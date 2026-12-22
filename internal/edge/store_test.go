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
