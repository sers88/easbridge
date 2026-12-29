// Package ical renders the events of a calendar folder as iCalendar objects (RFC 5545)
// for the read-only CalDAV calendar (ADR-0017 of the fork owner).
//
// This is the first cut, made for the engine (part 2): one VEVENT with its times in UTC
// (or as dates for an all-day event), the summary, the location, the description, the
// organizer, the busy status, the class and a cancelled status. The recurrence rule, the
// exceptions, VTIMEZONE and the attendees come in part 3. The output is deterministic:
// the same event gives the same bytes, so its ETag only moves when the event does.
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
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:" + ProdID)
	line("CALSCALE:GREGORIAN")
	line("BEGIN:VEVENT")
	line("UID:" + Escape(uid))
	// DTSTAMP is required; the start keeps the bytes stable (Exchange sends no stamp the
	// library reads, and the time of rendering would move the ETag on every sync).
	line("DTSTAMP:" + utcStamp(ev.Start))
	if ev.AllDay {
		start := allDayDate(ev.Start, ev.TimeZone)
		end := allDayDate(ev.End, ev.TimeZone)
		if !end.After(start) {
			end = start.AddDate(0, 0, 1)
		}
		line("DTSTART;VALUE=DATE:" + start.Format("20060102"))
		line("DTEND;VALUE=DATE:" + end.Format("20060102"))
	} else {
		line("DTSTART:" + utcStamp(ev.Start))
		if !ev.End.IsZero() && !ev.End.Before(ev.Start) {
			line("DTEND:" + utcStamp(ev.End))
		}
	}
	if ev.Subject != "" {
		line("SUMMARY:" + Escape(ev.Subject))
	}
	if ev.Location != "" {
		line("LOCATION:" + Escape(ev.Location))
	}
	if ev.Body != "" {
		line("DESCRIPTION:" + Escape(ev.Body))
	}
	if ev.OrganizerEmail != "" {
		org := "ORGANIZER"
		if ev.OrganizerName != "" {
			org += ";CN=" + paramValue(ev.OrganizerName)
		}
		line(org + ":mailto:" + ev.OrganizerEmail)
	}
	switch ev.Sensitivity {
	case 1, 2:
		line("CLASS:PRIVATE")
	case 3:
		line("CLASS:CONFIDENTIAL")
	}
	if ev.BusyStatus == 0 {
		line("TRANSP:TRANSPARENT")
	} else {
		line("TRANSP:OPAQUE")
	}
	if ev.MeetingStatus == 5 || ev.MeetingStatus == 7 {
		line("STATUS:CANCELLED")
	} else if ev.BusyStatus == 1 {
		line("STATUS:TENTATIVE")
	}
	if ev.Reminder > 0 {
		line("BEGIN:VALARM")
		line("ACTION:DISPLAY")
		line("DESCRIPTION:" + Escape(nonEmpty(ev.Subject, "Reminder")))
		line("TRIGGER:-PT" + strconv.Itoa(ev.Reminder) + "M")
		line("END:VALARM")
	}
	line("END:VEVENT")
	line("END:VCALENDAR")
	return uid, []byte(b.String())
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
