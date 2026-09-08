package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
	"github.com/gurpreetsingh/afterglow/internal/ingest/bmiss"
	"github.com/gurpreetsingh/afterglow/internal/store"
)

// The demo corpus, and why it is these two files and not the others.
//
// testdata/bmiss/runs/ holds twelve single-decision fixtures, each far below the
// prefilter's floor of 60 candidates from 3 handles, so none of them can drive a
// recap. testdata/bmiss/history/ holds fifty streams of deliberately filler
// text whose only interesting property is the shape of attendance, and its
// stream 50 carries the SAME session_id as the recap fixture below — ingesting
// both would merge two unrelated corpora into one session and the recorded
// model response would miss.
//
// So the demo seeds exactly the pair that were built to go together: one
// full-length capture and the attendance history behind its handles.
const (
	demoCaptureFile = "llm/session-recap.jsonl"
	demoHistoryFile = "llm/history.json"
)

// demoHistory is testdata/llm/history.json: which of the channel's earlier
// streams each handle turned up to.
type demoHistory struct {
	TargetOrdinal    int              `json:"target_ordinal"`
	FirstSessionDate string           `json:"first_session_date"`
	Attendance       map[string][]int `json:"attendance"`
}

// seedDemo loads the demo corpus and returns the channel and the session to
// recap. Running it twice inserts nothing the second time.
func seedDemo(ctx context.Context, db *store.DB, cfg config, log *slog.Logger) (store.Channel, store.Session, error) {
	capturePath := filepath.Join(cfg.TestdataDir, demoCaptureFile)
	historyPath := filepath.Join(cfg.TestdataDir, demoHistoryFile)

	header, err := readCaptureHeader(capturePath)
	if err != nil {
		return store.Channel{}, store.Session{}, err
	}

	var hist demoHistory
	raw, err := os.ReadFile(historyPath)
	if err != nil {
		return store.Channel{}, store.Session{}, fmt.Errorf("reading %s: %w", historyPath, err)
	}
	if err := json.Unmarshal(raw, &hist); err != nil {
		return store.Channel{}, store.Session{}, fmt.Errorf("parsing %s: %w", historyPath, err)
	}
	firstDate, err := time.ParseInLocation("2006-01-02", hist.FirstSessionDate, time.UTC)
	if err != nil {
		return store.Channel{}, store.Session{}, fmt.Errorf("%s first_session_date: %w", historyPath, err)
	}

	channel, err := db.EnsureChannel(ctx, store.Channel{
		Platform:          "bmiss",
		PlatformChannelID: header.TargetHandle,
		DisplayName:       header.TargetHandle,
		Slug:              header.TargetHandle,
		Timezone:          header.DeviceTZ,
		Watched:           true,
	}, cfg.MaxWatchedChannels)
	if err != nil {
		return store.Channel{}, store.Session{}, err
	}

	if err := seedPriorSessions(ctx, db, log, channel, header.SessionID, hist, firstDate); err != nil {
		return store.Channel{}, store.Session{}, err
	}

	session, err := ingestFile(ctx, db, cfg, log, capturePath)
	if err != nil {
		return store.Channel{}, store.Session{}, err
	}

	log.Info("demo corpus seeded",
		"channel", channel.Slug, "prior_sessions", hist.TargetOrdinal-1,
		"target_session", session.ID, "messages", session.MessageCount)
	return channel, session, nil
}

// seedPriorSessions writes the attendance behind the demo session.
//
// The rows written are JOIN rows: a handle, a timestamp, and nothing else. Not
// one word of chat text is invented here, because inventing chat text is the
// one thing this project must never do — even in a seeder, even for a demo.
// Join rows are what Bmiss actually gives us for a viewer who turns up, they
// are what the presence table is built from, and Message.Quotable() refuses
// every one of them, so nothing seeded here can ever reach a page.
func seedPriorSessions(ctx context.Context, db *store.DB, log *slog.Logger, channel store.Channel, targetSessionID string, hist demoHistory, firstDate time.Time) error {
	attendees := make(map[int][]string, hist.TargetOrdinal)
	for handle, ordinals := range hist.Attendance {
		for _, n := range ordinals {
			if n < hist.TargetOrdinal {
				attendees[n] = append(attendees[n], handle)
			}
		}
	}

	seeded := 0
	for n := 1; n < hist.TargetOrdinal; n++ {
		date := firstDate.AddDate(0, 0, 7*(n-1))
		startedAt := time.Date(date.Year(), date.Month(), date.Day(), 19, 0, 0, 0, time.UTC)
		sourceID := priorSessionID(targetSessionID, date)

		session, _, err := db.ResolveSession(ctx, channel.ID, sourceID, startedAt)
		if err != nil {
			return fmt.Errorf("opening seeded session %d: %w", n, err)
		}

		handles := attendees[n]
		sort.Strings(handles)
		msgs := make([]ingest.Message, 0, len(handles))
		for i, handle := range handles {
			msgs = append(msgs, ingest.Message{
				Platform:         ingest.PlatformBmiss,
				ChannelKey:       channel.PlatformChannelID,
				AuthorHandle:     handle,
				AuthorKey:        ingest.AuthorKey(handle),
				HandleConfidence: ingest.HandleExact,
				Kind:             ingest.KindJoin,
				TextSource:       ingest.TextFromNode,
				SentAt:           startedAt,
				CapturedAt:       startedAt,
				CaptureOrdinal:   1,
				Seq:              i + 1,
			})
		}
		if _, err := db.InsertMessages(ctx, session, msgs); err != nil {
			return fmt.Errorf("seeding session %d: %w", n, err)
		}

		// Closed so the session looks like every other finished stream. A
		// second seed finds it already closed, which is not an error.
		err = db.CloseSession(ctx, session.ID, startedAt.Add(2*time.Hour), "seed")
		if err != nil && !errors.Is(err, store.ErrSessionNotOpen) {
			return fmt.Errorf("closing seeded session %d: %w", n, err)
		}
		seeded++
	}

	log.Info("seeded prior attendance", "channel", channel.Slug, "sessions", seeded)
	return nil
}

// priorSessionID names a seeded prior stream inside the target's own room
// namespace, so a seeded session can never collide with the real one: the room
// part is shared and the date part is not.
func priorSessionID(targetSessionID string, date time.Time) string {
	room := targetSessionID
	if i := strings.LastIndex(room, ":"); i >= 0 {
		room = room[:i]
	}
	return room + ":" + date.Format("2006-01-02")
}

// readCaptureHeader reads a capture file's run_start line for the channel and
// session it belongs to, without parsing the whole file twice over.
func readCaptureHeader(path string) (bmiss.RunStart, error) {
	f, err := os.Open(path)
	if err != nil {
		return bmiss.RunStart{}, fmt.Errorf("opening %s: %w", path, err)
	}
	defer f.Close()

	run, err := bmiss.Parse(f)
	if err != nil {
		return bmiss.RunStart{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	return run.Header, nil
}
