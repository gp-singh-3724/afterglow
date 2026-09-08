package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/recap"
	"github.com/gurpreetsingh/afterglow/internal/store"
)

// selection is the pair of model calls a recap makes, plus the name of where
// they came from.
//
// Source is not decoration. A person reading the logs must never be left
// guessing whether a recap on a page came from a live model or from a recorded
// fixture, so it is logged at startup and again beside every generated recap.
type selection struct {
	Selector recap.Selector
	Hostile  recap.HostileReader
	Source   string
	Live     bool
}

// chooseSelection picks the live client when an API key is set and the recorded
// fixtures otherwise. The key is the only switch; there is no flag that can
// make a fixture run look live or the other way round.
func chooseSelection(cfg config) (selection, error) {
	if cfg.AnthropicAPIKey == "" {
		return selection{
			Selector: recap.NewFixtureSelector(filepath.Join(cfg.TestdataDir, "llm")),
			Hostile:  recap.NewFixtureHostileReader(filepath.Join(cfg.TestdataDir, "hostile")),
			Source:   "recorded fixtures in " + cfg.TestdataDir,
		}, nil
	}
	client, err := recap.NewClient(cfg.AnthropicAPIKey)
	if err != nil {
		return selection{}, fmt.Errorf("building the Anthropic client: %w", err)
	}
	return selection{
		Selector: client,
		Hostile:  client,
		Source:   "live Anthropic API, model " + recap.SelectionModel,
		Live:     true,
	}, nil
}

// logSelectionSource says, in one line, where this process's recaps will come
// from. It runs at startup for every subcommand that can generate one.
func logSelectionSource(log *slog.Logger, s selection) {
	log.Info("recap selection source",
		"live_model", s.Live, "source", s.Source, "model", recap.SelectionModel)
}

// generateRecap runs the pipeline for one session and optionally approves it.
//
// Approval is a separate, explicit step because recaps are created pending on
// purpose: a human reads one before it is reachable at its URL. The flag exists
// so the demo can produce a page without a second command, and it is logged
// whenever it is used.
func generateRecap(ctx context.Context, db *store.DB, cfg config, log *slog.Logger, sel selection, sessionID int64, approve bool) (store.Recap, error) {
	deps := recap.Deps{
		Store:    db,
		Selector: sel.Selector,
		Hostile:  sel.Hostile,
		Now:      time.Now,
		Limits:   cfg.limits(),
		Weights:  recap.DefaultWeights(),
		Config:   recap.DefaultConfig(),
		Model:    recap.SelectionModel,
	}

	recapID, err := recap.GenerateRecap(ctx, deps, sessionID)
	// Refusing to regenerate a published page is the pipeline working, not
	// failing: nothing is written, no cause is recorded, and the caller decides
	// what to do about it. Logging it at ERROR gave every ordinary re-run of the
	// demo a guaranteed false alarm.
	if errors.Is(err, recap.ErrRecapAlreadyPublished) {
		return store.Recap{}, err
	}
	if err != nil {
		// The pipeline has already recorded the cause on the recap row when it
		// had one. This is the log line that makes it a logged failure rather
		// than a half-rendered page.
		log.Error("recap generation failed",
			"session", sessionID, "recap", recapID, "live_model", sel.Live, "err", err)
		return store.Recap{}, err
	}

	// BeginRecap returns the existing reservation unchanged and spends no
	// budget for it, so it is also how the row is read back.
	r, err := db.BeginRecap(ctx, sessionID, time.Now(), cfg.MaxRecapsPerDay)
	if err != nil {
		return store.Recap{}, fmt.Errorf("reading back recap %d: %w", recapID, err)
	}

	log.Info("recap generated",
		"recap", r.ID, "session", sessionID, "state", r.State,
		"live_model", sel.Live, "source", sel.Source,
		"input_tokens", r.InputTokens, "output_tokens", r.OutputTokens)

	if approve {
		if err := db.ApproveRecap(ctx, r.ID); err != nil {
			return store.Recap{}, fmt.Errorf("approving recap %d: %w", r.ID, err)
		}
		log.Warn("recap approved without a human reading it, because --approve was passed",
			"recap", r.ID)
		r.State = "ready"
	}
	return r, nil
}

// recapPath is the URL a recap lives at. The ordinal is omitted for the first
// recap of a day so a page has exactly one address.
func recapPath(ch store.Channel, r store.Recap) string {
	date := r.LocalDate.Format("2006-01-02")
	if r.Ordinal > 1 {
		date = fmt.Sprintf("%s-%d", date, r.Ordinal)
	}
	return fmt.Sprintf("/r/%s/%s/%s", ch.Platform, ch.Slug, date)
}
