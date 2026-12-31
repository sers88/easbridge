package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
)

// Calendar folders of the read-only calendar (ADR-0017 of the fork owner), by the rules
// of the contact folders: a folder has its own Sync key, a download from key 0 is staged
// and swapped in by one transaction, and the calendar's ctag moves with every change of
// what it lists. Everything here is empty unless the calendar feature is on. The store
// keeps rendered iCalendar objects; it does not look into them.

// EAS folder types of the Calendar class.
const (
	TypeCalendar     = 8  // the default Calendar folder
	TypeUserCalendar = 13 // a user-created calendar folder
)

// IsCalendarType reports whether an EAS folder type is a calendar folder.
func IsCalendarType(t int) bool { return t == TypeCalendar || t == TypeUserCalendar }

// DefaultCalendarID is the path segment of the calendar of the default Calendar folder.
const DefaultCalendarID = "calendar"

// CalendarFolder is a calendar folder and the state of its calendar.
type CalendarFolder struct {
	ID          int64
	ServerID    string
	DisplayName string
	EASType     int
	CalID       string
	SyncKey     string
	// Complete: the first full download has finished and the calendar lists its events.
	Complete bool
	// Downloading: a download from key 0 is under way; its events are staged.
	Downloading bool
	// CTag changes whenever any event of the calendar changes.
	CTag       string
	LastSyncAt int64
}

const calendarFolderCols = `id, server_id, display_name, eas_type, cal_id, sync_key, complete, downloading, created_ns, ctag_seq, last_sync_at`

func scanCalendarFolder(sc interface{ Scan(...any) error }) (*CalendarFolder, error) {
	var f CalendarFolder
	var complete, downloading, created, seq int64
	if err := sc.Scan(&f.ID, &f.ServerID, &f.DisplayName, &f.EASType, &f.CalID, &f.SyncKey, &complete, &downloading, &created, &seq, &f.LastSyncAt); err != nil {
		return nil, err
	}
	f.Complete, f.Downloading = complete != 0, downloading != 0
	f.CTag = ctagOf(created, seq)
	return &f, nil
}

