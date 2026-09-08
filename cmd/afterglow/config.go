package main

import (
	"fmt"
	"strconv"

	"github.com/gurpreetsingh/afterglow/internal/recap"
)

// config is the whole deployment's settings, read from the environment once at
// boot. The two caps are the ones CLAUDE.md calls "enforced in code, not in
// discipline", so they are read here and then handed to the code that enforces
// them rather than being consulted ad hoc.
type config struct {
	DatabaseURL string
	Port        string

	MaxWatchedChannels int
	MaxRecapsPerDay    int
	MinAuthorMessages  int

	// TestdataDir is where the recorded model responses live. It is a
	// directory rather than a build tag because the offline path is the normal
	// path in this repository: there is no API key here.
	TestdataDir string

	// AnthropicAPIKey being non-empty is the ONLY thing that selects the live
	// model. Whichever it is gets logged at startup: nobody may be left unsure
	// whether a recap came from a model or from a fixture.
	AnthropicAPIKey string

	// AdminToken gates the approve and yank routes. Empty means they are not
	// served at all: approve is the one thing that publishes a page, and a
	// deployment that has not chosen a credential has not chosen to expose it.
	AdminToken string
}

// loadConfig reads the environment. getenv is a parameter so this is testable
// without mutating the process environment.
func loadConfig(getenv func(string) string) (config, error) {
	limits := recap.DefaultLimits()
	cfg := config{
		DatabaseURL:        getenv("DATABASE_URL"),
		Port:               orDefault(getenv("PORT"), "8080"),
		MaxWatchedChannels: limits.MaxWatchedChannels,
		MaxRecapsPerDay:    limits.MaxRecapsPerDay,
		MinAuthorMessages:  limits.MinAuthorMessages,
		TestdataDir:        orDefault(getenv("AFTERGLOW_TESTDATA_DIR"), "testdata"),
		AnthropicAPIKey:    getenv("ANTHROPIC_API_KEY"),
		AdminToken:         getenv("AFTERGLOW_ADMIN_TOKEN"),
	}

	if cfg.DatabaseURL == "" {
		return config{}, fmt.Errorf("DATABASE_URL is not set")
	}

	var err error
	if cfg.MaxWatchedChannels, err = positiveInt(getenv, "MAX_WATCHED_CHANNELS", cfg.MaxWatchedChannels); err != nil {
		return config{}, err
	}
	if cfg.MaxRecapsPerDay, err = positiveInt(getenv, "MAX_RECAPS_PER_DAY", cfg.MaxRecapsPerDay); err != nil {
		return config{}, err
	}
	if cfg.MinAuthorMessages, err = positiveInt(getenv, "MIN_AUTHOR_MESSAGES", cfg.MinAuthorMessages); err != nil {
		return config{}, err
	}
	return cfg, nil
}

// limits turns the config into the caps the recap pipeline checks before it
// spends anything.
func (c config) limits() recap.Limits {
	return recap.Limits{
		MaxWatchedChannels: c.MaxWatchedChannels,
		MaxRecapsPerDay:    c.MaxRecapsPerDay,
		MinAuthorMessages:  c.MinAuthorMessages,
	}
}

// positiveInt refuses a malformed or non-positive cap rather than falling back
// to the default. A typo in MAX_RECAPS_PER_DAY must not silently restore a
// bigger budget than the operator asked for.
func positiveInt(getenv func(string) string, name string, fallback int) (int, error) {
	raw := getenv(name)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s=%q is not a number", name, raw)
	}
	if n <= 0 {
		return 0, fmt.Errorf("%s=%d must be positive", name, n)
	}
	return n, nil
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
