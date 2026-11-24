// Package learning reads and scores measured lesson evidence, never changing
// the guard, policy or orders.
package learning

import (
	"context"
	"errors"
	"math"

	"tetik/internal/ledger"
)

type Lesson struct {
	ID           int64   `json:"id"`
	Text         string  `json:"text"`
	Scope        string  `json:"scope"`
	StoredStatus string  `json:"stored_status"`
	Status       string  `json:"status"`
	Support      uint32  `json:"support"`
	Contradict   uint32  `json:"contradict"`
	Confidence   float64 `json:"confidence"`
}

// Recall returns a bounded list of recent lessons from the compatible ledger.
// Scope is exact rather than a fuzzy inference about where a lesson applies.
func Recall(ctx context.Context, db *ledger.DB, scope string, limit int) ([]Lesson, error) {
	if limit < 1 || limit > 100 || len(scope) > 128 {
		return nil, errors.New("invalid lesson recall limits")
	}
	rows, err := db.SQL().QueryContext(ctx, `SELECT id,substr(text,1,512),substr(scope,1,128),status,support,contradict
		FROM lessons WHERE (?='' OR scope=?) ORDER BY id DESC LIMIT ?`, scope, scope, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Lesson, 0, limit)
	for rows.Next() {
		var l Lesson
		if err := rows.Scan(&l.ID, &l.Text, &l.Scope, &l.StoredStatus, &l.Support, &l.Contradict); err != nil {
			return nil, err
		}
		l.Confidence = Confidence(l.Support, l.Contradict)
		l.Status = classify(l.Support, l.Contradict, l.Confidence)
		out = append(out, l)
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
