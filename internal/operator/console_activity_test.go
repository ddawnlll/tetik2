package operator

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"tetik/internal/ledger"
)

func TestActivityListsDecisionsAndMergesOutages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := ledger.OpenDurable(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	add := func(at int64, kind, body string) {
		t.Helper()
		if _, err := db.AppendEvent(t.Context(), at, kind, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	first := `{"candles_1m":[1],"state":{"last_decision":{"at_ms":5,"text":"wait","model":"m","actions":["preflight: too_small"]}}}`
	add(1, "shadow_observation", `{"state":{"last_decision":null}}`)
	add(10, "shadow_observation", first)
	add(11, "shadow_model_retry", `{"reason":"provider_failure"}`)
	add(12, "shadow_observation", first) // the same decision again
	add(13, "shadow_model_retry", `{"reason":"provider_quota","limit":"weekly","resets_at_ms":99}`)
	add(14, "human", `{"human":{}}`)
	read, err := ledger.OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	handler := consoleWithLedger("fixture-token", "", time.Now, nil, read)
	get := func() (items []activityItem) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/activity", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatalf("no token: %d", w.Code)
		}
		r.Header.Set("Authorization", "Bearer fixture-token")
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil || w.Code != 200 {
			t.Fatalf("%d %v", w.Code, err)
		}
		return items
	}
	got := get()
	if len(got) != 2 || got[0].Limit != "weekly" || got[0].Count != 2 || got[0].Since != 11 || got[1].Text != "wait" || got[1].Actions[0] != "preflight: too_small" {
		t.Fatalf("%+v", got)
	}
	add(20, "shadow_observation", `{"state":{"last_decision":{"at_ms":19,"text":"short","model":"m"}}}`)
	if got = get(); len(got) != 3 || got[0].Text != "short" {
		t.Fatalf("new decision is missing: %+v", got)
	}
}
