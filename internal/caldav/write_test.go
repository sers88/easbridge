package caldav_test

import (
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"easbridge/internal/caldav"
	"easbridge/internal/engine"
	"easbridge/internal/ical"
)

type fakeWriter struct {
	calls []string
	err   error
	made  bool
	pre   engine.Precondition
}

func (f *fakeWriter) PutCalendarEvent(folderID int64, name string, ics []byte, pre engine.Precondition) (bool, error) {
	f.calls, f.pre = append(f.calls, "put "+name), pre
	return f.made, f.err
}

func (f *fakeWriter) DeleteCalendarEvent(folderID int64, name string, pre engine.Precondition) error {
	f.calls, f.pre = append(f.calls, "delete "+name), pre
	return f.err
}

func (h *harness) send(method, path, body string, hdr map[string]string) (int, http.Header) {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.url+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(testUser+":"+testPass)))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	r, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer r.Body.Close()
	io.Copy(io.Discard, r.Body)
	return r.StatusCode, r.Header
}

func TestWritesGoToTheWriterAndMapItsAnswers(t *testing.T) {
	fw := &fakeWriter{made: true}
	h := newHarnessWith(t, func(string) caldav.Writer { return fw })
	h.fill(ev("1", "Standup", 11))
	if r := h.do("PROPFIND", "/dav/calendars/me/calendar/", "0", `<D:propfind xmlns:D="DAV:"><D:prop><D:current-user-privilege-set/></D:prop></D:propfind>`, true); !strings.Contains(r.body, "<D:write/>") {
		t.Fatalf("a writable calendar offers the write privilege: %s", r.body)
	}
	cal := "/dav/calendars/me/calendar/"
	href := cal + "new-1.ics"
	code, hd := h.send("PUT", href, "BEGIN:VCALENDAR", map[string]string{"Content-Type": "text/calendar", "If-None-Match": "*"})
	if code != http.StatusCreated || hd.Get("ETag") != "" || !fw.pre.IfNoneMatch {
		t.Fatalf("create: %d etag %q pre %+v", code, hd.Get("ETag"), fw.pre)
	}
	fw.made = false
	if code, _ := h.send("PUT", href, "x", map[string]string{"If-Match": `"e1"`}); code != http.StatusNoContent || fw.pre.IfMatch != `"e1"` {
		t.Fatalf("change: %d %+v", code, fw.pre)
	}
	if code, _ := h.send("PUT", href, "x", map[string]string{"Content-Type": "text/plain"}); code != http.StatusUnsupportedMediaType {
		t.Fatalf("not text/calendar: %d", code)
	}
	for err, want := range map[error]int{
		engine.ErrEventPrecondition:                  http.StatusPreconditionFailed,
		engine.ErrEventForbidden:                     http.StatusForbidden,
		ical.ErrEventUnsupported:                     http.StatusForbidden,
		engine.ErrCalendarNotReady:                   http.StatusServiceUnavailable,
		&engine.WriteError{Err: io.ErrUnexpectedEOF}: http.StatusBadGateway,
	} {
		fw.err = err
		if code, _ := h.send("PUT", href, "x", nil); code != want {
			t.Errorf("%v: %d, want %d", err, code, want)
		}
	}
	fw.err = nil
	if code, _ := h.send("DELETE", href, "", nil); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := h.send("PUT", cal, "x", nil); code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT on the collection: %d", code)
	}
	if n := len(fw.calls); n != 8 {
		t.Errorf("calls %v", fw.calls)
	}
}
