// Package learning reads and scores measured lesson evidence, never changing
// the guard, policy or orders.
package learning

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"

	"tetik/internal/ledger"
)

type Lesson struct {
	ID              int64   `json:"id"`
	Text            string  `json:"text"`
	Scope           string  `json:"scope"`
	StoredStatus    string  `json:"stored_status"`
	LegacyStatus    string  `json:"legacy_status"` // from the counters, rule R0
	Status          string  `json:"status"`        // hypothesis, confirmed or revoked
	Support         uint32  `json:"support"`
	Contradict      uint32  `json:"contradict"`
	Confidence      float64 `json:"confidence"`
	CandidateID     string  `json:"candidate_id,omitempty"`
	Universe        string  `json:"universe,omitempty"`
	Direction       string  `json:"direction,omitempty"`
	DataSource      string  `json:"data_source,omitempty"`
	StrategyVersion string  `json:"strategy_version,omitempty"`
	ValidFromMS     int64   `json:"valid_from_ms,omitempty"`
	ValidUntilMS    int64   `json:"valid_until_ms,omitempty"`
}

// Recall returns a bounded list of recent lessons from the compatible ledger,
// whatever their status. Scope is exact rather than a fuzzy inference about
// where a lesson applies.
func Recall(ctx context.Context, db *ledger.DB, scope string, limit int) ([]Lesson, error) {
	return lessons(ctx, db, scope, limit, false, nil)
}

// Recallable returns only the lessons that the Trader may see: those whose
// latest verdict is a confirmation by an approved experiment.
func Recallable(ctx context.Context, db *ledger.DB, scope string, limit int) ([]Lesson, error) {
	return lessons(ctx, db, scope, limit, true, nil)
}

// RecallableForUniverse returns up to limit confirmed lessons compatible with
// the target trading universe (e.g. "BTCUSDT" vs "altcoins") and valid at
// nowMS (when nowMS > 0). Filtering is applied before the limit so newer
// altcoin-only or expired lessons never hide older valid BTCUSDT lessons.
func RecallableForUniverse(ctx context.Context, db *ledger.DB, scope, universe string, nowMS int64, limit int) ([]Lesson, error) {
	return lessons(ctx, db, scope, limit, true, func(l Lesson) bool {
		if !lessonMatchesUniverse(l, universe) {
			return false
		}
		if nowMS > 0 && l.ValidFromMS > 0 && nowMS < l.ValidFromMS {
			return false
		}
		if nowMS > 0 && l.ValidUntilMS > 0 && nowMS > l.ValidUntilMS {
			return false
		}
		return true
	})
}

func lessonMatchesUniverse(l Lesson, target string) bool {
	if target == "" {
		return true
	}
	if strings.EqualFold(target, "BTCUSDT") {
		if strings.EqualFold(l.Universe, "altcoins") || strings.Contains(l.CandidateID, "|btc_aligned|") || strings.Contains(l.Text, "btc_aligned") {
			return false
		}
	}
	if l.Universe == "" || l.Universe == "all" || l.Universe == "quarterly_universe" {
		return true
	}
	return strings.EqualFold(l.Universe, target)
}

