package eas

// easbridge patch 19: writing calendar items the way protocol 16.0 and 16.1 expect
// (ADR-0023 of the fork owner). The upstream CreateEvent/UpdateEvent build an item for
// 14.1 (calendar:Location, a client UID, attendees without a type) and send the Sync
// without GetChanges, so pending server changes in the same response were dropped. These
// calls send GetChanges=0, never bootstrap the key (the caller primes a committed one),
// check the per-item status and hand back the ServerId and the UID Exchange gave a new
// item. With 16.x, Exchange itself mails the requests, updates and cancellations to the
// attendees (MS-ASCMD 3.1.5.5, MS-ASCAL 3.1.4.4).

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hstern/go-activesync/wbxml"
)

// EventWrite is a calendar item to create or replace. A change replaces the whole item,
// so every field is always sent.
type EventWrite struct {
	Subject, Location, Body string
	Start, End              time.Time
	BusyStatus              int
	Sensitivity             int
	Reminder                int // minutes before Start; 0 for none
	// TimeZone is the base64 TIME_ZONE_INFORMATION; empty sends UTC.
	TimeZone string
	// Attendees: AttendeeType 1 required, 2 optional, 3 resource (0 is sent as 1).
	Attendees []EventAttendee
	// ClientUID is the client's own id of the item (calendar:ClientUid), sent on Add.
	ClientUID string
}

// EventWriteResult is what Exchange answered to an Add.
type EventWriteResult struct {
	ServerID string
	UID      string
}

// CreateEvent16 adds a calendar item.
func (c *httpClient) CreateEvent16(ctx context.Context, folderID string, w EventWrite) (*EventWriteResult, error) {
	if folderID == "" || w.Start.IsZero() || w.End.IsZero() {
		return nil, errors.New("eas: CreateEvent16: folder, start and end are required")
	}
	const clientID = "1"
	app := eventWriteApp(w, true)
	cmd := wbxml.E(wbxml.PageAirSync, "Add", wbxml.E(wbxml.PageAirSync, "ClientId", wbxml.Text(clientID)), app)
	coll, err := c.writeSync(ctx, folderID, cmd)
	if err != nil {
		return nil, err
	}
	resp := responseItem(coll, "Add")
	if resp == nil {
		return nil, errors.New("eas: CreateEvent16: the response names no new item")
	}
	if st := itemStatus(resp); st != StatusOK {
		return nil, &StatusError{Command: "Sync", Code: st}
	}
	sid := findShallow(resp, "ServerId", 1)
	if sid == nil || sid.TextContent() == "" {
		return nil, errors.New("eas: CreateEvent16: the response names no ServerId")
	}
	out := &EventWriteResult{ServerID: sid.TextContent()}
	if ad := findShallow(resp, "ApplicationData", 1); ad != nil {
		if u := ad.Find("UID"); u != nil {
			out.UID = u.TextContent()
		}
	}
	return out, nil
}

// ChangeEvent16 replaces a calendar item.
func (c *httpClient) ChangeEvent16(ctx context.Context, folderID, serverID string, w EventWrite) error {
	if folderID == "" || serverID == "" || w.Start.IsZero() || w.End.IsZero() {
		return errors.New("eas: ChangeEvent16: folder, item, start and end are required")
	}
	cmd := wbxml.E(wbxml.PageAirSync, "Change", wbxml.E(wbxml.PageAirSync, "ServerId", wbxml.Text(serverID)), eventWriteApp(w, false))
	coll, err := c.writeSync(ctx, folderID, cmd)
	if err != nil {
		return err
	}
	if resp := responseItem(coll, "Change"); resp != nil {
		if st := itemStatus(resp); st != StatusOK {
			return &StatusError{Command: "Sync", Code: st}
		}
	}
	return nil
}

// DeleteEvent16 deletes a calendar item.
func (c *httpClient) DeleteEvent16(ctx context.Context, folderID, serverID string) error {
	if folderID == "" || serverID == "" {
		return errors.New("eas: DeleteEvent16: folder and item are required")
	}
	cmd := wbxml.E(wbxml.PageAirSync, "Delete", wbxml.E(wbxml.PageAirSync, "ServerId", wbxml.Text(serverID)))
	coll, err := c.writeSync(ctx, folderID, cmd)
	if err != nil {
		return err
	}
	if resp := responseItem(coll, "Delete"); resp != nil {
		if st := itemStatus(resp); st != StatusOK {
			return &StatusError{Command: "Sync", Code: st}
		}
	}
	return nil
}

