// Package caldav serves the calendars of EASBridge as read-only CalDAV calendars
// (RFC 4791) on net/http and encoding/xml, with no dependency beyond the standard library
// (ADR-0017 of the fork owner). It is the CardDAV server of package carddav for events:
// OPTIONS, PROPFIND, REPORT (calendar-query and calendar-multiget), GET and HEAD, and
// nothing that writes. The ctag (calendarserver.org getctag) tells a client when to look
// again; sync-collection is not offered.
package caldav

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"easbridge/internal/engine"
	"easbridge/internal/store"
)

// Paths of the resources.
const (
	pathWellKnown = "/.well-known/caldav"
	pathDAV       = "/dav/"
	pathPrincipal = "/dav/principals/me/"
	pathHome      = "/dav/calendars/me/"
)

// Limits, those of the CardDAV server.
const (
	maxBody       = 64 << 10
	maxConcurrent = 8
	maxHrefs      = 1000
)

const davHeader = "1, 3, calendar-access"

// Options configures a Server.
type Options struct {
	// Login authenticates a Basic credential through the same path as IMAP LOGIN and
	// returns the canonical (lower-case) user.
	Login func(ctx context.Context, user, pass string) (string, error)
	// Ready, if set, is called after a login and before a request is answered (not for
	// OPTIONS), to wait a little for the mailbox's folder hierarchy after a start.
	Ready func(ctx context.Context, user string)
	// DB returns the current state database (it is replaced after a remote wipe).
	DB func() *store.DB
	// CalendarName is the display name of the calendar of the default Calendar folder;
	// empty keeps the folder's own name.
	CalendarName string
	// Writer, if set, takes the PUT and DELETE of events (ADR-0023 of the fork owner): it
	// returns the running engine of a user, nil when there is none. Without it the
	// calendars are read-only.
	Writer func(user string) Writer
	Log    *slog.Logger
}

// Writer writes the events of a user's calendars (an *engine.Account).
type Writer interface {
	PutCalendarEvent(folderID int64, name string, ics []byte, pre engine.Precondition) (created bool, err error)
	DeleteCalendarEvent(folderID int64, name string, pre engine.Precondition) error
}

// Server is the CalDAV server.
type Server struct {
	o   Options
	sem chan struct{}
	srv *http.Server
	log *slog.Logger
}

// New builds a Server.
func New(o Options) *Server {
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(discard{}, nil))
	}
	s := &Server{o: o, sem: make(chan struct{}, maxConcurrent), log: o.Log}
	s.srv = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}
	return s
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// Serve serves on a listener until Close (tests serve plain TCP).
func (s *Server) Serve(ln net.Listener) error { return s.srv.Serve(ln) }

// ServeTLS serves HTTPS on a plain listener with a copy of the given TLS configuration,
// HTTP/1.1 only.
func (s *Server) ServeTLS(ln net.Listener, cfg *tls.Config) error {
	c := cfg.Clone()
	c.NextProtos = []string{"http/1.1"}
	return s.srv.Serve(tls.NewListener(ln, c))
}

// Close stops the server.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.srv.Shutdown(ctx); err != nil {
		return s.srv.Close()
	}
	return nil
}

// Handler returns the handler (tests serve it with httptest).
func (s *Server) Handler() http.Handler { return s }

type kind int

const (
	kRoot kind = iota
	kDAV
	kPrincipal
	kHome
	kCalendar
	kEvent
)

func (k kind) String() string {
	return [...]string{"root", "dav", "principal", "home", "calendar", "event"}[k]
}

// allow is the Allow header of a resource: an event also takes PUT and DELETE when the
// calendars are writable.
func (s *Server) allow(k kind) string {
	a := k.allow()
	if s.o.Writer != nil && k == kEvent {
		a += ", PUT, DELETE"
	}
	return a
}

func (k kind) allow() string {
	switch k {
	case kCalendar:
		return "OPTIONS, PROPFIND, REPORT"
	case kEvent:
		return "OPTIONS, GET, HEAD, PROPFIND"
	}
	return "OPTIONS, PROPFIND"
}

