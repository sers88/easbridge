package engine

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"easbridge/internal/ical"
	"easbridge/internal/store"
	"easbridge/internal/upstream"
)

// Writing the calendar from CalDAV (ADR-0023 of the fork owner). A PUT or DELETE of an
// event becomes one Sync command on the Exchange calendar folder, from the committed key;
// the event is stored with the new key only once Exchange took it. With protocol 16.x
// Exchange mails the requests, updates and cancellations to the attendees. Only the user's
// own events that are not series can be changed or deleted; answering someone else's
// meeting stays with the meeting replies (ADR-0018).

// Reasons a calendar write is refused before anything goes to Exchange.
var (
	ErrCalendarReadOnly  = errors.New("engine: writing the calendar is off")
	ErrCalendarNotReady  = errors.New("engine: the calendar is not downloaded yet")
	ErrEventForbidden    = errors.New("engine: only the user's own single events can be changed or deleted")
	ErrEventPrecondition = errors.New("engine: the event is not in the state the request expects")
)

// WriteError is a calendar write Exchange refused or could not be reached for.
type WriteError struct{ Err error }

func (e *WriteError) Error() string {
	return "engine: Exchange did not take the calendar write: " + e.Err.Error()
}
func (e *WriteError) Unwrap() error { return e.Err }

// Precondition is what a client asked the current event to be: IfMatch an ETag (empty
// for none), IfNoneMatch "*" (the event must not exist).
type Precondition struct {
	IfMatch     string
	IfNoneMatch bool
}

func (p Precondition) check(exists bool, etag string) error {
	if p.IfNoneMatch && exists {
		return ErrEventPrecondition
	}
	if p.IfMatch != "" && (!exists || (p.IfMatch != "*" && strings.TrimPrefix(p.IfMatch, "W/") != etag)) {
		return ErrEventPrecondition
	}
	return nil
}

// ownEvent says whether a stored event is one the user may change: not an invitation
// they answer (X-EASBRIDGE-RESPONSE), not cancelled, not a series.
func ownEvent(ics []byte) bool {
	for _, p := range []string{"X-EASBRIDGE-RESPONSE:", "RRULE:", "RECURRENCE-ID", "STATUS:CANCELLED"} {
		if bytes.Contains(ics, []byte("\n"+p)) {
			return false
		}
	}
	return true
}

func (a *Account) writableFolder(folderID int64) (*store.CalendarFolder, error) {
	if !a.cfg.CalendarEnabled || !a.cfg.CalendarWrite {
		return nil, ErrCalendarReadOnly
	}
	f, err := a.st.CalendarFolderByID(folderID)
	if err != nil {
		return nil, err
	}
	if !f.Complete || f.Downloading || f.SyncKey == "" || f.SyncKey == "0" {
		return nil, ErrCalendarNotReady
	}
	return f, nil
}

// PutCalendarEvent creates or replaces the event with resource name name. created says
// a new item was made.
func (a *Account) PutCalendarEvent(folderID int64, name string, ics []byte, pre Precondition) (created bool, err error) {
	a.calmu.Lock()
	defer a.calmu.Unlock()
	f, err := a.writableFolder(folderID)
	if err != nil {
		return false, err
	}
	serverID, cur, err := a.st.CalendarEventItem(folderID, name)
	exists := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	etag := ""
	if exists {
		etag = cur.ETag
	}
	if err := pre.check(exists, etag); err != nil {
		return false, err
	}
	w, err := ical.ParseEvent(ics)
	if err != nil {
		return false, err
	}
	if exists && !ownEvent(cur.ICS) {
		return false, ErrEventForbidden
	}
	ev := w.Event
	ev.ResponseType = 1
	if len(ev.Attendees) > 0 {
		ev.MeetingStatus = 1
	}
	ctx, cancel := a.callCtx()
	defer cancel()
	var in store.CalendarEventIn
	var newKey string
	if exists {
		if newKey, err = a.upstream().ChangeEvent(ctx, f.ServerID, f.SyncKey, serverID, ev); err != nil {
			return false, a.writeFailed("change", err)
		}
		ev.ServerID = serverID
		_, out := ical.FromEventWithUID(cur.UID, ev)
		in = store.CalendarEventIn{ServerID: serverID, UID: cur.UID, ICS: out}
	} else {
		res, err := a.upstream().CreateEvent(ctx, f.ServerID, f.SyncKey, ev, w.UID)
		if err != nil {
			return false, a.writeFailed("create", err)
		}
		ev.ServerID, ev.UID, newKey = res.ServerID, res.UID, res.NewKey
		uid := ical.EventUID(a.user, f.ServerID, ev)
		if owner, err := a.st.CalendarUIDOwner(f.ID, uid, false); err == nil && owner != "" && owner != res.ServerID {
			uid = ical.DerivedUID(a.user, f.ServerID, res.ServerID)
		}
		_, out := ical.FromEventWithUID(uid, ev)
		in = store.CalendarEventIn{ServerID: res.ServerID, UID: uid, ICS: out, Name: name}
	}
	if err := a.commitWrite(f, store.CalendarBatch{CallKey: f.SyncKey, NewKey: newKey, Upserts: []store.CalendarEventIn{in}}); err != nil {
		return false, err
	}
	a.log.Info("calendar event written to Exchange", "created", !exists, "attendees", len(ev.Attendees))
	return !exists, nil
}

// DeleteCalendarEvent deletes the event with resource name name.
func (a *Account) DeleteCalendarEvent(folderID int64, name string, pre Precondition) error {
	a.calmu.Lock()
	defer a.calmu.Unlock()
	f, err := a.writableFolder(folderID)
	if err != nil {
		return err
	}
	serverID, cur, err := a.st.CalendarEventItem(folderID, name)
	if err != nil {
		return err
	}
	if err := pre.check(true, cur.ETag); err != nil {
		return err
	}
	if !ownEvent(cur.ICS) {
		return ErrEventForbidden
	}
	ctx, cancel := a.callCtx()
	defer cancel()
	newKey, err := a.upstream().DeleteEvent(ctx, f.ServerID, f.SyncKey, serverID)
	if err != nil {
		return a.writeFailed("delete", err)
	}
	if err := a.commitWrite(f, store.CalendarBatch{CallKey: f.SyncKey, NewKey: newKey, Deleted: []string{serverID}}); err != nil {
		return err
	}
	a.log.Info("calendar event deleted in Exchange")
	return nil
}

func (a *Account) commitWrite(f *store.CalendarFolder, b store.CalendarBatch) error {
	if _, err := a.commit(nil, func(tx *store.Tx) error {
		_, err := tx.ApplyCalendarBatch(f.ID, b)
		return err
	}); err != nil {
		// Exchange has the change; a fresh download brings the calendar back in line.
		a.log.Error("storing a calendar write failed; the calendar is downloaded again", "folder", f.ID, "err", err)
		a.markCalendarDue(f.ID)
		return fmt.Errorf("engine: storing the calendar write: %w", err)
	}
	return nil
}

func (a *Account) writeFailed(op string, err error) error {
	if !isPaused(err) {
		a.handleUpstreamError(err)
	}
	var se *upstream.StatusError
	if errors.As(err, &se) && se.Code == 3 {
		a.markCalendarDue()
	}
	a.log.Warn("Exchange did not take a calendar write", "op", op, "err", err)
	return &WriteError{Err: err}
}
