package operator

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestConsoleWebUIAuthAndCSP(t *testing.T) {
	handler := consoleHandler("fixture-token", "", time.Now)

	// Root and SPA routes open without Bearer token and enforce strict CSP.
	for _, route := range []string{"/", "/radar", "/coin/BTC", "/kaynaklar", "/masa", "/gecmis", "/ayarlar"} {
		r := httptest.NewRequest(http.MethodGet, route, http.NoBody)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s without token: got %d, want 200", route, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("GET %s Content-Type = %q, want text/html", route, ct)
		}
		csp := w.Header().Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "script-src 'self'", "style-src 'self'", "font-src 'self'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("GET %s CSP %q missing %q", route, csp, want)
			}
		}
		if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
			t.Errorf("GET %s CSP allows unsafe directives: %q", route, csp)
		}
		if body := w.Body.String(); !strings.Contains(body, `id="app"`) {
			t.Errorf("GET %s missing app mount element", route)
		}
	}

	// Local font and SVG logo assets open without token with expected types.
	for _, asset := range []struct {
		url, ct string
	}{
		{"/fonts/libre-franklin-latin.woff2", "font/woff2"},
		{"/fonts/libre-franklin-latin-ext.woff2", "font/woff2"},
		{"/logos/BTC.svg", "image/svg+xml"},
		{"/favicon.svg", "image/svg+xml"},
	} {
		r := httptest.NewRequest(http.MethodGet, asset.url, http.NoBody)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: got %d, want 200", asset.url, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); ct != asset.ct {
			t.Errorf("GET %s Content-Type = %q, want %q", asset.url, ct, asset.ct)
		}
	}

	// Unknown static paths return 404; non-GET/HEAD returns 405.
	for _, bad := range []string{"/nonexistent", "/assets/missing.js", "/coin/bad/path"} {
		r := httptest.NewRequest(http.MethodGet, bad, http.NoBody)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s: got %d, want 404", bad, w.Code)
		}
	}
	postRoot := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
	postW := httptest.NewRecorder()
	handler.ServeHTTP(postW, postRoot)
	if postW.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /: got %d, want 405", postW.Code)
	}

	// Every /api/* endpoint still fails closed with 401 without Bearer token.
	for _, apiPath := range []string{"/api", "/api/shadow", "/api/state", "/api/system", "/api/episodes", "/api/board", "/api/sources", "/api/learn", "/api/halt"} {
		r := httptest.NewRequest(http.MethodGet, apiPath, http.NoBody)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without token: got %d, want 401", apiPath, w.Code)
		}
	}
}
