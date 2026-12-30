// Package ical renders the events of a calendar folder as iCalendar objects (RFC 5545)
// for the read-only CalDAV calendar (ADR-0017 of the fork owner).
//
// A single event is one VEVENT with its times in UTC (or as dates for an all-day event).
// A series is written in its own zone with its VTIMEZONE, the RRULE, an EXDATE per
// deleted instance and an override VEVENT (RECURRENCE-ID) per changed one. The attendees
// carry their PARTSTAT, and a meeting the user has not answered is STATUS:TENTATIVE.
// The output is deterministic: the same event gives the same bytes, so its ETag only
// moves when the event does.
package ical

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"easbridge/internal/upstream"
)

// ProdID names the producer of the objects.
const ProdID = "-//easbridge//read-only calendar//EN"

// EventUID is the UID of an event: Exchange's own when it sent one, otherwise DerivedUID.
func EventUID(account, folderServerID string, ev upstream.Event) string {
	if u := strings.TrimSpace(ev.UID); u != "" {
		return u
	}
	return DerivedUID(account, folderServerID, ev.ServerID)
}

// DerivedUID is a stable UID made of the account, the folder's ServerId and the item's
// ServerId. It is also the UID of an item whose Exchange UID another item of the same
// folder already carries: Exchange lets two items share one (copies of a meeting), and a
// CalDAV calendar must not (RFC 4791 section 4.1).
func DerivedUID(account, folderServerID, itemServerID string) string {
	sum := sha256.Sum256([]byte(account + "\x00" + folderServerID + "\x00" + itemServerID))
	return "eas-" + hex.EncodeToString(sum[:])[:32]
}

// FromEvent renders one event as a VCALENDAR with one VEVENT.
func FromEvent(account, folderServerID string, ev upstream.Event) (uid string, ics []byte) {
	return FromEventWithUID(EventUID(account, folderServerID, ev), ev)
}

// FromEventWithUID renders an event under a UID the caller chose (DerivedUID for an item
// whose Exchange UID is taken in its calendar).
func FromEventWithUID(uid string, ev upstream.Event) (string, []byte) {
	var b strings.Builder
	line := func(s string) { writeFolded(&b, s) }
	form := formFor(ev)
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:" + ProdID)
	line("CALSCALE:GREGORIAN")
	if form.tz != nil {
		writeVTimezone(line, form.tz)
	}
	writeVEvent(line, uid, ev, form, nil)
	if ev.Recurrence != nil {
		for _, x := range sortedExceptions(ev.Exceptions) {
			if !x.Deleted && !x.Original.IsZero() {
				x := x
				writeVEvent(line, uid, ev, form, &x)
			}
		}
	}
	line("END:VCALENDAR")
	return uid, []byte(b.String())
}

