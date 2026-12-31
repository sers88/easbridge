package engine

import (
	"errors"
	"time"

	"easbridge/internal/ical"
	"easbridge/internal/store"
	"easbridge/internal/upstream"
)

// Calendar folders of the read-only calendar (ADR-0017 of the fork owner). The folders of
// type 8 and 13 are synced like the Contacts folders: by the engine's single worker, after
// the mail and the contacts, one Sync round trip at a time, each when it is due: at start,
// then every CalendarInterval, and at once while a download is under way. They are not
// part of Ping. The schedule reuses contactState.

// resumeCalendar schedules every stored calendar folder once at start-up.
func (a *Account) resumeCalendar() {
	if !a.cfg.CalendarEnabled {
		return
	}
	fs, err := a.st.CalendarFolders()
	if err != nil {
		a.log.Error("reading the calendar folders failed", "err", err)
		return
	}
	ids := make([]int64, 0, len(fs))
	for _, f := range fs {
		ids = append(ids, f.ID)
	}
	a.markCalendarDue(ids...)
}

// markCalendarDue makes the calendar folders due now.
func (a *Account) markCalendarDue(ids ...int64) {
	now := a.cfg.Clock()
	a.wmu.Lock()
	for _, id := range ids {
		ks := a.kstate[id]
		if ks == nil {
			ks = &contactState{}
			a.kstate[id] = ks
		}
		ks.due = now
	}
	a.wmu.Unlock()
	a.poke()
}

// calendarFoldersChanged reacts to the result of a hierarchy sync.
func (a *Account) calendarFoldersChanged(d store.CalendarFolderDiff) {
	if d.Empty() {
		return
	}
	a.wmu.Lock()
	for _, f := range d.Removed {
		delete(a.kstate, f.ID)
	}
	a.wmu.Unlock()
	ids := make([]int64, 0, len(d.Added))
	for _, f := range d.Added {
		ids = append(ids, f.ID)
	}
	a.markCalendarDue(ids...)
	a.log.Info("calendar folders updated", "added", len(d.Added), "removed", len(d.Removed), "renamed", len(d.Renamed))
}

// calendarStep syncs one calendar folder that is due and reports whether it did.
func (a *Account) calendarStep(now time.Time) bool {
	if !a.cfg.CalendarEnabled {
		return false
	}
	a.wmu.Lock()
	var pick int64
	var pickDue time.Time
	for id, ks := range a.kstate {
		if now.Before(ks.due) || now.Before(ks.retryAt) {
			continue
		}
		if pick == 0 || ks.due.Before(pickDue) || (ks.due.Equal(pickDue) && id < pick) {
			pick, pickDue = id, ks.due
		}
	}
	a.wmu.Unlock()
	if pick == 0 {
		return false
	}
	a.syncCalendarFolder(pick)
	return true
}

