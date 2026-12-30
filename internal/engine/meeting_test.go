//go:build devfake

package engine_test

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"easbridge/internal/engine"
	"easbridge/internal/fakeupstream"
	"easbridge/internal/store"
	"easbridge/internal/upstream"
)

func withResponses(c *engine.Config, s *fakeupstream.Server) { c.CalendarRespond = true }

// replyMail is the iTIP REPLY a client such as plMail sends: multipart/alternative with
// the answer as text and as a base64 text/calendar part.
var replySerial atomic.Int64

func replyMail(from, attendee, uid, partstat, recurrenceID string) []byte {
	ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nMETHOD:REPLY\r\n" +
		"BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20261230T120000Z\r\n" + recurrenceID +
		"ORGANIZER:mailto:org@example.test\r\n" +
		"ATTENDEE;CN=Alice;PARTSTAT=" + partstat + ":mailto:" + attendee + "\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
	enc := base64.StdEncoding.EncodeToString([]byte(ics))
	var wrapped strings.Builder
	for len(enc) > 76 {
		wrapped.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	wrapped.WriteString(enc + "\r\n")
	return []byte("From: Alice <" + from + ">\r\nTo: org@example.test\r\nSubject: Accepted: Standup\r\n" +
		"Message-ID: <reply-" + uid + "-" + strconv.FormatInt(replySerial.Add(1), 10) + "@example.test>\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=\"b1\"\r\n\r\n" +
		"--b1\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nAlice has accepted.\r\n" +
		"--b1\r\nContent-Type: text/calendar; charset=utf-8; method=REPLY\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		wrapped.String() + "--b1--\r\n")
}

func (e *env) calendarReady(a *engine.Account, n int) {
	e.t.Helper()
	f := e.calendarFolder(a, store.DefaultCalendarID)
	e.waitEvents(a, f.ID, n)
}

func TestAMeetingReplyIsRecordedInExchange(t *testing.T) {
	e := newEnv(t, withCalendar(withResponses))
	def := e.srv.DefaultCalendar(testUser)
	ev := meeting("Standup", 11)
	ev.UID, ev.MeetingStatus, ev.ResponseType, ev.BusyStatus = "UID-standup", 3, 5, 1
	id := e.srv.AddEvent(testUser, def, ev)
	a := e.login()
	e.calendarReady(a, 1)

	if err := a.SendMail(context.Background(), replyMail(testUser, testUser, "UID-standup", "ACCEPTED", "")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the meeting response", func() bool { return len(e.srv.Responses(testUser)) == 1 })
	r := e.srv.Responses(testUser)[0]
	if r.Folder != def || r.Item != id || r.Response != 1 || !r.Instance.IsZero() {
		t.Errorf("response %+v", r)
	}
	// The reply mail still goes to the organizer, once.
	if n := len(e.srv.Sent(testUser)); n != 1 {
		t.Errorf("%d mails sent, want the reply", n)
	}
	// The calendar follows: the event is answered now.
	f := e.calendarFolder(a, store.DefaultCalendarID)
	eventually(t, "the answer in the calendar", func() bool {
		return strings.Contains(joinedICS(e.events(a, f.ID)), "X-EASBRIDGE-RESPONSE:ACCEPTED")
	})
}

func TestAReplyToOneOccurrenceNamesTheInstance(t *testing.T) {
	e := newEnv(t, withCalendar(withResponses))
	def := e.srv.DefaultCalendar(testUser)
	ev := meeting("Weekly", 11)
	ev.UID = "UID-weekly"
	ev.Recurrence = &upstream.Recurrence{Type: 1, Interval: 1, DayOfWeek: 2}
	e.srv.AddEvent(testUser, def, ev)
	a := e.login()
	e.calendarReady(a, 1)

	// Monday 18 January 2027, 10:00 in Moscow is 07:00 UTC.
	rid := "RECURRENCE-ID;TZID=Russian Standard Time:20270118T100000\r\n"
	mime := replyMail(testUser, testUser, "UID-weekly", "DECLINED", rid)
	// The VTIMEZONE the reply carries defines the zone.
	if err := a.SendMail(context.Background(), withZone(mime)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the meeting response", func() bool { return len(e.srv.Responses(testUser)) == 1 })
	r := e.srv.Responses(testUser)[0]
	if r.Response != 3 || !r.Instance.Equal(time.Date(2027, 1, 18, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("response %+v", r)
	}
}

// withZone rewrites the reply with a VTIMEZONE for Russian Standard Time (UTC+3).
func withZone(mime []byte) []byte {
	s := string(mime)
	start := strings.Index(s, "Content-Transfer-Encoding: base64\r\n\r\n") + len("Content-Transfer-Encoding: base64\r\n\r\n")
	end := strings.Index(s[start:], "--b1--") + start
	raw, _ := base64.StdEncoding.DecodeString(strings.ReplaceAll(s[start:end], "\r\n", ""))
	ics := strings.Replace(string(raw), "BEGIN:VEVENT", "BEGIN:VTIMEZONE\r\nTZID:Russian Standard Time\r\nBEGIN:STANDARD\r\n"+
		"DTSTART:16010101T000000\r\nTZOFFSETFROM:+0300\r\nTZOFFSETTO:+0300\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\nBEGIN:VEVENT", 1)
	return []byte(s[:start] + base64.StdEncoding.EncodeToString([]byte(ics)) + "\r\n" + s[end:])
}

func TestMeetingRepliesThatLeaveExchangeAlone(t *testing.T) {
	e := newEnv(t, withCalendar(withResponses))
	def := e.srv.DefaultCalendar(testUser)
	ev := meeting("Standup", 11)
	ev.UID = "UID-standup"
	e.srv.AddEvent(testUser, def, ev)
	a := e.login()
	e.calendarReady(a, 1)

	for name, mime := range map[string][]byte{
		"another attendee":   replyMail(testUser, "bob@example.test", "UID-standup", "ACCEPTED", ""),
		"an unknown meeting": replyMail(testUser, testUser, "UID-unknown", "ACCEPTED", ""),
		"no answer":          replyMail(testUser, testUser, "UID-standup", "NEEDS-ACTION", ""),
		"a floating time":    replyMail(testUser, testUser, "UID-standup", "ACCEPTED", "RECURRENCE-ID:20270118T100000\r\n"),
	} {
		if err := a.SendMail(context.Background(), mime); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	consistently(t, "no meeting response", 300*time.Millisecond, func() bool { return len(e.srv.Responses(testUser)) == 0 })
	if n := len(e.srv.Sent(testUser)); n != 4 {
		t.Errorf("%d mails sent, want all 4", n)
	}
}

func TestMeetingRepliesAreOnlyMailWhenTheOptionIsOff(t *testing.T) {
	e := newEnv(t, withCalendar())
	def := e.srv.DefaultCalendar(testUser)
	ev := meeting("Standup", 11)
	ev.UID = "UID-standup"
	e.srv.AddEvent(testUser, def, ev)
	a := e.login()
	e.calendarReady(a, 1)
	if err := a.SendMail(context.Background(), replyMail(testUser, testUser, "UID-standup", "ACCEPTED", "")); err != nil {
		t.Fatal(err)
	}
	consistently(t, "no meeting response", 300*time.Millisecond, func() bool { return len(e.srv.Responses(testUser)) == 0 })
}
