package main

import (
	"testing"

	"github.com/gurpreetsingh/afterglow/internal/recap"
)

func env(pairs map[string]string) func(string) string {
	return func(k string) string { return pairs[k] }
}

// TestConfigDefaultsAreTheDocumentedCaps.
//
// The two caps are the whole of "cost cap enforced in code, not in discipline".
// A default that drifts away from recap.DefaultLimits would mean the binary and
// the pipeline disagreed about what a bad week costs.
func TestConfigDefaultsAreTheDocumentedCaps(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres:///x"}))
	if err != nil {
		t.Fatal(err)
	}
	want := recap.DefaultLimits()
	if cfg.MaxWatchedChannels != want.MaxWatchedChannels {
		t.Errorf("MAX_WATCHED_CHANNELS defaults to %d, want %d", cfg.MaxWatchedChannels, want.MaxWatchedChannels)
	}
	if cfg.MaxRecapsPerDay != want.MaxRecapsPerDay {
		t.Errorf("MAX_RECAPS_PER_DAY defaults to %d, want %d", cfg.MaxRecapsPerDay, want.MaxRecapsPerDay)
	}
	if cfg.MinAuthorMessages != want.MinAuthorMessages {
		t.Errorf("MIN_AUTHOR_MESSAGES defaults to %d, want %d", cfg.MinAuthorMessages, want.MinAuthorMessages)
	}
	if cfg.Port != "8080" {
		t.Errorf("PORT defaults to %q", cfg.Port)
	}
	if cfg.TestdataDir != "testdata" {
		t.Errorf("AFTERGLOW_TESTDATA_DIR defaults to %q", cfg.TestdataDir)
	}
	if cfg.limits() != want {
		t.Errorf("limits() = %+v, want %+v", cfg.limits(), want)
	}
}

func TestConfigReadsOverrides(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"DATABASE_URL":         "postgres:///y",
		"PORT":                 "9999",
		"MAX_WATCHED_CHANNELS": "3",
		"MAX_RECAPS_PER_DAY":   "7",
		"MIN_AUTHOR_MESSAGES":  "1",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != "9999" || cfg.MaxWatchedChannels != 3 || cfg.MaxRecapsPerDay != 7 || cfg.MinAuthorMessages != 1 {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
}

// TestConfigRefusesABrokenCap.
//
// A typo in a cost cap must stop the process, never fall back to the bigger
// default. Falling back is how an operator who meant to tighten a budget ends
// up with the original one.
func TestConfigRefusesABrokenCap(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"no database":      {},
		"cap not a number": {"DATABASE_URL": "postgres:///z", "MAX_WATCHED_CHANNELS": "fifty"},
		"cap zero":         {"DATABASE_URL": "postgres:///z", "MAX_RECAPS_PER_DAY": "0"},
		"cap negative":     {"DATABASE_URL": "postgres:///z", "MIN_AUTHOR_MESSAGES": "-1"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadConfig(env(vars)); err == nil {
				t.Fatal("loaded a config that should have been refused")
			}
		})
	}
}

func TestSplitCommandDefaultsToServe(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		command string
		rest    int
	}{
		{nil, "serve", 0},
		{[]string{"-x"}, "serve", 1},
		{[]string{"serve"}, "serve", 0},
		{[]string{"recap", "--session", "4"}, "recap", 2},
		{[]string{"demo"}, "demo", 0},
	} {
		got, rest := splitCommand(tc.args)
		if got != tc.command || len(rest) != tc.rest {
			t.Errorf("splitCommand(%q) = %q, %d args; want %q, %d", tc.args, got, len(rest), tc.command, tc.rest)
		}
	}
}
