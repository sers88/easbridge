package caldav

import (
	"encoding/xml"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"easbridge/internal/store"
)

// report answers a REPORT on a calendar: calendar-query and calendar-multiget (RFC 4791
// sections 7.8 and 7.9).
func (s *Server) report(w http.ResponseWriter, r *http.Request, user string, c *calInfo) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	root, err := parseXML(body)
	if err != nil {
		http.Error(w, "bad REPORT request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if d := r.Header.Get("Depth"); d != "" && d != "0" && d != "1" {
		http.Error(w, "Depth must be 0 or 1", http.StatusBadRequest)
		return
	}
	switch {
	case root.name.Space == nsCal && root.name.Local == "calendar-query":
		s.query(w, user, c, root)
	case root.name.Space == nsCal && root.name.Local == "calendar-multiget":
		s.multiget(w, user, c, root)
	default:
		writeError(w, http.StatusForbidden, "<D:supported-report/>")
	}
}

type reportProps struct {
	etag, data, ctype bool
	other             []xml.Name
}

func readReportProps(root *node) reportProps {
	var rp reportProps
	if p := root.child(nsDAV, "prop"); p != nil {
		for _, c := range p.children {
			switch {
			case c.name.Space == nsDAV && c.name.Local == "getetag":
				rp.etag = true
			case c.name.Space == nsDAV && c.name.Local == "getcontenttype":
				rp.ctype = true
			case c.name.Space == nsCal && c.name.Local == "calendar-data":
				rp.data = true // a component selection inside is ignored: the whole object is returned
			default:
				rp.other = append(rp.other, c.name)
			}
		}
	}
	return rp
}

func (rp reportProps) render(e store.CalendarEvent) []string {
	var out []string
	if rp.etag {
		out = append(out, "<D:getetag>"+escapeText(e.ETag)+"</D:getetag>")
	}
	if rp.ctype {
		out = append(out, "<D:getcontenttype>text/calendar; charset=utf-8; component=VEVENT</D:getcontenttype>")
	}
	if rp.data {
		out = append(out, "<C:calendar-data>"+escapeText(string(e.ICS))+"</C:calendar-data>")
	}
	return out
}

// timeRange is a time-range filter; a zero bound is open.
type timeRange struct{ start, end time.Time }

// readFilter reads the filter of a calendar-query. Accepted: no filter, a VCALENDAR
// comp-filter, inside it an optional VEVENT comp-filter with an optional time-range.
// Anything else (a prop-filter, a VTODO, a text match) is not applied by this server and
// is answered 403 supported-filter instead of returning the wrong set.
func readFilter(root *node) (tr timeRange, ok bool) {
	f := root.child(nsCal, "filter")
	if f == nil {
		return tr, true
	}
	if len(f.children) == 0 {
		return tr, true
	}
	if len(f.children) != 1 {
		return tr, false
	}
	cal := f.children[0]
	if cal.name.Space != nsCal || cal.name.Local != "comp-filter" || !strings.EqualFold(cal.attrs["name"], "VCALENDAR") {
		return tr, false
	}
	for _, c := range cal.children {
		if c.name.Space != nsCal || c.name.Local != "comp-filter" || !strings.EqualFold(c.attrs["name"], "VEVENT") {
			return tr, false
		}
		for _, cc := range c.children {
			if cc.name.Space != nsCal || cc.name.Local != "time-range" {
				return tr, false
			}
			var err error
			if v := cc.attrs["start"]; v != "" {
				if tr.start, err = parseUTC(v); err != nil {
					return tr, false
				}
			}
			if v := cc.attrs["end"]; v != "" {
				if tr.end, err = parseUTC(v); err != nil {
					return tr, false
				}
			}
		}
	}
	return tr, true
}

func parseUTC(v string) (time.Time, error) { return time.Parse("20060102T150405Z", v) }

