package caldav_test

import (
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easbridge/internal/caldav"
	"easbridge/internal/engine"
	"easbridge/internal/ical"
	"easbridge/internal/store"
	"easbridge/internal/upstream"
)

const (
	testUser = "alice@example.test"
	testPass = "secret"
)

type harness struct {
	t    *testing.T
	db   *store.DB
	acct *store.Account
	url  string
	fid  int64
}

func newHarness(t *testing.T) *harness { return newHarnessWith(t, nil) }

func newHarnessWith(t *testing.T, writer func(string) caldav.Writer) *harness {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h := &harness{t: t, db: db}
	if h.acct, err = db.Account(testUser); err != nil {
		t.Fatal(err)
	}
	srv := caldav.New(caldav.Options{
		Login: func(_ context.Context, user, pass string) (string, error) {
			if strings.EqualFold(user, testUser) && pass == testPass {
				return strings.ToLower(user), nil
			}
			return "", engine.ErrBadCredentials
		},
		DB:           func() *store.DB { return db },
		CalendarName: "Work calendar",
		Writer:       writer,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	h.url = "http://" + ln.Addr().String()
	return h
}

// fill stores a downloaded default calendar with the events.
func (h *harness) fill(evs ...upstream.Event) {
	h.t.Helper()
	if _, err := h.acct.Update(nil, func(tx *store.Tx) error {
		if _, err := tx.ApplyCalendarFolders([]store.FolderInput{{ServerID: "k1", ParentServerID: "0", DisplayName: "Calendar", EASType: store.TypeCalendar}}, nil, nil, true); err != nil {
			return err
		}
		fs, err := tx.CalendarFolders()
		if err != nil {
			return err
		}
		h.fid = fs[0].ID
		if _, err := tx.ApplyCalendarBatch(h.fid, store.CalendarBatch{CallKey: "0", NewKey: "a"}); err != nil {
			return err
		}
		b := store.CalendarBatch{CallKey: "a", NewKey: "b"}
		for _, ev := range evs {
			uid, ics := ical.FromEvent(testUser, "k1", ev)
			b.Upserts = append(b.Upserts, store.CalendarEventIn{ServerID: ev.ServerID, UID: uid, ICS: ics})
		}
		_, err = tx.ApplyCalendarBatch(h.fid, b)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
}

type resp struct {
	code   int
	header http.Header
	body   string
}

func (h *harness) do(method, path, depth, body string, auth bool) resp {
	h.t.Helper()
	req, err := http.NewRequest(method, h.url+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	if auth {
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(testUser+":"+testPass)))
	}
	if depth != "" {
		req.Header.Set("Depth", depth)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 10 * time.Second}
	r, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return resp{r.StatusCode, r.Header, string(b)}
}

func ev(id, subject string, day int) upstream.Event {
	s := time.Date(2027, 1, day, 7, 0, 0, 0, time.UTC)
	return upstream.Event{ServerID: id, UID: "UID-" + id, Subject: subject, Start: s, End: s.Add(time.Hour), BusyStatus: 2}
}

func TestDiscoveryLeadsFromTheWellKnownURLToTheCalendar(t *testing.T) {
	h := newHarness(t)
	h.fill(ev("1", "Standup", 11))
	if r := h.do("PROPFIND", "/.well-known/caldav", "0", "", false); r.code != http.StatusMovedPermanently || r.header.Get("Location") != "/dav/" {
		t.Fatalf("well-known: %d %q", r.code, r.header.Get("Location"))
	}
	if r := h.do("PROPFIND", "/dav/", "0", "", false); r.code != http.StatusUnauthorized {
		t.Fatalf("without a login: %d", r.code)
	}
	r := h.do("PROPFIND", "/dav/", "0", `<D:propfind xmlns:D="DAV:"><D:prop><D:current-user-principal/></D:prop></D:propfind>`, true)
	if r.code != http.StatusMultiStatus || !strings.Contains(r.body, "<D:href>/dav/principals/me/</D:href>") {
		t.Fatalf("principal: %d %s", r.code, r.body)
	}
	r = h.do("PROPFIND", "/dav/principals/me/", "0", `<D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><C:calendar-home-set/></D:prop></D:propfind>`, true)
	if !strings.Contains(r.body, "<C:calendar-home-set><D:href>/dav/calendars/me/</D:href></C:calendar-home-set>") {
		t.Fatalf("home set: %s", r.body)
	}
	r = h.do("PROPFIND", "/dav/calendars/me/", "1", `<D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:CS="http://calendarserver.org/ns/">
		<D:prop><D:resourcetype/><D:displayname/><CS:getctag/><D:current-user-privilege-set/><C:supported-calendar-component-set/></D:prop></D:propfind>`, true)
	for _, want := range []string{"<D:href>/dav/calendars/me/calendar/</D:href>", "<C:calendar/>", "<D:displayname>Work calendar</D:displayname>",
		"<CS:getctag>", `<C:comp name="VEVENT"/>`, "<D:read/>"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("calendar list lacks %s:\n%s", want, r.body)
		}
	}
	if strings.Contains(r.body, "<D:write") {
		t.Errorf("a read-only calendar offers a write privilege")
	}
	if r.header.Get("DAV") != "1, 3, calendar-access" {
		t.Errorf("DAV header %q", r.header.Get("DAV"))
	}
}

func TestEventsAreListedQueriedAndServed(t *testing.T) {
	h := newHarness(t)
	h.fill(ev("1", "Standup", 11), ev("2", "Retro", 20))
	r := h.do("PROPFIND", "/dav/calendars/me/calendar/", "1", `<D:propfind xmlns:D="DAV:"><D:prop><D:getetag/></D:prop></D:propfind>`, true)
	if n := strings.Count(r.body, ".ics</D:href>"); n != 2 {
		t.Fatalf("%d events listed:\n%s", n, r.body)
	}
	// calendar-query with a window that holds only the first meeting.
	q := `<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/><C:calendar-data/></D:prop>
		<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT"><C:time-range start="20270110T000000Z" end="20270112T000000Z"/></C:comp-filter></C:comp-filter></C:filter></C:calendar-query>`
	r = h.do("REPORT", "/dav/calendars/me/calendar/", "1", q, true)
	if r.code != http.StatusMultiStatus || !strings.Contains(r.body, "SUMMARY:Standup") || strings.Contains(r.body, "SUMMARY:Retro") {
		t.Fatalf("query: %d\n%s", r.code, r.body)
	}
	if !strings.Contains(r.body, "&#13;\n") {
		t.Errorf("the CRLF line ends are not kept in calendar-data")
	}
	name := store.EventName("1")
	href := "/dav/calendars/me/calendar/" + name
	mg := `<C:calendar-multiget xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/><C:calendar-data/></D:prop>
		<D:href>` + href + `</D:href><D:href>/dav/calendars/me/calendar/nope.ics</D:href></C:calendar-multiget>`
	r = h.do("REPORT", "/dav/calendars/me/calendar/", "1", mg, true)
	if !strings.Contains(r.body, "SUMMARY:Standup") || !strings.Contains(r.body, "404 Not Found") {
		t.Fatalf("multiget:\n%s", r.body)
	}
	g := h.do("GET", href, "", "", true)
	if g.code != http.StatusOK || !strings.HasPrefix(g.body, "BEGIN:VCALENDAR\r\n") || !strings.HasPrefix(g.header.Get("Content-Type"), "text/calendar") || g.header.Get("ETag") == "" {
		t.Fatalf("GET: %d %v\n%s", g.code, g.header, g.body)
	}
	req, _ := http.NewRequest("GET", h.url+href, nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(testUser+":"+testPass)))
	req.Header.Set("If-None-Match", g.header.Get("ETag"))
	if r2, err := http.DefaultClient.Do(req); err != nil || r2.StatusCode != http.StatusNotModified {
		t.Errorf("If-None-Match: %v %v", r2, err)
	}
}

func TestTheCalendarIsReadOnlyAndRefusesUnknownFilters(t *testing.T) {
	h := newHarness(t)
	h.fill(ev("1", "Standup", 11))
	href := "/dav/calendars/me/calendar/" + store.EventName("1")
	for _, m := range []string{"PUT", "DELETE", "PROPPATCH", "MKCALENDAR", "MOVE"} {
		if r := h.do(m, href, "", "x", true); r.code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", m, r.code)
		}
	}
	q := `<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/></D:prop>
		<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VTODO"/></C:comp-filter></C:filter></C:calendar-query>`
	if r := h.do("REPORT", "/dav/calendars/me/calendar/", "1", q, true); r.code != http.StatusForbidden || !strings.Contains(r.body, "supported-filter") {
		t.Errorf("VTODO filter: %d %s", r.code, r.body)
	}
	if r := h.do("PROPFIND", "/dav/calendars/me/calendar/", "infinity", "", true); r.code != http.StatusForbidden {
		t.Errorf("Depth infinity: %d", r.code)
	}
	if r := h.do("PROPFIND", "/dav/calendars/me/other/", "0", "", true); r.code != http.StatusNotFound {
		t.Errorf("unknown calendar: %d", r.code)
	}
}

func TestACalendarListsNothingBeforeItsFirstDownload(t *testing.T) {
	h := newHarness(t)
	if _, err := h.acct.Update(nil, func(tx *store.Tx) error {
		_, err := tx.ApplyCalendarFolders([]store.FolderInput{{ServerID: "k1", ParentServerID: "0", DisplayName: "Calendar", EASType: store.TypeCalendar}}, nil, nil, true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r := h.do("PROPFIND", "/dav/calendars/me/calendar/", "1", "", true)
	if r.code != http.StatusMultiStatus || strings.Contains(r.body, ".ics") {
		t.Errorf("%d %s", r.code, r.body)
	}
}
