# Calendar (read only, fork)

A fork feature, off by default: `EASBRIDGE_CALENDAR=on` syncs the calendar folders of the mailbox and serves them over
CalDAV, read only. Nothing is ever written to Exchange: answers to invitations, new events and changes stay on the phone or
in Outlook.

## Turning it on

| Variable | Default | Meaning |
|---|---|---|
| `EASBRIDGE_CALENDAR` | `off` | `on` or `off`. Off: no calendar sync and no CalDAV listener; the calendar data of an earlier run is removed at start (a cache Exchange can rebuild) |
| `EASBRIDGE_CALDAV_ADDR` | the listen IP, port `8444` | Where the CalDAV listener binds (TLS, the certificate of IMAP and SMTP). Set with the calendar off, it is a configuration error |
| `EASBRIDGE_CALENDAR_INTERVAL` | `15m` | How often each calendar folder is synced (5 minutes to 24 hours). Polling, like the contacts |

The login is that of IMAP: the Exchange user name and password, the same allow-list.

## In the client

- Address: `https://<host>:8444/`. Discovery goes through `/.well-known/caldav`, `current-user-principal` and
  `calendar-home-set`; every calendar folder of the mailbox (the default one and the ones the user made) is one calendar.
- Supported: PROPFIND, `calendar-query` with a VEVENT time range, `calendar-multiget`, GET, ETag and `getctag`. The
  privilege set is `read`; every write gets 403. There is no `sync-collection`: a client polls `getctag`.
- The client must trust the CA of the bridge, as for IMAP ([CONFIGURATION.md](CONFIGURATION.md)).

## What an event looks like

- A single event is one VEVENT in UTC, or with dates for an all-day event.
- A recurring meeting is a series: the RRULE from the Exchange pattern (daily, weekly, monthly by date or by the Nth
  weekday, yearly), an EXDATE for each deleted instance and an override VEVENT with RECURRENCE-ID for each changed one.
  The series is written in its own time zone with a VTIMEZONE, so the weekdays and daylight saving shifts are those of the
  organizer. A zone without daylight saving time and a whole-hour offset is named `Etc/GMT-N`; any other keeps its Windows
  name.
- Organizer and attendees, each with role and answer (PARTSTAT).
- The user's own answer: an invitation not answered yet, or answered tentatively, is `STATUS:TENTATIVE`; an answered
  meeting is `STATUS:CONFIRMED`; a cancelled one `STATUS:CANCELLED`. `X-EASBRIDGE-RESPONSE` carries the answer itself.
- Busy status (TRANSP), sensitivity (CLASS) and the reminder (VALARM).
- Exchange lets several items share one UID (copies of a meeting); a CalDAV calendar cannot. The first keeps it, the
  others get a stable UID made of their ServerId.

## State and health

- The calendar folders are synced like the Contacts folders: a first download from key 0, staged and shown in one step
  when it is complete, then changes. The bridge stores rendered objects only.
- `easbridge healthcheck -v` (and `/healthz`) shows `caldav_listening` and, per account, each calendar: whether it is
  complete, whether a download is under way and how many events it has.
- Schema 10 drops the calendar cache once, so an upgrade from 0.4.0-rc.2 downloads the calendar again.

## Limits

- Read only. Answering invitations from the client is a separate decision, not planned yet.
- Changes reach the client after the bridge's poll and the client's own, up to about 15 minutes each by default.
- Tested against one Exchange 2019 mailbox and the fake server. 0.4.0 is released after a few weeks of comparison with a
  phone.
