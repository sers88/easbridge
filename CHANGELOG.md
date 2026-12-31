# Changelog

All notable changes to EASBridge. The format follows Keep a Changelog; versions follow semantic versioning.

## [0.4.0-rc.9] - 2026-12-31

### Fixed

- Calendar writes: the start and the end go in the compact form of the Calendar class (`20270112T070000Z`); the dashed
  form of e-mail dates made Exchange 2019 refuse the item with status 6 (ConversionError). An empty location or body is
  not sent. Vendored go-activesync patch 19 amended.

## [0.4.0-rc.8] - 2026-12-31

### Added

- Calendar: `EASBRIDGE_CALENDAR_WRITE=on` lets CalDAV clients create, change and delete the user's own events (PUT and
  DELETE); Exchange mails the invitations, updates and cancellations itself (protocol 16.x). Invitations of others,
  cancelled meetings, series, single occurrences and all-day events are refused with 403. Off by default, see
  docs/CALENDAR.md. Vendored go-activesync patch 19.

## [0.4.0-rc.7] - 2026-12-31

### Added

- Mail: `EASBRIDGE_THREAD_INDEX=on` puts the Exchange conversation (Thread-Index) first in References of new mail,
  so IMAP clients thread replies whose parent is not in the mailbox, see docs/THREADING.md. Off by default.
- `EASBRIDGE_THREAD_INDEX_REBUILD=<mark>` rewrites the mail already stored once at start; the changed folders get a
  new UIDVALIDITY and clients download them again.

## [0.4.0-rc.6] - 2026-12-30

The database goes to schema 11: the calendar cache is dropped once and downloaded again at the first start (0.4.0-rc.5
cannot open it afterwards).

### Added

- Calendar: the events carry a COLOR (RFC 7986) by the user's answer, which plMail draws over the calendar's colour:
  dark orange for an invitation not answered yet, goldenrod for a tentative answer, dark gray for a declined or cancelled
  meeting. Accepted meetings, the ones the user organizes and appointments keep the calendar's colour.

### Fixed

- Calendar: a meeting with MeetingStatus 13 or 15 (cancelled, as 5 and 7) is `STATUS:CANCELLED` too.

## [0.4.0-rc.5] - 2026-12-30

The database stays at schema 10.

### Fixed

