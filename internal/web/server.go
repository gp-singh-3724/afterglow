// Package web serves the recap page.
//
// Server-rendered html/template, no JavaScript anywhere and no build step. The
// page's acceptance criterion is that it survives being screenshotted and
// reposted, so it is one document, one paint, system fonts and inlined CSS.
package web

import (
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/store"
)

// knownPlatforms mirrors the platform CHECK in the schema. Validating here
// keeps a junk path segment from reaching a query.
var knownPlatforms = map[string]bool{"bmiss": true, "twitch": true, "youtube": true}

// Server holds what the handlers need. There is one implementation of the store
// and there always will be, so it is taken concretely rather than behind an
// interface.
type Server struct {
	db  *store.DB
	log *slog.Logger

	// adminToken is the shared secret the two admin routes require. Empty means
	// the routes are not registered at all; see Routes.
	adminToken string
}

// NewServer wires the handlers to a database, a logger and the admin token.
//
// adminToken comes from AFTERGLOW_ADMIN_TOKEN. An empty token is a valid
// deployment: it serves recap pages and nothing else.
func NewServer(db *store.DB, log *slog.Logger, adminToken string) *Server {
	return &Server{db: db, log: log, adminToken: adminToken}
}

// Routes returns the mux. Go 1.22 wildcard patterns, matching cmd/afterglow.
//
// The two admin routes are NOT REGISTERED without a token. Approve is the one
// thing that publishes a page -- a recap is created pending precisely so a
// human reads it first -- and yank permanently removes somebody's words, so
// neither may be a URL a stranger can POST to. Not registering beats returning
// 401 from a disabled endpoint: a route that does not exist cannot be
// misconfigured into existing.
func (s *Server) Routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /r/{platform}/{channel}/{date}", s.handleRecap)

	if s.adminToken != "" {
		mux.HandleFunc("POST /admin/recaps/{id}/approve", s.requireAdmin(s.handleApprove))
		mux.HandleFunc("POST /admin/quotes/{id}/yank", s.requireAdmin(s.handleYank))
	}
	return mux
}

// requireAdmin gates a handler on the bearer token.
//
// Constant-time comparison, because a token that leaks a byte at a time to a
// timing probe is not a token. A mismatch is 404 rather than 401: an
// unauthenticated caller learns nothing about which recap ids exist, and the
// ids are small sequential integers.
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	want := []byte("Bearer " + s.adminToken)
	return func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare(got, want) != 1 {
			s.log.Warn("admin request refused", "path", r.URL.Path)
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		next(w, r)
	}
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) handleRecap(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	slug := r.PathValue("channel")

	if !knownPlatforms[platform] {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	date, ordinal, err := parseDateSegment(r.PathValue("date"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	ctx := r.Context()
	page, err := s.db.RecapForPage(ctx, platform, slug, date, ordinal)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.log.Error("loading recap page failed",
			"platform", platform, "channel", slug, "date", date.Format("2006-01-02"),
			"ordinal", ordinal, "err", err)
		http.Error(w, "recap unavailable", http.StatusInternalServerError)
		return
	}

	// The second opt-out layer. store.RecapForPage already filtered inside its
	// own query; this asks again, through a different query, because forgetting
	// one of the two is the likely failure.
	isOptedOut := func(authorKey string) (bool, error) {
		return s.db.IsOptedOut(ctx, page.Channel.Platform, authorKey, page.Channel.ID)
	}

	view, dropped, err := BuildView(page, isOptedOut)
	if err != nil {
		s.log.Error("building recap view failed", "recap_id", page.Recap.ID, "err", err)
		http.Error(w, "recap unavailable", http.StatusInternalServerError)
		return
	}
	for _, d := range dropped {
		s.log.Error("quote refused at render",
			"recap_id", page.Recap.ID, "quote_id", d.QuoteID,
			"message_id", d.MessageID, "reason", d.Reason)
	}

	body, err := RenderRecap(view)
	if err != nil {
		s.log.Error("rendering recap page failed", "recap_id", page.Recap.ID, "err", err)
		http.Error(w, "recap unavailable", http.StatusInternalServerError)
		return
	}
	writeRecapPage(w, view, body)
}

// writeRecapPage sets the headers a recap page must carry and writes it.
//
// The page is never cached. A yank has to take effect on the very next request,
// and a cached copy -- in a browser, in a proxy, or in a CDN we therefore do not
// put in front of this -- defeats that entirely. Private, zero-age and
// must-revalidate is the cost of the yank being real.
func writeRecapPage(w http.ResponseWriter, v RecapView, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
	if !v.Indexable {
		w.Header().Set("X-Robots-Tag", "noindex")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	err = s.db.ApproveRecap(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.log.Error("approving recap failed", "recap_id", id, "err", err)
		http.Error(w, "approve failed", http.StatusInternalServerError)
		return
	}
	s.log.Info("recap approved", "recap_id", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleYank(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	err = s.db.YankQuote(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.log.Error("yanking quote failed", "quote_id", id, "err", err)
		http.Error(w, "yank failed", http.StatusInternalServerError)
		return
	}
	s.log.Info("quote yanked", "quote_id", id)
	w.WriteHeader(http.StatusNoContent)
}

// parseDateSegment reads the last path segment as a local date and a recap
// ordinal: "2026-09-08" is the first recap of that day, "2026-09-08-2" the
// second. Two streams in one day would otherwise collide on the URL.
func parseDateSegment(segment string) (time.Time, int, error) {
	datePart, ordinalPart, hasOrdinal := segment, "", false
	if len(segment) > 10 {
		datePart, ordinalPart, hasOrdinal = segment[:10], segment[11:], segment[10] == '-'
		if !hasOrdinal {
			return time.Time{}, 0, errBadDateSegment(segment)
		}
	}

	date, err := time.ParseInLocation("2006-01-02", datePart, time.UTC)
	if err != nil {
		return time.Time{}, 0, errBadDateSegment(segment)
	}

	ordinal := 1
	if hasOrdinal {
		// No leading zeros and no "+2": the URL has one spelling, so a page
		// cannot exist at two addresses. strconv.Atoi accepts a sign, so the
		// digits are checked here rather than left to it.
		if !isDigits(ordinalPart) || strings.HasPrefix(ordinalPart, "0") {
			return time.Time{}, 0, errBadDateSegment(segment)
		}
		ordinal, err = strconv.Atoi(ordinalPart)
		if err != nil || ordinal < 1 {
			return time.Time{}, 0, errBadDateSegment(segment)
		}
	}
	return date, ordinal, nil
}

// isDigits reports whether every byte is an ASCII digit, and refuses the empty
// string. A sign, a space or a Unicode digit is not a recap ordinal.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func errBadDateSegment(segment string) error {
	return errors.New("web: " + strconv.Quote(segment) + " is not a recap date")
}