func listCalendarFolders(q querier, accountID int64) ([]CalendarFolder, error) {
	rows, err := q.Query(`SELECT `+calendarFolderCols+` FROM calendar_folders WHERE account_id = ?
		ORDER BY (cal_id != ?), display_name, cal_id`, accountID, DefaultCalendarID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarFolder
	for rows.Next() {
		f, err := scanCalendarFolder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

func oneCalendarFolder(q querier, where string, args ...any) (*CalendarFolder, error) {
	f, err := scanCalendarFolder(q.QueryRow(`SELECT `+calendarFolderCols+` FROM calendar_folders WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return f, err
}

// CalendarFolders lists the account's calendar folders, the default one first.
func (a *Account) CalendarFolders() ([]CalendarFolder, error) {
	return listCalendarFolders(a.db.r, a.ID)
}

// CalendarFolderByID looks a calendar folder up by local id.
func (a *Account) CalendarFolderByID(id int64) (*CalendarFolder, error) {
	return oneCalendarFolder(a.db.r, `account_id = ? AND id = ?`, a.ID, id)
}

// CalendarFolderByCal looks a calendar folder up by the path segment of its calendar.
func (a *Account) CalendarFolderByCal(cal string) (*CalendarFolder, error) {
	return oneCalendarFolder(a.db.r, `account_id = ? AND cal_id = ?`, a.ID, cal)
}

// CalendarFolders is the transactional variant.
func (t *Tx) CalendarFolders() ([]CalendarFolder, error) { return listCalendarFolders(t.tx, t.a.ID) }

// CalendarFolderByID is the transactional variant.
func (t *Tx) CalendarFolderByID(id int64) (*CalendarFolder, error) {
	return oneCalendarFolder(t.tx, `account_id = ? AND id = ?`, t.a.ID, id)
}

// CalendarFolderDiff reports what ApplyCalendarFolders did.
type CalendarFolderDiff struct {
	Added, Removed, Renamed []CalendarFolder
}

// Empty reports whether nothing changed.
func (d CalendarFolderDiff) Empty() bool { return len(d.Added)+len(d.Removed)+len(d.Renamed) == 0 }

func calIDFor(serverID string) string {
	sum := sha256.Sum256([]byte("easbridge calendar folder\x00" + serverID))
	return "c-" + hex.EncodeToString(sum[:])[:16]
}

// ApplyCalendarFolders applies a FolderSync result to the calendar folders, by the rules
// of ApplyContactFolders: the folders of type 8 and 13 among adds and updates are added
// or renamed, deleted ServerIds are removed with their events, a folder that stopped
// being a calendar folder is removed, and with full every stored calendar folder the
// result does not list is removed too. Other folders are not touched.
func (t *Tx) ApplyCalendarFolders(adds, updates []FolderInput, deleted []string, full bool) (CalendarFolderDiff, error) {
	var diff CalendarFolderDiff
	existing, err := t.CalendarFolders()
	if err != nil {
		return diff, err
	}
	byServer := map[string]CalendarFolder{}
	for _, f := range existing {
		byServer[f.ServerID] = f
	}
	incoming := map[string]FolderInput{}
	var order []string
	for _, in := range append(append([]FolderInput(nil), adds...), updates...) {
		if in.ServerID == "" {
			continue
		}
		if _, dup := incoming[in.ServerID]; !dup {
			order = append(order, in.ServerID)
		}
		incoming[in.ServerID] = in
	}
	remove := map[string]bool{}
	for _, sid := range deleted {
		remove[sid] = true
	}
	if full {
		for sid := range byServer {
			if in, ok := incoming[sid]; !ok || !IsCalendarType(in.EASType) {
				remove[sid] = true
			}
		}
	}
	for sid, in := range incoming {
		if !IsCalendarType(in.EASType) {
			remove[sid] = true
		}
	}
	for sid := range remove {
		if f, ok := byServer[sid]; ok {
			diff.Removed = append(diff.Removed, f)
			delete(byServer, sid)
		}
	}
	sort.Slice(diff.Removed, func(i, j int) bool { return diff.Removed[i].ID < diff.Removed[j].ID })
	for _, f := range diff.Removed {
		if _, err := t.tx.Exec(`DELETE FROM calendar_folders WHERE id = ?`, f.ID); err != nil {
			return diff, err
		}
	}
	taken := map[string]bool{}
	for _, f := range byServer {
		taken[f.CalID] = true
	}
	for _, sid := range order {
		in := incoming[sid]
		if !IsCalendarType(in.EASType) {
			continue
		}
		if f, ok := byServer[sid]; ok {
			if f.DisplayName != in.DisplayName || f.EASType != in.EASType {
				if _, err := t.tx.Exec(`UPDATE calendar_folders SET display_name = ?, eas_type = ? WHERE id = ?`, in.DisplayName, in.EASType, f.ID); err != nil {
					return diff, err
				}
				f.DisplayName, f.EASType = in.DisplayName, in.EASType
				diff.Renamed = append(diff.Renamed, f)
			}
			continue
		}
		cal := calIDFor(sid)
		if in.EASType == TypeCalendar && !taken[DefaultCalendarID] {
			cal = DefaultCalendarID
		}
		taken[cal] = true
		res, err := t.tx.Exec(`INSERT INTO calendar_folders(account_id, server_id, display_name, eas_type, cal_id, created_ns) VALUES (?, ?, ?, ?, ?, ?)`,
			t.a.ID, sid, in.DisplayName, in.EASType, cal, t.now.UnixNano())
		if err != nil {
			return diff, err
		}
		id, _ := res.LastInsertId()
		nf, err := t.CalendarFolderByID(id)
		if err != nil {
			return diff, err
		}
		diff.Added = append(diff.Added, *nf)
	}
	return diff, nil
}

// EventETag is the ETag of a rendered iCalendar object: its SHA-256, quoted.
func EventETag(ics []byte) string {
	sum := sha256.Sum256(ics)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// CalendarEventIn is one event of a Sync batch.
type CalendarEventIn struct {
	ServerID string
	UID      string
	ICS      []byte
	// Name is the resource name of a new event a client wrote (ADR-0023 of the fork
	// owner); empty derives it from the ServerId. An existing event keeps its name.
	Name string
}

// CalendarBatch is one Sync round trip of a calendar folder, ready to be stored, with
// the fields of ContactBatch.
type CalendarBatch struct {
	CallKey, NewKey string
	More            bool
	Reset           bool
	Upserts         []CalendarEventIn
	Deleted         []string
}

// CalendarBatchResult says what ApplyCalendarBatch did.
type CalendarBatchResult struct {
	Completed   bool
	Changed     bool
	Downloading bool
}

// ApplyCalendarBatch stores one Sync round trip of a calendar folder in the caller's
// transaction, together with the new key, by the rules of ApplyContactBatch: a call
// with key "0" or a reset starts a staged download, a data call that reports nothing
// more ends it by swapping the staged events in, and outside a download a batch applies
// to the visible events. ErrStaleKey when the committed key is not CallKey.
func (t *Tx) ApplyCalendarBatch(folderID int64, b CalendarBatch) (CalendarBatchResult, error) {
	var res CalendarBatchResult
	f, err := t.CalendarFolderByID(folderID)
	if err != nil {
		return res, err
	}
	if f.SyncKey != b.CallKey {
		return res, ErrStaleKey
	}
	changed := false
	downloading := f.Downloading
	if b.Reset || b.CallKey == "0" {
		if _, err := t.tx.Exec(`DELETE FROM calendar_events WHERE folder_id = ? AND staged = 1`, f.ID); err != nil {
			return res, err
		}
		downloading = true
	}
	staged := 0
	if downloading {
		staged = 1
	}
	for _, e := range b.Upserts {
		if e.ServerID == "" || e.UID == "" || len(e.ICS) == 0 {
			return res, errors.New("store: a calendar event needs a ServerId, a UID and bytes")
		}
		etag := EventETag(e.ICS)
		if !downloading {
			var old string
			err := t.tx.QueryRow(`SELECT etag FROM calendar_events WHERE folder_id = ? AND server_id = ? AND staged = 0`, f.ID, e.ServerID).Scan(&old)
			if err == nil && old == etag {
				continue
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return res, err
			}
			changed = true
		}
		if _, err := t.tx.Exec(`INSERT INTO calendar_events(folder_id, server_id, name, uid, etag, ics, staged) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(folder_id, server_id, staged) DO UPDATE SET uid = excluded.uid, etag = excluded.etag, ics = excluded.ics`,
			f.ID, e.ServerID, eventNameOf(e), e.UID, etag, e.ICS, staged); err != nil {
			return res, err
		}
	}
	for _, sid := range b.Deleted {
		r, err := t.tx.Exec(`DELETE FROM calendar_events WHERE folder_id = ? AND server_id = ? AND staged = ?`, f.ID, sid, staged)
		if err != nil {
			return res, err
		}
		if n, _ := r.RowsAffected(); n > 0 && !downloading {
			changed = true
		}
	}
	complete := f.Complete
	if downloading && !b.Reset && b.CallKey != "0" && !b.More {
		before, err := t.eventSignature(f.ID, 0)
		if err != nil {
			return res, err
		}
		after, err := t.eventSignature(f.ID, 1)
		if err != nil {
			return res, err
		}
		if _, err := t.tx.Exec(`DELETE FROM calendar_events WHERE folder_id = ? AND staged = 0`, f.ID); err != nil {
			return res, err
		}
		if _, err := t.tx.Exec(`UPDATE calendar_events SET staged = 0 WHERE folder_id = ? AND staged = 1`, f.ID); err != nil {
			return res, err
		}
		downloading, res.Completed = false, true
		changed = !f.Complete || before != after
		complete = true
	}
	seq := ""
	if changed {
		seq = ", ctag_seq = ctag_seq + 1"
	}
	if _, err := t.tx.Exec(`UPDATE calendar_folders SET sync_key = ?, complete = ?, downloading = ?, last_sync_at = ?`+seq+` WHERE id = ?`,
		b.NewKey, boolInt(complete), boolInt(downloading), t.now.Unix(), f.ID); err != nil {
		return res, err
	}
	res.Changed, res.Downloading = changed, downloading
	return res, nil
}

// eventSignature is a digest of the (ServerId, ETag) pairs of a calendar's visible or
// staged events. ServerId, not UID: the exceptions of a recurring meeting may share it.
func (t *Tx) eventSignature(folderID int64, staged int) (string, error) {
	rows, err := t.tx.Query(`SELECT server_id, etag FROM calendar_events WHERE folder_id = ? AND staged = ? ORDER BY server_id`, folderID, staged)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var sid, etag string
		if err := rows.Scan(&sid, &etag); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%s\x00", sid, etag)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CalendarEvent is an event as the CalDAV server serves it. Name is the resource name
// in the calendar, derived from the ServerId (UIDs from Exchange may repeat or hold
// characters a path cannot).
type CalendarEvent struct {
	Name string
	UID  string
	ETag string
	ICS  []byte
}

// EventName is the resource name of an event: a digest of its ServerId plus ".ics".
func EventName(serverID string) string {
	sum := sha256.Sum256([]byte("easbridge event\x00" + serverID))
	return hex.EncodeToString(sum[:])[:32] + ".ics"
}

// CalendarEvents lists the events a calendar shows: the visible ones, and none until
// the calendar's first full download has finished.
func (a *Account) CalendarEvents(folderID int64) ([]CalendarEvent, error) {
	rows, err := a.db.r.Query(`SELECT e.name, e.uid, e.etag, e.ics FROM calendar_events e JOIN calendar_folders f ON f.id = e.folder_id
		WHERE e.folder_id = ? AND f.account_id = ? AND f.complete = 1 AND e.staged = 0 ORDER BY e.name`, folderID, a.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarEvent
	for rows.Next() {
		var e CalendarEvent
		if err := rows.Scan(&e.Name, &e.UID, &e.ETag, &e.ICS); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CalendarEventByName returns one visible event of a calendar by resource name.
func (a *Account) CalendarEventByName(folderID int64, name string) (*CalendarEvent, error) {
	var e CalendarEvent
	err := a.db.r.QueryRow(`SELECT e.name, e.uid, e.etag, e.ics FROM calendar_events e JOIN calendar_folders f ON f.id = e.folder_id
		WHERE e.folder_id = ? AND f.account_id = ? AND f.complete = 1 AND e.staged = 0 AND e.name = ?`, folderID, a.ID, name).Scan(&e.Name, &e.UID, &e.ETag, &e.ICS)
	if err == nil {
		return &e, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return nil, ErrNotFound
}

// CalendarStat is the content-free state of one calendar, for /healthz.
type CalendarStat struct {
	Complete    bool
	Downloading bool
	Events      int
	Staged      int
}

// CalendarStats lists the state of every calendar in the order of CalendarFolders.
func (a *Account) CalendarStats() ([]CalendarStat, error) {
	rows, err := a.db.r.Query(`SELECT f.complete, f.downloading,
		COALESCE(SUM(e.staged = 0), 0), COALESCE(SUM(e.staged = 1), 0)
		FROM calendar_folders f LEFT JOIN calendar_events e ON e.folder_id = f.id
		WHERE f.account_id = ? GROUP BY f.id ORDER BY (f.cal_id != ?), f.display_name, f.cal_id`, a.ID, DefaultCalendarID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarStat
	for rows.Next() {
		var s CalendarStat
		var complete, downloading int
		if err := rows.Scan(&complete, &downloading, &s.Events, &s.Staged); err != nil {
			return nil, err
		}
		s.Complete, s.Downloading = complete != 0, downloading != 0
		if !s.Complete {
			s.Events = 0
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ResetCalendarFolder forgets a calendar folder's sync key: the next sync starts a fresh
// download (the events it shows stay until the new download completes).
func (t *Tx) ResetCalendarFolder(folderID int64) error {
	_, err := t.tx.Exec(`UPDATE calendar_folders SET sync_key = '0' WHERE id = ? AND account_id = ?`, folderID, t.a.ID)
	return err
}

// CalendarFoldersKept is ContactFoldersKept for the calendar folders (schema 9).
func (a *Account) CalendarFoldersKept() (bool, error) {
	var n int
	err := a.db.r.QueryRow(`SELECT calendar_folders_kept FROM accounts WHERE id = ?`, a.ID).Scan(&n)
	return n != 0, err
}

// SetCalendarFoldersKept records, in the transaction that commits a hierarchy, whether
// that hierarchy was applied with the calendar folders kept.
func (t *Tx) SetCalendarFoldersKept(kept bool) error {
	_, err := t.tx.Exec(`UPDATE accounts SET calendar_folders_kept = ? WHERE id = ?`, boolInt(kept), t.a.ID)
	return err
}

// DeleteCalendarData removes the calendar folders of the account with their events (a
// remote wipe, or the feature turned off).
func (t *Tx) DeleteCalendarData() error {
	for _, q := range []string{
		`DELETE FROM calendar_events WHERE folder_id IN (SELECT id FROM calendar_folders WHERE account_id = ?)`,
		`DELETE FROM calendar_folders WHERE account_id = ?`,
	} {
		if _, err := t.tx.Exec(q, t.a.ID); err != nil {
			return err
		}
	}
	return t.SetCalendarFoldersKept(false)
}

// PurgeCalendarData removes the calendar data of every account, in one transaction (the
// service calls it at start when the calendar feature is off). It reports how many
// calendar folders were removed.
func (db *DB) PurgeCalendarData() (int, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	tx, err := db.w.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM calendar_folders`).Scan(&n); err != nil {
		return 0, err
	}
	for _, q := range []string{`UPDATE accounts SET calendar_folders_kept = 0 WHERE calendar_folders_kept != 0`,
		`DELETE FROM calendar_events`, `DELETE FROM calendar_folders`} {
		if _, err := tx.Exec(q); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

// CalendarUIDOwner returns the ServerId of the event of a calendar folder that carries a
// UID, among the visible events or, with staged, among those of the download under way;
// "" when none does. The engine asks it so that no two events of a calendar share a UID.
func (a *Account) CalendarUIDOwner(folderID int64, uid string, staged bool) (string, error) {
	var sid string
	err := a.db.r.QueryRow(`SELECT e.server_id FROM calendar_events e JOIN calendar_folders f ON f.id = e.folder_id
		WHERE e.folder_id = ? AND f.account_id = ? AND e.staged = ? AND e.uid = ? ORDER BY e.server_id LIMIT 1`,
		folderID, a.ID, boolInt(staged), uid).Scan(&sid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return sid, err
}

// CalendarItem names one visible event of a calendar folder of the account.
type CalendarItem struct {
	FolderID       int64
	FolderServerID string
	ServerID       string
}

// CalendarItemsByUID returns the visible events that carry a UID, across the calendar
// folders of the account (ADR-0018 of the fork owner: the event a meeting reply is for).
// Within one folder a UID is unique, so more than one item means more than one folder.
func (a *Account) CalendarItemsByUID(uid string) ([]CalendarItem, error) {
	rows, err := a.db.r.Query(`SELECT f.id, f.server_id, e.server_id FROM calendar_events e JOIN calendar_folders f ON f.id = e.folder_id
		WHERE f.account_id = ? AND e.staged = 0 AND e.uid = ? ORDER BY f.id, e.server_id`, a.ID, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarItem
	for rows.Next() {
		var it CalendarItem
		if err := rows.Scan(&it.FolderID, &it.FolderServerID, &it.ServerID); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func eventNameOf(e CalendarEventIn) string {
	if e.Name != "" {
		return e.Name
	}
	return EventName(e.ServerID)
}

// CalendarEventItem is one visible event of a calendar by its resource name, with its
// ServerId (ADR-0023 of the fork owner: the item a client changes or deletes).
func (a *Account) CalendarEventItem(folderID int64, name string) (serverID string, ev *CalendarEvent, err error) {
	e := &CalendarEvent{}
	err = a.db.r.QueryRow(`SELECT e.server_id, e.name, e.uid, e.etag, e.ics FROM calendar_events e JOIN calendar_folders f ON f.id = e.folder_id
		WHERE e.folder_id = ? AND f.account_id = ? AND e.staged = 0 AND e.name = ?`, folderID, a.ID, name).Scan(&serverID, &e.Name, &e.UID, &e.ETag, &e.ICS)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, err
	}
	return serverID, e, nil
}
