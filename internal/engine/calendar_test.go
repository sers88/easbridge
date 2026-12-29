//go:build devfake

package engine_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"easbridge/internal/engine"
	"easbridge/internal/fakeupstream"
	"easbridge/internal/store"
	"easbridge/internal/upstream"
)

// withCalendar switches the read-only calendar on with fast timers, three items per Sync
// response (so that a download takes several round trips).
func withCalendar(mods ...func(*engine.Config, *fakeupstream.Server)) func(*engine.Config, *fakeupstream.Server) {
	return func(c *engine.Config, s *fakeupstream.Server) {
		c.CalendarEnabled = true
		c.CalendarInterval = 60 * time.Millisecond
		s.Window = 3
		for _, m := range mods {
			m(c, s)
		}
	}
}

func meeting(subject string, day int) upstream.Event {
	start := time.Date(2027, 1, day, 7, 0, 0, 0, time.UTC)
	return upstream.Event{Subject: subject, Start: start, End: start.Add(time.Hour), BusyStatus: 2}
}

func (e *env) calendarFolder(a *engine.Account, cal string) *store.CalendarFolder {
	e.t.Helper()
	var f *store.CalendarFolder
	eventually(e.t, "calendar folder "+cal, func() bool {
		var err error
		f, err = a.Store().CalendarFolderByCal(cal)
		return err == nil
	})
	return f
}

func (e *env) events(a *engine.Account, folderID int64) []store.CalendarEvent {
	evs, err := a.Store().CalendarEvents(folderID)
	if err != nil {
		e.t.Fatal(err)
	}
	return evs
}

func (e *env) waitEvents(a *engine.Account, folderID int64, n int) []store.CalendarEvent {
	e.t.Helper()
	var evs []store.CalendarEvent
	eventually(e.t, fmt.Sprintf("%d events in the calendar", n), func() bool {
		evs = e.events(a, folderID)
		return len(evs) == n
	})
	return evs
}

func joinedICS(evs []store.CalendarEvent) string {
	var b strings.Builder
	for _, ev := range evs {
		b.Write(ev.ICS)
	}
	return b.String()
}

func TestCalendarIsOffUnlessEnabled(t *testing.T) {
	e := newEnv(t)
	e.srv.AddEvent(testUser, e.srv.DefaultCalendar(testUser), meeting("Standup", 11))
	a := e.login()
	e.mirrored(a, "Inbox", "INBOX")
	consistently(t, "no calendar activity", 200*time.Millisecond, func() bool {
		fs, _ := a.Store().CalendarFolders()
		return len(fs) == 0 && e.srv.Calls("SyncCalendar") == 0
	})
	if e.mgr.Status().Accounts[0].Calendar != nil {
		t.Errorf("the health report mentions the calendar although it is off")
	}
}

func TestCalendarDownloadsInWindowsAndFollowsChanges(t *testing.T) {
	e := newEnv(t, withCalendar())
	def := e.srv.DefaultCalendar(testUser)
	var ids []string
	for i := 1; i <= 7; i++ {
		ids = append(ids, e.srv.AddEvent(testUser, def, meeting(fmt.Sprintf("Meeting %d", i), i)))
	}
	a := e.login()
	f := e.calendarFolder(a, store.DefaultCalendarID)
	if f.ServerID != def || f.EASType != 8 {
		t.Errorf("default calendar: %+v", f)
	}
	evs := e.waitEvents(a, f.ID, 7)
	all := joinedICS(evs)
	for i := 1; i <= 7; i++ {
		if !strings.Contains(all, fmt.Sprintf("SUMMARY:Meeting %d\r\n", i)) {
			t.Errorf("meeting %d is missing", i)
		}
	}
	if !strings.Contains(all, "DTSTART:20270101T070000Z\r\n") || !strings.Contains(all, "BEGIN:VCALENDAR\r\n") {
		t.Errorf("the objects are not iCalendar with UTC times:\n%s", evs[0].ICS)
	}
	ctag := e.calendarFolder(a, store.DefaultCalendarID).CTag

	// Changes in Exchange reach the calendar on the next poll.
	e.srv.UpdateEvent(testUser, def, ids[0], meeting("Moved", 20))
	e.srv.DeleteEvent(testUser, def, ids[1])
	e.srv.AddEvent(testUser, def, meeting("New", 21))
	eventually(t, "the changes", func() bool {
		s := joinedICS(e.events(a, f.ID))
		return len(e.events(a, f.ID)) == 7 && strings.Contains(s, "SUMMARY:Moved") && strings.Contains(s, "SUMMARY:New") &&
			!strings.Contains(s, "SUMMARY:Meeting 1\r\n") && !strings.Contains(s, "SUMMARY:Meeting 2\r\n")
	})
	if e.calendarFolder(a, store.DefaultCalendarID).CTag == ctag {
		t.Errorf("the ctag did not move")
	}
	st := e.mgr.Status().Accounts[0].Calendar
	if st == nil || len(st.Calendars) != 1 || !st.Calendars[0].Complete || st.Calendars[0].Events != 7 {
		t.Errorf("health: %+v", st)
	}
	// Mail is unaffected: no calendar folder among the mail folders.
	for _, mf := range mustFolders(t, a) {
		if mf.EASType == 8 || mf.EASType == 13 {
			t.Errorf("a calendar folder among the mail folders: %+v", mf)
		}
	}
}

