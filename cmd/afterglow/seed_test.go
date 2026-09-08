package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const testdataDir = "../../testdata"

// TestPriorSessionIDsCannotCollideWithTheTarget.
//
// A seeded prior stream that reused the target's session id would be stitched
// into it by ResolveSession, and the recap would be generated over two
// unrelated corpora merged into one night.
func TestPriorSessionIDsCannotCollideWithTheTarget(t *testing.T) {
	target := "bmiss:room_88214:2026-09-06"
	day := time.Date(2026, 8, 30, 0, 0, 0, 0, time.UTC)

	got := priorSessionID(target, day)
	if got != "bmiss:room_88214:2026-08-30" {
		t.Fatalf("priorSessionID = %q", got)
	}
	if got == target {
		t.Fatal("a seeded session took the target's identity")
	}
}

// TestDemoCorpusIsTheFilesTheRecordedResponsesWereRecordedAgainst.
//
// The demo is only reproducible because these two files go together: the
// capture and the attendance history behind its handles. This fails loudly if
// either moves.
func TestDemoCorpusIsTheFilesTheRecordedResponsesWereRecordedAgainst(t *testing.T) {
	for _, name := range []string{demoCaptureFile, demoHistoryFile} {
		if _, err := os.Stat(filepath.Join(testdataDir, name)); err != nil {
			t.Errorf("demo corpus file missing: %v", err)
		}
	}
	for _, dir := range []string{"llm", "hostile"} {
		if _, err := os.Stat(filepath.Join(testdataDir, dir)); err != nil {
			t.Errorf("recorded responses missing: %v", err)
		}
	}

	raw, err := os.ReadFile(filepath.Join(testdataDir, demoHistoryFile))
	if err != nil {
		t.Fatal(err)
	}
	var hist demoHistory
	if err := json.Unmarshal(raw, &hist); err != nil {
		t.Fatal(err)
	}
	if hist.TargetOrdinal < 2 {
		t.Fatalf("target_ordinal is %d; the demo needs prior streams to have any relationship signal at all", hist.TargetOrdinal)
	}
	if len(hist.Attendance) == 0 {
		t.Fatal("the demo history names nobody")
	}
	if _, err := time.Parse("2006-01-02", hist.FirstSessionDate); err != nil {
		t.Fatalf("first_session_date: %v", err)
	}
}
