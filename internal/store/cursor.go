package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// RAGCursor returns the last event seq pushed to any-rag, 0 when unset.
func (tx *Tx) RAGCursor(ctx context.Context, t messages.TenantID) (int64, error) {
	var seq int64
	err := tx.row(ctx, `SELECT seq FROM rag_cursor WHERE tenant_id = ?`, t).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return seq, err
}

// SetRAGCursor stores seq as the tenant's RAG cursor.
func (tx *Tx) SetRAGCursor(ctx context.Context, t messages.TenantID, seq int64) error {
	_, err := tx.exec(ctx, `INSERT INTO rag_cursor (tenant_id, seq) VALUES (?, ?)
		ON CONFLICT (tenant_id) DO UPDATE SET seq = excluded.seq, updated_at = {now}`, t, seq)
	return err
}
