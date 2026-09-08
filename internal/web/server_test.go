package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testAdminToken = "s3cret-token"

// These exercise the routing that happens before any database call, so the
// server is built with a nil store: every case here is rejected on the path
// alone. Anything that needs a real page is covered by the view and render
// tests, which build their fixtures by hand.
func testServer() *Server {
	return NewServer(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), testAdminToken)
}

func serverWithoutAdmin() *Server {
	return NewServer(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), "")
}

func TestRoutes(t *testing.T) {
	cases := []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/healthz", http.StatusOK},
		{http.MethodGet, "/r/mastodon/anaya/2026-09-08", http.StatusNotFound},
		{http.MethodGet, "/r/bmiss/anaya/not-a-date", http.StatusNotFound},
		{http.MethodGet, "/r/bmiss/anaya/2026-09-08-0", http.StatusNotFound},
		{http.MethodGet, "/nope", http.StatusNotFound},
		{http.MethodPost, "/admin/recaps/abc/approve", http.StatusNotFound},
		{http.MethodPost, "/admin/quotes/abc/yank", http.StatusNotFound},
		// The admin routes are POST-only: a page a browser can GET into is a
		// page a link can trigger.
		{http.MethodGet, "/admin/recaps/1/approve", http.StatusMethodNotAllowed},
		{http.MethodGet, "/admin/quotes/1/yank", http.StatusMethodNotAllowed},
	}
	routes := testServer().Routes()
	for _, c := range cases {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(c.method, c.path, nil)
			req.Header.Set("Authorization", "Bearer "+testAdminToken)
			routes.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Errorf("status = %d, want %d (body %q)", rec.Code, c.want, rec.Body.String())
			}
		})
	}
}

// TestAdminRoutesRefuseAnUnauthenticatedCaller.
//
// Approve is the only thing in the product that publishes a page, and the
// pending state exists so a human reads a recap before anyone can. Yank
// permanently removes somebody's words. Ids are small sequential integers, so
// an open endpoint is an enumerable one.
//
// The store is nil in these tests, which is the assertion: anything that
// reached a handler would panic rather than pass.
func TestAdminRoutesRefuseAnUnauthenticatedCaller(t *testing.T) {
	paths := []string{"/admin/recaps/1/approve", "/admin/quotes/1/yank"}
	headers := map[string]string{
		"no credentials":  "",
		"wrong token":     "Bearer not-the-token",
		"missing scheme":  testAdminToken,
		"empty bearer":    "Bearer ",
		"prefix of token": "Bearer " + testAdminToken[:4],
	}
	routes := testServer().Routes()
	for _, path := range paths {
		for name, header := range headers {
			t.Run(path+" "+name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, path, nil)
				if header != "" {
					req.Header.Set("Authorization", header)
				}
				routes.ServeHTTP(rec, req)
				if rec.Code != http.StatusNotFound {
					t.Errorf("status = %d, want 404", rec.Code)
				}
			})
		}
	}
}

// TestAdminRoutesDoNotExistWithoutAToken. A deployment that configures no admin
// token serves recap pages and nothing else; there is no endpoint to guess at.
func TestAdminRoutesDoNotExistWithoutAToken(t *testing.T) {
	routes := serverWithoutAdmin().Routes()
	for _, path := range []string{"/admin/recaps/1/approve", "/admin/quotes/1/yank"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", "Bearer "+testAdminToken)
		routes.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("POST %s = %d with no admin token configured, want 404", path, rec.Code)
		}
	}
}

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	testServer().Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != "ok" {
		t.Errorf("body = %q, want %q", got, "ok")
	}
}

// TestThereIsNoWritePathToAnyPlatform. Read-only against both platforms is a
// hard boundary, and the routing table is where a "reply" endpoint would first
// appear.
func TestThereIsNoWritePathToAnyPlatform(t *testing.T) {
	for _, path := range []string{
		"/r/bmiss/anaya/2026-09-08/reply",
		"/api/chat/send",
		"/admin/chat/post",
	} {
		rec := httptest.NewRecorder()
		testServer().Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s exists (status %d); nothing here may write to a chat", path, rec.Code)
		}
	}
}
