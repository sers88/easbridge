package ical

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"easbridge/internal/upstream"
)

// Reading an event a CalDAV client writes (ADR-0023 of the fork owner): one VEVENT,
// with a start and an end at an instant, becomes the fields of an Exchange calendar item.
// What the bridge cannot turn into the same item in Exchange is refused rather than
// guessed: series and their instances, all-day events, floating times.

// Reasons ParseEvent refuses an event. Every one wraps ErrEventUnsupported.
var (
	ErrEventUnsupported = errors.New("ical: the event cannot be written to Exchange")
	errEventShape       = wrapUnsupported("the object must hold exactly one VEVENT, with a UID")
	errEventSeries      = wrapUnsupported("recurring events and single occurrences are not written yet")
	errEventAllDay      = wrapUnsupported("all-day events are not written yet")
	errEventTime        = wrapUnsupported("DTSTART and DTEND must be instants: UTC or with a TZID")
	errEventMethod      = wrapUnsupported("an object with a METHOD is a message, not a calendar resource")
)

type unsupported struct{ msg string }

func (e unsupported) Error() string        { return "ical: " + e.msg }
func (e unsupported) Is(target error) bool { return target == ErrEventUnsupported }

func wrapUnsupported(msg string) error { return unsupported{msg} }

// Written is an event read from a client: its UID and the fields of the item.
type Written struct {
	UID   string
	Event upstream.Event
}

type zoneBlock struct {
	daylight bool
	rule     zoneRule
	hour     int
	minute   int
}

// ParseEvent reads the event a client PUTs.
func ParseEvent(ics []byte) (*Written, error) {
	lines := contentLines(ics)
	zones := map[string][]zoneBlock{}
	var (
		depth       []string
		zoneID      string
		cur         *zoneBlock
		events      int
		w           Written
		start, end  *contentLine
		duration    string
		inAlarm     bool
		alarmSeen   bool
		organizer   string
		attendees   []upstream.Attendee
		seenAddress = map[string]bool{}
	)
	top := func() string {
		if len(depth) == 0 {
			return ""
		}
		return depth[len(depth)-1]
	}
	for _, cl := range lines {
		v := strings.TrimSpace(cl.value)
		switch cl.name {
		case "BEGIN":
			c := strings.ToUpper(v)
			depth = append(depth, c)
			switch c {
			case "VEVENT":
				events++
			case "STANDARD", "DAYLIGHT":
				cur = &zoneBlock{daylight: c == "DAYLIGHT"}
			case "VALARM":
				inAlarm = true
			}
			continue
		case "END":
			c := strings.ToUpper(v)
			switch c {
			case "STANDARD", "DAYLIGHT":
				if cur != nil && zoneID != "" {
					zones[zoneID] = append(zones[zoneID], *cur)
				}
				cur = nil
			case "VTIMEZONE":
				zoneID = ""
			case "VALARM":
				inAlarm, alarmSeen = false, true
			}
			if len(depth) > 0 {
				depth = depth[:len(depth)-1]
			}
			continue
		case "METHOD":
			if len(depth) == 1 {
				return nil, errEventMethod
			}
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
				cur.rule.start, _ = time.Parse("20060102T150405", v)
				cur.hour, cur.minute = cur.rule.start.Hour(), cur.rule.start.Minute()
			case "TZOFFSETTO":
				cur.rule.to, _ = parseOffset(v)
			case "RRULE":
				cur.rule.yearly = yearlyRule(v)
			}
		case "VALARM":
			if inAlarm && !alarmSeen && cl.name == "TRIGGER" && !strings.EqualFold(cl.params["VALUE"], "DATE-TIME") &&
				!strings.EqualFold(cl.params["RELATED"], "END") {
				if d, ok := parseDuration(v); ok && d < 0 {
					w.Event.Reminder = int(-d / time.Minute)
				}
			}
		case "VEVENT":
			if events != 1 {
				continue
			}
			switch cl.name {
			case "UID":
				w.UID = v
			case "RRULE", "RDATE", "EXDATE", "RECURRENCE-ID":
				return nil, errEventSeries
			case "DTSTART":
				c := cl
				start = &c
			case "DTEND":
				c := cl
				end = &c
			case "DURATION":
				duration = v
			case "SUMMARY":
				w.Event.Subject = unescape(cl.value)
			case "LOCATION":
				w.Event.Location = unescape(cl.value)
			case "DESCRIPTION":
				w.Event.Body = unescape(cl.value)
			case "CLASS":
				switch strings.ToUpper(v) {
				case "PRIVATE":
					w.Event.Sensitivity = 2
				case "CONFIDENTIAL":
					w.Event.Sensitivity = 3
				}
			case "TRANSP":
				if strings.EqualFold(v, "TRANSPARENT") {
					w.Event.BusyStatus = -1
				}
			case "ORGANIZER":
				organizer = address(v)
			case "ATTENDEE":
				a := upstream.Attendee{Name: cl.params["CN"], Email: address(v), Type: 1}
				if strings.EqualFold(cl.params["ROLE"], "OPT-PARTICIPANT") || strings.EqualFold(cl.params["ROLE"], "NON-PARTICIPANT") {
					a.Type = 2
				}
				switch strings.ToUpper(cl.params["CUTYPE"]) {
				case "RESOURCE", "ROOM":
					a.Type = 3
				}
				if a.Email != "" && !seenAddress[a.Email] {
					seenAddress[a.Email] = true
					attendees = append(attendees, a)
				}
			}
		}
	}
	if events != 1 || w.UID == "" || start == nil {
		return nil, errEventShape
	}
	if strings.EqualFold(start.params["VALUE"], "DATE") || (end != nil && strings.EqualFold(end.params["VALUE"], "DATE")) {
		return nil, errEventAllDay
	}
	flat := flatZones(zones)
	s, err := instant(*start, flat)
	if err != nil {
		return nil, errEventTime
	}
	e := s
	switch {
	case end != nil:
		if e, err = instant(*end, flat); err != nil {
			return nil, errEventTime
		}
	case duration != "":
		d, ok := parseDuration(duration)
		if !ok || d < 0 {
			return nil, errEventTime
		}
		e = s.Add(d)
	}
	if e.Before(s) {
		return nil, errEventTime
	}
	w.Event.Start, w.Event.End = s, e
	if w.Event.BusyStatus == -1 {
		w.Event.BusyStatus = 0
	} else {
		w.Event.BusyStatus = 2
	}
	for _, a := range attendees {
		if a.Email != organizer {
			w.Event.Attendees = append(w.Event.Attendees, a)
		}
	}
	w.Event.TimeZone = eventZone(start.params["TZID"], zones[start.params["TZID"]], s)
	return &w, nil
}

