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

const (
	testModelKey   = "test-model-key-0000000000-WXYZ"
	testDemoKey    = "test-demo-key-00000000000-ABCD"
	testDemoSecret = "test-demo-secret-00000000-EFGH"
)

func setupConsole(t *testing.T) (http.Handler, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "secrets")
	store, err := openCredentialStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return time.UnixMilli(1_700_000_000_000) }
	return consoleWithSetup(newConsoleAuth("tok", "", "", clock), "missing.json", clock, nil, nil, store, nil), dir
}

func callSetup(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func statusByID(t *testing.T, w *httptest.ResponseRecorder) map[string]credentialStatus {
	t.Helper()
	var resp struct {
		Credentials []credentialStatus `json:"credentials"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
		t.Fatalf("setup status: %d %s", w.Code, w.Body)
	}
	out := map[string]credentialStatus{}
	for _, c := range resp.Credentials {
		out[c.ID] = c
	}
	return out
}

func TestSetupStoresSeparatedPrivateFilesWithoutEcho(t *testing.T) {
	h, dir := setupConsole(t)
	for id, item := range statusByID(t, callSetup(h, "GET", "/api/setup", "tok", "")) {
		if item.Configured {
			t.Fatalf("%s configured in an empty store", id)
		}
	}
	for path, body := range map[string]string{
		"/api/setup/opencode-go":  `{"key":"` + testModelKey + `"}`,
		"/api/setup/binance-demo": `{"key":"` + testDemoKey + `","secret":"` + testDemoSecret + `"}`,
	} {
		w := callSetup(h, "POST", path, "tok", body)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		for _, secret := range []string{testModelKey, testDemoKey, testDemoSecret} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("response contains a stored secret")
			}
		}
	}
	items := statusByID(t, callSetup(h, "GET", "/api/setup", "tok", ""))
	if !items["opencode-go"].Configured || items["opencode-go"].Hint != "WXYZ" || !items["binance-demo"].Configured || items["binance-demo"].Hint != "ABCD" || items["deepseek-direct"].Configured {
		t.Fatalf("unexpected status: %+v", items)
	}
	model, err := os.ReadFile(filepath.Join(dir, modelSecretsFile))
	if err != nil || !strings.Contains(string(model), "OPENCODE_GO_API_KEY="+testModelKey+"\n") || strings.Contains(string(model), "TETIK_DEMO") {
		t.Fatal("model file is wrong or contains an exchange credential")
	}
	demo, err := os.ReadFile(filepath.Join(dir, demoSecretsFile))
	if err != nil || !strings.Contains(string(demo), "TETIK_DEMO_API_SECRET="+testDemoSecret+"\n") || strings.Contains(string(demo), "OPENCODE") {
		t.Fatal("demo file is wrong or contains a model credential")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("temporary files left behind: %v %v", entries, err)
	}
	for _, e := range entries {
		if info, err := e.Info(); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s is not private", e.Name())
		}
	}
}

func TestSetupDeleteKeepsOtherProviders(t *testing.T) {
	h, _ := setupConsole(t)
	for _, id := range []string{"opencode-go", "deepseek-direct"} {
		if w := callSetup(h, "POST", "/api/setup/"+id, "tok", `{"key":"`+testModelKey+`"}`); w.Code != http.StatusOK {
			t.Fatalf("%s: %d", id, w.Code)
		}
	}
	items := statusByID(t, callSetup(h, "DELETE", "/api/setup/opencode-go", "tok", ""))
	if items["opencode-go"].Configured || !items["deepseek-direct"].Configured {
		t.Fatalf("unexpected status after delete: %+v", items)
	}
}

func TestSetupRefusals(t *testing.T) {
	h, dir := setupConsole(t)
	good := `{"key":"` + testModelKey + `"}`
	for _, c := range []struct {
		name, method, path, token, body string
		code                            int
	}{
		{"no token", "POST", "/api/setup/opencode-go", "", good, 401},
		{"wrong token", "GET", "/api/setup", "bad", "", 401},
		{"live exchange", "POST", "/api/setup/binance", "tok", `{"key":"` + testDemoKey + `","secret":"` + testDemoSecret + `"}`, 404},
		{"variable name as id", "POST", "/api/setup/LD_PRELOAD", "tok", good, 404},
		{"newline injection", "POST", "/api/setup/opencode-go", "tok", `{"key":"aaaaaaaaaaaa\nLD_PRELOAD=/tmp/x"}`, 400},
		{"shell characters", "POST", "/api/setup/opencode-go", "tok", `{"key":"aaaaaaaa$(id)aaaa"}`, 400},
		{"short", "POST", "/api/setup/opencode-go", "tok", `{"key":"short"}`, 400},
		{"empty", "POST", "/api/setup/opencode-go", "tok", `{"key":""}`, 400},
		{"missing secret", "POST", "/api/setup/binance-demo", "tok", `{"key":"` + testDemoKey + `"}`, 400},
		{"unexpected secret", "POST", "/api/setup/opencode-go", "tok", `{"key":"` + testModelKey + `","secret":"` + testDemoSecret + `"}`, 400},
		{"unknown field", "POST", "/api/setup/opencode-go", "tok", `{"key":"` + testModelKey + `","env":"X"}`, 400},
		{"trailing data", "POST", "/api/setup/opencode-go", "tok", good + good, 400},
		{"too large", "POST", "/api/setup/opencode-go", "tok", `{"key":"` + strings.Repeat("a", 5000) + `"}`, 400},
		{"wrong method on list", "POST", "/api/setup", "tok", good, 405},
		{"read one", "GET", "/api/setup/opencode-go", "tok", "", 405},
	} {
		if w := callSetup(h, c.method, c.path, c.token, c.body); w.Code != c.code {
			t.Errorf("%s: got %d, want %d", c.name, w.Code, c.code)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("a refused request wrote a file: %v %v", entries, err)
	}
}

func TestSetupDisabledWithoutStore(t *testing.T) {
	clock := time.Now
	h := consoleWithAuth(newConsoleAuth("tok", "", "", clock), "missing.json", clock, nil, nil)
	if w := callSetup(h, "GET", "/api/setup", "tok", ""); w.Code != http.StatusNotFound {
		t.Fatalf("setup without --secrets-dir: got %d, want 404", w.Code)
	}
}

func TestSetupStoreFailsClosed(t *testing.T) {
	open := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := openCredentialStore(open); err == nil {
		t.Fatal("accepted a directory that others can read")
	}
	for name, prepare := range map[string]func(path string) error{
		"public file":      func(p string) error { return os.WriteFile(p, nil, 0o644) },
		"unknown variable": func(p string) error { return os.WriteFile(p, []byte("LD_PRELOAD=/tmp/library.so\n"), 0o600) },
		"exchange in model file": func(p string) error {
			return os.WriteFile(p, []byte("TETIK_DEMO_API_KEY="+testDemoKey+"\n"), 0o600)
		},
		"symlink": func(p string) error { return os.Symlink("/dev/null", p) },
	} {
		h, dir := setupConsole(t)
		path := filepath.Join(dir, modelSecretsFile)
		if err := prepare(path); err != nil {
			t.Fatal(err)
		}
		before, _ := os.Lstat(path)
		if w := callSetup(h, "GET", "/api/setup", "tok", ""); w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: read got %d, want 503", name, w.Code)
		}
		if w := callSetup(h, "POST", "/api/setup/opencode-go", "tok", `{"key":"`+testModelKey+`"}`); w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: write got %d, want 503", name, w.Code)
		}
		if after, err := os.Lstat(path); err != nil || !os.SameFile(before, after) {
			t.Errorf("%s: the unusable file was replaced", name)
		}
		if _, err := openCredentialStore(dir); err == nil {
			t.Errorf("%s: the store opened", name)
		}
	}
}
