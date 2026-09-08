package web

import (
	"html"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// golang.org/x/net/html is not in the module graph and CLAUDE.md allows exactly
// one dependency, so these assertions are string-based rather than DOM-based.
// The one thing that genuinely needs parsing -- the text inside every
// data-quote-id element -- is extracted by hand below, which is reliable because
// html/template escapes '<', '>' and '&' inside the element, so neither the
// closing '>' of the tag nor the "</p>" can appear in a viewer's words.

type renderedQuote struct {
	messageID int64
	text      string
}

func extractQuotes(t *testing.T, doc string) []renderedQuote {
	t.Helper()
	const attr = `data-quote-id="`

	var out []renderedQuote
	rest := doc
	for {
		i := strings.Index(rest, attr)
		if i < 0 {
			return out
		}
		rest = rest[i+len(attr):]

		j := strings.Index(rest, `"`)
		if j < 0 {
			t.Fatalf("unterminated data-quote-id attribute")
		}
		id, err := strconv.ParseInt(rest[:j], 10, 64)
		if err != nil {
			t.Fatalf("data-quote-id %q is not a message id: %v", rest[:j], err)
		}
		rest = rest[j+1:]

		open := strings.Index(rest, ">")
		if open < 0 {
			t.Fatalf("unterminated tag carrying data-quote-id %d", id)
		}
		rest = rest[open+1:]

		end := strings.Index(rest, "</p>")
		if end < 0 {
			t.Fatalf("quote element for message %d is not closed", id)
		}
		out = append(out, renderedQuote{messageID: id, text: html.UnescapeString(rest[:end])})
		rest = rest[end:]
	}
}

// TestRenderedQuotesAreByteIdenticalToSource is the test the data-quote-id
// attribute exists for. A rendered quote that is not byte-for-byte its source
// message is the bug CLAUDE.md calls product-destroying.
func TestRenderedQuotesAreByteIdenticalToSource(t *testing.T) {
	page := fixturePage(t, defaultStats())
	source := map[int64]string{}
	for _, q := range page.Quotes {
		source[q.MessageID] = q.Text
	}

	doc := renderOrFail(t, buildOrFail(t, page, nobodyOptedOut))
	rendered := extractQuotes(t, doc)
	if len(rendered) != len(page.Quotes) {
		t.Fatalf("rendered %d quotes, page has %d", len(rendered), len(page.Quotes))
	}

	for _, r := range rendered {
		want, ok := source[r.messageID]
		if !ok {
			t.Fatalf("page rendered a quote for message %d, which is not in the recap", r.messageID)
		}
		if r.text != want {
			t.Errorf("message %d rendered as %q, source says %q", r.messageID, r.text, want)
		}
	}
}

// TestNoScriptAnywhere: the page has no JavaScript and no build step, and a
// quote is viewer-controlled input rendered in a page the streamer shares.
func TestNoScriptAnywhere(t *testing.T) {
	doc := renderOrFail(t, buildOrFail(t, fixturePage(t, defaultStats()), nobodyOptedOut))
	lower := strings.ToLower(doc)

	for _, forbidden := range []string{"<script", "</script", "javascript:", " onclick", " onload", " onerror"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("rendered page contains %q", forbidden)
		}
	}
	// The escaped form must survive, or the byte-identity test above is passing
	// for the wrong reason.
	if !strings.Contains(doc, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("a viewer's literal <script> text was not escaped into the page")
	}
}

// TestNoNetworkDependentAssets: a screenshot must not race a font or an image
// fetch, and there must be no flash of unstyled text.
func TestNoNetworkDependentAssets(t *testing.T) {
	doc := renderOrFail(t, buildOrFail(t, fixturePage(t, defaultStats()), nobodyOptedOut))
	lower := strings.ToLower(doc)

	for _, forbidden := range []string{"<link", "<img", "<iframe", "<svg", "@import", "@font-face", "url(", "http://", "https://", "og:image"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("rendered page contains %q, which needs a second request", forbidden)
		}
	}
	if !strings.Contains(doc, "<style>") {
		t.Error("stylesheet is not inlined into the head")
	}
}

// TestStatsAreOnlyTheThreeThatMeanSomething. Raw view count is absent from the
// type, so this guards the labels that are present.
func TestStatsAreOnlyTheThreeThatMeanSomething(t *testing.T) {
	v := buildOrFail(t, fixturePage(t, defaultStats()), nobodyOptedOut)
	if v.Stats == nil {
		t.Fatal("stats section is missing from a fully populated recap")
	}
	want := []StatView{
		{Value: "68", Label: "people in chat"},
		{Value: "3h 22m", Label: "on air"},
		{Value: "41 of 59", Label: "back from last stream"},
	}
	if len(v.Stats.Items) != len(want) {
		t.Fatalf("stats items = %+v, want %+v", v.Stats.Items, want)
	}
	for i, w := range want {
		if v.Stats.Items[i] != w {
			t.Errorf("stat %d = %+v, want %+v", i, v.Stats.Items[i], w)
		}
	}

	doc := renderOrFail(t, v)
	for _, forbidden := range []string{"views", "viewers", "watching", "impressions"} {
		if strings.Contains(strings.ToLower(doc), forbidden) {
			t.Errorf("rendered page mentions %q; the stats are deliberately not audience size", forbidden)
		}
	}
}

