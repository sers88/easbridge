package ical

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"easbridge/internal/upstream"
)

func TestARenderedEventIsStableAndEscaped(t *testing.T) {
	start := time.Date(2027, 1, 11, 7, 0, 0, 0, time.UTC)
	ev := upstream.Event{ServerID: "1:1", UID: "U-1", Subject: "Планёрка; итоги, план", Location: `Room\5`,
		Body: "line 1\nline 2", Start: start, End: start.Add(30 * time.Minute), BusyStatus: 2, Reminder: 15,
		OrganizerName: "Org, Inc", OrganizerEmail: "org@example.test", Sensitivity: 2}
	uid, a := FromEvent("u", "f", ev)
	_, b := FromEvent("u", "f", ev)
	if uid != "U-1" || string(a) != string(b) {
		t.Fatalf("not deterministic or wrong uid %q", uid)
	}
	s := string(a)
	for _, want := range []string{
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\n", "UID:U-1\r\n", "DTSTART:20270111T070000Z\r\n", "DTEND:20270111T073000Z\r\n",
		`SUMMARY:Планёрка\; итоги\, план` + "\r\n", `LOCATION:Room\\5` + "\r\n", `DESCRIPTION:line 1\nline 2` + "\r\n",
		`ORGANIZER;CN="Org, Inc":mailto:org@example.test` + "\r\n", "CLASS:PRIVATE\r\n", "TRANSP:OPAQUE\r\n",
		"TRIGGER:-PT15M\r\n", "END:VEVENT\r\nEND:VCALENDAR\r\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
}

func TestAnEventWithoutAUIDGetsAStableOne(t *testing.T) {
	ev := upstream.Event{ServerID: "1:2", Start: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
	u1, _ := FromEvent("u", "f", ev)
	u2, _ := FromEvent("u", "g", ev)
	if !strings.HasPrefix(u1, "eas-") || len(u1) != 36 || u1 == u2 {
		t.Errorf("uids %q %q", u1, u2)
	}
}

func TestAnAllDayEventIsADateInTheOrganizersZone(t *testing.T) {
	// Moscow: the day starts at 21:00 UTC of the day before.
	ev := upstream.Event{ServerID: "1", AllDay: true,
		Start: time.Date(2027, 1, 6, 21, 0, 0, 0, time.UTC), End: time.Date(2027, 1, 7, 21, 0, 0, 0, time.UTC),
		TimeZone: &upstream.TimeZone{Bias: -180}}
	_, b := FromEvent("u", "f", ev)
	s := string(b)
	if !strings.Contains(s, "DTSTART;VALUE=DATE:20270107\r\n") || !strings.Contains(s, "DTEND;VALUE=DATE:20270108\r\n") {
		t.Errorf("all-day dates:\n%s", s)
	}
	ev.TimeZone = nil
	_, b = FromEvent("u", "f", ev)
	if !strings.Contains(string(b), "DTSTART;VALUE=DATE:20270107\r\n") {
		t.Errorf("without a zone:\n%s", b)
	}
}

func TestLongLinesAreFoldedWithoutSplittingACharacter(t *testing.T) {
	ev := upstream.Event{ServerID: "1", Subject: strings.Repeat("Ж", 100), Start: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
	_, b := FromEvent("u", "f", ev)
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\r\n"), "\r\n") {
		if len(l) > 75 || !utf8.ValidString(l) {
			t.Errorf("line of %d octets or broken UTF-8: %q", len(l), l)
		}
	}
	unfolded := strings.ReplaceAll(string(b), "\r\n ", "")
	if !strings.Contains(unfolded, "SUMMARY:"+strings.Repeat("Ж", 100)+"\r\n") {
		t.Errorf("unfolding does not give the subject back")
	}
}

func TestACancelledMeetingAndAFreeSlot(t *testing.T) {
	_, b := FromEvent("u", "f", upstream.Event{ServerID: "1", MeetingStatus: 5, BusyStatus: 0, Start: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)})
	if s := string(b); !strings.Contains(s, "STATUS:CANCELLED\r\n") || !strings.Contains(s, "TRANSP:TRANSPARENT\r\n") {
		t.Errorf("%s", s)
	}
}
