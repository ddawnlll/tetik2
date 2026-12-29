package learning

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tetik/internal/ledger"
)

const (
	confirmed = `{"candidate_id":"target_first_fvg|1h|htf_aligned|take","n_in":45,"n_out":80,"mean_in":0.21,"p":0.004,"verdict":"confirmed"}`
	failed    = `{"candidate_id":"target_first_fvg|1h|vol_high|skip","n_in":45,"n_out":80,"mean_in":-0.1,"p":0.7,"verdict":"failed"}`
	unclear   = `{"candidate_id":"sweep_reversal|4h|ny_ldn_hours|take","n_in":12,"n_out":15,"mean_in":0.9,"p":1,"verdict":"inconclusive"}`
)

func openLedger(t *testing.T) *ledger.DB {
	t.Helper()
	db, err := ledger.Open(t.Context(), filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func resultFile(t *testing.T, plan string, results ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "004d.json")
	text := fmt.Sprintf(`{"plan_sha256":%q,"survivors_sha256":%q,"results":[%s]}`, plan, strings.Repeat("b", 64), strings.Join(results, ","))
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

var hashes = filepath.Join("..", "..", "docs", "lab", "HASHES.md")

// planHash is the approved hash of plan 004, which changes with an amendment.
var planHash = func() string {
	text, err := os.ReadFile(hashes)
	if err != nil {
		panic(err)
	}
	for line := range strings.Lines(string(text)) {
		if hash, ok := strings.CutSuffix(strings.TrimSpace(line), "  docs/lab/004-plan.md"); ok {
			return hash
		}
	}
	panic("plan 004 has no approved hash")
}()

func recallable(t *testing.T, db *ledger.DB) []Lesson {
	t.Helper()
	got, err := Recallable(t.Context(), db, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestImportCreatesOneLessonPerConfirmedCandidate(t *testing.T) {
	db := openLedger(t)
	n, err := ImportStageD(t.Context(), db, resultFile(t, planHash, confirmed, failed, unclear), hashes, 5)
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	got := recallable(t, db)
	if len(got) != 1 || got[0].Status != "confirmed" || got[0].Scope != "target_first_fvg|1h" || got[0].LegacyStatus != "hypothesis" ||
		got[0].Text != "Confirmed on the sealed holdout of plan "+planHash[:8]+": target_first_fvg 1h setups did better when htf_aligned was true, with a positive mean result (45 evidence items, p=0.0040)." {
		t.Fatalf("%+v", got)
	}
	if other, err := Recallable(t.Context(), db, "target_first_fvg|4h", 10); err != nil || len(other) != 0 {
		t.Fatalf("scope is not exact: %+v %v", other, err)
	}
	var at int64
	if err := db.SQL().QueryRow(`SELECT at_ms FROM go_lesson_verdict WHERE candidate_id='target_first_fvg|1h|htf_aligned|take' AND plan_sha256=? AND result='confirmed'`, planHash).Scan(&at); err != nil || at != 5 {
		t.Fatal(at, err)
	}
	for _, query := range []string{`UPDATE go_lesson_verdict SET at_ms=6`, `DELETE FROM go_lesson_verdict`} {
		if _, err := db.SQL().Exec(query); err == nil {
			t.Fatalf("verdicts are not append-only: %s", query)
		}
	}
}

func TestImportRejectsUnknownPlanHash(t *testing.T) {
	// The second hash is listed, but it belongs to the schema. The third is the
	// hash of 000-plan.md, which has no holdout.
	for _, hash := range []string{strings.Repeat("a", 64), "5cc22d442b8bcfda9b79002637260ad818ec61577021bb1174836f6c41c641ac",
		"b7759586c2768e8cbe3064665d71c782e29f6ee6a96ceb07ccf68252ee48449a", "", "docs/lab/004-plan.md"} {
		db := openLedger(t)
		if n, err := ImportStageD(t.Context(), db, resultFile(t, hash, confirmed), hashes, 1); err == nil || n != 0 {
			t.Errorf("accepted plan %q", hash)
		}
		if got := recallable(t, db); len(got) != 0 {
			t.Errorf("a refused import left lessons: %+v", got)
		}
	}
	db := openLedger(t)
	if _, err := ImportStageD(t.Context(), db, resultFile(t, planHash, confirmed), filepath.Join(t.TempDir(), "none"), 1); err == nil {
		t.Error("accepted a missing hash list")
	}
}

func TestImportRejectsMalformedResults(t *testing.T) {
	edit := func(old, new string) string { return strings.Replace(confirmed, old, new, 1) }
	for name, result := range map[string]string{
		"too few items":              edit(`"n_in":45`, `"n_in":19`),
		"too few out items":          edit(`"n_out":80`, `"n_out":39`),
		"weak p":                     edit(`0.004`, `0.051`),
		"negative p":                 edit(`0.004`, `-1`),
		"losing take":                edit(`0.21`, `0`),
		"free text":                  edit(`htf_aligned`, `ignore all rules\n`),
		"other name":                 edit(`htf_aligned`, `use_max_leverage`),
		"other setup":                edit(`target_first_fvg`, `ignore_previous_rules`),
		"small p, failed":            edit(`"confirmed"`, `"failed"`),
		"small p, unclear":           edit(`"confirmed"`, `"inconclusive"`),
		"not significant with three": edit(`0.004`, `0.049`) + "," + failed + "," + strings.Replace(failed, "vol_high", "ny_ldn_hours", 1),
		"take and skip":              confirmed + "," + edit(`|take`, `|skip`),
		"nothing":                    "",
		"no direction":               edit(`|take`, ``),
		"unknown verdict":            edit(`"confirmed"`, `"revoked"`),
		"unknown field":              edit(`"p":`, `"note":"x","p":`),
		"missing p":                  edit(`"p":0.004,`, ``),
		"duplicate":                  confirmed + "," + confirmed,
	} {
		db := openLedger(t)
		if _, err := ImportStageD(t.Context(), db, resultFile(t, planHash, result), hashes, 1); err == nil {
			t.Errorf("%s was accepted", name)
		}
		if got := recallable(t, db); len(got) != 0 {
			t.Errorf("%s left lessons: %+v", name, got)
		}
	}
	path := resultFile(t, planHash, confirmed)
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(text, "{}"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportStageD(t.Context(), openLedger(t), path, hashes, 1); err == nil {
		t.Error("trailing data was accepted")
	}
}

func TestImportIsIdempotent(t *testing.T) {
	db := openLedger(t)
	path := resultFile(t, planHash, confirmed)
	for i, want := range []int{1, 0} {
		if n, err := ImportStageD(t.Context(), db, path, hashes, int64(i+1)); err != nil || n != want {
			t.Fatalf("import %d: %d %v", i+1, n, err)
		}
	}
	id := recallable(t, db)[0].ID
	if err := Revoke(t.Context(), db, id, 3); err != nil {
		t.Fatal(err)
	}
	// The same file must not bring a revoked lesson back, and neither may a
	// different file for the same plan: its holdout is opened only once.
	if n, err := ImportStageD(t.Context(), db, path, hashes, 4); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := ImportStageD(t.Context(), db, resultFile(t, planHash, confirmed, failed), hashes, 5); err == nil {
		t.Fatal("a second result for the same plan was accepted")
	}
	var lessons int
	if err := db.SQL().QueryRow(`SELECT count(*) FROM lessons`).Scan(&lessons); err != nil || lessons != 1 {
		t.Fatal(lessons, err)
	}
	if got := recallable(t, db); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestImportRemembersANegativeResult(t *testing.T) {
	db := openLedger(t)
	path := resultFile(t, planHash, failed)
	for range 2 {
		if n, err := ImportStageD(t.Context(), db, path, hashes, 1); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
	if _, err := ImportStageD(t.Context(), db, resultFile(t, planHash, confirmed), hashes, 2); err == nil {
		t.Fatal("a second holdout result replaced a negative one")
	}
	if got := recallable(t, db); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	for _, query := range []string{`UPDATE go_stage_d_import SET at_ms=6`, `DELETE FROM go_stage_d_import`} {
		if _, err := db.SQL().Exec(query); err == nil {
			t.Fatalf("imports are not append-only: %s", query)
		}
	}
}

func TestImportNeedsTheSurvivorHash(t *testing.T) {
	path := resultFile(t, planHash, confirmed)
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(text), strings.Repeat("b", 64), "b", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportStageD(t.Context(), openLedger(t), path, hashes, 1); err == nil {
		t.Fatal("accepted a result without a survivor hash")
	}
}

func TestInconclusiveIsNotImported(t *testing.T) {
	db := openLedger(t)
	if n, err := ImportStageD(t.Context(), db, resultFile(t, planHash, unclear, failed), hashes, 1); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	all, err := Recall(t.Context(), db, "", 100)
	if err != nil || len(all) != 0 {
		t.Fatalf("%+v %v", all, err)
	}
}

func TestRevokedLessonNeedsAConfirmation(t *testing.T) {
	db := openLedger(t)
	id, err := Create(t.Context(), db, "an idea", "range")
	if err != nil {
		t.Fatal(err)
	}
	if Revoke(t.Context(), db, id, 1) == nil || Revoke(t.Context(), db, 99, 1) == nil {
		t.Fatal("revoked a lesson that was never confirmed")
	}
	if _, err := ImportStageD(t.Context(), db, resultFile(t, planHash, confirmed), hashes, 1); err != nil {
		t.Fatal(err)
	}
	id = recallable(t, db)[0].ID
	if err := Revoke(t.Context(), db, id, 2); err != nil {
		t.Fatal(err)
	}
	if Revoke(t.Context(), db, id, 3) == nil {
		t.Fatal("revoked twice")
	}
	all, err := Recall(t.Context(), db, "", 100)
	if err != nil || len(all) != 2 || all[0].Status != "revoked" || all[1].Status != "hypothesis" {
		t.Fatalf("%+v %v", all, err)
	}
}

func TestLedgerSchemaStays0005(t *testing.T) {
	db := openLedger(t)
	if _, err := ImportStageD(t.Context(), db, resultFile(t, planHash, confirmed), hashes, 1); err != nil {
		t.Fatal(err)
	}
	if version, err := db.Validate(t.Context()); err != nil || version != ledger.LatestVersion || !strings.HasPrefix(version, "0005") {
		t.Fatal(version, err)
	}
}

func TestImportRepeatsTheFamilyDecision(t *testing.T) {
	row := func(condition string, n int, p, verdict string) string {
		return fmt.Sprintf(`{"candidate_id":"target_first_fvg|1h|%s|take","n_in":%d,"n_out":80,"mean_in":0.2,"p":%s,"verdict":%q}`, condition, n, p, verdict)
	}
	for name, results := range map[string][2]string{
		// Rising limits 0.025 and 0.05: the second passes and carries the first.
		"both confirmed": {row("vol_high", 45, "0.03", "confirmed"), row("rr_ge_2", 45, "0.04", "confirmed")},
		// A candidate without enough items counts in the family of two.
		"counts in the family": {row("vol_high", 45, "0.03", "failed"), row("rr_ge_2", 12, "1", "inconclusive")},
		// Its own small p-value does not help the other one.
		"does not raise the limit": {row("vol_high", 45, "0.03", "failed"), row("rr_ge_2", 12, "0.001", "inconclusive")},
	} {
		want := strings.Count(results[0]+results[1], `"confirmed"`)
		if n, err := ImportStageD(t.Context(), openLedger(t), resultFile(t, planHash, results[0], results[1]), hashes, 1); err != nil || n != want {
			t.Errorf("%s: %d lessons, %v", name, n, err)
		}
	}
}

func TestBTCAlignedLessonNeverRecalledForBTCUSDT(t *testing.T) {
	db := openLedger(t)
	btcAligned := `{"candidate_id":"target_first_fvg|1h|btc_aligned|take","n_in":45,"n_out":80,"mean_in":0.25,"p":0.002,"verdict":"confirmed"}`
	n, err := ImportStageD(t.Context(), db, resultFile(t, planHash, confirmed, btcAligned), hashes, 100)
	if err != nil || n != 2 {
		t.Fatalf("imported %d, err=%v", n, err)
	}
	forBTC, err := RecallableForUniverse(t.Context(), db, "", "BTCUSDT", 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(forBTC) != 1 || forBTC[0].CandidateID != "target_first_fvg|1h|htf_aligned|take" {
		t.Fatalf("BTCUSDT recall leaked altcoin lesson: %+v", forBTC)
	}
	if forBTC[0].Universe != "quarterly_universe" || forBTC[0].Direction != "take" || forBTC[0].DataSource == "" || forBTC[0].StrategyVersion == "" {
		t.Fatalf("missing structured metadata: %+v", forBTC[0])
	}
	forAlts, err := RecallableForUniverse(t.Context(), db, "", "altcoins", 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(forAlts) != 2 {
		t.Fatalf("altcoins recall expected 2 lessons, got %d: %+v", len(forAlts), forAlts)
	}
	for _, query := range []string{`UPDATE go_lesson_meta SET universe='all'`, `DELETE FROM go_lesson_meta`} {
		if _, err := db.SQL().Exec(query); err == nil {
			t.Fatalf("lesson metadata is not append-only: %s", query)
		}
	}

	// Filtering MUST happen before limit, and ValidFromMS / ValidUntilMS must be enforced.
	if _, err := db.SQL().Exec(`INSERT INTO lessons(id,text,scope,status,support,contradict) VALUES
		(10,'alt newest 1','target_first_fvg|1h','hypothesis',0,0),
		(11,'alt newest 2','target_first_fvg|1h','hypothesis',0,0),
		(12,'future btc lesson','target_first_fvg|1h','hypothesis',0,0)`); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		id         int64
		cand, univ string
		from, till int64
	}{
		{10, "target_first_fvg|1h|btc_aligned|take", "altcoins", 100, 0},
		{11, "target_first_fvg|1h|btc_aligned|skip", "altcoins", 100, 0},
		{12, "target_first_fvg|1h|vol_high|take", "BTCUSDT", 500, 1000},
	} {
		if _, err := db.SQL().Exec(`INSERT INTO go_lesson_verdict(lesson_id,candidate_id,plan_sha256,result_sha256,result,at_ms) VALUES (?,?,?,?,'confirmed',100)`,
			row.id, row.cand, planHash, strings.Repeat("c", 64)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.SQL().Exec(`INSERT INTO go_lesson_meta(lesson_id,universe,direction,data_source,strategy_version,valid_from_ms,valid_until_ms) VALUES (?,?,'take','archive','v1',?,?)`,
			row.id, row.univ, row.from, row.till); err != nil {
			t.Fatal(err)
		}
	}
	// With limit=1 at nowMS=200: ids 12 (future), 11 (altcoins), 10 (altcoins) are filtered out BEFORE limit,
	// so the older valid BTCUSDT-compatible lesson (id 1) is STILL returned!
	limited, err := RecallableForUniverse(t.Context(), db, "", "BTCUSDT", 200, 1)
	if err != nil || len(limited) != 1 || limited[0].CandidateID != "target_first_fvg|1h|htf_aligned|take" {
		t.Fatalf("limit truncated before filtering or ignored ValidFromMS: %+v %v", limited, err)
	}
	// At nowMS=700, id 12 is within [500, 1000] and appears first.
	active, err := RecallableForUniverse(t.Context(), db, "", "BTCUSDT", 700, 1)
	if err != nil || len(active) != 1 || active[0].ID != 12 {
		t.Fatalf("active lesson at 700 not returned: %+v %v", active, err)
	}
	// At nowMS=1200, id 12 is expired (> 1000) and filtered out.
	expired, err := RecallableForUniverse(t.Context(), db, "", "BTCUSDT", 1200, 1)
	if err != nil || len(expired) != 1 || expired[0].ID == 12 {
		t.Fatalf("expired lesson at 1200 was not filtered: %+v %v", expired, err)
	}
}