func flatZones(z map[string][]zoneBlock) map[string][]zoneRule {
	out := make(map[string][]zoneRule, len(z))
	for id, bs := range z {
		for _, b := range bs {
			out[id] = append(out[id], b.rule)
		}
	}
	return out
}

// eventZone is the Exchange time zone of an event that starts at s in tzid: the rules of
// its VTIMEZONE, else the offset the named zone has at s. nil (UTC) when there is none.
func eventZone(tzid string, blocks []zoneBlock, s time.Time) *upstream.TimeZone {
	if tzid == "" {
		return nil
	}
	name := tzid
	if len(name) > 31 {
		name = name[:31]
	}
	if len(blocks) > 0 {
		var std, dl *zoneBlock
		for i := range blocks {
			b := &blocks[i]
			switch {
			case b.daylight && (dl == nil || b.rule.start.After(dl.rule.start)):
				dl = b
			case !b.daylight && (std == nil || b.rule.start.After(std.rule.start)):
				std = b
			}
		}
		if std == nil {
			std, dl = dl, nil
		}
		tz := &upstream.TimeZone{Bias: -std.rule.to, StandardName: name, DaylightName: name}
		if dl != nil && std.rule.yearly != nil && dl.rule.yearly != nil {
			tz.StandardDate = *std.rule.yearly
			tz.StandardDate.Hour, tz.StandardDate.Minute = std.hour, std.minute
			tz.DaylightDate = *dl.rule.yearly
			tz.DaylightDate.Hour, tz.DaylightDate.Minute = dl.hour, dl.minute
			tz.DaylightBias = -(dl.rule.to - std.rule.to)
		}
		return tz
	}
	if off, ok := etcOffset(tzid); ok {
		return &upstream.TimeZone{Bias: -off, StandardName: name, DaylightName: name}
	}
	if loc, err := time.LoadLocation(tzid); err == nil {
		_, off := s.In(loc).Zone()
		return &upstream.TimeZone{Bias: -off / 60, StandardName: name, DaylightName: name}
	}
	return nil
}

func address(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 7 && strings.EqualFold(v[:7], "mailto:") {
		v = v[7:]
	}
	return strings.ToLower(strings.TrimSpace(v))
}

// unescape reads a TEXT value (RFC 5545 section 3.3.11).
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 == len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch s[i] {
		case 'n', 'N':
			b.WriteByte('\n')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// parseDuration reads an RFC 5545 duration: [+-]P[nW][nD][T[nH][nM][nS]].
func parseDuration(s string) (time.Duration, bool) {
	neg := false
	switch {
	case strings.HasPrefix(s, "-"):
		neg, s = true, s[1:]
	case strings.HasPrefix(s, "+"):
		s = s[1:]
	}
	if !strings.HasPrefix(strings.ToUpper(s), "P") {
		return 0, false
	}
	s = strings.ToUpper(s[1:])
	var d time.Duration
	inTime, num, any := false, "", false
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			num += string(c)
		case c == 'T':
			inTime = true
		default:
			n, err := strconv.Atoi(num)
			if err != nil {
				return 0, false
			}
			num, any = "", true
			switch {
			case c == 'W' && !inTime:
				d += time.Duration(n) * 7 * 24 * time.Hour
			case c == 'D' && !inTime:
				d += time.Duration(n) * 24 * time.Hour
			case c == 'H' && inTime:
				d += time.Duration(n) * time.Hour
			case c == 'M' && inTime:
				d += time.Duration(n) * time.Minute
			case c == 'S' && inTime:
				d += time.Duration(n) * time.Second
			default:
				return 0, false
			}
		}
	}
	if num != "" || !any {
		return 0, false
	}
	if neg {
		d = -d
	}
	return d, true
}