- A gateway that cuts a held Ping with HTTP 502 or 504 (its idle timeout) no longer pauses all Exchange traffic of the
  mailbox: the Ping loop shortens the heartbeat as before, and the breaker is left alone. A 5xx that comes at once still
  counts (issue #4).
- A submission during a short pause of the breaker (up to 15 seconds, at most half the call timeout) waits for it to end
  instead of failing with a 4xx; a longer pause is refused as before. A client that answers an invitation does not retry
  a failed submission, so its reply was lost (issue #4).

## [0.4.0-rc.4] - 2026-12-30

Answers to invitations reach the Exchange calendar (fork). Off by default; the database stays at schema 10.

### Added

- `EASBRIDGE_CALENDAR_RESPOND=on` (needs `EASBRIDGE_CALENDAR=on`): an iTIP REPLY the client sends through SMTP (the
  answer to an invitation, as plMail mails it) is also recorded in the user's own Exchange calendar with a MeetingResponse
  on the calendar item, for the whole meeting or one occurrence (RECURRENCE-ID). The mail still goes to the organizer, and
  MeetingResponse is sent without SendResponse, so the organizer gets one answer. A reply whose attendee is not its sender,
  whose meeting is not exactly one event of the calendars, or whose instance cannot be read leaves Exchange unchanged.
- Vendored go-activesync patch 18: `RespondInviteInstance` (InstanceId).

## [0.4.0-rc.3] - 2026-12-30

The third test build of the read-only calendar. The database goes to schema 10: the calendar cache is dropped once and
downloaded again from Exchange at the first start (0.4.0-rc.2 cannot open it afterwards).

### Added

- Calendar: recurring meetings are rendered as series. The RRULE comes from the Exchange recurrence (daily, weekly,
  monthly, the Nth weekday of a month, yearly), a deleted instance is an EXDATE and a changed one an override VEVENT with
  RECURRENCE-ID. A series is written in its own time zone with a VTIMEZONE, so its weekdays and daylight saving shifts
  are the organizer's. Single events stay in UTC.
- Calendar: the attendees, with their role and answer (PARTSTAT).
- Calendar: the user's own answer to a meeting. An invitation not answered yet (or answered tentatively) is
  `STATUS:TENTATIVE` and carries `X-EASBRIDGE-RESPONSE`; an answered meeting is `STATUS:CONFIRMED`.
- Vendored go-activesync patch 17: `EventItem.ResponseType`.

### Fixed

- Calendar: a recurring meeting showed only its first instance, often long past, so a weekly meeting seemed missing
  (issue #3).
## [0.4.0-rc.2] - 2026-12-30

The second test build of the read-only calendar. The database stays at schema 9.

### Fixed

- Calendar: no two events of a calendar share a UID any more. Exchange lets several items carry the same UID (copies of a
  meeting); the first keeps it and the others get a stable UID made of their ServerId. A CalDAV client that keys events by
  UID (plMail does) refused the whole calendar.

## [0.4.0-rc.1] - 2026-12-30

A test build of the read-only calendar (fork). Off by default: without `EASBRIDGE_CALENDAR=on` behaviour is that of 0.3.3.
The database goes to schema 9 (two new tables and a column); 0.3.3 cannot open it afterwards.

### Added

- Read-only calendar over CalDAV: `EASBRIDGE_CALENDAR=on`, `EASBRIDGE_CALDAV_ADDR` (default the listen IP, port 8444),
  `EASBRIDGE_CALENDAR_INTERVAL` (15m, 5m to 24h). The calendar folders of Exchange are synced like the Contacts folders and
  served with discovery, `calendar-query` (VEVENT time range), `calendar-multiget`, GET, ETag and `getctag`; every write is refused.
- `/healthz`: `caldav_listening` and per account the state of each calendar.
- Vendored go-activesync patch 16: a spec-conform first calendar Sync and the location of protocol 16.x.

### Known limits

- An event is rendered as one VEVENT in UTC: recurrence, exceptions, the time zone and the attendees are not rendered yet,
  so a recurring meeting shows its first instance only.

## [0.3.3] - 2026-12-29

Fork build (sers88/easbridge) on top of 0.3.2. Behaviour, configuration and the database are unchanged.

### Changed

- Dependencies: `github.com/emersion/go-imap/v2` v2.0.0-beta.10, `github.com/emersion/go-smtp` 0.26.0,
  `modernc.org/sqlite` 1.64.0, `golang.org/x/term` 0.49.0, `golang.org/x/sys` 0.51.0; vendored go-activesync:
  `golang.org/x/crypto` 0.62.0, `github.com/smallstep/pkcs7` 0.3.0.
- Compat harness (CI only): `fast-xml-parser` 5.12.1.
- Image published as `ghcr.io/sers88/easbridge`.

## [0.3.2] - 2026-12-15

A rebuild with Go 1.27.5 and `github.com/emersion/go-smtp` 0.25.1. `govulncheck` finds the code of all six flaws below in the 0.3.1
binary; it finds none in 0.3.2. Behaviour, configuration and the database are unchanged.

### Security

- **`github.com/emersion/go-smtp` 0.25.1** fixes GO-2026-7029 (0.15.0 to 0.25.0): a client that sends one very long line between two
  `BDAT` commands of a message escapes the line length limit, and the server allocates memory without bound. The client must log in
  first (EASBridge refuses `MAIL FROM` before `AUTH`), so this needs a valid login, not just access to port 465.
- **Built with Go 1.27.5**, which fixes five flaws in the standard library (GO-2026-6859 is in 1.27.3 and earlier, the other four in
  1.27.4 and earlier). We know of no way to trigger any of them in EASBridge, but `govulncheck` finds the code on a path from the bridge:
  - GO-2026-6859 (fixed in 1.27.4): `net/http` can crash the process when a handler reads a body limited by `http.MaxBytesReader` while it
    writes the response header. The CardDAV server (port 8443) limits every request body this way, but reads it before it answers.
  - GO-2026-7038: `encoding/json` can use far more CPU and memory than the input size warrants. EASBridge decodes JSON only from its own
    database.
  - GO-2026-7049: a client that uses an `https://` proxy can send a later HTTPS request to the proxy instead of the target. It needs
    `HTTPS_PROXY` (or `https_proxy`) set to an `https://` URL and a plain `http://` request through it; EASBridge reaches Exchange over
    https and has no other proxy setting.
  - GO-2026-7051: a long invalid Unicode host name costs excessive CPU. EASBridge connects only to the configured ActiveSync host and
    follows redirects only on that host.
  - GO-2026-7052: `ReverseProxy` can use excessive CPU on a backend that sends very many trailers. EASBridge has no reverse proxy.

### Changed

- `go.mod` names the Go toolchain (1.27.5), so the CI checks run with the same Go release that builds the image. Building with another
  Go 1.27 release still works.

### Upgrading

Change the image tag to `0.3.2` and recreate the container. The database schema is still 8 and there is no migration, so going back to
0.3.1 works as far as the data goes. Do not stay on 0.3.1 or 0.3.0: both contain all six flaws.

## [0.3.1] - 2026-11-04

A rebuild with Go 1.27.3 and newer dependencies. Behaviour, configuration and the database are unchanged.

### Security

- **Built with Go 1.27.3**, which fixes GO-2026-6809 in Go 1.27.2 and earlier: `crypto/x509` now refuses the known compromised
  intermediate certificates when it verifies a chain. EASBridge verifies the Exchange server's certificate on every connection, and
  `govulncheck` reports that the 0.3.0 binary calls the affected code. Upgrading is the only step needed.

### Changed

- `modernc.org/sqlite` 1.60.1 to 1.61.1, which brings SQLite 3.54.1 for the state database.
- The release workflow uses `docker/login-action` 4.7.0 (was 4.6.0).

### Upgrading

Change the image tag to `0.3.1` and recreate the container. The database schema is still 8 and there is no migration, so going back to
0.3.0 works.

## [0.3.0] - first public release

A normal install now needs two values, the ActiveSync URL and the login. The design is in `docs/DESIGN-v0.3.md`.

### Added

- **`easbridge init`** and a compose override for people who already run MailFlow with Docker Compose.
  `docker run --rm -it --user "$(id -u):$(id -g)" -v "$PWD:/out" <image> init` asks for the ActiveSync URL and the logins (or takes
  `--eas-url` and `--users`), checks them with the rules of the configuration, reads MailFlow's compose file as text for the backend
  service and the network, and writes `docker-compose.easbridge.yml` and `easbridge.env` (it never overwrites without `--force`, and it
  writes no secrets). The override adds the `easbridge` service (hardened, no published ports, two named volumes, a 5 second health
  check) and gives MailFlow's backend `NODE_EXTRA_CA_CERTS`, the CA volume read only, and `depends_on: easbridge: condition:
  service_healthy`. A test merges it with MailFlow 3.9.0's `docker-compose.yml` and `docker-compose.ghcr.yml` with `docker compose config`.
- `INSTALL.md`: requirements, the install step by step with MailFlow 3.9.0's own screen labels, the route without Compose, first-run
  checks, upgrading, uninstalling and troubleshooting by symptom.
- The README is now a short front page. The detail moved to `docs/CONFIGURATION.md` (settings, TLS, listening addresses, device
  identity, running the container by hand), `docs/OPERATIONS.md` (the probe, first sync, Bcc, health, limits), `docs/CONTACTS.md` and
  `docs/SECURITY-MODEL.md`; `SECURITY.md` keeps the reporting policy.
- **An automatic certificate.** With no certificate files provided, EASBridge makes a private CA (ECDSA P-256, valid 20 years, a unique
  name) and a server certificate (valid 2 years) in `/data/tls/` (directory `0700`, keys `0600`) at its first start, reuses them, and
  renews the server certificate from the same CA 60 days before it ends, while running. MailFlow trusts the CA once. The certificate names
  `easbridge`, the host name, `EASBRIDGE_TLS_NAMES` (DNS names or IP addresses), `EASBRIDGE_LISTEN_IP` and the container's addresses; a
  change of names issues a new one from the same CA. A damaged or mismatched CA is never replaced silently: the bridge stops with one line.
- `EASBRIDGE_CA_EXPORT_DIR` (compose: `/ca`): `ca.pem` is written there at start and whenever it differs, for MailFlow's backend
  (`NODE_EXTRA_CA_CERTS`, which Node reads only at start). `easbridge ca` prints the CA (`docker exec easbridge /easbridge ca`).
- `EASBRIDGE_LISTEN_IP` (optional): one IP address that IMAP, SMTP and CardDAV bind on their default ports (993, 465, 8443). It must be an
  address of the container, or the bridge does not start. Without it the listeners bind all addresses of the container, which is refused
  when the network namespace does not look like a container's (host networking, for example); `EASBRIDGE_ALLOW_ANY_BIND=true` overrides
  that. `EASBRIDGE_IMAP_ADDR`, `EASBRIDGE_SMTP_ADDR` and `EASBRIDGE_CARDDAV_ADDR` still work and win per listener.
- `EASBRIDGE_CONTACTS=on|off`, default `on`. `off` together with `EASBRIDGE_CARDDAV_ADDR` is a configuration error.
- `EASBRIDGE_ALLOWED_USERS` accepts domain entries: `@example.com` allows every login of exactly that domain (case-insensitive, no
  subdomains).
- `/healthz`: `tls_mode` and `tls_server_expires_in_days`; in `directory_sweep`, `sweep_infeasible` and `sweep_infeasible_length`.
- The published image name is one constant (`internal/version.Image`); `make IMAGE=...`, the Dockerfile's `IMAGE` argument and `init --image`
  change it.
- `make e2e`: builds a test image with a fake Exchange inside, runs `init` next to a stand-in compose file, runs `docker compose up`, and
  checks that a Node 22 backend waited for the healthy bridge and reached IMAP, SMTP and CardDAV with certificate verification on. It
  skips cleanly when Docker is not usable.
- The build works without the project-local Go toolchain: `env.sh` uses the Go on `PATH` when the checkout has no `.toolchain`.

### Changed

- **Contacts are on by default.** An install that did not set `EASBRIDGE_CARDDAV_ADDR` now has the contacts feature on after the upgrade,
  with a CardDAV listener on port 8443. Set `EASBRIDGE_CONTACTS=off` to keep it as it was.
- `EASBRIDGE_IMAP_ADDR` and `EASBRIDGE_SMTP_ADDR` are no longer required. `EASBRIDGE_ALLOW_ANY_BIND` accepts `true` as well as `1`.
- Provided certificate files (`EASBRIDGE_TLS_CERT` and `EASBRIDGE_TLS_KEY`, or files at `/tls/server.pem` and `/tls/server-key.pem`) are
  used exactly as before and never written to. One of the pair alone, unreadable files, or a certificate that does not match its key stop
  the start with one line.
- The image has `/data` and `/ca` owned by the runtime user (uid 65532) and declares `/data` a volume, so a named Docker volume needs no
  `chown`. The image sets no `EASBRIDGE_TLS_*` variable.
- The full directory sweep (`EASBRIDGE_DIRECTORY_FULL=on`, off by default) is marked experimental and stops itself for the run when
  the directory answers no query shorter than three characters: walking every string of that length is not feasible.

### Fixed

- **The automatic CA is name-constrained.** MailFlow's backend trusts it through `NODE_EXTRA_CA_CERTS` for every outbound connection it
  makes, so a CA that could certify any name would be a skeleton key for whoever reads the data volume. The CA now carries critical name
  constraints: the DNS names it was created for and private addresses only. A required name outside them stops the start with one line
  that says how to start over; the host name and interface addresses are best effort.
- **A 403, an unfollowed redirect or an HTML logon page during a session was retried for ever.** They count against the user's budget now,
  and two in a row stop the mailbox's traffic like a 401 (404 and network errors are still retried with the back-off).
- **Nothing grows before a login is verified.** With a domain entry in the allow-list, no account row is made for a name that was never
  verified, the lock, failure and user maps are bounded and expire, and one source address may present only 10 unverified names in 10 minutes.
- At a login, HTTP 429, 5xx and time-outs no longer count as failed verifications: the same password waits a fixed 60 seconds with no
  escalation. 401, 403 and logon pages still count.
- `easbridge healthcheck -v` prints the health report (the image has no curl). The wildcard bind message and the allow-list entries are
  checked and explained. The image builds on the build platform and cross-compiles (no emulation for arm64) and declares no `EXPOSE`.
- A stop that arrived while the bridge was still starting could leave the process waiting for ever (go-smtp's `Serve`, called after
  `Close`, accepts until its listener is closed), so a container could ignore SIGTERM until Docker killed it. Shutdown now closes the IMAP,
  SMTP, health and CardDAV listeners itself and waits for the servers at most 10 seconds.
- Test fixtures and documentation carry neutral example values.

### Upgrading

The database schema is 8, as in 0.2.2; there is no migration. Take a copy of the data directory before any upgrade: an older version
cannot open a database that a newer one migrated.

## Before 0.3.0

These versions were not published; they are summarised here.

- **0.2.2.** The Contacts folders were never found on an install whose stored FolderSync key predated the contacts feature (the key
  stood for a hierarchy from which Exchange no longer mentions them). Schema 8 records whether the stored hierarchy kept them; with
  contacts on and the marker unset, the next FolderSync starts from key 0, once. Mail is not touched.
- **0.2.1.** An opt-in full sweep of the Global Address List into the Directory book (`EASBRIDGE_DIRECTORY_FULL`, off by default):
  calibration of the shortest query Exchange answers, a prefix walk with division of saturated prefixes, caps of 5,000 searches and 20
  characters, a persisted queue (schema 7), the shared lookup budget with the as-you-go lookups first.
- **0.2.0.** Read-only contacts over CardDAV: one address book for each Contacts folder of the mailbox, and a Directory book built one
  exact Global Address List match at a time for the addresses seen in mail, rate limited. MailFlow 3.9.0's CardDAV client and vCard
  parser run unchanged in the test suite.
- **0.1.8.** The Sent copy shows the Bcc recipients (the submitted bytes are kept and served until Exchange's copy, which has no Bcc
  header, is bound to them).
- **0.1.5 to 0.1.7.** Fixes for what the first contacts with a real Exchange 2019 found: device information inside the initial Provision
  request; the request for a first SyncKey carries nothing else; a MIME body that arrives as an inline string is the MIME; ENVELOPE as
  RFC 3501 writes it; Arabic mail in windows-1256, ISO-8859-6 and UTF-8. See `docs/TESTING.md`.
- **0.1.0 to 0.1.4.** The first version: IMAP4rev1 and SMTP submission in front of Exchange ActiveSync, a SQLite cache, push through
  Ping, a durable outbox for flag changes and deletes, first sync all or nothing per folder, lockout protection for the mailbox
  password, a circuit breaker, bounded MIME structure parsing, and the fixes from an independent security review.
