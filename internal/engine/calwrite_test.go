//go:build devfake

package engine_test

import (
	"errors"
	"strings"
	"testing"

	"easbridge/internal/engine"
	"easbridge/internal/fakeupstream"
	"easbridge/internal/ical"
	"easbridge/internal/store"
	"easbridge/internal/upstream"
)

func putICS(uid, subject, extra string) []byte {
	return []byte(strings.Join([]string{"BEGIN:VCALENDAR", "VERSION:2.0", "BEGIN:VEVENT", "UID:" + uid,
		"DTSTART:20270112T070000Z", "DTEND:20270112T080000Z", "SUMMARY:" + subject, extra, "END:VEVENT", "END:VCALENDAR", ""}, "\r\n"))
}

func TestCalendarWriteCreatesChangesAndDeletesOwnEvents(t *testing.T) {
	e := newEnv(t, withCalendar(func(c *engine.Config, _ *fakeupstream.Server) { c.CalendarWrite = true }))
	def := e.srv.DefaultCalendar(testUser)
	invite := meeting("Their meeting", 11)
	invite.ResponseType, invite.MeetingStatus = 5, 3
	theirs := e.srv.AddEvent(testUser, def, invite)
	a := e.login()
	f := e.calendarFolder(a, store.DefaultCalendarID)
	e.waitEvents(a, f.ID, 1)

	created, err := a.PutCalendarEvent(f.ID, "plmail-1.ics", putICS("plmail-1", "Plan", "ATTENDEE;CN=Bob:mailto:bob@example.test"),
		engine.Precondition{IfNoneMatch: true})
	if err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	evs := e.waitEvents(a, f.ID, 2)
	var mine store.CalendarEvent
	for _, ev := range evs {
		if ev.Name == "plmail-1.ics" {
			mine = ev
		}
	}
	if mine.Name == "" || !strings.Contains(string(mine.ICS), "SUMMARY:Plan") || !strings.Contains(strings.ReplaceAll(string(mine.ICS), "\r\n ", ""), "bob@example.test") {
		t.Fatalf("the new event is stored under the client's name: %+v", evs)
	}
	w := e.srv.CalendarWrites(testUser)
	if len(w) != 1 || !strings.HasPrefix(w[0], "create ") || !strings.HasSuffix(w[0], " plmail-1") {
		t.Fatalf("writes %v", w)
	}
	sid := strings.Fields(w[0])[1]
	if ev := e.srv.Event(testUser, def, sid); ev == nil || ev.MeetingStatus != 1 || len(ev.Attendees) != 1 {
		t.Fatalf("Exchange item %+v", ev)
	}
	// A second PUT with If-None-Match fails; with the ETag it changes the item.
	if _, err := a.PutCalendarEvent(f.ID, "plmail-1.ics", putICS("plmail-1", "Plan", ""), engine.Precondition{IfNoneMatch: true}); !errors.Is(err, engine.ErrEventPrecondition) {
		t.Fatalf("If-None-Match on an existing event: %v", err)
	}
	if _, err := a.PutCalendarEvent(f.ID, "plmail-1.ics", putICS("plmail-1", "Plan B", ""), engine.Precondition{IfMatch: `"stale"`}); !errors.Is(err, engine.ErrEventPrecondition) {
		t.Fatalf("a stale If-Match: %v", err)
	}
	if created, err := a.PutCalendarEvent(f.ID, "plmail-1.ics", putICS("plmail-1", "Plan B", ""), engine.Precondition{IfMatch: mine.ETag}); err != nil || created {
		t.Fatalf("change: %v %v", created, err)
	}
	if ev := e.srv.Event(testUser, def, sid); ev.Subject != "Plan B" || len(ev.Attendees) != 0 {
		t.Fatalf("changed item %+v", ev)
	}
	// Someone else's meeting and unsupported events are refused, Exchange untouched.
	theirName := store.EventName(theirs)
	if _, err := a.PutCalendarEvent(f.ID, theirName, putICS("x", "Mine now", ""), engine.Precondition{}); !errors.Is(err, engine.ErrEventForbidden) {
		t.Fatalf("someone else's meeting: %v", err)
	}
	if err := a.DeleteCalendarEvent(f.ID, theirName, engine.Precondition{}); !errors.Is(err, engine.ErrEventForbidden) {
		t.Fatalf("deleting someone else's meeting: %v", err)
	}
	if _, err := a.PutCalendarEvent(f.ID, "series.ics", putICS("s", "Daily", "RRULE:FREQ=DAILY"), engine.Precondition{}); !errors.Is(err, ical.ErrEventUnsupported) {
		t.Fatalf("a series: %v", err)
	}
	if err := a.DeleteCalendarEvent(f.ID, "plmail-1.ics", engine.Precondition{}); err != nil {
		t.Fatal(err)
	}
	e.waitEvents(a, f.ID, 1)
	if w := e.srv.CalendarWrites(testUser); len(w) != 3 || e.srv.Event(testUser, def, sid) != nil {
		t.Fatalf("writes %v", w)
	}
	// The next sync brings nothing twice: the writes moved the key.
	e.srv.UpdateEvent(testUser, def, theirs, upstream.Event{Subject: "Moved", Start: invite.Start, End: invite.End, ResponseType: 5, MeetingStatus: 3})
	eventually(t, "the server change arrives", func() bool {
		evs := e.events(a, f.ID)
		return len(evs) == 1 && strings.Contains(string(evs[0].ICS), "SUMMARY:Moved")
	})
}

func TestCalendarWriteOffIsReadOnly(t *testing.T) {
	e := newEnv(t, withCalendar())
	a := e.login()
	f := e.calendarFolder(a, store.DefaultCalendarID)
	if _, err := a.PutCalendarEvent(f.ID, "x.ics", putICS("x", "x", ""), engine.Precondition{}); !errors.Is(err, engine.ErrCalendarReadOnly) {
		t.Fatalf("%v", err)
	}
}