// writeSync sends one command from the stored key with GetChanges=0, stores the new
// key and returns the response's Collection.
func (c *httpClient) writeSync(ctx context.Context, folderID string, cmd *wbxml.Element) (*wbxml.Element, error) {
	key, err := c.cfg.State.SyncKey(ctx, folderID)
	if err != nil {
		return nil, fmt.Errorf("eas: read sync key: %w", err)
	}
	if key == "" || key == "0" {
		return nil, errors.New("eas: a calendar write needs a committed sync key")
	}
	doc := &wbxml.Document{Root: wbxml.E(wbxml.PageAirSync, "Sync",
		wbxml.E(wbxml.PageAirSync, "Collections",
			wbxml.E(wbxml.PageAirSync, "Collection",
				wbxml.E(wbxml.PageAirSync, "SyncKey", wbxml.Text(key)),
				wbxml.E(wbxml.PageAirSync, "CollectionId", wbxml.Text(folderID)),
				wbxml.E(wbxml.PageAirSync, "GetChanges", wbxml.Text("0")),
				wbxml.E(wbxml.PageAirSync, "Commands", cmd),
			)))}
	resp, err := c.post(ctx, "Sync", doc)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.Root == nil {
		return nil, errors.New("eas: empty Sync response to a calendar write")
	}
	if st := topStatus(resp.Root); st != 0 && st != StatusOK {
		return nil, &StatusError{Command: "Sync", Code: st}
	}
	coll := resp.Root.Find("Collection")
	if coll == nil {
		return nil, errors.New("eas: the Sync response to a calendar write has no collection")
	}
	if cs := findShallow(coll, "Status", 1); cs != nil {
		if code := atoi(cs.TextContent()); code != 0 && code != StatusOK {
			return nil, &StatusError{Command: "Sync", Code: code}
		}
	}
	nk := findShallow(coll, "SyncKey", 1)
	if nk == nil || nk.TextContent() == "" {
		return nil, errors.New("eas: the Sync response to a calendar write has no new key")
	}
	if err := c.cfg.State.SetSyncKey(ctx, folderID, nk.TextContent()); err != nil {
		return nil, fmt.Errorf("eas: persist key: %w", err)
	}
	return coll, nil
}

func responseItem(coll *wbxml.Element, name string) *wbxml.Element {
	rs := findShallow(coll, "Responses", 1)
	if rs == nil {
		return nil
	}
	for _, ch := range rs.Children {
		if e, ok := ch.(*wbxml.Element); ok && e.Name == name {
			return e
		}
	}
	return nil
}

func itemStatus(e *wbxml.Element) int {
	if s := findShallow(e, "Status", 1); s != nil {
		return atoi(s.TextContent())
	}
	return StatusOK
}

// eventWriteApp builds the ApplicationData in the order of the MS-ASCMD 4.16.1 example.
func eventWriteApp(w EventWrite, add bool) *wbxml.Element {
	cal := func(name, v string) *wbxml.Element { return wbxml.E(wbxml.PageCalendar, name, wbxml.Text(v)) }
	tz := w.TimeZone
	if tz == "" {
		tz = EncodeTimeZone(time.UTC)
	}
	app := wbxml.E(wbxml.PageAirSync, "ApplicationData", cal("TimeZone", tz), cal("AllDayEvent", "0"))
	if w.Body != "" {
		app.Children = append(app.Children, wbxml.E(wbxml.PageAirSyncBase, "Body",
			wbxml.E(wbxml.PageAirSyncBase, "Type", wbxml.Text("1")),
			wbxml.E(wbxml.PageAirSyncBase, "Data", wbxml.Text(w.Body))))
	}
	app.Children = append(app.Children, cal("BusyStatus", itoa(w.BusyStatus)), cal("EndTime", calendarTime(w.End)))
	if w.Location != "" {
		app.Children = append(app.Children, wbxml.E(wbxml.PageAirSyncBase, "Location",
			wbxml.E(wbxml.PageAirSyncBase, "DisplayName", wbxml.Text(w.Location))))
	}
	if w.Reminder > 0 {
		app.Children = append(app.Children, cal("Reminder", itoa(w.Reminder)))
	}
	app.Children = append(app.Children, cal("Sensitivity", itoa(w.Sensitivity)), cal("Subject", w.Subject),
		cal("StartTime", calendarTime(w.Start)))
	status := "0"
	if len(w.Attendees) > 0 {
		status = "1"
	}
	app.Children = append(app.Children, cal("MeetingStatus", status))
	if len(w.Attendees) > 0 {
		atts := wbxml.E(wbxml.PageCalendar, "Attendees")
		for _, a := range w.Attendees {
			typ := a.AttendeeType
			if typ < 1 || typ > 3 {
				typ = 1
			}
			at := wbxml.E(wbxml.PageCalendar, "Attendee", cal("Email", a.Email))
			if a.Name != "" {
				at.Children = append(at.Children, cal("Name", a.Name))
			}
			at.Children = append(at.Children, cal("AttendeeType", itoa(typ)))
			atts.Children = append(atts.Children, at)
		}
		app.Children = append(app.Children, atts)
	}
	if add && w.ClientUID != "" {
		app.Children = append(app.Children, cal("ClientUid", w.ClientUID))
	}
	return app
}

// calendarTime is the compact UTC form of the Calendar class (MS-ASCAL 2.2.2.42,
// MS-ASCMD 4.16.1.1: 20100503T090000Z); the dashed form of e-mail dates is refused with
// status 6 (ConversionError), as a real Exchange 2019 did.
func calendarTime(t time.Time) string { return t.UTC().Format("20060102T150405Z") }
