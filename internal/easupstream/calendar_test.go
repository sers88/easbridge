package easupstream_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hstern/go-activesync/eas"
	"github.com/hstern/go-activesync/wbxml"
)

// ---- Calendar Sync -------------------------------------------------------------

func cal(name, v string) *wbxml.Element { return e(wbxml.PageCalendar, name, txt(v)) }

func eventAdd(id string, kids ...*wbxml.Element) *wbxml.Element {
	app := e(wbxml.PageAirSync, "ApplicationData")
	for _, k := range kids {
		app.Children = append(app.Children, k)
	}
	return e(wbxml.PageAirSync, "Add", e(wbxml.PageAirSync, "ServerId", txt(id)), app)
}

func TestSyncCalendarFirstRequestIsTheKeyAndTheCollectionAndNothingElse(t *testing.T) {
	f := newFixture(t)
	m := f.open("")
	f.fake.on("Sync", func(*http.Request, *wbxml.Element) (int, *wbxml.Element) { return 0, syncResp("1", "k1", "1") })
	d, err := m.SyncCalendar(ctx, "1", "0")
	if err != nil || d.NewKey != "k1" || d.Reset || len(d.Added)+len(d.Changed)+len(d.Deleted) != 0 {
		t.Fatalf("%+v %v", d, err)
	}
	if f.fake.count("Sync") != 1 {
		t.Fatalf("%d requests", f.fake.count("Sync"))
	}
	var names []string
	for _, k := range kids(f.fake.last("Sync").Root.Find("Collection")) {
		names = append(names, k.Name)
	}
	if strings.Join(names, ",") != "SyncKey,CollectionId" {
		t.Errorf("the request for a first SyncKey holds %v (anything else is Sync status 4)", names)
	}
}

func TestSyncCalendarMapsAnEventWithItsRecurrenceExceptionsAndZone(t *testing.T) {
	f := newFixture(t)
	m := f.open("")
	tz := eas.EncodeTimeZone(time.FixedZone("MSK", 3*3600))
	f.fake.on("Sync", func(r *http.Request, in *wbxml.Element) (int, *wbxml.Element) {
		key, _ := text(in, "SyncKey")
		if key != "k1" {
			return 0, syncResp("1", "k1", "1")
		}
		return 0, syncResp("1", "k2", "1", commands(
			eventAdd("1:1",
				cal("TimeZone", tz), cal("UID", "040000008200E00074C5B7101A82E008"), cal("Subject", "Планёрка"),
				cal("StartTime", "20270111T070000Z"), cal("EndTime", "20270111T073000Z"),
				cal("BusyStatus", "2"), cal("Sensitivity", "0"), cal("MeetingStatus", "1"), cal("Reminder", "15"),
				cal("OrganizerName", "Org"), cal("OrganizerEmail", "org@example.test"),
				e(wbxml.PageAirSyncBase, "Location", e(wbxml.PageAirSyncBase, "DisplayName", txt("Room 5"))),
				e(wbxml.PageCalendar, "Attendees", e(wbxml.PageCalendar, "Attendee",
					cal("Email", "a@example.test"), cal("Name", "A"), cal("AttendeeStatus", "3"), cal("AttendeeType", "1"))),
				e(wbxml.PageCalendar, "Recurrence",
					cal("Recurrence_Type", "1"), cal("Recurrence_Interval", "1"), cal("Recurrence_DayOfWeek", "62")),
				e(wbxml.PageCalendar, "Exceptions",
					e(wbxml.PageCalendar, "Exception", cal("ExceptionStartTime", "20270112T070000Z"), cal("Deleted", "1")),
					e(wbxml.PageCalendar, "Exception", cal("ExceptionStartTime", "20270113T070000Z"),
						cal("StartTime", "20270113T090000Z"), cal("EndTime", "20270113T093000Z"), cal("Subject", "Moved"))),
			),
			e(wbxml.PageAirSync, "Delete", e(wbxml.PageAirSync, "ServerId", txt("1:9"))),
		))
	})
	if _, err := m.SyncCalendar(ctx, "1", "0"); err != nil {
		t.Fatal(err)
	}
	d, err := m.SyncCalendar(ctx, "1", "k1")
	if err != nil {
		t.Fatal(err)
	}
	if d.NewKey != "k2" || len(d.Added) != 1 || strings.Join(d.Deleted, ",") != "1:9" {
		t.Fatalf("delta %+v", d)
	}
	ev := d.Added[0]
	start := time.Date(2027, 1, 11, 7, 0, 0, 0, time.UTC)
	if ev.ServerID != "1:1" || ev.UID != "040000008200E00074C5B7101A82E008" || ev.Subject != "Планёрка" || ev.Location != "Room 5" ||
		!ev.Start.Equal(start) || !ev.End.Equal(start.Add(30*time.Minute)) || ev.AllDay ||
		ev.BusyStatus != 2 || ev.MeetingStatus != 1 || ev.Reminder != 15 ||
		ev.OrganizerEmail != "org@example.test" || ev.OrganizerName != "Org" {
		t.Errorf("event %+v", ev)
	}
	if len(ev.Attendees) != 1 || ev.Attendees[0].Email != "a@example.test" || ev.Attendees[0].Status != 3 || ev.Attendees[0].Type != 1 {
		t.Errorf("attendees %+v", ev.Attendees)
	}
	if r := ev.Recurrence; r == nil || r.Type != 1 || r.Interval != 1 || r.DayOfWeek != 62 || !r.Until.IsZero() {
		t.Errorf("recurrence %+v", r)
	}
	if len(ev.Exceptions) != 2 || !ev.Exceptions[0].Deleted || !ev.Exceptions[0].Original.Equal(start.Add(24*time.Hour)) ||
		ev.Exceptions[1].Subject != "Moved" || !ev.Exceptions[1].Start.Equal(start.Add(50*time.Hour)) {
		t.Errorf("exceptions %+v", ev.Exceptions)
	}
	if ev.TimeZone == nil || ev.TimeZone.Bias != -180 || ev.TimeZone.DaylightDate.Month != 0 {
		t.Errorf("time zone %+v", ev.TimeZone)
	}
	for _, want := range []string{"UID", "Subject", "Location", "StartTime", "Attendees", "Recurrence", "Exceptions", "TimeZone"} {
		if !strings.Contains(","+strings.Join(d.Fields, ",")+",", ","+want+",") {
			t.Errorf("fields %v lack %s", d.Fields, want)
		}
	}
	if strings.Contains(strings.Join(d.Fields, ","), "Room") {
		t.Errorf("the field list carries a value: %v", d.Fields)
	}
}

func TestSyncCalendarInvalidKeyRestartsFromZeroWithoutItems(t *testing.T) {
	f := newFixture(t)
	m := f.open("")
	f.fake.on("Sync", func(r *http.Request, in *wbxml.Element) (int, *wbxml.Element) {
		if key, _ := text(in, "SyncKey"); key == "0" {
			return 0, syncResp("1", "fresh", "1")
		}
		return 0, syncResp("1", "", "3")
	})
	d, err := m.SyncCalendar(ctx, "1", "stale")
	if err != nil || !d.Reset || d.NewKey != "fresh" || len(d.Added)+len(d.Changed)+len(d.Deleted) != 0 {
		t.Fatalf("%+v %v", d, err)
	}
}
