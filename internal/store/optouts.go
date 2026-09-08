package store

import (
	"context"
	"fmt"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
	"github.com/jackc/pgx/v5"
)

// ForgetResult reports what forgetting an author actually removed.
//
// MessagesRetained is the honest part. A message a published recap quotes is
// protected by an ON DELETE RESTRICT that exists so retention cannot destroy a
// page's ability to prove what it is quoting, so erasure cannot delete it. The
// quote is yanked and stops rendering anywhere; the row stays. Reporting the
// count is how that residue stays visible instead of silent.
type ForgetResult struct {
	MessagesDeleted     int64
	MessagesRetained    int64
	PresenceRowsDeleted int64
	QuotesYanked        int64
}

// AddOptOut records that an author does not want to be quoted. A nil channelID
// means every channel on the platform.
//
// The key is normalised on the way in, so an opt-out filed from a displayed
// handle still matches the rows stored under the normalised key.
func (db *DB) AddOptOut(ctx context.Context, platform, authorKey string, channelID *int64, reason string) error {
	key := ingest.AuthorKey(authorKey)
	if key == "" {
		return fmt.Errorf("store: an opt-out needs an author key")
	}

	// The two unique indexes are partial, so each needs its own conflict
	// target. Re-filing an opt-out is a no-op rather than an error: someone
	// asking twice to be left alone is not a failure.
	var err error
	if channelID == nil {
		_, err = db.pool.Exec(ctx, `
			INSERT INTO optouts (platform, author_key, channel_id, reason)
			VALUES ($1, $2, NULL, NULLIF($3, ''))
			ON CONFLICT (platform, author_key) WHERE channel_id IS NULL DO NOTHING`,
			platform, key, reason)
	} else {
		_, err = db.pool.Exec(ctx, `
			INSERT INTO optouts (platform, author_key, channel_id, reason)
			VALUES ($1, $2, $3, NULLIF($4, ''))
			ON CONFLICT (platform, author_key, channel_id) WHERE channel_id IS NOT NULL DO NOTHING`,
			platform, key, *channelID, reason)
	}
	if err != nil {
		return fmt.Errorf("recording opt-out for %s/%s: %w", platform, key, err)
	}
	return nil
}

// IsOptedOut reports whether this author has opted out of this channel, either
// specifically or platform-wide.
func (db *DB) IsOptedOut(ctx context.Context, platform, authorKey string, channelID int64) (bool, error) {
	key := ingest.AuthorKey(authorKey)
	var out bool
	err := db.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM optouts
			WHERE platform = $1 AND author_key = $2
			  AND (channel_id IS NULL OR channel_id = $3))`,
		platform, key, channelID).Scan(&out)
	if err != nil {
		return false, fmt.Errorf("checking opt-out for %s/%s: %w", platform, key, err)
	}
	return out, nil
}

// ForgetAuthor is the strongest thing a viewer can ask for: a platform-wide
// opt-out, their quotes yanked, their presence rows dropped and their messages
// deleted, all in one transaction.
//
// Order matters. The quotes are yanked first so nothing renders even for the
// messages that must be retained, and the messages are deleted last and
// explicitly exclude anything a recap_quotes row still points at — the same
// exclusion the retention prune makes, for the same reason.
func (db *DB) ForgetAuthor(ctx context.Context, platform, authorKey string) (ForgetResult, error) {
	key := ingest.AuthorKey(authorKey)
	if key == "" {
		return ForgetResult{}, fmt.Errorf("store: forgetting an author needs an author key")
	}

	var out ForgetResult
	err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO optouts (platform, author_key, channel_id, reason)
			VALUES ($1, $2, NULL, 'forget')
			ON CONFLICT (platform, author_key) WHERE channel_id IS NULL DO NOTHING`,
			platform, key); err != nil {
			return fmt.Errorf("recording opt-out for %s/%s: %w", platform, key, err)
		}

		tag, err := tx.Exec(ctx, `
			UPDATE recap_quotes q SET yanked_at = now()
			FROM recaps r
			JOIN channels c ON c.id = r.channel_id
			WHERE q.recap_id = r.id AND c.platform = $1
			  AND q.author_key = $2 AND q.yanked_at IS NULL`, platform, key)
		if err != nil {
			return fmt.Errorf("yanking quotes of %s/%s: %w", platform, key, err)
		}
		out.QuotesYanked = tag.RowsAffected()

		tag, err = tx.Exec(ctx, `
			DELETE FROM author_sessions a
			USING channels c
			WHERE c.id = a.channel_id AND c.platform = $1 AND a.author_key = $2`, platform, key)
		if err != nil {
			return fmt.Errorf("deleting presence of %s/%s: %w", platform, key, err)
		}
		out.PresenceRowsDeleted = tag.RowsAffected()

		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM messages m
			JOIN channels c ON c.id = m.channel_id
			WHERE c.platform = $1 AND m.author_key = $2
			  AND EXISTS (SELECT 1 FROM recap_quotes q WHERE q.message_id = m.id)`,
			platform, key).Scan(&out.MessagesRetained); err != nil {
			return fmt.Errorf("counting retained messages of %s/%s: %w", platform, key, err)
		}

		tag, err = tx.Exec(ctx, `
			DELETE FROM messages m
			USING channels c
			WHERE c.id = m.channel_id AND c.platform = $1 AND m.author_key = $2
			  AND NOT EXISTS (SELECT 1 FROM recap_quotes q WHERE q.message_id = m.id)`,
			platform, key)
		if err != nil {
			return fmt.Errorf("deleting messages of %s/%s: %w", platform, key, err)
		}
		out.MessagesDeleted = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return ForgetResult{}, err
	}
	return out, nil
}
