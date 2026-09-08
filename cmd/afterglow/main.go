// Command afterglow ingests stream chat and generates post-stream recaps.
// See CLAUDE.md for scope and architecture.
//
//	afterglow serve                  run migrations, then serve (the default)
//	afterglow ingest --dir DIR       parse capture JSONL into the database
//	afterglow recap --session ID     run the recap pipeline for one session
//	afterglow seed                   load the demo corpus from testdata/
//	afterglow demo                   seed, recap, print the URL
//
// Every subcommand runs migrations first. There is no path in this binary that
// writes to a stream's chat, and there never will be.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/recap"
	"github.com/gurpreetsingh/afterglow/internal/store"
	"github.com/gurpreetsingh/afterglow/internal/web"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(context.Background(), os.Args[1:], log); err != nil {
		log.Error("afterglow failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, log *slog.Logger) error {
	command, rest := splitCommand(args)

	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}

	openCtx, cancelOpen := context.WithTimeout(ctx, 10*time.Second)
	defer cancelOpen()
	db, err := store.Open(openCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer db.Close()

	// Migrations run before anything else, including before the listener is
	// bound: a container that comes up serving against a schema it has not
	// migrated is a container that serves errors.
	migrateCtx, cancelMigrate := context.WithTimeout(ctx, 60*time.Second)
	defer cancelMigrate()
	if err := db.Migrate(migrateCtx); err != nil {
		return fmt.Errorf("migrating: %w", err)
	}
	log.Info("database ready", "command", command,
		"max_watched_channels", cfg.MaxWatchedChannels,
		"max_recaps_per_day", cfg.MaxRecapsPerDay,
		"min_author_messages", cfg.MinAuthorMessages)

	switch command {
	case "serve":
		return serve(ctx, db, cfg, log)
	case "ingest":
		return runIngest(ctx, db, cfg, log, rest)
	case "recap":
		return runRecap(ctx, db, cfg, log, rest)
	case "seed":
		_, _, err := seedDemo(ctx, db, cfg, log)
		return err
	case "demo":
		return runDemo(ctx, db, cfg, log)
	default:
		return fmt.Errorf("unknown command %q: expected serve, ingest, recap, seed or demo", command)
	}
}

// splitCommand pulls the subcommand off the front of the arguments. A bare
// invocation serves, which is what the container's entrypoint does.
func splitCommand(args []string) (string, []string) {
	if len(args) == 0 || args[0][0] == '-' {
		return "serve", args
	}
	return args[0], args[1:]
}

func serve(ctx context.Context, db *store.DB, cfg config, log *slog.Logger) error {
	sel, err := chooseSelection(cfg)
	if err != nil {
		return err
	}
	logSelectionSource(log, sel)

	// The admin routes exist only when a token is configured, so say which it
	// is: an operator who expects to be able to approve a recap and cannot must
	// not have to read the source to find out why.
	log.Info("admin routes", "enabled", cfg.AdminToken != "")

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           web.NewServer(db, log, cfg.AdminToken).Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	go sweepIdleSessions(ctx, db, log)
	go pruneExpired(ctx, db, log)

	go func() {
		log.Info("listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	log.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

// sweepInterval is well under the shortest session gap, so a stream that ends
// is noticed within a few minutes of its gap elapsing rather than an hour after.
const sweepInterval = 5 * time.Minute

// pruneInterval is hourly. Retention is measured in days, so anything more
// frequent is churn.
const pruneInterval = time.Hour

// pruneBatch keeps one DELETE off a long lock. See store.PruneExpiredMessages.
const pruneBatch = 5000

// sweepIdleSessions closes sessions whose capture died without a run_end
// record. Without it a lost emulator means a stream that is never recapped.
func sweepIdleSessions(ctx context.Context, db *store.DB, log *slog.Logger) {
	tick(ctx, sweepInterval, func() {
		n, err := db.SweepIdleSessions(ctx, time.Now())
		if err != nil {
			log.Error("sweeping idle sessions failed", "err", err)
			return
		}
		if n > 0 {
			log.Info("closed idle sessions", "sessions", n)
		}
	})
}

// pruneExpired enforces the retention windows. Raw chat goes early; presence
// rows, which hold integers rather than words, run on their own longer clock.
func pruneExpired(ctx context.Context, db *store.DB, log *slog.Logger) {
	tick(ctx, pruneInterval, func() {
		now := time.Now()
		messages, err := db.PruneExpiredMessages(ctx, now, pruneBatch)
		if err != nil {
			log.Error("pruning expired messages failed", "err", err)
			return
		}
		presence, err := db.PruneExpiredPresence(ctx, now)
		if err != nil {
			log.Error("pruning expired presence failed", "err", err)
			return
		}
		if messages > 0 || presence > 0 {
			log.Info("pruned expired rows", "messages", messages, "presence", presence)
		}
	})
}

// tick runs work immediately and then on an interval until the context ends.
// Immediately, because a process that has just restarted after being down for a
// day should not wait an hour to catch up.
func tick(ctx context.Context, every time.Duration, work func()) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		work()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func runIngest(ctx context.Context, db *store.DB, cfg config, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("ingest", flag.ContinueOnError)
	dir := fs.String("dir", "", "directory of *.jsonl capture files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("ingest: --dir is required")
	}
	return ingestDir(ctx, db, cfg, log, *dir)
}

func runRecap(ctx context.Context, db *store.DB, cfg config, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("recap", flag.ContinueOnError)
	sessionID := fs.Int64("session", 0, "session id to recap")
	approve := fs.Bool("approve", false, "publish the recap without a human reading it first")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *sessionID <= 0 {
		return errors.New("recap: --session is required")
	}

	sel, err := chooseSelection(cfg)
	if err != nil {
		return err
	}
	logSelectionSource(log, sel)

	r, err := generateRecap(ctx, db, cfg, log, sel, *sessionID, *approve)
	if err != nil {
		return err
	}
	log.Info("recap ready to read", "recap", r.ID, "state", r.State, "date", r.LocalDate.Format("2006-01-02"))
	return nil
}

// runDemo is the whole product in one command: seed the corpus, generate the
// recap, publish it, print its URL.
//
// It pins min_author_messages to 1 rather than using the deployment default,
// because the recorded selection in testdata/llm was recorded against the
// candidate set that floor produces. Running the demo at a different floor
// changes the candidate set and the fixture misses loudly, which is the design
// working; overriding it here is how the demo stays reproducible. With a live
// API key the deployment default applies and nothing is pinned.
func runDemo(ctx context.Context, db *store.DB, cfg config, log *slog.Logger) error {
	sel, err := chooseSelection(cfg)
	if err != nil {
		return err
	}
	logSelectionSource(log, sel)

	if !sel.Live {
		cfg.MinAuthorMessages = 1
		log.Info("demo pinned min_author_messages to 1 to match the recorded candidate set")
	}

	channel, session, err := seedDemo(ctx, db, cfg, log)
	if err != nil {
		return err
	}

	r, err := generateRecap(ctx, db, cfg, log, sel, session.ID, true)
	// Running the demo twice must not regenerate a page that already exists.
	// The refusal comes from the pipeline, not from here; this only reads the
	// published recap back so the URL can still be printed.
	if errors.Is(err, recap.ErrRecapAlreadyPublished) {
		log.Info("recap already published, not regenerating", "session", session.ID)
		r, err = db.BeginRecap(ctx, session.ID, time.Now(), cfg.MaxRecapsPerDay)
	}
	if err != nil {
		return err
	}

	fmt.Printf("recap %d is ready at http://localhost:%s%s\n", r.ID, cfg.Port, recapPath(channel, r))
	return nil
}
