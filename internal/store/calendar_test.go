package store

import (
	"errors"
	"strings"
	"testing"
)

func vevent(server, uid, summary string) CalendarEventIn {
	return CalendarEventIn{ServerID: server, UID: uid, ICS: []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nSUMMARY:" + summary + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")}
}

func addCalendarFolders(t *testing.T, a *Account) []CalendarFolder {
	t.Helper()
	if _, err := a.Update(nil, func(tx *Tx) error {
		_, err := tx.ApplyCalendarFolders([]FolderInput{
			{ServerID: "k1", ParentServerID: "0", DisplayName: "Calendar", EASType: TypeCalendar},
			{ServerID: "k2", ParentServerID: "0", DisplayName: "Team", EASType: TypeUserCalendar},
			{ServerID: "m1", ParentServerID: "0", DisplayName: "Inbox", EASType: TypeInbox},
			{ServerID: "c1", ParentServerID: "0", DisplayName: "Contacts", EASType: TypeContacts},
		}, nil, nil, true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fs, err := a.CalendarFolders()
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func applyCal(t *testing.T, a *Account, id int64, b CalendarBatch) CalendarBatchResult {
	t.Helper()
	var res CalendarBatchResult
	if _, err := a.Update(nil, func(tx *Tx) error {
		var err error
		res, err = tx.ApplyCalendarBatch(id, b)
		return err
	}); err != nil {
		t.Fatalf("ApplyCalendarBatch(%+v): %v", b, err)
	}
	return res
}

func summaries(t *testing.T, a *Account, id int64) string {
	t.Helper()
	evs, err := a.CalendarEvents(id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		s := string(e.ICS)
		s = s[strings.Index(s, "SUMMARY:")+8:]
		out = append(out, s[:strings.Index(s, "\r")])
	}
	return strings.Join(out, ",")
}

func TestCalendarFoldersAreKeptApartFromMailAndContacts(t *testing.T) {
	_, a := openTemp(t)
	fs := addCalendarFolders(t, a)
	if len(fs) != 2 {
		t.Fatalf("only the calendar folders belong here: %+v", fs)
	}
	if fs[0].CalID != DefaultCalendarID || fs[0].EASType != TypeCalendar {
		t.Errorf("the default calendar comes first with the fixed id: %+v", fs[0])
	}
	if !strings.HasPrefix(fs[1].CalID, "c-") || len(fs[1].CalID) != 18 || fs[1].DisplayName != "Team" {
		t.Errorf("a user calendar gets a hashed id: %+v", fs[1])
	}
	if cs, _ := a.ContactFolders(); len(cs) != 0 {
		t.Errorf("calendar folders touched the contact folders: %+v", cs)
	}
	if mail, _ := a.Folders(); len(mail) != 0 {
		t.Errorf("calendar folders leaked into the mail folders: %+v", mail)
	}
	// A rename, then the folder disappears from a full hierarchy.
	if _, err := a.Update(nil, func(tx *Tx) error {
		d, err := tx.ApplyCalendarFolders(nil, []FolderInput{{ServerID: "k2", ParentServerID: "0", DisplayName: "Team 2", EASType: TypeUserCalendar}}, nil, false)
		if err == nil && (len(d.Renamed) != 1 || d.Renamed[0].DisplayName != "Team 2") {
			t.Errorf("rename %+v", d)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Update(nil, func(tx *Tx) error {
		d, err := tx.ApplyCalendarFolders([]FolderInput{{ServerID: "k1", ParentServerID: "0", DisplayName: "Calendar", EASType: TypeCalendar}}, nil, nil, true)
		if err == nil && (len(d.Removed) != 1 || d.Removed[0].ServerID != "k2") {
			t.Errorf("full hierarchy %+v", d)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCalendarDownloadIsStagedAndSwappedInAtOnce(t *testing.T) {
	_, a := openTemp(t)
	id := addCalendarFolders(t, a)[0].ID
	applyCal(t, a, id, CalendarBatch{CallKey: "0", NewKey: "k1"})
	r := applyCal(t, a, id, CalendarBatch{CallKey: "k1", NewKey: "k2", More: true, Upserts: []CalendarEventIn{vevent("1:1", "U1", "One")}})
	if !r.Downloading || r.Completed || summaries(t, a, id) != "" {
		t.Fatalf("a calendar lists nothing during its first download: %+v %q", r, summaries(t, a, id))
	}
	f0, _ := a.CalendarFolderByID(id)
	r = applyCal(t, a, id, CalendarBatch{CallKey: "k2", NewKey: "k3", Upserts: []CalendarEventIn{vevent("1:2", "U2", "Two"), vevent("1:3", "U2", "Two, moved")}})
	if !r.Completed || !r.Changed || r.Downloading {
		t.Fatalf("the last batch completes the download: %+v", r)
	}
	f1, _ := a.CalendarFolderByID(id)
	if !f1.Complete || f1.SyncKey != "k3" || f1.CTag == f0.CTag {
		t.Errorf("folder after the download %+v (ctag was %s)", f1, f0.CTag)
	}
	evs, _ := a.CalendarEvents(id)
	if len(evs) != 3 {
		t.Fatalf("two events of one UID (an exception of a meeting) are both kept: %d", len(evs))
	}
	for _, e := range evs {
		if !strings.HasSuffix(e.Name, ".ics") || e.ETag != EventETag(e.ICS) {
			t.Errorf("event %+v", e)
		}
	}
	got, err := a.CalendarEventByName(id, EventName("1:2"))
	if err != nil || got.UID != "U2" {
		t.Errorf("by name: %+v %v", got, err)
	}
	if _, err := a.CalendarEventByName(id, "nope.ics"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown name: %v", err)
	}
	// Incremental: the same bytes do not move the ctag, a change and a delete do.
	r = applyCal(t, a, id, CalendarBatch{CallKey: "k3", NewKey: "k4", Upserts: []CalendarEventIn{vevent("1:1", "U1", "One")}})
	if r.Changed {
		t.Errorf("an unchanged event moved the ctag")
	}
	r = applyCal(t, a, id, CalendarBatch{CallKey: "k4", NewKey: "k5", Upserts: []CalendarEventIn{vevent("1:1", "U1", "One!")}, Deleted: []string{"1:3"}})
	if !r.Changed || summaries(t, a, id) == "" || strings.Contains(summaries(t, a, id), "moved") {
		t.Errorf("incremental %+v %q", r, summaries(t, a, id))
	}
	// A reset keeps the visible events until the new download completes.
	applyCal(t, a, id, CalendarBatch{CallKey: "k5", NewKey: "r1", Reset: true})
	if n := len(strings.Split(summaries(t, a, id), ",")); n != 2 {
		t.Errorf("the events vanished on a reset: %d", n)
	}
	r = applyCal(t, a, id, CalendarBatch{CallKey: "r1", NewKey: "r2", Upserts: []CalendarEventIn{vevent("1:7", "U7", "Seven")}})
	if !r.Completed || summaries(t, a, id) != "Seven" {
		t.Errorf("after the new download: %+v %q", r, summaries(t, a, id))
	}
	st, _ := a.CalendarStats()
	if len(st) != 2 || !st[0].Complete || st[0].Events != 1 || st[1].Complete || st[1].Events != 0 {
		t.Errorf("stats %+v", st)
	}
}

func TestCalendarBatchWithAStaleKeyIsRefused(t *testing.T) {
	_, a := openTemp(t)
	id := addCalendarFolders(t, a)[0].ID
	_, err := a.Update(nil, func(tx *Tx) error {
		_, err := tx.ApplyCalendarBatch(id, CalendarBatch{CallKey: "other", NewKey: "x"})
		return err
	})
	if !errors.Is(err, ErrStaleKey) {
		t.Fatalf("err = %v", err)
	}
}

func TestCalendarDataIsRemovedWithTheFeature(t *testing.T) {
	db, a := openTemp(t)
	id := addCalendarFolders(t, a)[0].ID
	applyCal(t, a, id, CalendarBatch{CallKey: "0", NewKey: "k1"})
	if _, err := a.Update(nil, func(tx *Tx) error { return tx.SetCalendarFoldersKept(true) }); err != nil {
		t.Fatal(err)
	}
	if kept, _ := a.CalendarFoldersKept(); !kept {
		t.Fatal("kept not recorded")
	}
	n, err := db.PurgeCalendarData()
	if err != nil || n != 2 {
		t.Fatalf("purge %d %v", n, err)
	}
	if fs, _ := a.CalendarFolders(); len(fs) != 0 {
		t.Errorf("folders left: %+v", fs)
	}
	if kept, _ := a.CalendarFoldersKept(); kept {
		t.Errorf("the hierarchy still counts as kept")
	}
	addCalendarFolders(t, a)
	if _, err := a.Update(nil, func(tx *Tx) error { return tx.DeleteCalendarData() }); err != nil {
		t.Fatal(err)
	}
	if fs, _ := a.CalendarFolders(); len(fs) != 0 {
		t.Errorf("DeleteCalendarData left %+v", fs)
	}
}
