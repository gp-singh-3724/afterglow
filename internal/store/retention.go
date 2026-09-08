package store

import (
	"context"
	"fmt"
	"time"
)

// PruneExpiredMessages deletes raw chat past its retention window, in batches,
// and returns how many rows went.
//
// Quoted messages are excluded in the WHERE clause. There is also an ON DELETE
// RESTRICT that would refuse the delete, but relying on catching that error
// would mean the prune's correctness depended on a failure path: one quoted
// message in a batch would abort the whole statement and the rest of the batch
// would never be pruned. The constraint is the backstop; this predicate is the
// mechanism.
//
// A yanked quote still holds its message. The yank is an audit record of a
// removal, and the row it points at has to stay for the record to mean
// anything.
//
// Batched because a 500k-row delete in one statement holds locks and bloats WAL
// for no benefit. The loop stops as soon as a batch comes back empty.
func (db *DB) PruneExpiredMessages(ctx context.Context, now time.Time, batch int) (int64, error) {
	if batch <= 0 {
		return 0, fmt.Errorf("store: prune batch size must be positive, got %d", batch)
	}

	var total int64
	for {
		tag, err := db.pool.Exec(ctx, `
			DELETE FROM messages
			WHERE id IN (
				SELECT m.id FROM messages m
				WHERE m.expires_at <= $1
				  AND NOT EXISTS (SELECT 1 FROM recap_quotes q WHERE q.message_id = m.id)
				ORDER BY m.expires_at
				LIMIT $2)`, now, batch)
		if err != nil {
			return total, fmt.Errorf("pruning expired messages: %w", err)
		}
		n := tag.RowsAffected()
		total += n
		if n < int64(batch) {
			return total, nil
		}
	}
}

// PruneExpiredPresence deletes author_sessions past their own, much longer,
// expiry.
//
// Presence runs on a separate clock from raw chat on purpose: "kai has been at
// 47 of your last 50" cannot survive a seven-day prune of the messages, and no
// Bmiss API can reconstruct it. Keeping that someone was present is a few
// integers; keeping what they said is the sensitive part, and only the second
// one is deleted early. It is still a record that a handle attended a stream,
// so it expires too.
func (db *DB) PruneExpiredPresence(ctx context.Context, now time.Time) (int64, error) {
	tag, err := db.pool.Exec(ctx, `DELETE FROM author_sessions WHERE expires_at <= $1`, now)
	if err != nil {
		return 0, fmt.Errorf("pruning expired presence: %w", err)
	}
	return tag.RowsAffected(), nil
}