// matches reports whether an event overlaps the range (RFC 4791 section 9.9). A
// recurring event (RRULE or RDATE) always matches: its instances are not expanded here,
// and a client asking for a window must not lose a series that started before it.
func (tr timeRange) matches(ics []byte) bool {
	if tr.start.IsZero() && tr.end.IsZero() {
		return true
	}
	start, end, recurring, ok := eventSpan(string(ics))
	if !ok || recurring {
		return true
	}
	if !tr.end.IsZero() && !start.Before(tr.end) {
		return false
	}
	if !tr.start.IsZero() && !end.After(tr.start) {
		return false
	}
	return true
}

// eventSpan reads DTSTART and DTEND of the first VEVENT (UTC or date values, the forms
// package ical writes); without DTEND a timed event lasts zero and a date event one day.
func eventSpan(ics string) (start, end time.Time, recurring, ok bool) {
	unfolded := strings.ReplaceAll(ics, "\r\n ", "")
	var haveEnd, dateValue bool
	inEvent := false
	for _, line := range strings.Split(unfolded, "\r\n") {
		switch {
		case line == "BEGIN:VEVENT":
			inEvent = true
		case line == "END:VEVENT":
			if inEvent {
				goto done
			}
		case !inEvent:
		case strings.HasPrefix(line, "RRULE:") || strings.HasPrefix(line, "RDATE"):
			recurring = true
		case strings.HasPrefix(line, "DTSTART"):
			t, d, err := parseValue(line)
			if err != nil {
				return start, end, recurring, false
			}
			start, dateValue = t, d
		case strings.HasPrefix(line, "DTEND"):
			t, _, err := parseValue(line)
			if err != nil {
				return start, end, recurring, false
			}
			end, haveEnd = t, true
		}
	}
done:
	if start.IsZero() {
		return start, end, recurring, false
	}
	if !haveEnd {
		end = start
		if dateValue {
			end = start.AddDate(0, 0, 1)
		}
	}
	return start, end, recurring, true
}

func parseValue(line string) (time.Time, bool, error) {
	i := strings.IndexByte(line, ':')
	if i < 0 {
		return time.Time{}, false, errors.New("no value")
	}
	v := line[i+1:]
	if strings.Contains(line[:i], "VALUE=DATE") && len(v) == 8 {
		t, err := time.Parse("20060102", v)
		return t, true, err
	}
	t, err := parseUTC(v)
	return t, false, err
}

// query answers a calendar-query.
func (s *Server) query(w http.ResponseWriter, user string, c *calInfo, root *node) {
	tr, ok := readFilter(root)
	if !ok {
		writeError(w, http.StatusForbidden, "<C:supported-filter/>")
		return
	}
	rp := readReportProps(root)
	evs, err := s.eventsOf(user, c)
	if err != nil {
		s.fail(w, err)
		return
	}
	ms := newMultistatus()
	for _, e := range evs {
		if !tr.matches(e.ICS) {
			continue
		}
		ms.response(eventHref(c.id, e.Name), rp.render(e), rp.other)
	}
	writeMultistatus(w, ms)
}

// multiget answers a calendar-multiget: the events of the hrefs, 404 for a href that names
// no event of this calendar.
func (s *Server) multiget(w http.ResponseWriter, user string, c *calInfo, root *node) {
	rp := readReportProps(root)
	var hrefs []string
	for _, ch := range root.children {
		if ch.name.Space == nsDAV && ch.name.Local == "href" {
			hrefs = append(hrefs, strings.TrimSpace(ch.text))
		}
	}
	if len(hrefs) > maxHrefs {
		http.Error(w, "too many hrefs", http.StatusRequestEntityTooLarge)
		return
	}
	ms := newMultistatus()
	prefix := calHref(c.id)
	for _, h := range hrefs {
		p := h
		if u, err := url.Parse(h); err == nil {
			p = u.Path
		}
		name, ok := strings.CutPrefix(p, prefix)
		if !ok || !strings.HasSuffix(name, ".ics") || strings.Contains(name, "/") {
			ms.statusResponse(h, "HTTP/1.1 404 Not Found")
			continue
		}
		e, err := s.eventOf(user, c, name)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				ms.statusResponse(h, "HTTP/1.1 404 Not Found")
				continue
			}
			s.fail(w, err)
			return
		}
		ms.response(eventHref(c.id, e.Name), rp.render(*e), rp.other)
	}
	writeMultistatus(w, ms)
}
