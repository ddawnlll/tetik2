package operator

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetik/internal/ledger"
)

const feedFixture = `<?xml version="1.0"?><rss><channel>
<item><title><![CDATA[Bitcoin &amp; ETF <b>flows</b>]]></title><guid>a</guid><pubDate>Thu, 31 Dec 2026 10:00:00 +0000</pubDate><description>&lt;p&gt;Body  text&lt;/p&gt;</description></item>
<item><title>Future</title><guid>b</guid><pubDate>Fri, 01 Jan 2027 10:00:00 +0000</pubDate></item>
<item><title>Old</title><guid>c</guid><pubDate>Thu, 01 Jan 2026 10:00:00 GMT</pubDate></item>
<item><title>No date</title><guid>d</guid></item>
</channel></rss>`

func TestNewsSyncArchivesContextOnly(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	body := feedFixture
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()
	db, err := ledger.Open(t.Context(), filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	feed := newsFeed{ID: "rss:test", URL: srv.URL}
	stats, err := syncFeed(t.Context(), db, srv.Client(), feed, now)
	if err != nil || stats.Fetched != 1 || stats.Inserted != 1 {
		t.Fatalf("first sync: %+v %v", stats, err)
	}
	if _, err := db.SQL().Exec(`UPDATE source_cards SET calls=9,mode='muted' WHERE source='rss:test'`); err != nil {
		t.Fatal(err)
	}
	if stats, err = syncFeed(t.Context(), db, srv.Client(), feed, now.Add(time.Minute)); err != nil || stats.Unchanged != 1 || stats.Inserted != 0 {
		t.Fatalf("second sync: %+v %v", stats, err)
	}
	var text, mode string
	var calls, posts, orders int
	if err := db.SQL().QueryRow(`SELECT (SELECT text FROM ext_posts),mode,calls,(SELECT COUNT(*) FROM ext_posts),(SELECT COUNT(*) FROM ext_calls) FROM source_cards`).Scan(&text, &mode, &calls, &posts, &orders); err != nil {
		t.Fatal(err)
	}
	if text != "Bitcoin & ETF flows\nBody text" || mode != "muted" || calls != 9 || posts != 1 || orders != 0 {
		t.Fatalf("%q %s %d %d %d", text, mode, calls, posts, orders)
	}
	for _, bad := range []string{"not xml", "<rss><channel></channel></rss>"} {
		body = bad
		if _, err := syncFeed(t.Context(), db, srv.Client(), feed, now); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestNewsFeedConfig(t *testing.T) {
	if feeds, err := loadNewsFeeds("../../config"); err != nil || len(feeds) != 4 {
		t.Fatalf("shipped feeds: %v %v", feeds, err)
	}
	for _, bad := range []string{
		`url = "http://example.org/rss"`, `url = "https://u:p@example.org/rss"`, `url = "file:///etc/passwd"`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "sources.toml"), []byte("[[source]]\nid = \"rss:x\"\nkind = \"rss\"\nmode = \"context\"\n"+bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadNewsFeeds(dir); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestMarketPanels(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000)
	calls := 0
	exchange := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.Header.Get("X-MBX-APIKEY") != "" || r.URL.Query().Get("symbol") != "BTCUSDT" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`[[1,"2","3","1","2.5","9",300,"22",4,"5","11","0"]]`))
	}))
	defer exchange.Close()
	path := filepath.Join(t.TempDir(), "radar.json")
	clock := func() time.Time { return now }
	h := consoleWithSetup(newConsoleAuth("tok", "", "", clock), "", clock, nil, nil, nil, newMarketPanels(path, exchange.URL, clock))
	check := func(url, token string, code int, body string) {
		t.Helper()
		if w := callSetup(h, "GET", url, token, ""); w.Code != code || !strings.Contains(w.Body.String(), body) {
			t.Fatalf("%s: %d %s", url, w.Code, w.Body)
		}
	}
	check("/api/radar", "", 401, "")
	check("/api/radar", "tok", 200, `"available":false`)
	for text, code := range map[string]int{
		`{"at_ms":1699999990000,"scanned":3,"candidates":[{"candidate":{"symbol":"SOLUSDT","total":70}}]}`: 200,
		`{"at_ms":1700000000001}`: 503, `{}`: 503, `broken`: 503,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		want := `"available":false`
		if code == 200 {
			want = `"age_ms":10000`
		}
		check("/api/radar", "tok", code, want)
	}
	for range 2 {
		check("/api/candles?symbol=BTC", "tok", 200, `"candles":[[1,"2","3","1","2.5","22"]]`)
	}
	if calls != 1 {
		t.Fatalf("cache missed: %d calls", calls)
	}
	check("/api/candles?symbol=BTC%26limit=1", "tok", 400, "")
	check("/api/candles", "tok", 400, "")
	check("/api/candles?symbol=NOPE", "tok", 503, "")
	if w := callSetup(h, "POST", "/api/radar", "tok", "{}"); w.Code != 405 {
		t.Fatalf("POST radar: %d", w.Code)
	}
	off := consoleWithAuth(newConsoleAuth("tok", "", "", clock), "", clock, nil, nil)
	for _, p := range []string{"/api/radar", "/api/candles?symbol=BTC"} {
		if w := callSetup(off, "GET", p, "tok", ""); w.Code != 404 {
			t.Fatalf("%s without its flag: %d", p, w.Code)
		}
	}
}
