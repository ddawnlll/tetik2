package operator

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"tetik/internal/ledger"
)

func TestTelegramPollAcceptsOnlyPrivateOwnerAndDeduplicates(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	var replies atomic.Int32
	message := func(id, date, chat, from int64, typ, text string) string {
		return fmt.Sprintf(`{"update_id":%d,"message":{"date":%d,"chat":{"id":%d,"type":%q},"from":{"id":%d},"text":%q}}`, id, date, chat, typ, from, text)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/getUpdates":
			fmt.Fprintf(w, `{"ok":true,"result":[%s,%s,%s,%s,%s]}`,
				message(10, now.Unix(), 8, 7, "private", "/resume"),
				message(11, now.Unix(), 7, 7, "group", "/resume"),
				message(12, now.Unix(), 7, 7, "private", "/halt fixture"),
				message(13, now.Unix()-500, 7, 7, "private", "/resume"),
				message(14, now.Unix(), 7, 7, "private", "/resume"))
		case "/sendMessage":
			var reply struct {
				Chat int64  `json:"chat_id"`
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&reply); err != nil || reply.Chat != 7 || reply.Text == "" {
				t.Errorf("invalid reply: %+v %v", reply, err)
			}
			replies.Add(1)
			fmt.Fprint(w, `{"ok":true}`)
		default:
			t.Errorf("unexpected method %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	db, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bot := paperTelegram{db: db, owner: 7, botID: 9, endpoint: server.URL, client: server.Client(), now: func() time.Time { return now }}
	for range 2 {
		if err := bot.poll(ctx, io.Discard, true); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := db.EventCount(ctx); err != nil || n != 2 {
		t.Fatalf("expected exactly halt and resume: %d %v", n, err)
	}
	if state, _, err := db.OwnerBrake(ctx, 0); err != nil || state != ledger.OwnerHaltHalted {
		t.Fatalf("running: %v %v", state, err)
	}
	if state, err := db.OwnerHalt(ctx); err != nil || state != ledger.OwnerHaltResumed {
		t.Fatalf("after restart: %v %v", state, err)
	}
	if n := replies.Load(); n != 4 {
		t.Fatalf("expected initial action replies and two stale resume refusals: %d", n)
	}
}