func lessons(ctx context.Context, db *ledger.DB, scope string, limit int, confirmedOnly bool, match func(Lesson) bool) ([]Lesson, error) {
	if limit < 1 || limit > 100 || len(scope) > 128 {
		return nil, errors.New("invalid lesson recall limits")
	}
	// The verdict and metadata tables exist only after the first import.
	var verdictTable, metaTable bool
	if err := db.SQL().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='go_lesson_verdict')`).Scan(&verdictTable); err != nil {
		return nil, err
	}
	if err := db.SQL().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='go_lesson_meta')`).Scan(&metaTable); err != nil {
		return nil, err
	}
	verdict := `'hypothesis'`
	candExpr := `''`
	if verdictTable {
		verdict = `coalesce((SELECT result FROM go_lesson_verdict v WHERE v.lesson_id=lessons.id ORDER BY v.id DESC LIMIT 1),'hypothesis')`
		candExpr = `coalesce((SELECT candidate_id FROM go_lesson_verdict v WHERE v.lesson_id=lessons.id ORDER BY v.id DESC LIMIT 1),'')`
	}
	metaCols := `'', '', '', '', 0, 0`
	metaJoin := ``
	if metaTable {
		metaCols = `coalesce(m.universe,''), coalesce(m.direction,''), coalesce(m.data_source,''), coalesce(m.strategy_version,''), coalesce(m.valid_from_ms,0), coalesce(m.valid_until_ms,0)`
		metaJoin = ` LEFT JOIN go_lesson_meta m ON m.lesson_id=lessons.id`
	}
	query := `SELECT lessons.id,substr(lessons.text,1,512),substr(lessons.scope,1,128),lessons.status,lessons.support,lessons.contradict,` +
		verdict + ` AS verdict,` + candExpr + `,` + metaCols +
		` FROM lessons` + metaJoin +
		` WHERE (?='' OR lessons.scope=?) AND (NOT ? OR verdict='confirmed') ORDER BY lessons.id DESC`
	var rows *sql.Rows
	var err error
	if match == nil {
		rows, err = db.SQL().QueryContext(ctx, query+` LIMIT ?`, scope, scope, confirmedOnly, limit)
	} else {
		rows, err = db.SQL().QueryContext(ctx, query, scope, scope, confirmedOnly)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Lesson, 0, limit)
	for rows.Next() {
		var l Lesson
		if err := rows.Scan(&l.ID, &l.Text, &l.Scope, &l.StoredStatus, &l.Support, &l.Contradict, &l.Status,
			&l.CandidateID, &l.Universe, &l.Direction, &l.DataSource, &l.StrategyVersion, &l.ValidFromMS, &l.ValidUntilMS); err != nil {
			return nil, err
		}
		if match != nil && !match(l) {
			continue
		}
		l.Confidence = Confidence(l.Support, l.Contradict)
		l.LegacyStatus = classify(l.Support, l.Contradict, l.Confidence)
		out = append(out, l)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

func classify(support, contradict uint32, lower float64) string {
	evidence := uint64(support) + uint64(contradict)
	switch {
	case evidence < 10:
		return "hypothesis"
	case lower <= 0.5:
		return "retired"
	case evidence >= 30:
		return "core"
	default:
		return "supported"
	}
}

// Confidence is the 5th percentile of Beta(1+support,1+contradict) with a
// uniform prior. It is probabilistic evidence, not a trading or money value.
func Confidence(support, contradict uint32) float64 {
	a, b := float64(support)+1, float64(contradict)+1
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	lo, hi := 0.0, 1.0
	for range 56 {
		x := (lo + hi) / 2
		front := math.Exp(lab - la - lb + a*math.Log(x) + b*math.Log1p(-x))
		var value float64
		if x < (a+1)/(a+b+2) {
			value = front * betaFraction(x, a, b) / a
		} else {
			value = 1 - front*betaFraction(1-x, b, a)/b
		}
		if math.IsNaN(value) {
			return 0
		}
		if value < 0.05 {
			lo = x
		} else {
			hi = x
		}
	}
	return (lo + hi) / 2
}

func betaFraction(x, a, b float64) float64 {
	const tiny = 1e-30
	nonzero := func(v float64) float64 {
		if math.Abs(v) < tiny {
			return math.Copysign(tiny, v)
		}
		return v
	}
	c, d := 1.0, 1/nonzero(1-(a+b)*x/(a+1))
	h := d
	for i := 1; i <= 300; i++ {
		m := float64(i)
		for _, n := range [2]float64{m * (b - m) * x / ((a + 2*m - 1) * (a + 2*m)), -(a + m) * (a + b + m) * x / ((a + 2*m) * (a + 2*m + 1))} {
			d = 1 / nonzero(1+n*d)
			c = nonzero(1 + n/c)
			h *= d * c
		}
		if math.Abs(d*c-1) < 3e-16 {
			break
		}
	}
	return h
}
