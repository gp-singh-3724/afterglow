package main

import (
	"strings"
	"testing"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/recap"
	"github.com/gurpreetsingh/afterglow/internal/store"
)

// TestSelectionSourceIsDecidedByTheAPIKeyAlone.
//
// This is the one thing a person must never be unsure about: whether a recap
// came from a live model or from a recorded fixture. There is exactly one
// switch, it is the presence of a key, and the answer it gives is carried in
// Source so it can be logged.
func TestSelectionSourceIsDecidedByTheAPIKeyAlone(t *testing.T) {
	offline, err := chooseSelection(config{TestdataDir: "testdata"})
	if err != nil {
		t.Fatal(err)
	}
	if offline.Live {
		t.Error("no API key is set and the live model was selected anyway")
	}
	if !strings.Contains(offline.Source, "fixture") {
		t.Errorf("offline source reads %q, which does not say it is a fixture", offline.Source)
	}
	if offline.Selector == nil || offline.Hostile == nil {
		t.Fatal("the offline selection is missing a caller")
	}

	live, err := chooseSelection(config{TestdataDir: "testdata", AnthropicAPIKey: "sk-not-a-real-key"})
	if err != nil {
		t.Fatal(err)
	}
	if !live.Live {
		t.Error("an API key is set and the fixture selector was chosen anyway")
	}
	if !strings.Contains(live.Source, recap.SelectionModel) {
		t.Errorf("live source reads %q, which does not name the model", live.Source)
	}
}

// TestRecapPathHasOneSpellingPerPage. The URL parser in internal/web accepts
// "2026-09-08" and "2026-09-08-2" and nothing else, so the printer must emit
// exactly those two shapes.
func TestRecapPathHasOneSpellingPerPage(t *testing.T) {
	ch := store.Channel{Platform: "bmiss", Slug: "anaya"}
	day := time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)

	if got := recapPath(ch, store.Recap{LocalDate: day, Ordinal: 1}); got != "/r/bmiss/anaya/2026-09-08" {
		t.Errorf("first recap of the day is at %q", got)
	}
	if got := recapPath(ch, store.Recap{LocalDate: day, Ordinal: 2}); got != "/r/bmiss/anaya/2026-09-08-2" {
		t.Errorf("second recap of the day is at %q", got)
	}
}
