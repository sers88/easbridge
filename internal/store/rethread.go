package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// The one-time rebuild of the stored mail for ADR-0019 of the fork owner: the stored
// bytes of every message are rewritten (the conversation's stand-in root first in
// References), and a folder where any message changed gets a new UIDVALIDITY, because
// IMAP forbids new bytes under an old UID: clients drop their copy of the folder and
// download it again. It runs at start, before the engine, so nothing else uses the
// database meanwhile; a mark in meta keeps it from running twice for the same request.

const metaRethread = "thread_index_rebuild"

// RethreadMark is the mark of the last rebuild ("" when there was none).
func (db *DB) RethreadMark() (string, error) {
	var v string
	err := db.w.QueryRow(`SELECT value FROM meta WHERE key = ?`, metaRethread).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// RethreadResult counts what a rebuild changed.
type RethreadResult struct {
	Messages, Folders int
}

// Rethread rewrites the stored MIME of every message of every account with fn (which
// says whether it changed the bytes), gives each folder with a changed message a new
// UIDVALIDITY, and records mark. One transaction per folder: an interrupted rebuild
// leaves whole folders done or untouched, and running it again finishes the rest (fn
// leaves a rewritten message alone).
func (db *DB) Rethread(mark string, fn func([]byte) ([]byte, bool)) (RethreadResult, error) {
	var res RethreadResult
	users, err := db.AccountUsers()
	if err != nil {
		return res, err
	}
	for _, u := range users {
		a, err := db.Account(u)
		if err != nil {
			return res, err
		}
		folders, err := a.Folders()
		if err != nil {
			return res, err
		}
		for _, f := range folders {
			n := 0
			if _, err := a.Update(nil, func(tx *Tx) error {
				n = 0
				pks, err := messagePKs(tx, f.ID)
				if err != nil {
					return err
				}
				for _, pk := range pks {
					var data []byte
					if err := tx.tx.QueryRow(`SELECT data FROM mime WHERE message_pk = ?`, pk).Scan(&data); err != nil {
						if errors.Is(err, sql.ErrNoRows) {
							continue
						}
						return err
					}
					out, changed := fn(data)
					if !changed {
						continue
					}
					if err := tx.ReplaceMIME(pk, out); err != nil {
						return err
					}
					n++
				}
				if n == 0 {
					return nil
				}
				uv, err := tx.nextUIDValidity()
				if err != nil {
					return err
				}
				_, err = tx.tx.Exec(`UPDATE folders SET uid_validity = ? WHERE id = ?`, uv, f.ID)
				return err
			}); err != nil {
				return res, fmt.Errorf("store: rebuild of folder %d: %w", f.ID, err)
			}
			if n > 0 {
				res.Messages += n
				res.Folders++
			}
		}
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if _, err := db.w.Exec(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		metaRethread, mark); err != nil {
		return res, err
	}
	return res, nil
}

func messagePKs(tx *Tx, folderID int64) ([]int64, error) {
	rows, err := tx.tx.Query(`SELECT id FROM messages WHERE folder_id = ? ORDER BY id`, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var pk int64
		if err := rows.Scan(&pk); err != nil {
			return nil, err
		}
		out = append(out, pk)
	}
	return out, rows.Err()
}
