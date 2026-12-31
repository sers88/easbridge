//go:build devfake

package fakeupstream

import (
	"context"
	"fmt"
	"sort"
	"time"

	"easbridge/internal/upstream"
)

// Calendar folders of the fake Exchange (ADR-0017 of the fork owner): ordinary folders of
// type 8 or 13 in the hierarchy whose items are events, synced with the key discipline of
// the Contacts folders.

// EAS folder types of the Calendar class.
const (
	TypeCalendar     = 8
	TypeUserCalendar = 13
)

type calendarFolder struct {
	items         map[string]*upstream.Event
	keys          map[string]*cSnap
	serial        int
	invalidBefore int
}

func esig(e *upstream.Event) string { return fmt.Sprintf("%#v", *e) }

func (s *Server) calendarFolderLocked(user, folderID string) *calendarFolder {
	kf := calendarOf(s.acct(user), folderID)
	if kf == nil {
		panic("fakeupstream: no calendar folder " + folderID)
	}
	return kf
}

// calendarOf returns the events of a calendar folder, created empty on first use for a
// folder of the hierarchy of type 8 or 13 (the Calendar of every new user), nil for any
// other folder.
func calendarOf(a *account, folderID string) *calendarFolder {
	if kf := a.calendars[folderID]; kf != nil {
		return kf
	}
	f := a.folders[folderID]
	if f == nil || (f.typ != TypeCalendar && f.typ != TypeUserCalendar) {
		return nil
	}
	if a.calendars == nil {
		a.calendars = map[string]*calendarFolder{}
	}
	kf := &calendarFolder{items: map[string]*upstream.Event{}, keys: map[string]*cSnap{}}
	a.calendars[folderID] = kf
	return kf
}

// AddCalendarFolder creates a calendar folder (type 8 or 13) and returns its ServerId.
func (s *Server) AddCalendarFolder(user, name string, typ int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.acct(user)
	f := s.addFolderLocked(a, "0", name, typ)
	if a.calendars == nil {
		a.calendars = map[string]*calendarFolder{}
	}
	a.calendars[f.id] = &calendarFolder{items: map[string]*upstream.Event{}, keys: map[string]*cSnap{}}
	return f.id
}

// AddEvent puts an event into a calendar folder and returns its ServerId.
func (s *Server) AddEvent(user, folderID string, e upstream.Event) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	kf := s.calendarFolderLocked(user, folderID)
	a := s.acct(user)
	if e.ServerID == "" {
		a.nextItem++
		e.ServerID = fmt.Sprintf("%s:%d", folderID, a.nextItem)
	}
	cp := e
	kf.items[e.ServerID] = &cp
	s.notifyLocked()
	return e.ServerID
}

// UpdateEvent replaces an event (as if edited in Outlook).
func (s *Server) UpdateEvent(user, folderID, id string, e upstream.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kf := s.calendarFolderLocked(user, folderID)
	e.ServerID = id
	cp := e
	kf.items[id] = &cp
	s.notifyLocked()
}

// DeleteEvent removes an event.
func (s *Server) DeleteEvent(user, folderID, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.calendarFolderLocked(user, folderID).items, id)
	s.notifyLocked()
}

// ResetCalendarFolder invalidates every Sync key of a calendar folder.
func (s *Server) ResetCalendarFolder(user, folderID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kf := s.calendarFolderLocked(user, folderID)
	kf.invalidBefore = kf.serial + 1
	s.notifyLocked()
}

func (kf *calendarFolder) issue(known map[string]string, folderID string) string {
	kf.serial++
	key := fmt.Sprintf("%s-k%d", folderID, kf.serial)
	cp := make(map[string]string, len(known))
	for k, v := range known {
		cp[k] = v
	}
	kf.keys[key] = &cSnap{serial: kf.serial, known: cp}
	return key
}

