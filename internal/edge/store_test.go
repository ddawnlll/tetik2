package edge

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSchemaMatchesApprovedFile(t *testing.T) {
	approved, err := os.ReadFile(filepath.Join("..", "..", "docs", "lab", "004-schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(approved, []byte(schemaSQL)) {
		t.Fatal("internal/edge/schema.sql differs from docs/lab/004-schema.sql")
	}
}

func TestDigestCoversEverythingButCreationTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "episodes.sqlite")
	db, err := createEpisodes(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hash := strings.Repeat("a", 64)
	if _, err := db.Exec(`INSERT INTO runs VALUES (1,'plan',?,?,?,'{}',1)`, hash, hash, strings.Repeat("b", 40)); err != nil {
		t.Fatal(err)
	}
	digest := func() string {
		t.Helper()
		d, err := Digest(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	first := digest()
	if _, err := db.Exec(`UPDATE runs SET created_ms = 2`); err != nil {
		t.Fatal(err)
	}
	if digest() != first {
		t.Fatal("the creation time changed the digest")
	}
	for _, change := range []string{
		`UPDATE runs SET params_json = '{"a":1}'`,
		`INSERT INTO universe VALUES ('BTCUSDT', 1, 2, 1, 3)`,
		`INSERT INTO candidates VALUES ('a', 'sweep_reversal', '1h', 'x', 1)`,
		`INSERT INTO candidates VALUES ('b', 'sweep_reversal', '1h', 'y', 1)`,
		`UPDATE candidates SET condition_id = 'z' WHERE candidate_id = 'b'`,
		`INSERT INTO signals VALUES (1,1,'X','sweep_reversal','1h','long',0,100,'c','discovery',10,9,12,1,'armed',NULL,'{}')`,
		`INSERT INTO signals VALUES (2,1,'X','sweep_reversal','1h','long',5,100,'c','discovery',10,9,12,1,'armed',NULL,'{"a":1}')`,
		`INSERT INTO conditions VALUES (1,'x',1,0)`,
		`INSERT INTO conditions VALUES (2,'x',NULL,NULL)`,
		`INSERT INTO outcomes (signal_id, run_id, fill) VALUES (1,1,'expired')`,
		`INSERT INTO holdout_opens VALUES (1,1,'[]','fixture')`,
	} {
		if _, err := db.Exec(change); err != nil {
			t.Fatal(err)
		}
		next := digest()
		if next == first {
			t.Fatalf("not covered by the digest: %s", change)
		}
		first = next
	}
}

func TestCountsReportItems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "episodes.sqlite")
	db, err := createEpisodes(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hash := strings.Repeat("a", 64)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO runs VALUES (1,'plan',?,?,?,'{}',1)`, hash, hash, strings.Repeat("b", 40))
	for _, c := range Candidates() {
		exec(`INSERT INTO candidates VALUES (?,?,?,?,?)`, c.ID, c.Setup, c.Timeframe, c.Condition, c.Direction)
	}
	// 60 days in condition with two signals each, 210 days out of it, one day
	// with an unknown value, and rows of another split or status.
	id := 0
	add := func(cluster int, split, status string, value any) {
		id++
		var reason any
		if status == "rejected" {
			reason = "rr_below_1"
		}
		exec(`INSERT INTO signals VALUES (?,1,'X','sweep_reversal','1h','long',?,100000,?,?,10,9,12,1,?,?,'{}')`, id, id, cluster, split, status, reason)
		exec(`INSERT INTO conditions VALUES (?,'vol_high',?,?)`, id, value, 0)
	}
	for day := range 60 {
		add(day, "discovery", "armed", 1)
		add(day, "discovery", "armed", 1)
	}
	for day := range 210 {
		add(day, "discovery", "armed", 0)
	}
	add(500, "discovery", "armed", nil)
	add(501, "discovery", "rejected", 1)
	add(502, "holdout", "armed", 1)
	var out strings.Builder
	if err := WriteCounts(t.Context(), path, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| `sweep_reversal / 1h / vol_high / take` | 60 | 210 |  |",
		"| `sweep_reversal / 4h / vol_high / take` | 0 | 0 | UNDERPOWERED (upper bound) |",
		"70 of 72 candidates are underpowered",
		"| sweep_reversal | 1h | discovery | armed |  | 331 |",
		"| sweep_reversal | 1h | discovery | rejected | rr_below_1 | 1 |",
		"| vol_high | 1h | 333 | 1 |",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report has no line %s", want)
		}
	}
}
