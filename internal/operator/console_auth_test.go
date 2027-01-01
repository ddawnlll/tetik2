package operator

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateConsoleAuthEnv(t *testing.T) {
	if err := validateConsoleAuthEnv("", "", ""); err == nil {
		t.Error("expected error when no auth env is set")
	}
	if err := validateConsoleAuthEnv("", "admin", ""); err == nil {
		t.Error("expected error when only KASA_USER is set")
	}
	if err := validateConsoleAuthEnv("", "", "secret"); err == nil {
		t.Error("expected error when only KASA_PASSWORD is set")
	}
	if err := validateConsoleAuthEnv("tok", "admin", ""); err == nil {
		t.Error("expected error when KASA_USER is set without KASA_PASSWORD")
	}
	if err := validateConsoleAuthEnv("tok", "", ""); err != nil {
		t.Errorf("token-only should succeed: %v", err)
	}
	if err := validateConsoleAuthEnv("", "admin", "secret"); err != nil {
		t.Errorf("user+password should succeed: %v", err)
	}
	if err := validateConsoleAuthEnv("tok", "admin", "secret"); err != nil {
		t.Errorf("token+login should succeed: %v", err)
	}
}

func TestConsoleLoginLogoutAndRateLimit(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000)
	clock := func() time.Time { return now }
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(statePath, []byte(`{"updated_ms":1699999999000}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Password login disabled when KASA_USER/KASA_PASSWORD absent.
	noLogin := consoleWithAuth(newConsoleAuth("static-tok", "", "", clock), statePath, clock, nil, nil)
	r404 := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"a","password":"b"}`))
	w404 := httptest.NewRecorder()
	noLogin.ServeHTTP(w404, r404)
	if w404.Code != http.StatusNotFound {
		t.Fatalf("login without credentials configured: got %d, want 404", w404.Code)
	}

	// Both password login and static KASA_TOKEN enabled.
	auth := newConsoleAuth("static-tok", "sahip", "cok-gizli-sifre", clock)
	handler := consoleWithAuth(auth, statePath, clock, nil, nil)

	// Static KASA_TOKEN still works.
	reqStatic := httptest.NewRequest(http.MethodGet, "/api/shadow", http.NoBody)
	reqStatic.Header.Set("Authorization", "Bearer static-tok")
	wStatic := httptest.NewRecorder()
	handler.ServeHTTP(wStatic, reqStatic)
	if wStatic.Code != http.StatusOK {
		t.Fatalf("static token: got %d, want 200", wStatic.Code)
	}

	// Non-POST /api/login returns 405.
	wGet := httptest.NewRecorder()
	handler.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "/api/login", http.NoBody))
	if wGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/login: got %d, want 405", wGet.Code)
	}

	// Unknown JSON field rejected with 400.
	wBad := httptest.NewRecorder()
	handler.ServeHTTP(wBad, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"sahip","password":"cok-gizli-sifre","extra":1}`)))
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: got %d, want 400", wBad.Code)
	}

	// 5 bad attempts -> 401, 6th -> 429 rate-limited.
	for i := range consoleMaxLoginFails {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"sahip","password":"wrong"}`)))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("bad attempt %d: got %d, want 401", i+1, w.Code)
		}
	}
	wLimit := httptest.NewRecorder()
	handler.ServeHTTP(wLimit, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"sahip","password":"cok-gizli-sifre"}`)))
	if wLimit.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt within window: got %d, want 429", wLimit.Code)
	}

	// Advance past rate-limit window; valid login returns ephemeral Bearer token.
	now = now.Add(consoleLoginWindow + time.Second)
	wOK := httptest.NewRecorder()
	handler.ServeHTTP(wOK, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"sahip","password":"cok-gizli-sifre"}`)))
	if wOK.Code != http.StatusOK {
		t.Fatalf("valid login: got %d %s", wOK.Code, wOK.Body.String())
	}
	var resp struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expires_at_ms"`
	}
	if err := json.Unmarshal(wOK.Body.Bytes(), &resp); err != nil || len(resp.Token) != 64 || resp.ExpiresAt <= now.UnixMilli() {
		t.Fatalf("unexpected login response: %s", wOK.Body.String())
	}

	// Ephemeral token accesses /api/shadow.
	callShadow := func(tok string) int {
		r := httptest.NewRequest(http.MethodGet, "/api/shadow", http.NoBody)
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	if code := callShadow(resp.Token); code != http.StatusOK {
		t.Fatalf("ephemeral token /api/shadow: got %d, want 200", code)
	}

	// Logout immediately revokes ephemeral token.
	rOut := httptest.NewRequest(http.MethodPost, "/api/logout", http.NoBody)
	rOut.Header.Set("Authorization", "Bearer "+resp.Token)
	wOut := httptest.NewRecorder()
	handler.ServeHTTP(wOut, rOut)
	if wOut.Code != http.StatusNoContent {
		t.Fatalf("POST /api/logout: got %d, want 204", wOut.Code)
	}
	if code := callShadow(resp.Token); code != http.StatusUnauthorized {
		t.Fatalf("revoked token /api/shadow: got %d, want 401", code)
	}

	// Fresh login expires after TTL.
	wOK2 := httptest.NewRecorder()
	handler.ServeHTTP(wOK2, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"sahip","password":"cok-gizli-sifre"}`)))
	if wOK2.Code != http.StatusOK {
		t.Fatalf("second login: got %d", wOK2.Code)
	}
	var resp2 struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(wOK2.Body.Bytes(), &resp2)
	now = now.Add(consoleSessionTTL + time.Millisecond)
	if code := callShadow(resp2.Token); code != http.StatusUnauthorized {
		t.Fatalf("expired token /api/shadow: got %d, want 401", code)
	}
}