// SyncCalendar implements upstream.Mailbox.
func (m *Mailbox) SyncCalendar(ctx context.Context, folderID, key string) (*upstream.CalendarDelta, error) {
	if err := m.gate(ctx, "SyncCalendar", folderID); err != nil {
		return nil, err
	}
	a, err := m.enter("SyncCalendar")
	if err != nil {
		return nil, err
	}
	defer m.srv.mu.Unlock()
	kf := calendarOf(a, folderID)
	if kf == nil {
		return nil, &upstream.StatusError{Op: "Sync", Code: 8, Perm: true, Reason: "folder not found"}
	}
	if key == "0" || key == "" {
		return &upstream.CalendarDelta{NewKey: kf.issue(map[string]string{}, folderID)}, nil
	}
	snap := kf.keys[key]
	if snap == nil || snap.serial < kf.invalidBefore {
		return &upstream.CalendarDelta{NewKey: kf.issue(map[string]string{}, folderID), Reset: true}, nil
	}
	var adds, changes, deletes []string
	for id, e := range kf.items {
		old, ok := snap.known[id]
		switch {
		case !ok:
			adds = append(adds, id)
		case old != esig(e):
			changes = append(changes, id)
		}
	}
	for id := range snap.known {
		if _, ok := kf.items[id]; !ok {
			deletes = append(deletes, id)
		}
	}
	sort.Strings(adds)
	sort.Strings(changes)
	sort.Strings(deletes)
	w := m.srv.Window
	if w <= 0 {
		w = 5
	}
	next := make(map[string]string, len(snap.known))
	for k, v := range snap.known {
		next[k] = v
	}
	d := &upstream.CalendarDelta{}
	n := 0
	take := func() bool {
		if n >= w {
			d.MoreAvailable = true
			return false
		}
		n++
		return true
	}
	for _, id := range adds {
		if !take() {
			break
		}
		d.Added = append(d.Added, *kf.items[id])
		next[id] = esig(kf.items[id])
	}
	for _, id := range changes {
		if !take() {
			break
		}
		d.Changed = append(d.Changed, *kf.items[id])
		next[id] = esig(kf.items[id])
	}
	for _, id := range deletes {
		if !take() {
			break
		}
		d.Deleted = append(d.Deleted, id)
		delete(next, id)
	}
	d.NewKey = kf.issue(next, folderID)
	return d, nil
}

// DefaultCalendar returns the ServerId of the user's Calendar folder (type 8), "" when
// there is none.
func (s *Server) DefaultCalendar(user string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.acct(user)
	for _, id := range a.order {
		if f := a.folders[id]; f != nil && f.typ == TypeCalendar {
			return id
		}
	}
	return ""
}

// RespondMeeting implements upstream.Mailbox: the answer becomes the event's
// ResponseType (1 accept is 3, 2 tentative is 2, 3 decline is 4) when it is for the
// whole item. Every call is kept in Responses.
func (m *Mailbox) RespondMeeting(ctx context.Context, folderID, itemID string, response int, instance time.Time) error {
	if err := m.gate(ctx, "MeetingResponse", folderID); err != nil {
		return err
	}
	a, err := m.enter("MeetingResponse")
	if err != nil {
		return err
	}
	defer m.srv.mu.Unlock()
	kf := calendarOf(a, folderID)
	if kf == nil || kf.items[itemID] == nil || response < 1 || response > 3 {
		return &upstream.StatusError{Op: "MeetingResponse", Code: 2, Perm: true, Reason: "invalid meeting request"}
	}
	a.responses = append(a.responses, MeetingResponse{Folder: folderID, Item: itemID, Response: response, Instance: instance})
	if instance.IsZero() {
		kf.items[itemID].ResponseType = [4]int{0, 3, 2, 4}[response]
		m.srv.notifyLocked()
	}
	return nil
}

// MeetingResponse is one RespondMeeting call the fake Exchange took.
type MeetingResponse struct {
	Folder, Item string
	Response     int
	Instance     time.Time
}

// Responses returns the meeting responses of a user, in order.
func (s *Server) Responses(user string) []MeetingResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]MeetingResponse(nil), s.acct(user).responses...)
}

// calendarWrite checks the key of a calendar write and returns the folder and the items
// the key knows.
func calendarWrite(a *account, folderID, key string) (*calendarFolder, map[string]string, error) {
	kf := calendarOf(a, folderID)
	if kf == nil {
		return nil, nil, &upstream.StatusError{Op: "Sync", Code: 8, Perm: true, Reason: "folder not found"}
	}
	snap := kf.keys[key]
	if snap == nil || snap.serial < kf.invalidBefore {
		return nil, nil, &upstream.StatusError{Op: "Sync", Code: 3, Reason: "invalid sync key"}
	}
	next := make(map[string]string, len(snap.known))
	for k, v := range snap.known {
		next[k] = v
	}
	return kf, next, nil
}

