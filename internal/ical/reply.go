package ical

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"easbridge/internal/upstream"
)

// Reading the iTIP REPLY (RFC 5546) a client mails when the user answers an invitation
// (ADR-0018 of the fork owner). Only what the bridge needs to answer the same meeting in
// Exchange is read: the UID, the instance, the attendee and their answer.

// Reply is the answer one meeting reply carries.
type Reply struct {
	UID string
	// Instance is the original start of the occurrence answered (RECURRENCE-ID); zero
	// for the whole meeting.
	Instance time.Time
	// Attendee is the address of the one ATTENDEE, lowercased.
	Attendee string
	// Response is the MeetingResponse UserResponse: 1 accepted, 2 tentative, 3 declined.
	Response int
}

// Reasons ParseReply gives up on a message that is a meeting reply.
var (
	ErrReplyShape    = errors.New("ical: a meeting reply must hold one VEVENT with one ATTENDEE and a UID")
	ErrReplyAnswer   = errors.New("ical: the PARTSTAT of the reply is not ACCEPTED, TENTATIVE or DECLINED")
	ErrReplyInstance = errors.New("ical: the RECURRENCE-ID of the reply cannot be read as an instant")
)

// maxCalendarPart caps the text/calendar part read from a message.
const maxCalendarPart = 1 << 20

// ParseReply finds the iTIP REPLY in a message. ok is false, with a nil error, for a
// message that carries none (most mail); an error means a reply was there but cannot be
// used, and the message goes out as it is.
func ParseReply(msg []byte) (r *Reply, ok bool, err error) {
	m, err := mail.ReadMessage(bytes.NewReader(msg))
	if err != nil {
		return nil, false, nil
	}
	ics := findCalendarPart(m.Header.Get("Content-Type"), m.Header.Get("Content-Transfer-Encoding"), m.Body, 0)
	if ics == nil || !strings.EqualFold(calendarMethod(ics), "REPLY") {
		return nil, false, nil
	}
	r, err = parseReplyObject(ics)
	return r, true, err
}

// findCalendarPart returns the first text/calendar part of an entity, decoded.
func findCalendarPart(ctype, cte string, body io.Reader, depth int) []byte {
	if depth > 8 {
		return nil
	}
	mt, params, err := mime.ParseMediaType(ctype)
	if err != nil {
		return nil
	}
	switch {
	case strings.HasPrefix(mt, "multipart/"):
		mr := multipart.NewReader(body, params["boundary"])
		for {
			p, err := mr.NextRawPart()
			if err != nil {
				return nil
			}
			if b := findCalendarPart(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p, depth+1); b != nil {
				return b
			}
		}
	case mt == "text/calendar" || mt == "application/ics":
		var rd io.Reader = io.LimitReader(body, maxCalendarPart)
		switch strings.ToLower(strings.TrimSpace(cte)) {
		case "base64":
			rd = base64.NewDecoder(base64.StdEncoding, newlineStripper{rd})
		case "quoted-printable":
			rd = quotedprintable.NewReader(rd)
		}
		b, err := io.ReadAll(io.LimitReader(rd, maxCalendarPart))
		if err != nil || len(b) == 0 {
			return nil
		}
		return b
	}
	return nil
}

// newlineStripper drops CR and LF, which base64.NewDecoder does not skip on its own
// in every position.
type newlineStripper struct{ r io.Reader }

func (n newlineStripper) Read(p []byte) (int, error) {
	k, err := n.r.Read(p)
	j := 0
	for _, c := range p[:k] {
		if c != '\r' && c != '\n' {
			p[j] = c
			j++
		}
	}
	return j, err
}

// contentLine is one unfolded content line: the name, its parameters and the value.
type contentLine struct {
	name   string
	params map[string]string
	value  string
}

// contentLines unfolds an iCalendar object into its lines.
func contentLines(ics []byte) []contentLine {
	var raw []string
	sc := bufio.NewScanner(bytes.NewReader(ics))
	sc.Buffer(make([]byte, 64*1024), maxCalendarPart)
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		if (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && len(raw) > 0 {
			raw[len(raw)-1] += l[1:]
			continue
		}
		raw = append(raw, l)
	}
	out := make([]contentLine, 0, len(raw))
	for _, l := range raw {
		if cl, ok := parseContentLine(l); ok {
			out = append(out, cl)
		}
	}
	return out
}