// TestAbsentSectionsRenderNothingAtAll is the corpus-tier degradation contract:
// a section missing from the view model leaves no heading and no empty state.
func TestAbsentSectionsRenderNothingAtAll(t *testing.T) {
	stats := fixtureStats{TimingQuality: "exact"}
	page := fixturePage(t, stats)
	page.Quotes = page.Quotes[:1] // message of the night only

	v := buildOrFail(t, page, nobodyOptedOut)
	doc := renderOrFail(t, v)

	headings := map[string]any{
		"The wall":             v.Wall,
		"Peak moment":          v.Peak,
		"The turn":             v.Turn,
		"Who came back":        v.CameBack,
		"New voices":           v.NewVoices,
		"Streaks":              v.Streaks,
		"The night in numbers": v.Stats,
	}
	for heading := range headings {
		if strings.Contains(doc, heading) {
			t.Errorf("absent section still rendered the heading %q", heading)
		}
	}
	// Scoped to the rendered body: the stylesheet says "list-style: none" and
	// the og:description says "nothing generated", neither of which is copy.
	body := doc[strings.Index(doc, "</style>"):]
	for _, emptyState := range []string{"no messages", "nothing here", "not enough", "was removed", "unavailable", "no one", "empty"} {
		if strings.Contains(strings.ToLower(body), emptyState) {
			t.Errorf("page contains empty-state copy %q; an absent section must be silent", emptyState)
		}
	}
	for _, section := range []string{`class="wall"`, `class="peak"`, `class="turn"`, `class="came-back"`, `class="new-voices"`, `class="streaks"`, `class="stats"`} {
		if strings.Contains(body, section) {
			t.Errorf("absent section still rendered its container %s", section)
		}
	}
	if !strings.Contains(doc, "Message of the night") {
		t.Error("the one section that is present did not render")
	}
}

// TestCacheHeadersDefeatCaching: a yank has to take effect on the next request.
func TestCacheHeadersDefeatCaching(t *testing.T) {
	v := buildOrFail(t, fixturePage(t, defaultStats()), nobodyOptedOut)
	rec := httptest.NewRecorder()
	writeRecapPage(rec, v, []byte("<html></html>"))

	if got, want := rec.Header().Get("Cache-Control"), "private, max-age=0, must-revalidate"; got != want {
		t.Errorf("Cache-Control = %q, want %q", got, want)
	}
	if got, want := rec.Header().Get("Content-Type"), "text/html; charset=utf-8"; got != want {
		t.Errorf("Content-Type = %q, want %q", got, want)
	}
	if got := rec.Header().Get("X-Robots-Tag"); got != "noindex" {
		t.Errorf("an unlisted recap sent X-Robots-Tag %q, want noindex", got)
	}
}

func TestUnlistedRecapCarriesNoindexMeta(t *testing.T) {
	page := fixturePage(t, defaultStats())
	doc := renderOrFail(t, buildOrFail(t, page, nobodyOptedOut))
	if !strings.Contains(doc, `<meta name="robots" content="noindex">`) {
		t.Error("unlisted recap did not render a noindex meta tag")
	}

	page.Recap.Visibility = "public"
	doc = renderOrFail(t, buildOrFail(t, page, nobodyOptedOut))
	if strings.Contains(doc, "noindex") {
		t.Error("public recap rendered a noindex meta tag")
	}
}

func TestOpenGraphIsTitleAndDescriptionOnly(t *testing.T) {
	doc := renderOrFail(t, buildOrFail(t, fixturePage(t, defaultStats()), nobodyOptedOut))
	for _, want := range []string{`property="og:title"`, `property="og:description"`} {
		if !strings.Contains(doc, want) {
			t.Errorf("page is missing %s", want)
		}
	}
	if strings.Contains(doc, "og:image") {
		t.Error("page emitted og:image; OG image rendering is out of scope")
	}
	if !strings.Contains(doc, "anaya on 8 September 2026") {
		t.Errorf("og:title is not the templated string; page head:\n%s", head(doc))
	}
}

func head(doc string) string {
	if i := strings.Index(doc, "</head>"); i > 0 {
		return doc[:i]
	}
	return doc
}

func TestParseDateSegment(t *testing.T) {
	cases := []struct {
		segment string
		date    string
		ordinal int
		wantErr bool
	}{
		{segment: "2026-09-08", date: "2026-09-08", ordinal: 1},
		{segment: "2026-09-08-2", date: "2026-09-08", ordinal: 2},
		{segment: "2026-09-08-11", date: "2026-09-08", ordinal: 11},
		{segment: "2026-09-08-0", wantErr: true},
		{segment: "2026-09-08-01", wantErr: true},
		{segment: "2026-09-08-", wantErr: true},
		{segment: "2026-09-08x2", wantErr: true},
		// strconv.Atoi accepts a sign, which would give one page two addresses.
		{segment: "2026-09-08-+1", wantErr: true},
		{segment: "2026-09-08-+2", wantErr: true},
		{segment: "2026-09-08- 2", wantErr: true},
		{segment: "2026-9-8", wantErr: true},
		{segment: "not-a-date", wantErr: true},
		{segment: "", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.segment, func(t *testing.T) {
			date, ordinal, err := parseDateSegment(c.segment)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parseDateSegment(%q) = %v, %d, want an error", c.segment, date, ordinal)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseDateSegment(%q): %v", c.segment, err)
			}
			if got := date.Format("2006-01-02"); got != c.date {
				t.Errorf("date = %s, want %s", got, c.date)
			}
			if ordinal != c.ordinal {
				t.Errorf("ordinal = %d, want %d", ordinal, c.ordinal)
			}
		})
	}
}
