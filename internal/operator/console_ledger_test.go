package operator

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetik/internal/ledger"
)

func TestKasaReferenceLedgerPanels(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.SQL().ExecContext(ctx, `
		INSERT INTO episodes(id,mode,opened_ms,closed_ms,pnl_micro_usd) VALUES(7,'paper',900,1000,-42),(8,'paper',800,NULL,NULL);
		INSERT INTO desks(id,trigger_id) VALUES(42,'trigger-one');
		INSERT INTO board(id,desk_id,ts_ms,author,type,body_json) VALUES(1,42,700,'fixture','Decision','{"ok":true}');
		INSERT INTO verdicts(id,desk_id,role,p_win) VALUES(1,42,'analyst',0.5);
		INSERT INTO source_cards(source,calls) VALUES('fixture-source',4);
		INSERT INTO ext_posts(source,msg_id,version,posted_ms,text,deleted) VALUES('rss:a','1',1,10,'old',0),('rss:a','1',2,10,'new',0),('rss:a','2',1,20,'gone',0),('rss:a','2',2,20,'gone',1);
		INSERT INTO lessons VALUES(1,'hypothesis text',NULL,'hypothesis',0,0);
		INSERT INTO daily_balances(day,close_micro_usd) VALUES('2026-01-01',19000000);`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AppendEvent(ctx, 900, "human", []byte(`{"human":{"halt":{"at":900,"reason":"fixture"}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	read, err := ledger.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	handler := consoleWithLedger("fixture-token", "", time.Now, nil, read)
	for _, tc := range []struct {
		method, url string
		authorized  bool
		code        int
		body        string
	}{
		{"GET", "/api/episodes", false, 401, ""},
		{"GET", "/api/episodes?limit=1", true, 200, `"net_micro_usdt":-42,"opened_at":900`},
		{"GET", "/api/episodes?limit=-1", true, 400, ""},
		{"GET", "/api/board", true, 200, `"body":{"ok":true}`},
		{"GET", "/api/desk/42", true, 200, `"role":"analyst"`},
		{"GET", "/api/desk/43", true, 404, ""},
		{"GET", "/api/sources", true, 200, `"source":"fixture-source"`},
		{"GET", "/api/posts", true, 200, `[{"at":10,"id":"1","source":"rss:a","text":"new"}]`},
		{"GET", "/api/learn", true, 200, `"arms":[],"experiments":[],"lessons":[`},
		{"GET", "/api/state", true, 200, `"balance_micro_usdt":19000000`},
		{"GET", "/api/state", true, 200, `"halted":true`},
		{"GET", "/api/state", true, 200, `"mode":"paper"`},
		{"GET", "/api/state", true, 200, `"open_episodes":1`},
		{"GET", "/api/system", true, 200, `"event_count":1`},
		{"GET", "/api/system", true, 200, `"feed":"missing"`},
		{"GET", "/api/system", true, 200, `"last_event":"human"`},
		{"POST", "/api/episodes", true, 405, ""},
		{"POST", "/api/state", true, 405, ""},
		{"POST", "/api/halt", true, 404, ""},
	} {
		r := httptest.NewRequest(tc.method, tc.url, http.NoBody)
		if tc.authorized {
			r.Header.Set("Authorization", "Bearer fixture-token")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("%s %s: got %d %s", tc.method, tc.url, w.Code, w.Body.String())
		}
	}
}