// syncCalendarFolder performs one Sync round trip for a calendar folder and commits the
// rendered events with the new key.
func (a *Account) syncCalendarFolder(id int64) {
	a.calmu.Lock()
	defer a.calmu.Unlock()
	f, err := a.st.CalendarFolderByID(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.wmu.Lock()
			delete(a.kstate, id)
			a.wmu.Unlock()
			return
		}
		a.log.Warn("reading a calendar folder failed; its sync waits", "folder", id, "err", err)
		a.calendarBackoff(id)
		return
	}
	ctx, cancel := a.callCtx()
	delta, err := a.upstream().SyncCalendar(ctx, f.ServerID, f.SyncKey)
	cancel()
	if err != nil {
		a.calendarFailed(f, err)
		return
	}
	batch := store.CalendarBatch{CallKey: f.SyncKey, NewKey: delta.NewKey, More: delta.MoreAvailable, Reset: delta.Reset, Deleted: delta.Deleted}
	// The batch goes to the staged events when it starts or continues a download.
	staged := f.Downloading || f.SyncKey == "0" || delta.Reset
	inBatch := map[string]string{} // UID -> ServerId, in this batch
	for _, group := range [][]upstream.Event{delta.Added, delta.Changed} {
		for _, ev := range group {
			if ev.ServerID == "" {
				continue
			}
			uid := ical.EventUID(a.user, f.ServerID, ev)
			owner, ok := inBatch[uid]
			if !ok {
				var err error
				if owner, err = a.st.CalendarUIDOwner(f.ID, uid, staged); err != nil {
					a.log.Error("reading the calendar failed", "folder", id, "err", err)
					a.calendarBackoff(id)
					return
				}
			}
			if owner != "" && owner != ev.ServerID {
				// Exchange lets two items share a UID; a CalDAV calendar does not.
				uid = ical.DerivedUID(a.user, f.ServerID, ev.ServerID)
			}
			inBatch[uid] = ev.ServerID
			uid, ics := ical.FromEventWithUID(uid, ev)
			batch.Upserts = append(batch.Upserts, store.CalendarEventIn{ServerID: ev.ServerID, UID: uid, ICS: ics})
		}
	}
	var res store.CalendarBatchResult
	if _, err := a.commit(nil, func(tx *store.Tx) error {
		var err error
		res, err = tx.ApplyCalendarBatch(f.ID, batch)
		return err
	}); err != nil {
		if errors.Is(err, store.ErrStaleKey) {
			a.markCalendarDue(id)
			return
		}
		a.log.Error("storing a calendar sync batch failed", "folder", id, "err", err)
		a.calendarBackoff(id)
		return
	}
	if delta.Reset {
		a.log.Warn("server reset the calendar sync key; downloading the folder again (the events stay until the new download is complete)", "folder", id)
	}
	a.log.Debug("calendar sync batch", "folder", id, "adds", len(delta.Added), "changes", len(delta.Changed),
		"deletes", len(delta.Deleted), "more", delta.MoreAvailable, "reset", delta.Reset)
	if res.Completed {
		n := 0
		if ks, err := a.st.CalendarStats(); err == nil {
			for _, s := range ks {
				n += s.Events
			}
		}
		a.log.Info("calendar downloaded", "folder", id, "events_in_all_calendars", n)
	}
	a.wmu.Lock()
	ks := a.kstate[id]
	if ks == nil {
		ks = &contactState{}
		a.kstate[id] = ks
	}
	ks.failures, ks.retryAt = 0, time.Time{}
	now := a.cfg.Clock()
	if res.Downloading || delta.MoreAvailable || delta.Reset || batch.CallKey == "0" {
		ks.due = now
	} else {
		ks.due = now.Add(a.cfg.CalendarInterval)
	}
	a.wmu.Unlock()
}

// calendarFailed reacts to a failed calendar Sync, like contactsFailed.
func (a *Account) calendarFailed(f *store.CalendarFolder, err error) {
	if isPaused(err) {
		return
	}
	if a.handleUpstreamError(err) {
		return
	}
	var se *upstream.StatusError
	switch {
	case errors.Is(err, upstream.ErrHierarchyChanged), errors.As(err, &se) && (se.Code == 12 || se.Code == 8):
		a.log.Info("calendar sync needs a folder refresh first", "folder", f.ID, "err", err)
		a.requestFolderSync()
	default:
		a.log.Warn("calendar Sync failed", "folder", f.ID, "err", err)
	}
	a.calendarBackoff(f.ID)
}

func (a *Account) calendarBackoff(id int64) {
	a.wmu.Lock()
	ks := a.kstate[id]
	if ks == nil {
		ks = &contactState{}
		a.kstate[id] = ks
	}
	ks.failures++
	ks.retryAt = a.backoff(ks.failures)
	a.wmu.Unlock()
}

// CalendarStatus is the content-free state of the calendar feature for /healthz.
type CalendarStatus struct {
	Calendars []CalendarFolderStatus `json:"calendars"`
}

// CalendarFolderStatus is one calendar: whether its first download is complete, whether
// one is under way, and how many events it lists.
type CalendarFolderStatus struct {
	Complete    bool `json:"complete"`
	Downloading bool `json:"downloading"`
	Events      int  `json:"events"`
}

func (a *Account) calendarStatus() *CalendarStatus {
	cs := &CalendarStatus{Calendars: []CalendarFolderStatus{}}
	if stats, err := a.st.CalendarStats(); err == nil {
		for _, s := range stats {
			cs.Calendars = append(cs.Calendars, CalendarFolderStatus{Complete: s.Complete, Downloading: s.Downloading, Events: s.Events})
		}
	}
	return cs
}
