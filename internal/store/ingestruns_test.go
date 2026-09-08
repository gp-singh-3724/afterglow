package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// TestIngestRunRecordsCaptureHealth also pins the property the unique index
// exists for: re-running the ingest directory is free.
func TestIngestRunRecordsCaptureHealth(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	ch := seedChannel(t, db, "anaya")

	session, res := ingestFixture(t, db, ch, "session-05-crash-no-end")
	run := loadFixtureRun(t, "session-05-crash-no-end")
	if !run.Crashed() {
		t.Fatal("fixture drifted: session-05 is supposed to have no run_end")
	}

	rejects, err := json.Marshal(run.Rejects)
	if err != nil {
		t.Fatalf("encoding rejects: %v", err)
	}
	sum := sha256.Sum256([]byte("session-05-crash-no-end"))

	record := IngestRun{
		ChannelID:     ch.ID,
		SessionID:     session.ID,
		Source:        "bmiss",
		RunID:         run.Header.RunID,
		FileName:      "run-" + run.Header.RunID + ".jsonl",
		FileSHA256:    sum[:],
		CaptureTool:   run.Header.CaptureTool,
		ToolVersion:   run.Header.ToolVersion,
		ProfileID:     run.Header.ProfileID,
		AppVersion:    run.Header.App.VersionName,
		SchemaVersion: run.Header.V,
		LinesTotal:    run.LinesRead,
		Inserted:      res.Inserted,
		Duplicates:    res.Duplicates,
		Rejected:      len(run.Rejects),
		Rejects:       rejects,
		Status:        "partial",
		StartedAt:     run.Header.At,
		FinishedAt:    run.Header.At.Add(time.Hour),
	}

	if _, err := db.FindIngestRun(ctx, sum[:]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unrecorded file was found (%v), want ErrNotFound", err)
	}
	if err := db.RecordIngestRun(ctx, record); err != nil {
		t.Fatalf("recording ingest run: %v", err)
	}

	got, err := db.FindIngestRun(ctx, sum[:])
	if err != nil {
		t.Fatalf("finding ingest run: %v", err)
	}
	if got.RunID != record.RunID || got.SessionID != session.ID || got.Status != "partial" {
		t.Errorf("got %+v, want the run recorded above", got)
	}
	if got.Inserted != res.Inserted || got.Rejected != len(run.Rejects) {
		t.Errorf("counts round-tripped as %d inserted / %d rejected, want %d / %d",
			got.Inserted, got.Rejected, res.Inserted, len(run.Rejects))
	}
	if len(got.Rejects) == 0 || string(got.Rejects) == "[]" {
		t.Errorf("the torn final line was not recorded: %s", got.Rejects)
	}

	// A capture file is renamed into place and never rewritten, so the same
	// hash is the same file and recording it again changes nothing.
	if err := db.RecordIngestRun(ctx, record); err != nil {
		t.Fatalf("re-recording the same file: %v", err)
	}
	var runs int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM ingest_runs`).Scan(&runs); err != nil {
		t.Fatalf("counting runs: %v", err)
	}
	if runs != 1 {
		t.Errorf("%d ingest runs recorded, want 1", runs)
	}

	if err := db.RecordIngestRun(ctx, IngestRun{Source: "bmiss", Status: "ok"}); err == nil {
		t.Error("a run with no file hash was accepted")
	}
}
