package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// migratedDB is testDB with the schema applied, which every test below needs.
func migratedDB(t *testing.T) *DB {
	t.Helper()
	db := testDB(t)
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

// seedChannel creates one watched channel with room under the cap.
func seedChannel(t *testing.T, db *DB, slug string) Channel {
	t.Helper()
	c, err := db.EnsureChannel(context.Background(), Channel{
		Platform:          "bmiss",
		PlatformChannelID: "room_" + slug,
		DisplayName:       slug,
		Slug:              slug,
		Timezone:          "Asia/Kolkata",
		Watched:           true,
		SessionGap:        45 * time.Minute,
	}, 50)
	if err != nil {
		t.Fatalf("seeding channel %s: %v", slug, err)
	}
	return c
}

// TestChannelCarriesItsPrefilterConfig. The column is the per-channel
// calibration hook, and it is only a hook if the read path returns it.
func TestChannelCarriesItsPrefilterConfig(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	ch := seedChannel(t, db, "anaya")
	if string(ch.PrefilterConfig) != "{}" {
		t.Errorf("a new channel has prefilter_config %q, want the empty document", ch.PrefilterConfig)
	}

	if _, err := db.pool.Exec(ctx,
		`UPDATE channels SET prefilter_config = $2::jsonb WHERE id = $1`,
		ch.ID, `{"extra_deny_terms":["clanker"]}`); err != nil {
		t.Fatalf("setting config: %v", err)
	}

	for name, read := range map[string]func() (Channel, error){
		"ChannelBySlug": func() (Channel, error) { return db.ChannelBySlug(ctx, "bmiss", "anaya") },
		"WatchedChannels": func() (Channel, error) {
			cs, err := db.WatchedChannels(ctx)
			if err != nil {
				return Channel{}, err
			}
			return cs[0], nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := read()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(got.PrefilterConfig), "clanker") {
				t.Errorf("prefilter_config = %q, want the stored deny term", got.PrefilterConfig)
			}
		})
	}
}

func TestEnsureChannelReturnsTheExistingRow(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	first := seedChannel(t, db, "anaya")

	// A second announcement of the same channel must not create a second row,
	// and must not rewrite settings someone chose deliberately.
	second, err := db.EnsureChannel(ctx, Channel{
		Platform:          "bmiss",
		PlatformChannelID: "room_anaya",
		DisplayName:       "different",
		Slug:              "different",
		RetentionDays:     90,
		Watched:           true,
	}, 50)
	if err != nil {
		t.Fatalf("re-ensuring channel: %v", err)
	}
	if second.ID != first.ID {
		t.Errorf("EnsureChannel created a second row (%d then %d)", first.ID, second.ID)
	}
	if second.RetentionDays != first.RetentionDays {
		t.Errorf("retention was rewritten to %d, want %d", second.RetentionDays, first.RetentionDays)
	}
	if second.SessionGap != 45*time.Minute {
		t.Errorf("session gap round-tripped as %v, want 45m", second.SessionGap)
	}
}

// TestEnsureChannelCapHoldsUnderConcurrency is the cost cap from CLAUDE.md,
// which is a rule about code rather than about discipline. Ingestion for an
// over-cap channel must never start, and the count and the insert have to be
// one atomic decision or two ingesters racing both see room for one more.
func TestEnsureChannelCapHoldsUnderConcurrency(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	const cap, attempts = 3, 12

	var wg sync.WaitGroup
	results := make([]error, attempts)
	for i := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.EnsureChannel(ctx, Channel{
				Platform:          "bmiss",
				PlatformChannelID: fmt.Sprintf("room_%02d", i),
				DisplayName:       fmt.Sprintf("streamer %02d", i),
				Slug:              fmt.Sprintf("streamer-%02d", i),
				Watched:           true,
			}, cap)
			results[i] = err
		}()
	}
	wg.Wait()

	created, refused := 0, 0
	for i, err := range results {
		switch {
		case err == nil:
			created++
		case errors.Is(err, ErrChannelCapReached):
			refused++
		default:
			t.Errorf("attempt %d failed for the wrong reason: %v", i, err)
		}
	}
	if created != cap {
		t.Errorf("%d channels created, want exactly %d — the cap did not hold", created, cap)
	}
	if refused != attempts-cap {
		t.Errorf("%d attempts refused, want %d", refused, attempts-cap)
	}

	watched, err := db.WatchedChannels(ctx)
	if err != nil {
		t.Fatalf("listing watched channels: %v", err)
	}
	if len(watched) != cap {
		t.Errorf("%d watched channels in the database, want %d", len(watched), cap)
	}
}

// An unwatched channel costs nothing to keep, so it is neither counted nor
// capped. A cold recap for a channel nobody is ingesting must stay possible.
func TestEnsureChannelDoesNotCapUnwatchedChannels(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	seedChannel(t, db, "anaya")

	_, err := db.EnsureChannel(ctx, Channel{
		Platform:          "youtube",
		PlatformChannelID: "UC_cold",
		DisplayName:       "Cold",
		Slug:              "cold",
		Watched:           false,
	}, 1)
	if err != nil {
		t.Fatalf("an unwatched channel must not be capped: %v", err)
	}
}

func TestChannelBySlug(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	want := seedChannel(t, db, "anaya")

	got, err := db.ChannelBySlug(ctx, "bmiss", "anaya")
	if err != nil {
		t.Fatalf("looking up channel: %v", err)
	}
	if got.ID != want.ID || got.Timezone != "Asia/Kolkata" {
		t.Errorf("got %+v, want id %d in Asia/Kolkata", got, want.ID)
	}

	if _, err := db.ChannelBySlug(ctx, "bmiss", "nobody"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing channel returned %v, want ErrNotFound", err)
	}
}
