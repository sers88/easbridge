//go:build devfake

package main

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"easbridge/internal/config"
)

// TestTheCalendarIsServedByCalDAVEndToEnd runs serve with EASBRIDGE_CALENDAR=on and the
// fake Exchange: an event added there is found through CalDAV discovery over TLS, read by
// calendar-query and GET, writes are refused, and /healthz reports the listener and the calendar.
func TestTheCalendarIsServedByCalDAVEndToEnd(t *testing.T) {
	calc := make(chan string, 1)
	testHooks = func(h *serveHooks) { h.onCalDAV = func(a string) { calc <- a } }
	defer func() { testHooks = nil }()
	b := startBridge(t, t.TempDir(), map[string]string{
		config.EnvCalendar: "on", config.EnvCalDAVAddr: "127.0.0.1:0", config.EnvCalendarInterval: "5m",
	})
	select {
	case b.carddav = <-calc: // dav() talks to b.carddav: point it at the CalDAV listener
	case <-time.After(5 * time.Second):
		t.Fatalf("no CalDAV listener:\n%s", b.logs.String())
	}
	const user, pass = "alice@example.test", "pw-contacts-test-battery"
	b.post("/event?user="+user, `{"ServerID":"","UID":"UID-standup","Subject":"Планёрка","Location":"Room 5",
		"Start":"2027-01-11T07:00:00Z","End":"2027-01-11T07:30:00Z","BusyStatus":2}`)

	code, hdr, body := b.dav("PROPFIND", "/.well-known/caldav", "", "", "")
	if code != http.StatusMovedPermanently || hdr.Get("Location") != "/dav/" {
		t.Fatalf("well-known: %d %v", code, hdr)
	}
	// The first login starts the engine; the calendar appears after its first download.
	var events []string
	deadline := time.Now().Add(15 * time.Second)
	for {
		code, _, body = b.dav("PROPFIND", "/dav/calendars/me/calendar/", user, pass,
			`<D:propfind xmlns:D="DAV:"><D:prop><D:getetag/></D:prop></D:propfind>`, "Depth", "1")
		events = regexp.MustCompile(`/dav/calendars/me/calendar/[0-9a-f]+\.ics`).FindAllString(body, -1)
		if code == http.StatusMultiStatus && len(events) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the event did not appear: %d %s\n%s", code, body, b.logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	_, _, body = b.dav("PROPFIND", "/dav/principals/me/", user, pass,
		`<D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><C:calendar-home-set/></D:prop></D:propfind>`, "Depth", "0")
	if !strings.Contains(body, "/dav/calendars/me/") {
		t.Fatalf("calendar-home-set: %s", body)
	}
	q := `<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/><C:calendar-data/></D:prop>
		<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT"><C:time-range start="20270101T000000Z" end="20270201T000000Z"/></C:comp-filter></C:comp-filter></C:filter></C:calendar-query>`
	code, _, body = b.dav("REPORT", "/dav/calendars/me/calendar/", user, pass, q, "Depth", "1")
	if code != http.StatusMultiStatus || !strings.Contains(body, "SUMMARY:Планёрка") || !strings.Contains(body, "DTSTART:20270111T070000Z") {
		t.Fatalf("calendar-query: %d\n%s", code, body)
	}
	code, hdr, body = b.dav("GET", events[0], user, pass, "")
	if code != http.StatusOK || !strings.Contains(body, "UID:UID-standup\r\n") || !strings.Contains(body, "LOCATION:Room 5\r\n") {
		t.Fatalf("GET: %d %v\n%s", code, hdr, body)
	}
	if code, _, _ := b.dav("PUT", events[0], user, pass, body); code != http.StatusMethodNotAllowed {
		t.Errorf("PUT: %d", code)
	}
	if code, _, _ := b.dav("PROPFIND", "/dav/", user, "wrong", ""); code != http.StatusUnauthorized {
		t.Errorf("a wrong password: %d", code)
	}

	h := b.healthz()
	if h["caldav_listening"] != true {
		t.Errorf("healthz caldav_listening: %v", h["caldav_listening"])
	}
	raw, _ := json.Marshal(h["accounts"])
	if !strings.Contains(string(raw), `"calendar":{"calendars":[{"complete":true,"downloading":false,"events":1}]}`) {
		t.Errorf("healthz calendar: %s", raw)
	}
}