func TestCalendarFoldersFollowTheHierarchy(t *testing.T) {
	e := newEnv(t, withCalendar())
	a := e.login()
	e.calendarFolder(a, store.DefaultCalendarID)
	team := e.srv.AddCalendarFolder(testUser, "Team", fakeupstream.TypeUserCalendar)
	e.srv.AddEvent(testUser, team, meeting("Retro", 5))
	eventually(t, "the new calendar", func() bool {
		fs, _ := a.Store().CalendarFolders()
		return len(fs) == 2 && fs[1].DisplayName == "Team" && fs[1].Complete && len(e.events(a, fs[1].ID)) == 1
	})
	e.srv.RemoveFolder(testUser, team)
	eventually(t, "the calendar is gone", func() bool {
		fs, _ := a.Store().CalendarFolders()
		return len(fs) == 1
	})
}

func TestCalendarKeyResetKeepsTheEventsUntilTheNewDownload(t *testing.T) {
	e := newEnv(t, withCalendar())
	def := e.srv.DefaultCalendar(testUser)
	for i := 1; i <= 4; i++ {
		e.srv.AddEvent(testUser, def, meeting(fmt.Sprintf("M%d", i), i))
	}
	a := e.login()
	f := e.calendarFolder(a, store.DefaultCalendarID)
	e.waitEvents(a, f.ID, 4)
	e.srv.ResetCalendarFolder(testUser, def)
	eventually(t, "the reset was seen", func() bool { return strings.Contains(e.logs.String(), "server reset the calendar sync key") })
	if n := len(e.events(a, f.ID)); n != 4 && n != 0 {
		t.Errorf("events during the new download: %d", n)
	}
	e.waitEvents(a, f.ID, 4)
	if n := len(e.events(a, f.ID)); n == 0 {
		t.Errorf("the calendar went empty")
	}
}

func TestTurningTheCalendarOnReadsTheHierarchyOnceInFull(t *testing.T) {
	e := newEnv(t)
	e.srv.AddEvent(testUser, e.srv.DefaultCalendar(testUser), meeting("Standup", 11))
	a := e.login()
	e.mirrored(a, "Inbox", "INBOX")
	eventually(t, "a hierarchy key", func() bool { k, _ := a.Store().FolderSyncKey(); return k != "0" })
	zeros := e.zeroKeys()
	e.reopen(0, false, func(c *engine.Config) { c.CalendarEnabled, c.CalendarInterval = true, 60*time.Millisecond })
	a = e.login()
	f := e.calendarFolder(a, store.DefaultCalendarID)
	e.waitEvents(a, f.ID, 1)
	if got := e.zeroKeys(); got != zeros+1 {
		t.Errorf("FolderSync from key 0: %d more, want exactly one", got-zeros)
	}
	if kept, _ := a.Store().CalendarFoldersKept(); !kept {
		t.Errorf("the marker was not recorded")
	}
}

func TestEventsThatShareAUIDInExchangeGetDistinctUIDs(t *testing.T) {
	e := newEnv(t, withCalendar())
	def := e.srv.DefaultCalendar(testUser)
	for i := 1; i <= 3; i++ {
		m := meeting(fmt.Sprintf("Copy %d", i), i)
		m.UID = "040000008200E00074C5B7101A82E008-SAME"
		e.srv.AddEvent(testUser, def, m)
	}
	solo := meeting("Solo", 9)
	solo.UID = "UID-solo"
	e.srv.AddEvent(testUser, def, solo)
	a := e.login()
	f := e.calendarFolder(a, store.DefaultCalendarID)
	evs := e.waitEvents(a, f.ID, 4)
	seen := map[string]bool{}
	same := 0
	for _, ev := range evs {
		if seen[ev.UID] {
			t.Errorf("UID %s twice in the calendar", ev.UID)
		}
		seen[ev.UID] = true
		if !strings.Contains(string(ev.ICS), "UID:"+ev.UID+"\r\n") {
			t.Errorf("the object does not carry its UID %s", ev.UID)
		}
		if ev.UID == "040000008200E00074C5B7101A82E008-SAME" {
			same++
		}
	}
	if same != 1 || !seen["UID-solo"] {
		t.Errorf("the Exchange UID is kept once and a unique one as it is: %v", seen)
	}
	// A later change of one of the copies keeps the calendar free of duplicates.
	e.srv.AddEvent(testUser, def, func() upstream.Event { m := meeting("Copy 4", 4); m.UID = "UID-solo"; return m }())
	evs = e.waitEvents(a, f.ID, 5)
	seen = map[string]bool{}
	for _, ev := range evs {
		if seen[ev.UID] {
			t.Errorf("after an incremental sync UID %s is there twice", ev.UID)
		}
		seen[ev.UID] = true
	}
}