// writeVEvent writes the VEVENT of an event, or with x the override of one instance of
// its series (RECURRENCE-ID, the instance's own values over the master's).
func writeVEvent(line func(string), uid string, ev upstream.Event, form timeForm, x *upstream.Exception) {
	start, end := ev.Start, ev.End
	subject, location, body := ev.Subject, ev.Location, ev.Body
	busy, reminder := ev.BusyStatus, ev.Reminder
	if x != nil {
		dur := ev.End.Sub(ev.Start)
		start = x.Original
		if !x.Start.IsZero() {
			start = x.Start
		}
		end = start.Add(dur)
		if !x.End.IsZero() && !x.End.Before(start) {
			end = x.End
		}
		subject, location, body = nonEmpty(x.Subject, subject), nonEmpty(x.Location, location), nonEmpty(x.Body, body)
		if x.BusyStatus > 0 {
			busy = x.BusyStatus
		}
		if x.Reminder > 0 {
			reminder = x.Reminder
		}
	}
	line("BEGIN:VEVENT")
	line("UID:" + Escape(uid))
	// DTSTAMP is required; the start keeps the bytes stable (Exchange sends no stamp the
	// library reads, and the time of rendering would move the ETag on every sync).
	line("DTSTAMP:" + utcStamp(start))
	if x != nil {
		line(form.prop("RECURRENCE-ID", x.Original))
	}
	if ev.AllDay {
		s := allDayDate(start, ev.TimeZone)
		e := allDayDate(end, ev.TimeZone)
		if !e.After(s) {
			e = s.AddDate(0, 0, 1)
		}
		line("DTSTART;VALUE=DATE:" + s.Format("20060102"))
		line("DTEND;VALUE=DATE:" + e.Format("20060102"))
	} else {
		line(form.prop("DTSTART", start))
		if !end.IsZero() && !end.Before(start) {
			line(form.prop("DTEND", end))
		}
	}
	if x == nil && ev.Recurrence != nil {
		if rule := rrule(ev.Recurrence, form.until(ev.Recurrence.Until)); rule != "" {
			line("RRULE:" + rule)
		}
		for _, d := range sortedExceptions(ev.Exceptions) {
			if d.Deleted && !d.Original.IsZero() {
				line(form.prop("EXDATE", d.Original))
			}
		}
	}
	if subject != "" {
		line("SUMMARY:" + Escape(subject))
	}
	if location != "" {
		line("LOCATION:" + Escape(location))
	}
	if body != "" {
		line("DESCRIPTION:" + Escape(body))
	}
	if ev.OrganizerEmail != "" {
		org := "ORGANIZER"
		if ev.OrganizerName != "" {
			org += ";CN=" + paramValue(ev.OrganizerName)
		}
		line(org + ":mailto:" + ev.OrganizerEmail)
	}
	for _, a := range ev.Attendees {
		if s := attendeeLine(a); s != "" {
			line(s)
		}
	}
	switch ev.Sensitivity {
	case 1, 2:
		line("CLASS:PRIVATE")
	case 3:
		line("CLASS:CONFIDENTIAL")
	}
	if busy == 0 {
		line("TRANSP:TRANSPARENT")
	} else {
		line("TRANSP:OPAQUE")
	}
	// A meeting the user has not answered (or answered tentatively) is TENTATIVE, so a
	// client can tell it from an accepted one; X-EASBRIDGE-RESPONSE keeps the answer.
	switch {
	case cancelled(ev):
		line("STATUS:CANCELLED")
	case ev.ResponseType == 2 || ev.ResponseType == 5 || busy == 1:
		line("STATUS:TENTATIVE")
	case ev.MeetingStatus != 0:
		line("STATUS:CONFIRMED")
	}
	if ev.ResponseType >= 2 && ev.ResponseType <= 5 {
		line("X-EASBRIDGE-RESPONSE:" + partStat(ev.ResponseType))
	}
	if c := responseColor(ev); c != "" {
		line("COLOR:" + c)
	}
	if reminder > 0 {
		line("BEGIN:VALARM")
		line("ACTION:DISPLAY")
		line("DESCRIPTION:" + Escape(nonEmpty(subject, "Reminder")))
		line("TRIGGER:-PT" + strconv.Itoa(reminder) + "M")
		line("END:VALARM")
	}
	line("END:VEVENT")
}
func nonEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func utcStamp(t time.Time) string {
	if t.IsZero() {
		return "19700101T000000Z"
	}
	return t.UTC().Format("20060102T150405Z")
}

// allDayDate is the local calendar date of an all-day boundary. Exchange sends the
// local midnight in UTC (Moscow: 21:00 the day before); the event's zone, when given,
// turns it back. Without a zone the UTC date is used, rounded to the nearest midnight.
func allDayDate(t time.Time, tz *upstream.TimeZone) time.Time {
	if tz != nil {
		t = t.Add(-time.Duration(tz.Bias) * time.Minute)
	} else {
		t = t.UTC().Add(12 * time.Hour)
	}
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// Escape escapes a TEXT value (RFC 5545 section 3.3.11).
func Escape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`)
	return r.Replace(s)
}

// paramValue quotes a parameter value when it holds a character that needs it, and
// drops the characters a parameter cannot hold.
func paramValue(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '"' || r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if strings.ContainsAny(s, ";:,") {
		return `"` + s + `"`
	}
	return s
}

// writeFolded writes one content line, folded at 75 octets without splitting a UTF-8
// sequence, with CRLF line ends.
func writeFolded(b *strings.Builder, s string) {
	limit := 75
	for len(s) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		b.WriteString(s[:cut])
		b.WriteString("\r\n ")
		s = s[cut:]
		limit = 74 // the leading space of the continuation counts
	}
	b.WriteString(s)
	b.WriteString("\r\n")
}

// responseColor is the COLOR (RFC 7986, a CSS3 name) that tells the user's answer at a
// glance: dark orange for an invitation not answered yet, goldenrod for a tentative
// answer, dark gray for a declined or cancelled meeting. An accepted meeting, one the
// user organizes and an appointment get none and keep the colour of their calendar.
func responseColor(ev upstream.Event) string {
	switch {
	case cancelled(ev):
		return "darkgray"
	case ev.MeetingStatus&3 != 3 || ev.ResponseType == 1 || ev.ResponseType == 3:
		return ""
	case ev.ResponseType == 4:
		return "darkgray"
	case ev.ResponseType == 2:
		return "goldenrod"
	default: // a received meeting, answered with nothing yet (5) or not said (0)
		return "darkorange"
	}
}

// cancelled reports a cancelled meeting: MeetingStatus 5, 7, 13 or 15 (MS-ASCAL 2.2.2.29,
// where 9 to 15 repeat 1 to 7).
func cancelled(ev upstream.Event) bool { return ev.MeetingStatus&5 == 5 }