// CreateEvent implements upstream.Mailbox: the new item is the user's own (organizer),
// a meeting when it has attendees, and the new key already knows it.
func (m *Mailbox) CreateEvent(ctx context.Context, folderID, key string, ev upstream.Event, clientUID string) (*upstream.EventWritten, error) {
	if err := m.gate(ctx, "CreateEvent", folderID); err != nil {
		return nil, err
	}
	a, err := m.enter("CreateEvent")
	if err != nil {
		return nil, err
	}
	defer m.srv.mu.Unlock()
	kf, next, err := calendarWrite(a, folderID, key)
	if err != nil {
		return nil, err
	}
	a.nextItem++
	ev.ServerID = fmt.Sprintf("%s:%d", folderID, a.nextItem)
	ev.UID = fmt.Sprintf("EX-%d", a.nextItem)
	ev.ResponseType, ev.MeetingStatus = 1, 0
	if len(ev.Attendees) > 0 {
		ev.MeetingStatus = 1
	}
	cp := ev
	kf.items[ev.ServerID] = &cp
	next[ev.ServerID] = esig(&cp)
	a.calWrites = append(a.calWrites, "create "+ev.ServerID+" "+clientUID)
	return &upstream.EventWritten{ServerID: ev.ServerID, UID: ev.UID, NewKey: kf.issue(next, folderID)}, nil
}

// ChangeEvent implements upstream.Mailbox: the item takes the new fields and keeps its
// ServerId, UID and the user's role.
func (m *Mailbox) ChangeEvent(ctx context.Context, folderID, key, serverID string, ev upstream.Event) (string, error) {
	if err := m.gate(ctx, "ChangeEvent", folderID); err != nil {
		return "", err
	}
	a, err := m.enter("ChangeEvent")
	if err != nil {
		return "", err
	}
	defer m.srv.mu.Unlock()
	kf, next, err := calendarWrite(a, folderID, key)
	if err != nil {
		return "", err
	}
	old := kf.items[serverID]
	if old == nil {
		return "", &upstream.StatusError{Op: "Sync", Code: 8, Perm: true, Reason: "object not found"}
	}
	ev.ServerID, ev.UID, ev.ResponseType, ev.MeetingStatus = serverID, old.UID, old.ResponseType, old.MeetingStatus
	if len(ev.Attendees) > 0 && ev.MeetingStatus == 0 {
		ev.MeetingStatus = 1
	}
	cp := ev
	kf.items[serverID] = &cp
	next[serverID] = esig(&cp)
	a.calWrites = append(a.calWrites, "change "+serverID)
	return kf.issue(next, folderID), nil
}

// DeleteEvent implements upstream.Mailbox.
func (m *Mailbox) DeleteEvent(ctx context.Context, folderID, key, serverID string) (string, error) {
	if err := m.gate(ctx, "DeleteEvent", folderID); err != nil {
		return "", err
	}
	a, err := m.enter("DeleteEvent")
	if err != nil {
		return "", err
	}
	defer m.srv.mu.Unlock()
	kf, next, err := calendarWrite(a, folderID, key)
	if err != nil {
		return "", err
	}
	if kf.items[serverID] == nil {
		return "", &upstream.StatusError{Op: "Sync", Code: 8, Perm: true, Reason: "object not found"}
	}
	delete(kf.items, serverID)
	delete(next, serverID)
	a.calWrites = append(a.calWrites, "delete "+serverID)
	return kf.issue(next, folderID), nil
}

// CalendarWrites returns the calendar writes of a user, in order.
func (s *Server) CalendarWrites(user string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.acct(user).calWrites...)
}

// Event returns a copy of one event of a calendar folder (nil when there is none).
func (s *Server) Event(user, folderID, id string) *upstream.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := calendarOf(s.acct(user), folderID).items[id]
	if e == nil {
		return nil
	}
	cp := *e
	return &cp
}
