package config

import (
	"strings"
	"testing"
	"time"
)

func TestTheCalendarIsOffByDefault(t *testing.T) {
	c := mustLoad(t, minimal())
	if c.Calendar || c.CalendarEnabled() || c.CalDAVAddr != "" {
		t.Errorf("calendar on by default: %+v", c)
	}
}

func TestTheCalendarOnFollowsTheListenIPOnPort8444(t *testing.T) {
	c := mustLoad(t, with(minimal(), EnvListenIP, "10.0.0.5", EnvCalendar, "on"))
	if !c.CalendarEnabled() || c.CalDAVAddr != "10.0.0.5:8444" || c.CalendarInterval != 15*time.Minute {
		t.Errorf("%q %v", c.CalDAVAddr, c.CalendarInterval)
	}
	c = mustLoad(t, with(minimal(), EnvListenIP, "10.0.0.5", EnvCalendar, "on", EnvCalDAVAddr, "127.0.0.1:1444", EnvCalendarInterval, "30m"))
	if c.CalDAVAddr != "127.0.0.1:1444" || c.CalendarInterval != 30*time.Minute {
		t.Errorf("%q %v", c.CalDAVAddr, c.CalendarInterval)
	}
}

func TestCalendarSettingsThatContradictEachOtherAreRefused(t *testing.T) {
	for name, kv := range map[string][]string{
		"an address with the calendar off": {EnvCalDAVAddr, "10.0.0.5:8444"},
		"a bad switch":                     {EnvCalendar, "yes"},
		"the CardDAV address":              {EnvCalendar, "on", EnvCalDAVAddr, "10.0.0.5:8443"},
		"the IMAP address":                 {EnvCalendar, "on", EnvCalDAVAddr, "10.0.0.5:993"},
		"too short an interval":            {EnvCalendar, "on", EnvCalendarInterval, "1m"},
		"responses without the calendar":   {EnvCalendarRespond, "on"},
		"a bad responses switch":           {EnvCalendar, "on", EnvCalendarRespond, "1"},
	} {
		args := append([]string{EnvListenIP, "10.0.0.5"}, kv...)
		if _, err := Load(env(with(minimal(), args...))); err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), "EASBRIDGE_CAL") {
			t.Errorf("%s: the error does not name the calendar variable: %v", name, err)
		}
	}
}

func TestMeetingResponsesAreOffByDefault(t *testing.T) {
	c := mustLoad(t, with(minimal(), EnvListenIP, "10.0.0.5", EnvCalendar, "on"))
	if c.CalendarRespond {
		t.Error("meeting responses are on by default")
	}
	c = mustLoad(t, with(minimal(), EnvListenIP, "10.0.0.5", EnvCalendar, "on", EnvCalendarRespond, "on"))
	if !c.CalendarRespond {
		t.Error("EASBRIDGE_CALENDAR_RESPOND=on is ignored")
	}
}
