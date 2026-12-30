package engine

import (
	"bytes"
	"net/mail"
	"strings"

	"easbridge/internal/ical"
	"easbridge/internal/mimeutil"
)

// Answers to invitations (ADR-0018 of the fork owner). A client that answers an
// invitation mails the organizer an iTIP REPLY; Exchange does not read the user's own
// outgoing replies, so the meeting would stay unanswered in the user's calendar (and on
// the phone). With CalendarRespond on, a reply that went out through SMTP is also
// recorded in Exchange with a MeetingResponse on the calendar item. The mail itself is
// what tells the organizer: MeetingResponse is sent without SendResponse, so the
// organizer gets one answer. Anything unclear leaves Exchange unchanged; the mail has
// gone out either way.

var responseNames = map[int]string{1: "accepted", 2: "tentative", 3: "declined"}

// answerMeeting records the answer of a meeting reply that was just sent. It runs after
// the submission, outside the SMTP transaction.
func (a *Account) answerMeeting(mime []byte) {
	r, ok, err := ical.ParseReply(mime)
	if !ok {
		return
	}
	if err != nil {
		a.log.Warn("a meeting reply was sent, but its answer cannot be recorded in the Exchange calendar", "reason", err)
		return
	}
	if from := senderAddress(mime); from == "" || from != r.Attendee {
		a.log.Warn("a meeting reply was sent for an attendee other than its sender; the Exchange calendar is not changed")
		return
	}
	items, err := a.st.CalendarItemsByUID(r.UID)
	if err != nil {
		a.log.Error("looking up the meeting of a reply failed; the Exchange calendar is not changed", "err", err)
		return
	}
	if len(items) != 1 {
		a.log.Warn("a meeting reply was sent, but not exactly one calendar event carries its UID; the Exchange calendar is not changed",
			"events", len(items))
		return
	}
	it := items[0]
	ctx, cancel := a.callCtx()
	err = a.upstream().RespondMeeting(ctx, it.FolderServerID, it.ServerID, r.Response, r.Instance)
	cancel()
	if err != nil {
		a.log.Warn("recording a meeting answer in Exchange failed; the reply mail was sent", "response", responseNames[r.Response],
			"instance", !r.Instance.IsZero(), "err", err)
		return
	}
	a.log.Info("meeting answer recorded in Exchange", "response", responseNames[r.Response], "instance", !r.Instance.IsZero())
	a.markCalendarDue(it.FolderID)
}

// senderAddress is the From address of a message, lowercased; "" when there is none or
// more than one.
func senderAddress(mime []byte) string {
	hdr, _ := mimeutil.SplitHeader(mime)
	m, err := mail.ReadMessage(bytes.NewReader(append(append([]byte(nil), hdr...), '\r', '\n')))
	if err != nil {
		return ""
	}
	list, err := mail.ParseAddressList(m.Header.Get("From"))
	if err != nil || len(list) != 1 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(list[0].Address))
}