const allAllowed = "OPTIONS, PROPFIND, REPORT, GET, HEAD"

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		w.Header().Set("Retry-After", "5")
		http.Error(w, "too many requests at once", http.StatusServiceUnavailable)
		return
	}
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
	res := "-"
	defer func() {
		s.log.Debug("caldav request", "method", r.Method, "status", sw.code, "resource", res, "took", time.Since(start).Round(time.Millisecond).String())
	}()
	w = sw
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)

	if r.URL.Path == pathWellKnown {
		res = "well-known"
		http.Redirect(w, r, pathDAV, http.StatusMovedPermanently)
		return
	}
	user, ok := s.authenticate(w, r)
	if !ok {
		res = "auth"
		return
	}
	if s.o.Ready != nil && r.Method != http.MethodOptions {
		s.o.Ready(r.Context(), user)
	}
	k, cal, name, found := s.route(user, r.URL.Path)
	if found {
		res = k.String()
	}
	switch r.Method {
	case http.MethodOptions:
		if !found {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("DAV", davHeader)
		w.Header().Set("Allow", s.allow(k))
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
	case "PROPFIND":
		if !found {
			http.NotFound(w, r)
			return
		}
		s.propfind(w, r, user, k, cal, name)
	case "REPORT":
		if !found {
			http.NotFound(w, r)
			return
		}
		if k != kCalendar {
			w.Header().Set("Allow", s.allow(k))
			http.Error(w, "REPORT is only answered on a calendar", http.StatusMethodNotAllowed)
			return
		}
		s.report(w, r, user, cal)
	case http.MethodGet, http.MethodHead:
		if !found {
			http.NotFound(w, r)
			return
		}
		if k != kEvent {
			w.Header().Set("Allow", s.allow(k))
			http.Error(w, "this is a collection; PROPFIND lists it", http.StatusMethodNotAllowed)
			return
		}
		s.getEvent(w, r, user, cal, name)
	case http.MethodPut, http.MethodDelete:
		if s.o.Writer == nil {
			w.Header().Set("Allow", allAllowed)
			http.Error(w, "this calendar is read-only", http.StatusMethodNotAllowed)
			return
		}
		if !found {
			http.NotFound(w, r)
			return
		}
		if k != kEvent {
			w.Header().Set("Allow", s.allow(k))
			http.Error(w, "only an event can be written", http.StatusMethodNotAllowed)
			return
		}
		res = "event-write"
		s.writeEvent(w, r, user, cal, name)
	default:
		w.Header().Set("Allow", allAllowed)
		w.Header().Set("DAV", davHeader)
		http.Error(w, "this calendar is read-only", http.StatusMethodNotAllowed)
	}
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}

