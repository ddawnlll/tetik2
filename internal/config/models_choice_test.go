package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestModelChoices(t *testing.T) {
	options, defaults, err := ModelOptions("../../config")
	if err != nil || defaults["trader"].Model != "gemini-neon" || defaults["desk"].Model != "gemini-helium" {
		t.Fatal(options, defaults, err)
	}
	if !(ModelChoice{"gemini-neon", "high"}).Allowed(options) || (ModelChoice{"gemini-neon", "max"}).Allowed(options) || (ModelChoice{"unknown", "high"}).Allowed(options) {
		t.Fatal("wrong options", options)
	}
	dir := t.TempDir()
	if got, err := ReadModelChoices(dir); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	want := ModelChoice{"gemini-helium", "low"}
	if err := WriteModelChoices(dir, map[string]ModelChoice{"trader": want}); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadModelChoices(dir); err != nil || got["trader"] != want {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"{", "null"} {
		if err := os.WriteFile(filepath.Join(dir, ModelChoiceFile), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadModelChoices(dir); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
