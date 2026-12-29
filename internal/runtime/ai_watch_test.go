package runtime

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPaperStatusRequiresBothLocksAndFreshReport(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	check := func(at time.Time, ready bool) {
		t.Helper()
		var out bytes.Buffer
		err := paperStatus(dir, at, &out)
		var state struct{ Ready bool }
		if json.Unmarshal(out.Bytes(), &state) != nil || state.Ready != ready || (err == nil) != ready {
			t.Fatalf("ready=%v got %s %v", ready, out.String(), err)
		}
	}
	check(now, false)
	if err := atomicJSON(filepath.Join(dir, "report.json"), map[string]any{"as_of_utc": now, "steps_completed": 1, "exchange_writes": 0}); err != nil {
		t.Fatal(err)
	}
	check(now, false)
	watch, err := acquirePaperLock(dir, "watch.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	if duplicate, err := acquirePaperLock(dir, "watch.lock"); err == nil {
		duplicate.Close()
		t.Fatal("duplicate supervisor")
	}
	check(now, false)
	worker, err := acquirePaperLock(dir, "paper.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	check(now, true)
	check(now.Add(81*time.Minute), false)
	halt := filepath.Join(dir, "HALT")
	if err := os.WriteFile(halt, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(now, false)
	if err := os.Remove(halt); err != nil {
		t.Fatal(err)
	}
	watch.Close()
	check(now, false)
}
