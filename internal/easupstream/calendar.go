package easupstream

import (
	"context"
	"time"

	"github.com/hstern/go-activesync/eas"

	"easbridge/internal/upstream"
)

// SyncCalendar implements upstream.Mailbox: one Sync round trip for a calendar folder
// from the committed key, by the rules of SyncContacts. The first request of a chain
// (key "0") is the key and the folder only (vendored patch 16), with no FilterType, so
// the download carries every event of the folder.
func (m *Mailbox) SyncCalendar(ctx context.Context, folderID, key string) (*upstream.CalendarDelta, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	if key == "" {
		key = "0"
	}
	m.st.prime(folderID, key)
	res, err := m.cl.SyncCalendarFolder(ctx, folderID)
	reset := false
	if err != nil && key != "0" && eas.IsStatusCode(err, eas.StatusInvalidSyncKey) {
		reset = true
		m.st.prime(folderID, "0")
		res, err = m.cl.SyncCalendarFolder(ctx, folderID)
	}
	if err != nil {
		return nil, mapError("Sync", err)
	}
	newKey, _ := m.st.take(folderID)
	d := &upstream.CalendarDelta{NewKey: newKey, MoreAvailable: res.MoreAvailable, Reset: reset, Deleted: res.Deleted}
	if reset {
		d.Added, d.Changed, d.Deleted = nil, nil, nil
	} else {
		for i := range res.Added {
			d.Added = append(d.Added, toEvent(&res.Added[i]))
		}
		for i := range res.Changed {
			d.Changed = append(d.Changed, toEvent(&res.Changed[i]))
		}
	}
	d.Fields = eventFieldNames(res.Added, res.Changed)
	return d, nil
}

func toEvent(e *eas.EventItem) upstream.Event {
	ev := upstream.Event{
		ServerID: e.ServerID, UID: e.UID,
		Subject: e.Subject, Location: e.Location, Body: e.Body,
		Start: e.StartTime.UTC(), End: e.EndTime.UTC(), AllDay: e.AllDayEvent,
		BusyStatus: e.BusyStatus, Sensitivity: e.Sensitivity, MeetingStatus: e.MeetingStatus, ResponseType: e.ResponseType,
		Reminder:      e.Reminder,
		OrganizerName: e.OrganizerName, OrganizerEmail: e.OrganizerEmail,
	}
	for _, a := range e.Attendees {
		ev.Attendees = append(ev.Attendees, upstream.Attendee{Name: a.Name, Email: a.Email, Status: a.AttendeeStatus, Type: a.AttendeeType})
	}
	if r := e.Recurrence; r != nil {
		ev.Recurrence = &upstream.Recurrence{
			Type: int(r.Type), Interval: r.Interval, Until: r.Until.UTC(), Occurrences: r.Occurrences,
			DayOfWeek: int(r.DayOfWeek), DayOfMonth: r.DayOfMonth, WeekOfMonth: r.WeekOfMonth,
			MonthOfYear: r.MonthOfYear, FirstDayOfWeek: r.FirstDayOfWeek,
		}
	}
	for _, x := range e.Exceptions {
		ev.Exceptions = append(ev.Exceptions, upstream.Exception{
			Original: x.ExceptionStartTime.UTC(), Deleted: x.Deleted,
			Subject: x.Subject, Location: x.Location, Body: x.Body,
			Start: x.StartTime.UTC(), End: x.EndTime.UTC(), AllDay: x.AllDayEvent,
			BusyStatus: x.BusyStatus, Reminder: x.Reminder,
		})
	}
	if e.TimeZoneRaw != "" {
		tz := e.TimeZone
		rule := func(s eas.SystemTime) upstream.TransitionRule {
			return upstream.TransitionRule{Year: int(s.Year), Month: int(s.Month), DayOfWeek: int(s.DayOfWeek),
				Day: int(s.Day), Hour: int(s.Hour), Minute: int(s.Minute)}
		}
		ev.TimeZone = &upstream.TimeZone{
			Bias: int(tz.BiasMinutes), StandardName: tz.StandardName, DaylightName: tz.DaylightName,
			StandardDate: rule(tz.StandardDate), DaylightDate: rule(tz.DaylightDate),
			StandardBias: int(tz.StandardBias), DaylightBias: int(tz.DaylightBias),
		}
	}
	return ev
}

