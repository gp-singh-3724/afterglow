package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// IngestRun is one capture file's trip through the reader, mirroring the
// ingest_runs table.
//
// It is capture health as much as an audit trail: a jump in Rejected, or
// LocatorLevel drifting in the notes, is the Bmiss app announcing an update
// before the data goes bad.
//
// ChannelID and SessionID are zero when the file could not be tied to either —
// a file rejected at its header has no session.
type IngestRun struct {
	ID        int64
	ChannelID int64
	SessionID int64

	Source        string
	RunID         string
	FileName      string
	FileSHA256    []byte
	CaptureTool   string
	ToolVersion   string
	ProfileID     string
	AppVersion    string
	SchemaVersion int

	LinesTotal int
	Inserted   int
	Duplicates int
	Rejected   int
	Rejects    json.RawMessage
	Notes      json.RawMessage

	Status     string
	Error      string
	StartedAt  time.Time
	FinishedAt time.Time
}

const ingestRunColumns = `
	id, coalesce(channel_id, 0), coalesce(session_id, 0), source, coalesce(run_id, ''),
	file_name, file_sha256, coalesce(capture_tool, ''), coalesce(tool_version, ''),
	coalesce(profile_id, ''), coalesce(app_version, ''), coalesce(schema_version, 0),
	lines_total, inserted, duplicates, rejected, rejects, notes,
	status, coalesce(error, ''), started_at, finished_at`

func scanIngestRun(s scanner) (IngestRun, error) {
	var r IngestRun
	var rejects, notes []byte
	err := s.Scan(&r.ID, &r.ChannelID, &r.SessionID, &r.Source, &r.RunID, &r.FileName,
		&r.FileSHA256, &r.CaptureTool, &r.ToolVersion, &r.ProfileID, &r.AppVersion,
		&r.SchemaVersion, &r.LinesTotal, &r.Inserted, &r.Duplicates, &r.Rejected,
		&rejects, &notes, &r.Status, &r.Error, &r.StartedAt, &r.FinishedAt)
	if err != nil {
		return IngestRun{}, err
	}
	r.Rejects = json.RawMessage(rejects)
	r.Notes = json.RawMessage(notes)
	return r, nil
}

// FindIngestRun looks a run up by the hash of the file it read, which is what
// makes re-running the ingest directory free.
func (db *DB) FindIngestRun(ctx context.Context, fileSHA256 []byte) (IngestRun, error) {
	r, err := scanIngestRun(db.pool.QueryRow(ctx,
		`SELECT `+ingestRunColumns+` FROM ingest_runs WHERE file_sha256 = $1`, fileSHA256))
	if errors.Is(err, pgx.ErrNoRows) {
		return IngestRun{}, ErrNotFound
	}
	if err != nil {
		return IngestRun{}, fmt.Errorf("looking up ingest run %x: %w", fileSHA256, err)
	}
	return r, nil
}

// RecordIngestRun stores the outcome of reading one capture file.
//
// Recording the same file twice is a no-op. Capture files are renamed into
// place and never rewritten, so the same hash is the same file and the first
// record of it is the true one.
func (db *DB) RecordIngestRun(ctx context.Context, r IngestRun) error {
	if len(r.FileSHA256) == 0 {
		return fmt.Errorf("store: an ingest run needs the hash of the file it read")
	}
	_, err := db.pool.Exec(ctx, `
		INSERT INTO ingest_runs (
			channel_id, session_id, source, run_id, file_name, file_sha256,
			capture_tool, tool_version, profile_id, app_version, schema_version,
			lines_total, inserted, duplicates, rejected, rejects, notes,
			status, error, started_at, finished_at)
		VALUES (
			NULLIF($1, 0)::bigint, NULLIF($2, 0)::bigint, $3, NULLIF($4, ''), $5, $6,
			NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, ''), NULLIF($10, ''), NULLIF($11, 0),
			$12, $13, $14, $15,
			coalesce(NULLIF($16, '')::jsonb, '[]'::jsonb),
			coalesce(NULLIF($17, '')::jsonb, '[]'::jsonb),
			$18, NULLIF($19, ''), $20, $21)
		ON CONFLICT (file_sha256) DO NOTHING`,
		r.ChannelID, r.SessionID, r.Source, r.RunID, r.FileName, r.FileSHA256,
		r.CaptureTool, r.ToolVersion, r.ProfileID, r.AppVersion, r.SchemaVersion,
		r.LinesTotal, r.Inserted, r.Duplicates, r.Rejected,
		string(r.Rejects), string(r.Notes),
		r.Status, r.Error, r.StartedAt, r.FinishedAt)
	if err != nil {
		return fmt.Errorf("recording ingest run for %s: %w", r.FileName, err)
	}
	return nil
}
