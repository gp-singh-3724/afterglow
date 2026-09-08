package store

import (
	"context"
	"crypto/sha256"
	"embed"
	"fmt"
	"io/fs"
	"sort"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// advisoryLockKey namespaces the migration lock. Any constant works as long as
// every process agrees on it; this is the low 63 bits of a hash of the project
// name, fixed here so it is greppable.
const advisoryLockKey int64 = 0x4166746572676C77 // "Aftergl w"

type migration struct {
	version string // the filename, which sorts lexically into apply order
	body    string
	sum     [32]byte
}

func loadMigrations() ([]migration, error) {
	entries, err := fs.Glob(migrationFS, "migrations/*.sql")
	if err != nil {
		return nil, fmt.Errorf("listing migrations: %w", err)
	}
	sort.Strings(entries)

	out := make([]migration, 0, len(entries))
	for _, path := range entries {
		body, err := migrationFS.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", path, err)
		}
		out = append(out, migration{
			version: path[len("migrations/"):],
			body:    string(body),
			sum:     sha256.Sum256(body),
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no migrations embedded — the binary is misbuilt")
	}
	return out, nil
}

// Migrate applies every embedded migration that has not been applied yet.
//
// Up-only by design. Each migration runs inside its own transaction together
// with the row recording it, so a failure leaves the database at a clean
// earlier version rather than half-migrated.
//
// A migration whose file has changed since it was applied is a hard error, not
// a warning: silently diverging schemas between a developer's machine and
// production is the failure this checksum exists to prevent.
func (db *DB) Migrate(ctx context.Context) error {
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}

	conn, err := db.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquiring connection for migration: %w", err)
	}
	defer conn.Release()

	// Serialise migrations across processes. Two containers starting at once is
	// the normal case on a rolling deploy, not an exotic one.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		return fmt.Errorf("taking migration lock: %w", err)
	}
	defer func() {
		// Best effort: if this fails the session is broken and the lock is
		// released when the connection closes anyway.
		_, _ = conn.Exec(context.WithoutCancel(ctx),
			`SELECT pg_advisory_unlock($1)`, advisoryLockKey)
	}()

	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
		    version    TEXT PRIMARY KEY,
		    checksum   BYTEA NOT NULL,
		    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`); err != nil {
		return fmt.Errorf("creating schema_migrations: %w", err)
	}

	applied := map[string][]byte{}
	rows, err := conn.Query(ctx, `SELECT version, checksum FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("reading applied migrations: %w", err)
	}
	for rows.Next() {
		var v string
		var sum []byte
		if err := rows.Scan(&v, &sum); err != nil {
			rows.Close()
			return fmt.Errorf("scanning applied migration: %w", err)
		}
		applied[v] = sum
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading applied migrations: %w", err)
	}

	for _, m := range migrations {
		if prev, ok := applied[m.version]; ok {
			if string(prev) != string(m.sum[:]) {
				return fmt.Errorf(
					"migration %s was modified after it was applied "+
						"(recorded %x, file is %x); write a new migration instead of editing this one",
					m.version, prev[:8], m.sum[:8])
			}
			continue
		}

		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, m.body); err != nil {
				return fmt.Errorf("applying %s: %w", m.version, err)
			}
			_, err := tx.Exec(ctx,
				`INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)`,
				m.version, m.sum[:])
			if err != nil {
				return fmt.Errorf("recording %s: %w", m.version, err)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
