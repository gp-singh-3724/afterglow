// Package store is the Postgres access layer.
//
// There is one implementation of everything here and there will never be a
// second, so there are no repository interfaces: a MessageRepository with one
// implementer is the speculative abstraction CLAUDE.md forbids. Tests run
// against a real Postgres, skipped when none is configured.
//
// pgx types never appear in an exported signature. The driver is pgx native
// rather than database/sql because the operation that matters is bulk-inserting
// a scroll-dump of a few hundred thousand rows, and CopyFrom into a temp table
// followed by INSERT ... SELECT ... ON CONFLICT DO NOTHING is the only shape
// that is both one round trip and idempotent.
package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DB is a handle on the database.
type DB struct {
	pool *pgxpool.Pool
}

var (
	// ErrNotFound is returned when a lookup matches no row.
	ErrNotFound = errors.New("store: not found")

	// ErrChannelCapReached means MAX_WATCHED_CHANNELS would be exceeded. The cap
	// is checked before a channel can be created, so ingestion for an
	// over-cap channel never starts.
	ErrChannelCapReached = errors.New("store: watched-channel cap reached")

	// ErrRecapBudgetExhausted means MAX_RECAPS_PER_DAY has been reached. It is
	// returned before any model call is made.
	ErrRecapBudgetExhausted = errors.New("store: daily recap budget exhausted")

	// ErrProvenanceMismatch means a quote no longer matches the message it
	// claims to quote. Nothing is stored or rendered when this is returned.
	ErrProvenanceMismatch = errors.New("store: quote does not match its source message")

	// ErrSessionNotOpen means an operation that is only legal on an open
	// session was attempted on a closed one.
	ErrSessionNotOpen = errors.New("store: session is not open")

	// ErrQuoteYanked means a regenerated recap tried to quote a message that
	// had already been yanked from it. A yank is a removal someone asked for,
	// so it survives regeneration rather than being overwritten by it.
	ErrQuoteYanked = errors.New("store: message was yanked from this recap")
)

// Open connects to Postgres and verifies the connection.
func Open(ctx context.Context, dsn string) (*DB, error) {
	return openWithSchema(ctx, dsn, "")
}

// openWithSchema is Open with an optional search_path pinned on every pooled
// connection. Tests use it to give each test its own schema; production passes
// an empty schema and gets the database default.
//
// The search_path has to be set in the pool config rather than with a SET
// afterwards: a pool opens connections lazily, so a SET on one connection
// leaves every later one pointing somewhere else.
func openWithSchema(ctx context.Context, dsn, schema string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("store: parsing dsn: %w", err)
	}
	if schema != "" {
		cfg.ConnConfig.RuntimeParams["search_path"] = schema
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("store: connecting: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: pinging: %w", err)
	}
	return &DB{pool: pool}, nil
}

// Close releases the pool.
func (db *DB) Close() { db.pool.Close() }

// Ping verifies the database is reachable.
func (db *DB) Ping(ctx context.Context) error { return db.pool.Ping(ctx) }
