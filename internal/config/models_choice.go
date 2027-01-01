package config

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
)

// ModelChoiceFile holds the owner's model selection inside the paper directory.
// It names models only; keys, prices and limits stay in models.toml (ADR 0024).
const ModelChoiceFile = "model-choice.json"

// ModelRoles maps the names shown to the owner to roles in models.toml.
var ModelRoles = map[string]string{"trader": "trader", "desk": "structure"}

// ModelChoice selects one configured model.
type ModelChoice struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// ModelOption is one model the owner may pick.
type ModelOption struct {
	Model    string   `json:"model"`
	Provider string   `json:"provider"`
	Efforts  []string `json:"efforts"`
}

// ModelOptions lists the models that have a usage budget, and the role defaults.
func ModelOptions(dir string) ([]ModelOption, map[string]ModelChoice, error) {
	var file struct {
		Roles map[string]struct {
			Model  string `toml:"model"`
			Effort string `toml:"effort"`
		} `toml:"roles"`
		Models map[string]struct {
			Provider string   `toml:"provider"`
			Efforts  []string `toml:"efforts"`
		} `toml:"models"`
	}
	blob, err := os.ReadFile(filepath.Join(dir, "models.toml"))
	if err != nil {
		return nil, nil, err
	}
	if err := toml.Unmarshal(blob, &file); err != nil {
		return nil, nil, err
	}
	options := []ModelOption{}
	for name, m := range file.Models {
		if m.Provider != "opencode-go" && m.Provider != "gemini-app" {
			continue
		}
		efforts := m.Efforts
		if len(efforts) == 0 {
			efforts = []string{"low", "medium", "high"}
		}
		options = append(options, ModelOption{Model: name, Provider: m.Provider, Efforts: efforts})
	}
	sort.Slice(options, func(i, j int) bool { return options[i].Model < options[j].Model })
	defaults := map[string]ModelChoice{}
	for id, role := range ModelRoles {
		defaults[id] = ModelChoice{Model: file.Roles[role].Model, Effort: file.Roles[role].Effort}
	}
	return options, defaults, nil
}

// Allowed reports whether options contain the choice.
func (c ModelChoice) Allowed(options []ModelOption) bool {
	return slices.ContainsFunc(options, func(o ModelOption) bool { return o.Model == c.Model && slices.Contains(o.Efforts, c.Effort) })
}

// ReadModelChoices returns an empty map when the owner has not chosen yet.
func ReadModelChoices(root string) (map[string]ModelChoice, error) {
	f, err := os.OpenFile(filepath.Join(root, ModelChoiceFile), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]ModelChoice{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return nil, errors.New("model choice must be a small regular file")
	}
	choices := map[string]ModelChoice{}
	if err := json.NewDecoder(io.LimitReader(f, 4096)).Decode(&choices); err != nil || choices == nil {
		return nil, errors.New("model choice is not valid JSON")
	}
	return choices, nil
}

// WriteModelChoices replaces the file atomically.
func WriteModelChoices(root string, choices map[string]ModelChoice) error {
	blob, err := json.Marshal(choices)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(root, ".model-choice-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(blob); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(root, ModelChoiceFile))
}
