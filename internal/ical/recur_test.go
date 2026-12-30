package ical

import (
	"strings"
	"testing"
	"time"

	"easbridge/internal/upstream"
)

var moscow = &upstream.TimeZone{Bias: -180, StandardName: "Russian Standard Time"}

// W. Europe: UTC+1, daylight UTC+2 from the last Sunday of March 02:00 to the last
// Sunday of October 03:00.
var berlin = &upstream.TimeZone{
	Bias: -60, StandardName: "W. Europe Standard Time", DaylightName: "W. Europe Daylight Time",
	StandardDate: upstream.TransitionRule{Month: 10, DayOfWeek: 0, Day: 5, Hour: 3},
	DaylightDate: upstream.TransitionRule{Month: 3, DayOfWeek: 0, Day: 5, Hour: 2},
	DaylightBias: -60,
}

func render(t *testing.T, ev upstream.Event) string {
	t.Helper()
	_, ics := FromEventWithUID("u1", ev)
	return strings.ReplaceAll(string(ics), "\r\n ", "")
}

func has(t *testing.T, ics string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(ics, "\r\n"+l+"\r\n") {
			t.Errorf("missing %q in\n%s", l, ics)
		}
	}
}

func hasNot(t *testing.T, ics string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(ics, p) {
			t.Errorf("unexpected %q in\n%s", p, ics)
		}
	}
}

func TestWeeklySeriesInItsZone(t *testing.T) {
	// Monday 01:00 Moscow is Sunday 22:00 UTC: the weekday must be the local one.
	start := time.Date(2026, 11, 29, 22, 0, 0, 0, time.UTC)
	ev := upstream.Event{
		ServerID: "1:1", Subject: "Планёрка", Start: start, End: start.Add(30 * time.Minute),
		BusyStatus: 2, MeetingStatus: 3, ResponseType: 3, TimeZone: moscow,
		Recurrence: &upstream.Recurrence{Type: 1, Interval: 1, DayOfWeek: 2, FirstDayOfWeek: 1,
			Until: time.Date(2027, 3, 1, 22, 0, 0, 0, time.UTC)},
		Exceptions: []upstream.Exception{
			{Original: start.AddDate(0, 0, 14), Subject: "Планёрка (перенос)", Start: start.AddDate(0, 0, 15)},
			{Original: start.AddDate(0, 0, 7), Deleted: true},
		},
	}
	ics := render(t, ev)
	has(t, ics,
		"BEGIN:VTIMEZONE", "TZID:Etc/GMT-3", "TZOFFSETTO:+0300",
		"DTSTART;TZID=Etc/GMT-3:20261130T010000", "DTEND;TZID=Etc/GMT-3:20261130T013000",
		"RRULE:FREQ=WEEKLY;BYDAY=MO;WKST=MO;UNTIL=20270301T220000Z",
		"EXDATE;TZID=Etc/GMT-3:20261207T010000",
		"RECURRENCE-ID;TZID=Etc/GMT-3:20261214T010000",
		"DTSTART;TZID=Etc/GMT-3:20261215T010000", "DTEND;TZID=Etc/GMT-3:20261215T013000",
		"SUMMARY:Планёрка (перенос)", "STATUS:CONFIRMED", "X-EASBRIDGE-RESPONSE:ACCEPTED")
	if n := strings.Count(ics, "BEGIN:VEVENT"); n != 2 {
		t.Fatalf("%d VEVENTs, want the master and one override", n)
	}
	if strings.Index(ics, "RRULE") > strings.Index(ics, "RECURRENCE-ID") {
		t.Error("the master must come first")
	}
	// Exceptions in another order give the same bytes.
	ev.Exceptions[0], ev.Exceptions[1] = ev.Exceptions[1], ev.Exceptions[0]
	if render(t, ev) != ics {
		t.Error("output depends on the order of the exceptions")
	}
}

func TestSeriesWithDaylightSaving(t *testing.T) {
	// 09:00 Berlin in winter is 08:00 UTC, in summer 07:00 UTC.
	if got := localStamp(berlin, time.Date(2027, 1, 11, 8, 0, 0, 0, time.UTC)); got != "20270111T090000" {
		t.Errorf("winter %s", got)
	}
	if got := localStamp(berlin, time.Date(2027, 7, 12, 7, 0, 0, 0, time.UTC)); got != "20270712T090000" {
		t.Errorf("summer %s", got)
	}
	start := time.Date(2027, 1, 11, 8, 0, 0, 0, time.UTC)
	ics := render(t, upstream.Event{Start: start, End: start.Add(time.Hour), BusyStatus: 2, TimeZone: berlin,
		Recurrence: &upstream.Recurrence{Type: 3, Interval: 1, DayOfWeek: 2, WeekOfMonth: 5, Occurrences: 10}})
	has(t, ics,
		"TZID:W. Europe Standard Time",
		"DTSTART;TZID=W. Europe Standard Time:20270111T090000",
		"RRULE:FREQ=MONTHLY;BYDAY=-1MO;COUNT=10",
		"BEGIN:STANDARD", "DTSTART:19701025T030000", "RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU",
		"TZOFFSETFROM:+0200", "TZOFFSETTO:+0100",
		"BEGIN:DAYLIGHT", "DTSTART:19700329T020000", "RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU")
}

