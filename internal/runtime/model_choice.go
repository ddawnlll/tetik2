package runtime

import (
	"errors"
	"log"
	"time"

	cfg "tetik/internal/config"
)

// modelSwitch applies the owner's choice between two model calls. An unreadable
// or refused choice never changes the running model.
type modelSwitch struct {
	config, root, id string
	applied          cfg.ModelChoice // zero: the default of models.toml
	refused          string
}

// next returns the choice to load, and false when nothing changed.
func (m *modelSwitch) next() (cfg.ModelChoice, bool) {
	if m == nil {
		return cfg.ModelChoice{}, false
	}
	choices, err := cfg.ReadModelChoices(m.root)
	if err != nil {
		m.refuse(err)
		return cfg.ModelChoice{}, false
	}
	want := choices[m.id]
	if want == m.applied {
		m.refused = ""
		return want, false
	}
	if want != (cfg.ModelChoice{}) {
		options, _, err := cfg.ModelOptions(m.config)
		if err == nil && !want.Allowed(options) {
			err = errors.New("the chosen model is not configured")
		}
		if err != nil {
			m.refuse(err)
			return want, false
		}
	}
	return want, true
}

func (m *modelSwitch) refuse(err error) {
	if m.refused != err.Error() {
		log.Printf("model choice for %s refused: %v", m.id, err)
		m.refused = err.Error()
	}
}

// refreshModel runs while no wake is in flight; the caller holds s.mu.
func (s *shadow) refreshModel() {
	want, changed := s.choice.next()
	if !changed {
		return
	}
	model, effort, tokens, prices, budget, client, err := loadModel(s.choice.config, s.role, want)
	if err != nil {
		s.choice.refuse(err)
		return
	}
	s.model, s.reasoningEffort, s.maxTokens, s.prices, s.budget, s.client = model, effort, tokens, prices, budget, client
	// The old provider's wait does not apply, and its replies may carry fields
	// another provider rejects.
	s.modelFailures, s.modelRetryAt, s.modelError = 0, time.Time{}, nil
	if len(s.thread) > 1 {
		s.thread = s.thread[:1]
	}
	s.choice.applied, s.choice.refused = want, ""
	log.Printf("trader model is now %s (%s)", model, effort)
}

func (d *desk) refreshModel() {
	want, changed := d.choice.next()
	if !changed {
		return
	}
	model, effort, tokens, prices, budget, client, err := loadModel(d.choice.config, cfg.ModelRoles["desk"], want)
	if err != nil {
		d.choice.refuse(err)
		return
	}
	d.model, d.effort, d.tokens, d.prices, d.budget, d.client = model, effort, tokens, prices, budget, client
	d.choice.applied, d.choice.refused = want, ""
	log.Printf("desk model is now %s (%s)", model, effort)
}
