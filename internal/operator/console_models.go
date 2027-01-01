package operator

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"

	"tetik/i18n"
	"tetik/internal/config"
)

// modelPanel lets the owner pick a configured model for the paper Trader and the
// desk. The running process applies it before its next model call.
type modelPanel struct {
	config, root string
	secrets      *credentialStore
	mu           sync.Mutex
}

func (p *modelPanel) serve(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/models" {
		return false
	}
	fail := func(code int, key string) bool {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": i18n.Console(key)})
		return true
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	all, chosen, err := config.ModelOptions(p.config)
	if err != nil {
		return fail(http.StatusServiceUnavailable, "models_unavailable")
	}
	keys, err := p.secrets.status()
	if err != nil {
		return fail(http.StatusServiceUnavailable, "setup_store_unusable")
	}
	options := slices.DeleteFunc(all, func(o config.ModelOption) bool {
		return !slices.ContainsFunc(keys, func(k credentialStatus) bool { return k.ID == o.Provider && k.Configured })
	})
	saved, err := config.ReadModelChoices(p.root)
	if err != nil {
		if r.Method == http.MethodGet {
			return fail(http.StatusServiceUnavailable, "models_unavailable")
		}
		saved = map[string]config.ModelChoice{} // a new choice repairs the file
	}
	if r.Method == http.MethodPost {
		var body struct {
			Role   string `json:"role"`
			Model  string `json:"model"`
			Effort string `json:"effort"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		d.DisallowUnknownFields()
		if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF {
			return fail(http.StatusBadRequest, "models_invalid")
		}
		want := config.ModelChoice{Model: body.Model, Effort: body.Effort}
		if _, known := config.ModelRoles[body.Role]; !known || !want.Allowed(options) {
			return fail(http.StatusBadRequest, "models_invalid")
		}
		saved[body.Role] = want
		if err := config.WriteModelChoices(p.root, saved); err != nil {
			return fail(http.StatusServiceUnavailable, "models_unavailable")
		}
	}
	for role, c := range saved {
		if _, known := config.ModelRoles[role]; known {
			chosen[role] = c
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"options": options, "roles": chosen})
	return true
}
