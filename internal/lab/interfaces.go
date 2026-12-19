// This file defines the learning-rule test contracts for the lab harness.
//
// A World produces episodes with known ground truth; a Learner consumes one
// evidence item at a time and reports newly promoted lesson ids. Experiments
// compare learners on identical worlds and seeds without changing production
// packages.
package lab

// Observation is one measured evidence item fed to a Learner.
type Observation struct {
	LessonID    string  `json:"lesson_id"`
	EpisodeID   string  `json:"episode_id"`
	TimestampMS int64   `json:"timestamp_ms"`
	Cluster     string  `json:"cluster,omitempty"`
	InCondition bool    `json:"in_condition"`
	Support     bool    `json:"support"`
	NetR        float64 `json:"net_r"`
}

// Truth is the known ground truth of one lesson candidate in a World.
type Truth struct {
	LessonID    string  `json:"lesson_id"`
	TrueEffectR float64 `json:"true_effect_r"`
	InCondition bool    `json:"in_condition"`
}

// Dataset is one deterministic World draw with its ground truth.
type Dataset struct {
	LessonIDs    []string         `json:"lesson_ids"`
	Observations []Observation    `json:"observations"`
	Truth        map[string]Truth `json:"truth"`
}

// Learner feeds on evidence items and reports newly promoted lesson ids.
//
// Observe is called once per evidence item in chronological order. It returns
// only lesson ids promoted by that item, not lessons promoted earlier.
type Learner interface {
	ID() string
	Observe(item Observation) []string
}

// World produces episodes with known ground truth for one explicit seed.
//
// Generate must be deterministic: the same seed and parameters produce the
// same Dataset byte-for-byte. It must not use network, exchange or LLM calls.
type World interface {
	ID() string
	Generate(seed uint64) (Dataset, error)
}
