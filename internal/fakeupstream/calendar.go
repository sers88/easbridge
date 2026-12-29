//go:build devfake

package fakeupstream

import (
	"context"

	"easbridge/internal/upstream"
)

// SyncCalendar implements upstream.Mailbox. The fake Exchange has no calendar folders
// yet (the engine does not sync calendars before the second part of ADR-0017 of the
// fork owner); every folder is unknown, as for a contacts folder that does not exist.
func (m *Mailbox) SyncCalendar(ctx context.Context, folderID, key string) (*upstream.CalendarDelta, error) {
	if err := m.gate(ctx, "SyncCalendar", folderID); err != nil {
		return nil, err
	}
	if _, err := m.enter("SyncCalendar"); err != nil {
		return nil, err
	}
	m.srv.mu.Unlock()
	return nil, &upstream.StatusError{Op: "Sync", Code: 8, Perm: true, Reason: "folder not found"}
}
