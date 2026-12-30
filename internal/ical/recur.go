package ical

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"easbridge/internal/upstream"
)

// The recurrence of an event (RRULE, EXDATE, RECURRENCE-ID) and the zone it repeats in
// (VTIMEZONE). A series is written in the event's own zone, so its weekdays and its
// daylight saving shifts are those of the organizer (a weekly meeting at 01:00 in Moscow
// is on Monday there and on Sunday in UTC). A single event stays in UTC.

var weekdays = [7]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// tzID names the zone. A zone without daylight saving time and with a whole-hour offset
// gets its IANA Etc name (Etc/GMT-3 is UTC+3), which every client resolves on its own;
// any other keeps the Windows standard name, which the VTIMEZONE written with it defines.
func tzID(tz *upstream.TimeZone) string {
	std := -(tz.Bias + tz.StandardBias)
	if tz.DaylightDate.Month == 0 && std%60 == 0 {
		h := std / 60
		switch {
		case h == 0:
			return "Etc/UTC"
		case h > 0:
			return "Etc/GMT-" + strconv.Itoa(h)
		default:
			return "Etc/GMT+" + strconv.Itoa(-h)
		}
	}
	if n := strings.TrimSpace(tz.StandardName); n != "" {
		return n
	}
	return "UTC" + offset(std)
}

// offset formats minutes east of UTC as +HHMM.
func offset(min int) string {
	sign := "+"
	if min < 0 {
		sign, min = "-", -min
	}
	return fmt.Sprintf("%s%02d%02d", sign, min/60, min%60)
}

func hasDST(tz *upstream.TimeZone) bool {
	return tz.DaylightDate.Month != 0 && tz.StandardDate.Month != 0
}

// transition is the local wall-clock time of a SYSTEMTIME rule in a year.
func transition(year int, r upstream.TransitionRule) time.Time {
	if r.Year != 0 {
		return time.Date(r.Year, time.Month(r.Month), r.Day, r.Hour, r.Minute, 0, 0, time.UTC)
	}
	first := time.Date(year, time.Month(r.Month), 1, r.Hour, r.Minute, 0, 0, time.UTC)
	d := first.AddDate(0, 0, (r.DayOfWeek-int(first.Weekday())+7)%7)
	for n := 1; n < r.Day; n++ {
		next := d.AddDate(0, 0, 7)
		if next.Month() != d.Month() {
			break // 5 means the last one of the month
		}
		d = next
	}
	return d
}

// offsetAt is the UTC offset of the zone, in minutes east, at an instant.
func offsetAt(tz *upstream.TimeZone, t time.Time) int {
	std := -(tz.Bias + tz.StandardBias)
	if !hasDST(tz) {
		return std
	}
	dst := -(tz.Bias + tz.DaylightBias)
	y := t.UTC().Add(time.Duration(std) * time.Minute).Year()
	start := transition(y, tz.DaylightDate).Add(-time.Duration(std) * time.Minute)
	end := transition(y, tz.StandardDate).Add(-time.Duration(dst) * time.Minute)
	in := !t.Before(start) && t.Before(end)
	if end.Before(start) { // southern hemisphere: daylight time spans the new year
		in = !t.Before(start) || t.Before(end)
	}
	if in {
		return dst
	}
	return std
}

// localStamp is an instant as the zone's wall-clock time (a DATE-TIME with TZID).
func localStamp(tz *upstream.TimeZone, t time.Time) string {
	return t.UTC().Add(time.Duration(offsetAt(tz, t)) * time.Minute).Format("20060102T150405")
}

// writeVTimezone writes the VTIMEZONE of a zone.
func writeVTimezone(line func(string), tz *upstream.TimeZone) {
	std := -(tz.Bias + tz.StandardBias)
	line("BEGIN:VTIMEZONE")
	line("TZID:" + tzID(tz))
	if !hasDST(tz) {
		line("BEGIN:STANDARD")
		line("DTSTART:19700101T000000")
		line("TZOFFSETFROM:" + offset(std))
		line("TZOFFSETTO:" + offset(std))
		line("END:STANDARD")
		line("END:VTIMEZONE")
		return
	}
	dst := -(tz.Bias + tz.DaylightBias)
	part := func(name string, r upstream.TransitionRule, from, to int) {
		line("BEGIN:" + name)
		line("DTSTART:" + transition(1970, r).Format("20060102T150405"))
		if r.Year == 0 {
			n := strconv.Itoa(r.Day)
			if r.Day >= 5 {
				n = "-1"
			}
			line(fmt.Sprintf("RRULE:FREQ=YEARLY;BYMONTH=%d;BYDAY=%s%s", r.Month, n, weekdays[r.DayOfWeek%7]))
		}
		line("TZOFFSETFROM:" + offset(from))
		line("TZOFFSETTO:" + offset(to))
		line("END:" + name)
	}
	part("STANDARD", tz.StandardDate, dst, std)
	part("DAYLIGHT", tz.DaylightDate, std, dst)
	line("END:VTIMEZONE")
}

// dayList is the BYDAY list of an EAS day-of-week mask (bit 0 Sunday).
func dayList(mask int) []string {
	var out []string
	for i, d := range weekdays {
		if mask&(1<<i) != 0 {
			out = append(out, d)
		}
	}
	return out
}

