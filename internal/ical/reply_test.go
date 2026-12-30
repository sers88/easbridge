package ical

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"
)

func mailWith(ctype, cte, body string) []byte {
	h := "From: a@example.test\r\nTo: o@example.test\r\nSubject: x\r\nMIME-Version: 1.0\r\nContent-Type: " + ctype + "\r\n"
	if cte != "" {
		h += "Content-Transfer-Encoding: " + cte + "\r\n"
	}
	return []byte(h + "\r\n" + body)
}

func replyICS(event string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nMETHOD:REPLY\r\n" + event + "END:VCALENDAR\r\n"
}

const berlinZone = "BEGIN:VTIMEZONE\r\nTZID:W. Europe Standard Time\r\n" +
	"BEGIN:STANDARD\r\nDTSTART:16010101T030000\r\nTZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nRRULE:FREQ=YEARLY;BYDAY=-1SU;BYMONTH=10\r\nEND:STANDARD\r\n" +
	"BEGIN:DAYLIGHT\r\nDTSTART:16010101T020000\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0200\r\nRRULE:FREQ=YEARLY;BYDAY=-1SU;BYMONTH=3\r\nEND:DAYLIGHT\r\n" +
	"END:VTIMEZONE\r\n"

func TestParseReplyReadsTheAnswer(t *testing.T) {
	ics := replyICS("BEGIN:VEVENT\r\nUID:040000008200E00074C5B7101A82E008\r\nATTENDEE;CN=\"Doe, Jane\";PARTSTAT=TENTATIVE;\r\n RSVP=FALSE:MAILTO:Jane@Example.TEST\r\nEND:VEVENT\r\n")
	r, ok, err := ParseReply(mailWith("text/calendar; method=REPLY; charset=utf-8", "", ics))
	if !ok || err != nil {
		t.Fatalf("ok %v err %v", ok, err)
	}
	if r.UID != "040000008200E00074C5B7101A82E008" || r.Attendee != "jane@example.test" || r.Response != 2 || !r.Instance.IsZero() {
		t.Errorf("%+v", r)
	}
}

func TestParseReplyInstances(t *testing.T) {
	for name, c := range map[string]struct {
		zone, rid string
		want      time.Time
	}{
		"utc":            {"", "RECURRENCE-ID:20270118T070000Z", time.Date(2027, 1, 18, 7, 0, 0, 0, time.UTC)},
		"etc zone":       {"", "RECURRENCE-ID;TZID=Etc/GMT-3:20270118T100000", time.Date(2027, 1, 18, 7, 0, 0, 0, time.UTC)},
		"winter, zoned":  {berlinZone, "RECURRENCE-ID;TZID=W. Europe Standard Time:20270118T090000", time.Date(2027, 1, 18, 8, 0, 0, 0, time.UTC)},
		"summer, zoned":  {berlinZone, "RECURRENCE-ID;TZID=\"W. Europe Standard Time\":20270719T090000", time.Date(2027, 7, 19, 7, 0, 0, 0, time.UTC)},
		"after the turn": {berlinZone, "RECURRENCE-ID;TZID=W. Europe Standard Time:20271101T090000", time.Date(2027, 11, 1, 8, 0, 0, 0, time.UTC)},
	} {
		ics := replyICS(c.zone + "BEGIN:VEVENT\r\nUID:u\r\n" + c.rid + "\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:a@example.test\r\nEND:VEVENT\r\n")
		r, ok, err := ParseReply(mailWith("text/calendar; method=REPLY", "", ics))
		if !ok || err != nil {
			t.Errorf("%s: ok %v err %v", name, ok, err)
			continue
		}
		if !r.Instance.Equal(c.want) || r.Response != 1 {
			t.Errorf("%s: %v, want %v", name, r.Instance, c.want)
		}
	}
}

func TestParseReplyFindsTheNestedBase64Part(t *testing.T) {
	ics := replyICS("BEGIN:VEVENT\r\nUID:u\r\nATTENDEE;PARTSTAT=DECLINED:mailto:a@example.test\r\nEND:VEVENT\r\n")
	body := "--o\r\nContent-Type: multipart/alternative; boundary=i\r\n\r\n--i\r\nContent-Type: text/plain\r\n\r\nno\r\n" +
		"--i\r\nContent-Type: text/calendar; method=REPLY\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		b64Lines(ics) + "--i--\r\n--o--\r\n"
	r, ok, err := ParseReply(mailWith("multipart/mixed; boundary=o", "", body))
	if !ok || err != nil || r.Response != 3 {
		t.Fatalf("%+v %v %v", r, ok, err)
	}
}

func b64Lines(s string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(s))
	var out string
	for len(enc) > 76 {
		out += enc[:76] + "\r\n"
		enc = enc[76:]
	}
	return out + enc + "\r\n"
}

func TestParseReplyIgnoresOtherMail(t *testing.T) {
	for name, m := range map[string][]byte{
		"plain":   mailWith("text/plain", "", "hello"),
		"request": mailWith("text/calendar; method=REQUEST", "", "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:u\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"),
		"garbage": []byte("not a message"),
	} {
		if _, ok, err := ParseReply(m); ok || err != nil {
			t.Errorf("%s: ok %v err %v", name, ok, err)
		}
	}
}

func TestParseReplyRefusesWhatItCannotUse(t *testing.T) {
	for name, c := range map[string]struct {
		event string
		want  error
	}{
		"two attendees": {"UID:u\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:a@x\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:b@x\r\n", ErrReplyShape},
		"no uid":        {"ATTENDEE;PARTSTAT=ACCEPTED:mailto:a@x\r\n", ErrReplyShape},
		"needs-action":  {"UID:u\r\nATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:a@x\r\n", ErrReplyAnswer},
		"a date":        {"UID:u\r\nRECURRENCE-ID;VALUE=DATE:20270118\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:a@x\r\n", ErrReplyInstance},
		"floating":      {"UID:u\r\nRECURRENCE-ID:20270118T100000\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:a@x\r\n", ErrReplyInstance},
		"unknown zone":  {"UID:u\r\nRECURRENCE-ID;TZID=Nowhere:20270118T100000\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:a@x\r\n", ErrReplyInstance},
	} {
		ics := replyICS("BEGIN:VEVENT\r\n" + c.event + "END:VEVENT\r\n")
		_, ok, err := ParseReply(mailWith("text/calendar; method=REPLY", "", ics))
		if !ok || !errors.Is(err, c.want) {
			t.Errorf("%s: ok %v err %v, want %v", name, ok, err, c.want)
		}
	}
}
