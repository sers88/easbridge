# Calendar (fork)

A fork feature, off by default: `EASBRIDGE_CALENDAR=on` syncs the calendar folders of the mailbox and serves them over
CalDAV, read only by default. Two writes can be turned on, each off by default: the answer to an invitation
([below](#answers-to-invitations)) and the user's own events ([below](#writing-events)).

## Turning it on

| Variable | Default | Meaning |
|---|---|---|
| `EASBRIDGE_CALENDAR` | `off` | `on` or `off`. Off: no calendar sync and no CalDAV listener; the calendar data of an earlier run is removed at start (a cache Exchange can rebuild) |
| `EASBRIDGE_CALDAV_ADDR` | the listen IP, port `8444` | Where the CalDAV listener binds (TLS, the certificate of IMAP and SMTP). Set with the calendar off, it is a configuration error |
| `EASBRIDGE_CALENDAR_INTERVAL` | `15m` | How often each calendar folder is synced (5 minutes to 24 hours). Polling, like the contacts |
| `EASBRIDGE_CALENDAR_RESPOND` | `off` | `on`: the answers to invitations the client mails are recorded in the Exchange calendar ([below](#answers-to-invitations)) |

The login is that of IMAP: the Exchange user name and password, the same allow-list.

## In the client

- Address: `https://<host>:8444/`. Discovery goes through `/.well-known/caldav`, `current-user-principal` and
  `calendar-home-set`; every calendar folder of the mailbox (the default one and the ones the user made) is one calendar.
- Supported: PROPFIND, `calendar-query` with a VEVENT time range, `calendar-multiget`, GET, ETag and `getctag`. The
  privilege set is `read`; every write gets 405 unless `EASBRIDGE_CALENDAR_WRITE` is on. There is no `sync-collection`: a client polls `getctag`.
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
- The answer as a colour (COLOR, RFC 7986), which a client such as plMail draws over the calendar's colour: dark orange
  for an invitation not answered yet, goldenrod for a tentative answer, dark gray for a declined or cancelled meeting.
  Accepted meetings, the user's own and appointments keep the calendar's colour.
- Busy status (TRANSP), sensitivity (CLASS) and the reminder (VALARM).
- Exchange lets several items share one UID (copies of a meeting); a CalDAV calendar cannot. The first keeps it, the
  others get a stable UID made of their ServerId.

## Answers to invitations

With `EASBRIDGE_CALENDAR_RESPOND=on`: a client that answers an invitation mails the organizer an iTIP REPLY (plMail does,
from the card above the invitation). Exchange does not read the user's own outgoing replies, so the meeting would stay
unanswered in the user's calendar and on the phone. The bridge sends the mail as usual and then records the answer with a
MeetingResponse on the calendar item: for the whole meeting, or for one occurrence when the reply has a RECURRENCE-ID.

- The mail is what tells the organizer; MeetingResponse goes without SendResponse, so the organizer gets one answer.
- Only a reply with one VEVENT and one ATTENDEE, that attendee being the From address, and PARTSTAT ACCEPTED, TENTATIVE
  or DECLINED is used. Its UID must be that of exactly one event of the calendars. A RECURRENCE-ID must be in UTC or carry
  a TZID the reply defines (VTIMEZONE) or that names a known zone.
- Anything else leaves Exchange unchanged, with one line in the log; the mail has gone out either way.
- The answer reaches the CalDAV calendar with the next sync of the folder, which follows at once.

## State and health

- The calendar folders are synced like the Contacts folders: a first download from key 0, staged and shown in one step
  when it is complete, then changes. The bridge stores rendered objects only.
- `easbridge healthcheck -v` (and `/healthz`) shows `caldav_listening` and, per account, each calendar: whether it is
  complete, whether a download is under way and how many events it has.
- Schemas 10 and 11 drop the calendar cache once each, so an upgrade from 0.4.0-rc.2 or rc.5 downloads the calendar again.

## Limits

- Read only, except the answers to invitations above. A proposed new time is not supported.
- Changes reach the client after the bridge's poll and the client's own, up to about 15 minutes each by default.
- Tested against one Exchange 2019 mailbox and the fake server. 0.4.0 is released after a few weeks of comparison with a
  phone.

## Writing events

With `EASBRIDGE_CALENDAR_WRITE=on` the calendars offer `write`, `bind` and `unbind`, and an event takes PUT and DELETE.
A PUT of a new resource creates an item in the Exchange calendar folder, a PUT of an existing one replaces it, a DELETE
deletes it. Each is one Exchange Sync command from the committed key (`GetChanges=0`, so no server change is lost);
the event is stored, under the name the client chose, only after Exchange took it. The bridge stores the event as it
renders it from the Exchange item, so a PUT answers without an ETag and the client reads the event again.

With protocol 16.0 and 16.1 Exchange itself mails the invitations, the updates and the cancellations to the attendees
when it takes the item (MS-ASCMD 3.1.5.5). The organizer is the mailbox; the client's own ATTENDEE line for the
organizer is left out.

What is taken: one VEVENT with a UID, a start and an end (or a duration) in UTC or with a TZID (a VTIMEZONE of the
object, an `Etc/` zone or an IANA name), SUMMARY, LOCATION, DESCRIPTION, ATTENDEE (ROLE and CUTYPE give the type),
CLASS, TRANSP and the first VALARM before the start.

What is refused, with 403 and nothing sent to Exchange:

- a change or a delete of an invitation of someone else (answer it from its mail instead), of a cancelled meeting or of
  a series;
- a recurring event, an override of one occurrence, an all-day event, a floating time, an object with a METHOD.

`If-Match` and `If-None-Match: *` are checked against the stored event (412). While the calendar is downloading the
write gets 503; an error from Exchange gets 502. Start with an event without attendees, then one with yourself only.