// parseContentLine splits "NAME;P=V;Q="x:y":value", honouring quoted parameter values.
func parseContentLine(l string) (contentLine, bool) {
	cl := contentLine{params: map[string]string{}}
	inQuote := false
	split := -1
	for i, c := range l {
		if c == '"' {
			inQuote = !inQuote
		} else if c == ':' && !inQuote {
			split = i
			break
		}
	}
	if split < 0 {
		return cl, false
	}
	head, value := l[:split], l[split+1:]
	parts := splitParams(head)
	cl.name = strings.ToUpper(strings.TrimSpace(parts[0]))
	for _, p := range parts[1:] {
		k, v, _ := strings.Cut(p, "=")
		cl.params[strings.ToUpper(strings.TrimSpace(k))] = strings.Trim(v, `"`)
	}
	cl.value = value
	return cl, cl.name != ""
}

func splitParams(s string) []string {
	var out []string
	inQuote, start := false, 0
	for i, c := range s {
		switch {
		case c == '"':
			inQuote = !inQuote
		case c == ';' && !inQuote:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// calendarMethod is the METHOD of the VCALENDAR.
func calendarMethod(ics []byte) string {
	for _, cl := range contentLines(ics) {
		if cl.name == "METHOD" {
			return strings.TrimSpace(cl.value)
		}
		if cl.name == "BEGIN" && strings.EqualFold(cl.value, "VEVENT") {
			break
		}
	}
	return ""
}

// zoneRule is one STANDARD or DAYLIGHT block of a VTIMEZONE.
type zoneRule struct {
	start  time.Time // DTSTART, local wall clock as UTC
	to     int       // TZOFFSETTO, minutes east
	yearly *upstream.TransitionRule
}

func parseReplyObject(ics []byte) (*Reply, error) {
	zones := map[string][]zoneRule{}
	var (
		depth                  []string
		zoneID                 string
		cur                    *zoneRule
		events, attendees      int
		uid, partstat, address string
		recur                  *contentLine
	)
	top := func() string {
		if len(depth) == 0 {
			return ""
		}
		return depth[len(depth)-1]
	}
	for _, cl := range contentLines(ics) {
		v := strings.TrimSpace(cl.value)
		switch cl.name {
		case "BEGIN":
			c := strings.ToUpper(v)
			depth = append(depth, c)
			switch c {
			case "VEVENT":
				events++
			case "STANDARD", "DAYLIGHT":
				cur = &zoneRule{}
			}
			continue
		case "END":
			c := strings.ToUpper(v)
			if (c == "STANDARD" || c == "DAYLIGHT") && cur != nil && zoneID != "" {
				zones[zoneID] = append(zones[zoneID], *cur)
				cur = nil
			}
			if c == "VTIMEZONE" {
				zoneID = ""
			}
			if len(depth) > 0 {
				depth = depth[:len(depth)-1]
			}
			continue
		}
		switch top() {
		case "VTIMEZONE":
			if cl.name == "TZID" {
				zoneID = v
			}
		case "STANDARD", "DAYLIGHT":
			if cur == nil {
				continue
			}
			switch cl.name {
			case "DTSTART":
				cur.start, _ = time.Parse("20060102T150405", v)
			case "TZOFFSETTO":
				cur.to, _ = parseOffset(v)
			case "RRULE":
				cur.yearly = yearlyRule(v)
			}
		case "VEVENT":
			if events != 1 {
				continue
			}
			switch cl.name {
			case "UID":
				uid = v
			case "RECURRENCE-ID":
				c := cl
				recur = &c
			case "ATTENDEE":
				attendees++
				partstat = strings.ToUpper(cl.params["PARTSTAT"])
				address = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v, "mailto:"), "MAILTO:")))
			}
		}
	}
	if events != 1 || attendees != 1 || uid == "" || address == "" {
		return nil, ErrReplyShape
	}
	r := &Reply{UID: uid, Attendee: address}
	switch partstat {
	case "ACCEPTED":
		r.Response = 1
	case "TENTATIVE":
		r.Response = 2
	case "DECLINED":
		r.Response = 3
	default:
		return nil, ErrReplyAnswer
	}
	if recur != nil {
		t, err := instant(*recur, zones)
		if err != nil {
			return nil, err
		}
		r.Instance = t
	}
	return r, nil
}

// parseOffset reads +HHMM or -HHMM(SS) as minutes east of UTC.
func parseOffset(s string) (int, bool) {
	if len(s) < 5 || (s[0] != '+' && s[0] != '-') {
		return 0, false
	}
	h, err1 := strconv.Atoi(s[1:3])
	m, err2 := strconv.Atoi(s[3:5])
	if err1 != nil || err2 != nil {
		return 0, false
	}
	off := h*60 + m
	if s[0] == '-' {
		off = -off
	}
	return off, true
}

