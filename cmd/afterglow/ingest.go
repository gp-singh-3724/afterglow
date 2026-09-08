package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/ingest/bmiss"
	"github.com/gurpreetsingh/afterglow/internal/store"
)

// ingestDir reads every *.jsonl capture file in a directory, oldest name first.
//
// Only *.jsonl, never *.jsonl.partial: capture/host/CONTRACT.md says a leftover
// .partial means the capture died mid-write, and those are ingested only
// deliberately. Files are independent, so one bad file is logged and skipped
// rather than aborting the rest — but the command still exits non-zero, because
// a systematic capture regression must not look like a clean run.
func ingestDir(ctx context.Context, db *store.DB, cfg config, log *slog.Logger, dir string) error {
	names, err := captureFiles(dir)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("no *.jsonl capture files in %s", dir)
	}

	failed := 0
	for _, path := range names {
		if _, err := ingestFile(ctx, db, cfg, log, path); err != nil {
			failed++
			log.Error("ingesting capture file failed", "file", path, "err", err)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d capture files failed", failed, len(names))
	}
	return nil
}

func captureFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading capture directory: %w", err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".jsonl" {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// ingestFile parses one capture file and stores what it holds, returning the
// session the file belongs to.
//
// Re-ingesting a file is free and changes nothing: the file hash is looked up
// first, and below that the store's dedupe key makes the insert a no-op anyway.
// Both layers exist because the first is an optimisation and the second is the
// guarantee.
func ingestFile(ctx context.Context, db *store.DB, cfg config, log *slog.Logger, path string) (store.Session, error) {
	startedAt := time.Now()

	raw, err := os.ReadFile(path)
	if err != nil {
		return store.Session{}, fmt.Errorf("reading %s: %w", path, err)
	}
	sum := sha256.Sum256(raw)

	if prior, err := db.FindIngestRun(ctx, sum[:]); err == nil {
		// A capture file is renamed into place and never rewritten, so the same
		// hash is the same bytes and re-parsing it would fail exactly the same
		// way. A file that was refused once stays refused, and it is reported
		// again rather than passed over quietly.
		if prior.Status == "failed" {
			return store.Session{}, fmt.Errorf("%s was already refused by ingest run %d: %s",
				filepath.Base(path), prior.ID, prior.Error)
		}
		log.Info("capture file already ingested, skipping",
			"file", filepath.Base(path), "ingest_run", prior.ID, "status", prior.Status)
		return db.SessionByID(ctx, prior.SessionID)
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.Session{}, fmt.Errorf("looking up %s: %w", path, err)
	}

	run, parseErr := bmiss.Parse(strings.NewReader(string(raw)))

	// A file that failed at its header has no channel and no session, so the
	// run is recorded with neither rather than guessed at.
	rejects, err := auditJSON(run.Rejects)
	if err != nil {
		return store.Session{}, fmt.Errorf("recording rejects for %s: %w", path, err)
	}
	notes, err := auditJSON(run.Notes)
	if err != nil {
		return store.Session{}, fmt.Errorf("recording notes for %s: %w", path, err)
	}

	record := store.IngestRun{
		Source:        run.Header.CaptureTool,
		RunID:         run.Header.RunID,
		FileName:      filepath.Base(path),
		FileSHA256:    sum[:],
		CaptureTool:   run.Header.CaptureTool,
		ToolVersion:   run.Header.ToolVersion,
		ProfileID:     run.Header.ProfileID,
		AppVersion:    run.Header.App.VersionName,
		SchemaVersion: run.Header.V,
		LinesTotal:    run.LinesRead,
		Rejected:      len(run.Rejects),
		Rejects:       rejects,
		Notes:         notes,
		StartedAt:     startedAt,
	}
	if record.Source == "" {
		record.Source = "bmiss"
	}

	if parseErr != nil {
		record.Status = "failed"
		record.Error = parseErr.Error()
		record.FinishedAt = time.Now()
		if err := db.RecordIngestRun(ctx, record); err != nil {
			return store.Session{}, errors.Join(parseErr, err)
		}
		return store.Session{}, parseErr
	}

	channel, err := db.EnsureChannel(ctx, store.Channel{
		Platform:          "bmiss",
		PlatformChannelID: run.Header.TargetHandle,
		DisplayName:       run.Header.TargetHandle,
		Slug:              run.Header.TargetHandle,
		Timezone:          run.Header.DeviceTZ,
		Watched:           true,
	}, cfg.MaxWatchedChannels)
	if err != nil {
		return store.Session{}, err
	}

	session, _, err := db.ResolveSession(ctx, channel.ID, run.Header.SessionID, run.Header.At)
	if err != nil {
		return store.Session{}, err
	}

	res, err := db.InsertMessages(ctx, session, run.Messages)
	if err != nil {
		return store.Session{}, err
	}

	// A crashed run is left open for the idle sweeper. That is the whole reason
	// the sweeper exists: a lost emulator must still produce a recap.
	if run.End != nil {
		if err := db.CloseSession(ctx, session.ID, run.End.At, "run_end_record"); err != nil &&
			!errors.Is(err, store.ErrSessionNotOpen) {
			return store.Session{}, err
		}
	}

	record.ChannelID = channel.ID
	record.SessionID = session.ID
	record.Inserted = res.Inserted
	record.Duplicates = res.Duplicates
	record.Status = "ok"
	if len(run.Rejects) > 0 {
		record.Status = "partial"
	}
	record.FinishedAt = time.Now()
	if err := db.RecordIngestRun(ctx, record); err != nil {
		return store.Session{}, err
	}

	log.Info("capture file ingested",
		"file", filepath.Base(path), "channel", channel.Slug, "session", session.ID,
		"inserted", res.Inserted, "duplicates", res.Duplicates,
		"rejected", len(run.Rejects), "crashed", run.Crashed())
	return db.SessionByID(ctx, session.ID)
}

// auditJSON encodes one of the two audit columns on ingest_runs. A nil slice
// becomes an empty array rather than JSON null, which is what the column's
// default shape is; an encoding failure is returned rather than swallowed,
// because the rejects list is how a capture regression is diagnosed and losing
// it quietly is the silent failure the project forbids.
func auditJSON(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if string(b) == "null" {
		return json.RawMessage("[]"), nil
	}
	return b, nil
}
