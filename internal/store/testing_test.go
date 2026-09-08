package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// testDB gives the test its own Postgres schema, so tests can run against one
// database without colliding and leave nothing behind.
//
// Skipped when AFTERGLOW_TEST_DATABASE_URL is unset. Every pure-logic test in
// this project runs without a database; only the store layer needs one, and
// `go test ./...` must stay green on a machine that has none.
func testDB(t *testing.T) *DB {
	t.Helper()

	dsn := os.Getenv("AFTERGLOW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set AFTERGLOW_TEST_DATABASE_URL to run store tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	schema := testSchemaName(t)

	// Create the schema on a throwaway connection, because the real pool has to
	// be opened with search_path already pointing at it.
	admin, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("opening test database: %v", err)
	}
	if _, err := admin.pool.Exec(ctx, `CREATE SCHEMA `+quoteIdent(schema)); err != nil {
		admin.Close()
		t.Fatalf("creating test schema %s: %v", schema, err)
	}
	admin.Close()

	db, err := openWithSchema(ctx, dsn, schema)
	if err != nil {
		t.Fatalf("opening pool on schema %s: %v", schema, err)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		db.Close()

		cleanup, err := Open(ctx, dsn)
		if err != nil {
			t.Logf("could not reopen to drop schema %s: %v", schema, err)
			return
		}
		defer cleanup.Close()
		if _, err := cleanup.pool.Exec(ctx, `DROP SCHEMA IF EXISTS `+quoteIdent(schema)+` CASCADE`); err != nil {
			t.Logf("dropping schema %s: %v", schema, err)
		}
	})

	return db
}

// testSchemaName derives a Postgres-legal, collision-resistant schema name from
// the test name. Postgres truncates identifiers at 63 bytes, so the unique
// suffix goes first in the budget and the readable part is what gets trimmed.
func testSchemaName(t *testing.T) string {
	t.Helper()

	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 32
		default:
			return '_'
		}
	}, t.Name())

	suffix := fmt.Sprintf("_%d", time.Now().UnixNano()%1_000_000_000)
	const maxIdent = 63
	if len(safe)+len(suffix) > maxIdent {
		safe = safe[:maxIdent-len(suffix)]
	}
	return safe + suffix
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
