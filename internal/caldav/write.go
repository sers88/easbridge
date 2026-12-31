package caldav

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"easbridge/internal/engine"
	"easbridge/internal/ical"
	"easbridge/internal/store"
)

// writeEvent answers a PUT or DELETE of an event (ADR-0023 of the fork owner). The bridge
// stores the event as Exchange gives it back, not the client's bytes, so a PUT answers
// without an ETag (RFC 4791 section 5.3.4) and the client reads the event again.
func (s *Server) writeEvent(w http.ResponseWriter, r *http.Request, user string, c *calInfo, name string) {
	wr := s.o.Writer(user)
	if wr == nil {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "the mailbox is not connected yet", http.StatusServiceUnavailable)
		return
	}
	pre := engine.Precondition{IfMatch: strings.TrimSpace(r.Header.Get("If-Match")), IfNoneMatch: strings.TrimSpace(r.Header.Get("If-None-Match")) == "*"}
	if pre.IfMatch == "*" {
		pre.IfMatch = ""
		if r.Method == http.MethodPut {
			pre.IfMatch = "*"
		}
	}
	var err error
	created := false
	if r.Method == http.MethodDelete {
		err = wr.DeleteCalendarEvent(c.folderID, name, pre)
	} else {
		if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(strings.ToLower(ct), "text/calendar") {
			http.Error(w, "an event is text/calendar", http.StatusUnsupportedMediaType)
			return
		}
		body, rerr := io.ReadAll(r.Body)
		if rerr != nil {
			http.Error(w, "the event is too large", http.StatusRequestEntityTooLarge)
			return
		}
		created, err = wr.PutCalendarEvent(c.folderID, name, body, pre)
	}
	var we *engine.WriteError
	switch {
	case err == nil && r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	case err == nil && created:
		w.WriteHeader(http.StatusCreated)
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, engine.ErrEventPrecondition):
		http.Error(w, "the event changed meanwhile", http.StatusPreconditionFailed)
	case errors.Is(err, engine.ErrEventForbidden):
		http.Error(w, "only your own single events can be changed here; answer an invitation from its mail", http.StatusForbidden)
	case errors.Is(err, ical.ErrEventUnsupported):
		// RFC 4791 section 5.3.2.1: a precondition of the calendar is not met.
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, engine.ErrCalendarReadOnly):
		http.Error(w, "this calendar is read-only", http.StatusMethodNotAllowed)
	case errors.Is(err, engine.ErrCalendarNotReady):
		w.Header().Set("Retry-After", "60")
		http.Error(w, "the calendar is still being downloaded", http.StatusServiceUnavailable)
	case errors.As(err, &we):
		http.Error(w, "Exchange did not take the change", http.StatusBadGateway)
	default:
		s.log.Error("caldav: writing an event failed", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}
