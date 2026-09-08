package store

import (
	"context"
	"strings"
	"testing"
)

func TestMigrateCreatesEverySchemaObject(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	wantTables := []string{
		"schema_migrations",
		"channels", "sessions", "messages", "author_sessions",
		"optouts", "recaps", "recap_quotes", "ingest_runs",
	}
	for _, name := range wantTables {
		var exists bool
		err := db.pool.QueryRow(ctx,
			`SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists)
		if err != nil {
			t.Fatalf("checking %s: %v", name, err)
		}
		if !exists {
			t.Errorf("table %s was not created", name)
		}
	}
}

// TestMigrateIsIdempotent is the assertion that makes it safe to run migrations
// at boot on every container start.
func TestMigrateIsIdempotent(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("second migrate must be a no-op, got: %v", err)
	}

	embedded, err := loadMigrations()
	if err != nil {
		t.Fatalf("loading migrations: %v", err)
	}
	var applied int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatalf("counting migrations: %v", err)
	}
	if applied != len(embedded) {
		t.Errorf("%d migrations recorded after running twice, want %d", applied, len(embedded))
	}
}

// TestMigrateRefusesEditedMigration pins the checksum guard. Editing an applied
// migration is how a developer's schema silently diverges from production.
func TestMigrateRefusesEditedMigration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// Simulate the file having changed since it was applied.
	if _, err := db.pool.Exec(ctx,
		`UPDATE schema_migrations SET checksum = $1`, []byte("not the real checksum")); err != nil {
		t.Fatalf("tampering with checksum: %v", err)
	}

	err := db.Migrate(ctx)
	if err == nil {
		t.Fatal("a migration edited after application must be refused")
	}
	if !strings.Contains(err.Error(), "was modified after it was applied") {
		t.Errorf("error should explain the problem, got: %v", err)
	}
}
