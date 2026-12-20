package store

import (
	"context"
	"fmt"
	"slices"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// PurgeTenant deletes every row of the tenant from every table of BackupTables,
// children first, and reports the rows removed per table. Foreign keys are
// deferred, so a self-reference needs no order.
func (tx *Tx) PurgeTenant(ctx context.Context, t messages.TenantID) (map[string]int64, error) {
	if t == "" {
		return nil, fmt.Errorf("%w: purge needs a tenant", messages.ErrInvalid)
	}
	if err := tx.deferForeignKeys(ctx); err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	for _, tb := range slices.Backward(BackupTables) {
		// The name comes from BackupTables, never from input.
		n, err := tx.exec(ctx, "DELETE FROM "+tb.Name+" WHERE tenant_id = ?", t)
		if err != nil {
			return nil, fmt.Errorf("purge %s: %w", tb.Name, err)
		}
		counts[tb.Name] = n
	}
	return counts, tx.foreignKeysNow(ctx)
}
