package ical

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func icsOf(lines ...string) []byte { return []byte(strings.Join(lines, "\r\n") + "\r\n") }

func TestParseEventReadsAMeetingWithItsZone(t *testing.T) {
	w, err := ParseEvent(icsOf("BEGIN:VCALENDAR", "VERSION:2.0",
		"BEGIN:VTIMEZONE", "TZID:Europe/Berlin",
		"BEGIN:STANDARD", "DTSTART:19701025T030000", "TZOFFSETFROM:+0200", "TZOFFSETTO:+0100", "RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU", "END:STANDARD",
		"BEGIN:DAYLIGHT", "DTSTART:19700329T020000", "TZOFFSETFROM:+0100", "TZOFFSETTO:+0200", "RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU", "END:DAYLIGHT",
		"END:VTIMEZONE",
		"BEGIN:VEVENT", "UID:plmail-1", "DTSTAMP:20261231T080000Z",
		"DTSTART;TZID=Europe/Berlin:20270112T100000", "DTEND;TZID=Europe/Berlin:20270112T110000",
		"SUMMARY:Plan\\, 2027", "LOCATION:Room 1", "DESCRIPTION:line one\\nline two",
		"ORGANIZER;CN=Me:mailto:me@example.test",
		"ATTENDEE;CN=Me;PARTSTAT=ACCEPTED:mailto:me@example.test",
		"ATTENDEE;CN=\"Bob, B.\";ROLE=REQ-PARTICIPANT:mailto:Bob@Example.test",
		"ATTENDEE;ROLE=OPT-PARTICIPANT:mailto:eve@example.test",
		"ATTENDEE;CUTYPE=ROOM:mailto:room@example.test",
		"CLASS:PRIVATE",
		"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER:-PT15M", "END:VALARM",
		"END:VEVENT", "END:VCALENDAR"))
	if err != nil {
		t.Fatal(err)
	}
	e := w.Event
	if w.UID != "plmail-1" || e.Subject != "Plan, 2027" || e.Location != "Room 1" || e.Body != "line one\nline two" {
		t.Errorf("texts: %+v", w)
	}
	if !e.Start.Equal(time.Date(2027, 1, 12, 9, 0, 0, 0, time.UTC)) || !e.End.Equal(e.Start.Add(time.Hour)) {
		t.Errorf("times %v %v", e.Start, e.End)
	}
	if e.BusyStatus != 2 || e.Sensitivity != 2 || e.Reminder != 15 {
		t.Errorf("busy %d sensitivity %d reminder %d", e.BusyStatus, e.Sensitivity, e.Reminder)
	}
	if len(e.Attendees) != 3 || e.Attendees[0].Email != "bob@example.test" || e.Attendees[0].Name != "Bob, B." ||
		e.Attendees[0].Type != 1 || e.Attendees[1].Type != 2 || e.Attendees[2].Type != 3 {
		t.Errorf("attendees (the organizer is left out) %+v", e.Attendees)
	}
	tz := e.TimeZone
	if tz == nil || tz.Bias != -60 || tz.DaylightBias != -60 || tz.StandardDate.Month != 10 || tz.DaylightDate.Month != 3 ||
		tz.DaylightDate.Day != 5 || tz.DaylightDate.Hour != 2 {
		t.Errorf("zone %+v", tz)
	}
}

func TestParseEventUTCAndDuration(t *testing.T) {
	w, err := ParseEvent(icsOf("BEGIN:VCALENDAR", "BEGIN:VEVENT", "UID:x", "DTSTART:20270112T070000Z", "DURATION:PT1H30M",
		"TRANSP:TRANSPARENT", "END:VEVENT", "END:VCALENDAR"))
	if err != nil {
		t.Fatal(err)
	}
	if w.Event.End.Sub(w.Event.Start) != 90*time.Minute || w.Event.BusyStatus != 0 || w.Event.TimeZone != nil || len(w.Event.Attendees) != 0 {
		t.Errorf("%+v", w.Event)
	}
	w, err = ParseEvent(icsOf("BEGIN:VCALENDAR", "BEGIN:VEVENT", "UID:x", "DTSTART;TZID=Europe/Moscow:20270112T100000",
		"DTEND;TZID=Europe/Moscow:20270112T110000", "END:VEVENT", "END:VCALENDAR"))
	if err != nil || w.Event.TimeZone == nil || w.Event.TimeZone.Bias != -180 || w.Event.Start.Hour() != 7 {
		t.Fatalf("a named zone without VTIMEZONE: %+v %v", w, err)
	}
}

func TestParseEventRefusesWhatItCannotWrite(t *testing.T) {
	for name, ics := range map[string][]byte{
		"series":   icsOf("BEGIN:VCALENDAR", "BEGIN:VEVENT", "UID:x", "DTSTART:20270112T070000Z", "RRULE:FREQ=DAILY", "END:VEVENT", "END:VCALENDAR"),
		"instance": icsOf("BEGIN:VCALENDAR", "BEGIN:VEVENT", "UID:x", "RECURRENCE-ID:20270112T070000Z", "DTSTART:20270112T070000Z", "END:VEVENT", "END:VCALENDAR"),
		"all-day":  icsOf("BEGIN:VCALENDAR", "BEGIN:VEVENT", "UID:x", "DTSTART;VALUE=DATE:20270112", "END:VEVENT", "END:VCALENDAR"),
		"floating": icsOf("BEGIN:VCALENDAR", "BEGIN:VEVENT", "UID:x", "DTSTART:20270112T070000", "END:VEVENT", "END:VCALENDAR"),
		"no uid":   icsOf("BEGIN:VCALENDAR", "BEGIN:VEVENT", "DTSTART:20270112T070000Z", "END:VEVENT", "END:VCALENDAR"),
		"two":      icsOf("BEGIN:VCALENDAR", "BEGIN:VEVENT", "UID:x", "DTSTART:20270112T070000Z", "END:VEVENT", "BEGIN:VEVENT", "UID:y", "DTSTART:20270112T070000Z", "END:VEVENT", "END:VCALENDAR"),
		"method":   icsOf("BEGIN:VCALENDAR", "METHOD:REQUEST", "BEGIN:VEVENT", "UID:x", "DTSTART:20270112T070000Z", "END:VEVENT", "END:VCALENDAR"),
		"backward": icsOf("BEGIN:VCALENDAR", "BEGIN:VEVENT", "UID:x", "DTSTART:20270112T070000Z", "DTEND:20270112T060000Z", "END:VEVENT", "END:VCALENDAR"),
	} {
		if _, err := ParseEvent(ics); !errors.Is(err, ErrEventUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