// authenticate checks the Basic credential through the shared login path, with the
// answers of the CardDAV server (401 only for a wrong password, 503 otherwise).
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (string, bool) {
	challenge := func() {
		w.Header().Set("WWW-Authenticate", `Basic realm="easbridge", charset="UTF-8"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
	}
	user, pass, ok := parseBasic(r.Header.Get("Authorization"))
	if !ok || user == "" || pass == "" {
		challenge()
		return "", false
	}
	u, err := s.o.Login(engine.WithSource(r.Context(), engine.SourceFromString(r.RemoteAddr)), user, pass)
	switch {
	case err == nil:
		return u, true
	case errors.Is(err, engine.ErrBadCredentials):
		challenge()
	default:
		wait := 60 * time.Second
		var te *engine.ThrottledError
		if errors.As(err, &te) {
			if d := time.Until(te.Until); d > 0 {
				wait = d
			}
		}
		if wait > 24*time.Hour {
			wait = 24 * time.Hour
		}
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		http.Error(w, "the service is not available for this login now", http.StatusServiceUnavailable)
	}
	return "", false
}

func parseBasic(h string) (user, pass string, ok bool) {
	const prefix = "basic "
	if len(h) < len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(h[len(prefix):]))
	if err != nil {
		return "", "", false
	}
	u, p, found := strings.Cut(string(raw), ":")
	if !found {
		return "", "", false
	}
	return u, p, true
}

// calInfo is a calendar as the server lists it.
type calInfo struct {
	id       string
	name     string
	ctag     string
	folderID int64
}

func (s *Server) account(user string) (*store.Account, error) {
	db := s.o.DB()
	if db == nil {
		return nil, errors.New("no database")
	}
	return db.Account(user)
}

// calendars lists the calendars of a user, the default one first.
func (s *Server) calendars(user string) ([]calInfo, error) {
	a, err := s.account(user)
	if err != nil {
		return nil, err
	}
	fs, err := a.CalendarFolders()
	if err != nil {
		return nil, err
	}
	var out []calInfo
	for _, f := range fs {
		name := f.DisplayName
		if f.CalID == store.DefaultCalendarID && s.o.CalendarName != "" {
			name = s.o.CalendarName
		}
		if strings.TrimSpace(name) == "" {
			name = "Calendar"
		}
		out = append(out, calInfo{id: f.CalID, name: name, ctag: f.CTag, folderID: f.ID})
	}
	return out, nil
}

func (s *Server) eventsOf(user string, c *calInfo) ([]store.CalendarEvent, error) {
	a, err := s.account(user)
	if err != nil {
		return nil, err
	}
	return a.CalendarEvents(c.folderID)
}

func (s *Server) eventOf(user string, c *calInfo, name string) (*store.CalendarEvent, error) {
	a, err := s.account(user)
	if err != nil {
		return nil, err
	}
	return a.CalendarEventByName(c.folderID, name)
}

// route maps a path to a resource; for an event, name is the resource name with ".ics".
func (s *Server) route(user, p string) (k kind, c *calInfo, name string, found bool) {
	switch p {
	case "/":
		return kRoot, nil, "", true
	case "/dav", pathDAV:
		return kDAV, nil, "", true
	case strings.TrimSuffix(pathPrincipal, "/"), pathPrincipal:
		return kPrincipal, nil, "", true
	case strings.TrimSuffix(pathHome, "/"), pathHome:
		return kHome, nil, "", true
	}
	rest, ok := strings.CutPrefix(p, pathHome)
	if !ok || rest == "" {
		return 0, nil, "", false
	}
	id, tail, hasSlash := strings.Cut(rest, "/")
	if id == "" || strings.ContainsAny(id, "\x00") {
		return 0, nil, "", false
	}
	cals, err := s.calendars(user)
	if err != nil {
		return 0, nil, "", false
	}
	var ci *calInfo
	for i := range cals {
		if cals[i].id == id {
			ci = &cals[i]
		}
	}
	if ci == nil {
		return 0, nil, "", false
	}
	if !hasSlash || tail == "" {
		return kCalendar, ci, "", true
	}
	if !strings.HasSuffix(tail, ".ics") || len(tail) <= len(".ics") || strings.Contains(tail, "/") {
		return 0, nil, "", false
	}
	return kEvent, ci, tail, true
}

func calHref(id string) string         { return pathHome + id + "/" }
func eventHref(id, name string) string { return pathHome + id + "/" + name }

// getEvent serves one event (GET and HEAD).
func (s *Server) getEvent(w http.ResponseWriter, r *http.Request, user string, c *calInfo, name string) {
	ev, err := s.eventOf(user, c, name)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/calendar; charset=utf-8")
	h.Set("ETag", ev.ETag)
	if match := r.Header.Get("If-None-Match"); match != "" && etagMatches(match, ev.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(ev.ICS)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		w.Write(ev.ICS)
	}
}

func etagMatches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimSpace(t)
		if t == "*" || subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(t, "W/")), []byte(etag)) == 1 {
			return true
		}
	}
	return false
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	s.log.Error("caldav: reading the calendar failed", "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}