func TestRRuleTypes(t *testing.T) {
	for _, c := range []struct {
		r    upstream.Recurrence
		want string
	}{
		{upstream.Recurrence{Type: 0, Interval: 2}, "FREQ=DAILY;INTERVAL=2"},
		{upstream.Recurrence{Type: 0, DayOfWeek: 62}, "FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR"},
		{upstream.Recurrence{Type: 1, DayOfWeek: 2 | 32, Interval: 2}, "FREQ=WEEKLY;BYDAY=MO,FR;WKST=SU;INTERVAL=2"},
		{upstream.Recurrence{Type: 2, DayOfMonth: 15}, "FREQ=MONTHLY;BYMONTHDAY=15"},
		{upstream.Recurrence{Type: 3, DayOfWeek: 62, WeekOfMonth: 1}, "FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=1"},
		{upstream.Recurrence{Type: 5, MonthOfYear: 4, DayOfMonth: 12}, "FREQ=YEARLY;BYMONTH=4;BYMONTHDAY=12"},
		{upstream.Recurrence{Type: 6, MonthOfYear: 11, DayOfWeek: 16, WeekOfMonth: 4}, "FREQ=YEARLY;BYMONTH=11;BYDAY=4TH"},
		{upstream.Recurrence{Type: 4}, ""},
	} {
		r := c.r
		if got := rrule(&r, ""); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
}

func TestAllDaySeries(t *testing.T) {
	// A birthday: midnight Moscow is 21:00 UTC the day before.
	start := time.Date(2026, 4, 11, 21, 0, 0, 0, time.UTC)
	ics := render(t, upstream.Event{Start: start, End: start.Add(24 * time.Hour), AllDay: true, TimeZone: moscow,
		Recurrence: &upstream.Recurrence{Type: 5, MonthOfYear: 4, DayOfMonth: 12,
			Until: time.Date(2030, 4, 11, 21, 0, 0, 0, time.UTC)},
		Exceptions: []upstream.Exception{{Original: start.AddDate(1, 0, 0), Deleted: true}}})
	has(t, ics, "DTSTART;VALUE=DATE:20260412", "DTEND;VALUE=DATE:20260413",
		"RRULE:FREQ=YEARLY;BYMONTH=4;BYMONTHDAY=12;UNTIL=20300412", "EXDATE;VALUE=DATE:20270412")
	hasNot(t, ics, "VTIMEZONE")
}

func TestSingleEventStaysUTC(t *testing.T) {
	start := time.Date(2027, 1, 12, 10, 0, 0, 0, time.UTC)
	ics := render(t, upstream.Event{Start: start, End: start.Add(time.Hour), TimeZone: moscow, BusyStatus: 2,
		Exceptions: []upstream.Exception{{Original: start, Deleted: true}}})
	has(t, ics, "DTSTART:20270112T100000Z", "DTEND:20270112T110000Z")
	hasNot(t, ics, "VTIMEZONE", "TZID", "EXDATE", "RRULE")
}

func TestUnansweredMeetingAndAttendees(t *testing.T) {
	start := time.Date(2027, 1, 13, 8, 0, 0, 0, time.UTC)
	ics := render(t, upstream.Event{Start: start, End: start.Add(time.Hour), BusyStatus: 1, MeetingStatus: 3,
		ResponseType: 5, OrganizerName: "Org", OrganizerEmail: "org@corp.example",
		Attendees: []upstream.Attendee{
			{Name: "Иванов, Пётр", Email: "p@corp.example", Status: 3, Type: 1},
			{Name: "Anna", Email: "a@corp.example", Status: 0, Type: 2},
			{Name: "Room 1", Email: "room@corp.example", Status: 4, Type: 3},
			{Name: "No address"},
		}})
	has(t, ics,
		"STATUS:TENTATIVE", "X-EASBRIDGE-RESPONSE:NEEDS-ACTION",
		`ATTENDEE;CN="Иванов, Пётр";ROLE=REQ-PARTICIPANT;PARTSTAT=ACCEPTED:mailto:p@corp.example`,
		"ATTENDEE;CN=Anna;ROLE=OPT-PARTICIPANT;PARTSTAT=NEEDS-ACTION:mailto:a@corp.example",
		"ATTENDEE;CN=Room 1;CUTYPE=RESOURCE;ROLE=NON-PARTICIPANT;PARTSTAT=DECLINED:mailto:room@corp.example")
	hasNot(t, ics, "No address")
}

func TestTheAnswerIsAColour(t *testing.T) {
	start := time.Date(2027, 1, 13, 8, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		meeting, response int
		want              string
	}{
		"appointment":            {0, 0, ""},
		"organizer":              {1, 1, ""},
		"organizer, forwarded":   {9, 0, ""},
		"accepted":               {3, 3, ""},
		"not answered":           {3, 5, "darkorange"},
		"received, no answer":    {11, 0, "darkorange"},
		"tentative":              {3, 2, "goldenrod"},
		"declined":               {3, 4, "darkgray"},
		"cancelled":              {7, 3, "darkgray"},
		"cancelled, high status": {15, 5, "darkgray"},
	} {
		ics := render(t, upstream.Event{Start: start, End: start.Add(time.Hour), BusyStatus: 2, MeetingStatus: c.meeting, ResponseType: c.response})
		if c.want == "" {
			if strings.Contains(ics, "COLOR") {
				t.Errorf("%s: coloured", name)
			}
			continue
		}
		if !strings.Contains(ics, "\r\nCOLOR:"+c.want+"\r\n") {
			t.Errorf("%s: want COLOR:%s in\n%s", name, c.want, ics)
		}
		if strings.HasPrefix(name, "cancelled") && !strings.Contains(ics, "STATUS:CANCELLED") {
			t.Errorf("%s: not cancelled", name)
		}
	}
}