// yearlyRule reads the RRULE of a VTIMEZONE block of the usual shape,
// FREQ=YEARLY;BYMONTH=m;BYDAY=nDD (n from -1 to 5), as a SYSTEMTIME rule.
func yearlyRule(v string) *upstream.TransitionRule {
	r := &upstream.TransitionRule{}
	freq := false
	for _, p := range strings.Split(v, ";") {
		k, val, _ := strings.Cut(p, "=")
		switch strings.ToUpper(k) {
		case "FREQ":
			freq = strings.EqualFold(val, "YEARLY")
		case "BYMONTH":
			r.Month, _ = strconv.Atoi(val)
		case "BYDAY":
			if len(val) < 3 {
				return nil
			}
			n, err := strconv.Atoi(val[:len(val)-2])
			if err != nil {
				return nil
			}
			day := strings.ToUpper(val[len(val)-2:])
			r.DayOfWeek = -1
			for i, d := range weekdays {
				if d == day {
					r.DayOfWeek = i
				}
			}
			if r.DayOfWeek < 0 || n == 0 || n < -1 || n > 5 {
				return nil
			}
			if n == -1 {
				n = 5
			}
			r.Day = n
		}
	}
	if !freq || r.Month < 1 || r.Month > 12 || r.Day == 0 {
		return nil
	}
	return r
}

// instant reads a DATE-TIME property as an instant: UTC, or local time with a TZID the
// reply defines (VTIMEZONE) or names as an Etc/GMT zone or an IANA zone. A date or a
// floating time is refused: the instance would be a guess.
func instant(cl contentLine, zones map[string][]zoneRule) (time.Time, error) {
	v := strings.TrimSpace(cl.value)
	if strings.EqualFold(cl.params["VALUE"], "DATE") {
		return time.Time{}, ErrReplyInstance
	}
	if strings.HasSuffix(v, "Z") {
		t, err := time.Parse("20060102T150405Z", v)
		if err != nil {
			return time.Time{}, ErrReplyInstance
		}
		return t, nil
	}
	local, err := time.Parse("20060102T150405", v)
	if err != nil {
		return time.Time{}, ErrReplyInstance
	}
	tzid := cl.params["TZID"]
	if tzid == "" {
		return time.Time{}, ErrReplyInstance
	}
	if rules := zones[tzid]; len(rules) > 0 {
		if off, ok := offsetOfLocal(rules, local); ok {
			return local.Add(-time.Duration(off) * time.Minute), nil
		}
		return time.Time{}, ErrReplyInstance
	}
	if off, ok := etcOffset(tzid); ok {
		return local.Add(-time.Duration(off) * time.Minute), nil
	}
	if loc, err := time.LoadLocation(tzid); err == nil {
		return time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), local.Minute(), local.Second(), 0, loc).UTC(), nil
	}
	return time.Time{}, ErrReplyInstance
}

// etcOffset reads the names tzID writes: Etc/UTC and Etc/GMT-N (UTC+N) or Etc/GMT+N.
func etcOffset(id string) (int, bool) {
	switch id {
	case "Etc/UTC", "UTC", "Etc/GMT":
		return 0, true
	}
	rest, ok := strings.CutPrefix(id, "Etc/GMT")
	if !ok || len(rest) < 2 {
		return 0, false
	}
	h, err := strconv.Atoi(rest[1:])
	if err != nil || h > 14 {
		return 0, false
	}
	if rest[0] == '-' {
		return h * 60, true
	}
	if rest[0] == '+' {
		return -h * 60, true
	}
	return 0, false
}

// offsetOfLocal is the offset in force at a local wall-clock time: that of the block
// whose latest onset at or before it is the latest of all.
func offsetOfLocal(rules []zoneRule, local time.Time) (int, bool) {
	var best time.Time
	off, found := 0, false
	for _, r := range rules {
		for _, y := range []int{local.Year(), local.Year() - 1} {
			onset := r.start
			if r.yearly != nil {
				rule := *r.yearly
				rule.Hour, rule.Minute = r.start.Hour(), r.start.Minute()
				if y < r.start.Year() {
					continue
				}
				onset = transition(y, rule)
			}
			if onset.After(local) {
				continue
			}
			if !found || onset.After(best) {
				best, off, found = onset, r.to, true
			}
		}
	}
	return off, found
}