// rrule is the RRULE value of an EAS recurrence, empty for a type it does not know.
// until is the UNTIL value, already formatted to match DTSTART.
func rrule(r *upstream.Recurrence, until string) string {
	var p []string
	nth := func() string {
		if r.WeekOfMonth >= 5 {
			return "-1"
		}
		return strconv.Itoa(r.WeekOfMonth)
	}
	byNth := func() {
		days := dayList(r.DayOfWeek)
		switch {
		case len(days) == 1 && r.WeekOfMonth > 0:
			p = append(p, "BYDAY="+nth()+days[0])
		case len(days) > 0:
			p = append(p, "BYDAY="+strings.Join(days, ","))
			if r.WeekOfMonth > 0 {
				p = append(p, "BYSETPOS="+nth())
			}
		}
	}
	switch r.Type {
	case 0:
		p = append(p, "FREQ=DAILY")
		if days := dayList(r.DayOfWeek); len(days) > 0 && len(days) < 7 {
			p = append(p, "BYDAY="+strings.Join(days, ","))
		}
	case 1:
		p = append(p, "FREQ=WEEKLY")
		if days := dayList(r.DayOfWeek); len(days) > 0 {
			p = append(p, "BYDAY="+strings.Join(days, ","))
		}
		p = append(p, "WKST="+weekdays[r.FirstDayOfWeek%7])
	case 2:
		p = append(p, "FREQ=MONTHLY")
		if r.DayOfMonth > 0 {
			p = append(p, "BYMONTHDAY="+strconv.Itoa(r.DayOfMonth))
		}
	case 3:
		p = append(p, "FREQ=MONTHLY")
		byNth()
	case 5:
		p = append(p, "FREQ=YEARLY")
		if r.MonthOfYear > 0 {
			p = append(p, "BYMONTH="+strconv.Itoa(r.MonthOfYear))
		}
		if r.DayOfMonth > 0 {
			p = append(p, "BYMONTHDAY="+strconv.Itoa(r.DayOfMonth))
		}
	case 6:
		p = append(p, "FREQ=YEARLY")
		if r.MonthOfYear > 0 {
			p = append(p, "BYMONTH="+strconv.Itoa(r.MonthOfYear))
		}
		byNth()
	default:
		return ""
	}
	if r.Interval > 1 {
		p = append(p, "INTERVAL="+strconv.Itoa(r.Interval))
	}
	switch {
	case r.Occurrences > 0:
		p = append(p, "COUNT="+strconv.Itoa(r.Occurrences))
	case until != "":
		p = append(p, "UNTIL="+until)
	}
	return strings.Join(p, ";")
}

// timeForm writes the instants of one event in one form: all-day dates, the zone's local
// time (a series with a zone) or UTC.
type timeForm struct {
	allDay bool
	tz     *upstream.TimeZone // set for a timed series with a zone
	dateTZ *upstream.TimeZone // the zone all-day boundaries are read in
}

func formFor(ev upstream.Event) timeForm {
	f := timeForm{allDay: ev.AllDay, dateTZ: ev.TimeZone}
	if !ev.AllDay && ev.Recurrence != nil && ev.TimeZone != nil {
		f.tz = ev.TimeZone
	}
	return f
}

// prop is "NAME;params:value" for an instant in this form.
func (f timeForm) prop(name string, t time.Time) string {
	switch {
	case f.allDay:
		return name + ";VALUE=DATE:" + allDayDate(t, f.dateTZ).Format("20060102")
	case f.tz != nil:
		return name + ";TZID=" + paramValue(tzID(f.tz)) + ":" + localStamp(f.tz, t)
	default:
		return name + ":" + utcStamp(t)
	}
}

// until is the UNTIL value: a date for an all-day series, UTC otherwise (RFC 5545
// section 3.3.10 asks for UTC when DTSTART has a zone).
func (f timeForm) until(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if f.allDay {
		return allDayDate(t, f.dateTZ).Format("20060102")
	}
	return utcStamp(t)
}

// sortedExceptions orders the exceptions by their original start, so the bytes are the
// same whatever order Exchange sent them in.
func sortedExceptions(xs []upstream.Exception) []upstream.Exception {
	out := append([]upstream.Exception(nil), xs...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Original.Before(out[j].Original) })
	return out
}

// partStat is the PARTSTAT of an EAS attendee status or response type.
func partStat(status int) string {
	switch status {
	case 2:
		return "TENTATIVE"
	case 3:
		return "ACCEPTED"
	case 4:
		return "DECLINED"
	default:
		return "NEEDS-ACTION"
	}
}

// attendeeLine is the ATTENDEE property of an attendee, empty without an address.
func attendeeLine(a upstream.Attendee) string {
	email := strings.TrimSpace(a.Email)
	if email == "" {
		return ""
	}
	s := "ATTENDEE"
	if a.Name != "" {
		s += ";CN=" + paramValue(a.Name)
	}
	switch a.Type {
	case 2:
		s += ";ROLE=OPT-PARTICIPANT"
	case 3:
		s += ";CUTYPE=RESOURCE;ROLE=NON-PARTICIPANT"
	default:
		s += ";ROLE=REQ-PARTICIPANT"
	}
	return s + ";PARTSTAT=" + partStat(a.Status) + ":mailto:" + email
}