// eventFieldNames lists the names (never the values) of the fields at least one of the
// items carried, in a fixed order, for `easbridge probe`.
func eventFieldNames(lists ...[]eas.EventItem) []string {
	present := map[string]bool{}
	for _, l := range lists {
		for i := range l {
			e := &l[i]
			for _, f := range []struct {
				name string
				set  bool
			}{
				{"UID", e.UID != ""}, {"Subject", e.Subject != ""}, {"Location", e.Location != ""},
				{"Body", e.Body != ""}, {"StartTime", !e.StartTime.IsZero()}, {"EndTime", !e.EndTime.IsZero()},
				{"AllDayEvent", e.AllDayEvent}, {"BusyStatus", e.BusyStatus != 0},
				{"Sensitivity", e.Sensitivity != 0}, {"MeetingStatus", e.MeetingStatus != 0},
				{"Reminder", e.Reminder != 0}, {"ResponseType", e.ResponseType != 0}, {"Organizer", e.OrganizerEmail != "" || e.OrganizerName != ""},
				{"Attendees", len(e.Attendees) > 0}, {"Recurrence", e.Recurrence != nil},
				{"Exceptions", len(e.Exceptions) > 0}, {"TimeZone", e.TimeZoneRaw != ""},
			} {
				if f.set {
					present[f.name] = true
				}
			}
		}
	}
	order := []string{"UID", "Subject", "Location", "Body", "StartTime", "EndTime", "AllDayEvent", "BusyStatus",
		"Sensitivity", "MeetingStatus", "Reminder", "ResponseType", "Organizer", "Attendees", "Recurrence", "Exceptions", "TimeZone"}
	var out []string
	for _, n := range order {
		if present[n] {
			out = append(out, n)
		}
	}
	return out
}

// RespondMeeting implements upstream.Mailbox: one MeetingResponse on a calendar item,
// for one instance when instance is set (vendored patch 18). No SendResponse: the reply
// mail the client sent tells the organizer.
func (m *Mailbox) RespondMeeting(ctx context.Context, folderID, itemID string, response int, instance time.Time) error {
	if err := m.ready(); err != nil {
		return err
	}
	_, err := m.cl.RespondInviteInstance(ctx, folderID, itemID, eas.MeetingResponseChoice(response), instance)
	return mapError("MeetingResponse", err)
}

// CreateEvent implements upstream.Mailbox (vendored patch 19).
func (m *Mailbox) CreateEvent(ctx context.Context, folderID, key string, ev upstream.Event, clientUID string) (*upstream.EventWritten, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	m.st.prime(folderID, key)
	res, err := m.cl.CreateEvent16(ctx, folderID, eventWrite(ev, clientUID))
	newKey, _ := m.st.take(folderID)
	if err != nil {
		return nil, mapError("Sync", err)
	}
	return &upstream.EventWritten{ServerID: res.ServerID, UID: res.UID, NewKey: newKey}, nil
}

// ChangeEvent implements upstream.Mailbox (vendored patch 19).
func (m *Mailbox) ChangeEvent(ctx context.Context, folderID, key, serverID string, ev upstream.Event) (string, error) {
	if err := m.ready(); err != nil {
		return "", err
	}
	m.st.prime(folderID, key)
	err := m.cl.ChangeEvent16(ctx, folderID, serverID, eventWrite(ev, ""))
	newKey, _ := m.st.take(folderID)
	if err != nil {
		return "", mapError("Sync", err)
	}
	return newKey, nil
}

// DeleteEvent implements upstream.Mailbox (vendored patch 19).
func (m *Mailbox) DeleteEvent(ctx context.Context, folderID, key, serverID string) (string, error) {
	if err := m.ready(); err != nil {
		return "", err
	}
	m.st.prime(folderID, key)
	err := m.cl.DeleteEvent16(ctx, folderID, serverID)
	newKey, _ := m.st.take(folderID)
	if err != nil {
		return "", mapError("Sync", err)
	}
	return newKey, nil
}

func eventWrite(ev upstream.Event, clientUID string) eas.EventWrite {
	w := eas.EventWrite{
		Subject: ev.Subject, Location: ev.Location, Body: ev.Body, Start: ev.Start, End: ev.End,
		BusyStatus: ev.BusyStatus, Sensitivity: ev.Sensitivity, Reminder: ev.Reminder, ClientUID: clientUID,
	}
	for _, a := range ev.Attendees {
		w.Attendees = append(w.Attendees, eas.EventAttendee{Name: a.Name, Email: a.Email, AttendeeType: a.Type})
	}
	if tz := ev.TimeZone; tz != nil {
		rule := func(r upstream.TransitionRule) eas.SystemTime {
			return eas.SystemTime{Year: uint16(r.Year), Month: uint16(r.Month), DayOfWeek: uint16(r.DayOfWeek),
				Day: uint16(r.Day), Hour: uint16(r.Hour), Minute: uint16(r.Minute)}
		}
		z := eas.EASTimeZone{BiasMinutes: int32(tz.Bias), StandardName: tz.StandardName, DaylightName: tz.DaylightName,
			StandardDate: rule(tz.StandardDate), DaylightDate: rule(tz.DaylightDate),
			StandardBias: int32(tz.StandardBias), DaylightBias: int32(tz.DaylightBias)}
		w.TimeZone = z.Encode()
	}
	return w
}
