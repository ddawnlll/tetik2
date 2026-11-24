package learning

import (
	"math"
	"path/filepath"
	"testing"

	"tetik/internal/ledger"
)

func TestLessonLifecycleAndExactScope(t *testing.T) {
	for _, tc := range []struct {
		s, c   uint32
		status string
	}{{0, 0, "hypothesis"}, {9, 0, "hypothesis"}, {10, 0, "supported"}, {30, 0, "core"}, {15, 15, "retired"}, {30, 60, "retired"}} {
		if got := classify(tc.s, tc.c, Confidence(tc.s, tc.c)); got != tc.status {
			t.Fatalf("%+v: %s", tc, got)
		}
	}
	for _, n := range []uint32{0, 10, 30, 1000} {
		if got, want := Confidence(n, 0), math.Pow(0.05, 1/float64(n+1)); math.Abs(got-want) > 1e-12 {
			t.Fatalf("confidence %d: %g != %g", n, got, want)
		}
	}
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().ExecContext(ctx, `INSERT INTO lessons VALUES(1,'first','range','hypothesis',14,0),(2,'second','trend','core',30,50)`); err != nil {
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
	got, err := Recall(ctx, read, "range", 1)
	if err != nil || len(got) != 1 || got[0].ID != 1 || got[0].Status != "supported" || got[0].StoredStatus != "hypothesis" {
		t.Fatalf("%+v %v", got, err)
	}
}
