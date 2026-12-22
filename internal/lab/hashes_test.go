// This file guards the approved lab plan files against silent edits.
//
// The test reads docs/lab/HASHES.md, recomputes SHA-256 for every listed file
// and fails if any hash differs, any listed file is missing, or any plan file
// under docs/lab is not present in the manifest. It is the mechanical part of
// the rule that approved plans and thresholds cannot be edited without review.
package lab_test

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestPlanHashesMatchHASHES(t *testing.T) {
	root := filepath.Join("..", "..")
	labDir := filepath.Join(root, "docs", "lab")
	manifestPath := filepath.Join(labDir, "HASHES.md")
	manifest, err := os.Open(manifestPath)
	if err != nil {
		t.Fatalf("open manifest: %v", err)
	}
	defer manifest.Close()

	listed := map[string]bool{}
	scanner := bufio.NewScanner(manifest)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("HASHES.md line %d: want '<sha256>  <path>', got %q", lineNo, line)
		}
		wantHash, path := fields[0], fields[1]
		if len(wantHash) != 64 {
			t.Fatalf("HASHES.md line %d: invalid sha256 %q", lineNo, wantHash)
		}
		if _, err := hex.DecodeString(wantHash); err != nil {
			t.Fatalf("HASHES.md line %d: invalid sha256 %q: %v", lineNo, wantHash, err)
		}
		if listed[path] {
			t.Fatalf("HASHES.md line %d: duplicate path %q", lineNo, path)
		}
		listed[path] = true
		full := filepath.Join(root, filepath.FromSlash(path))
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatalf("read listed file %s: %v", path, err)
		}
		sum := sha256.Sum256(data)
		gotHash := hex.EncodeToString(sum[:])
		if gotHash != strings.ToLower(wantHash) {
			t.Fatalf("hash mismatch for %s: HASHES.md has %s, file has %s", path, wantHash, gotHash)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan manifest: %v", err)
	}

	plans, err := filepath.Glob(filepath.Join(labDir, "[0-9][0-9][0-9]-plan.md"))
	if err != nil {
		t.Fatalf("glob plans: %v", err)
	}
	sort.Strings(plans)
	for _, plan := range plans {
		rel, err := filepath.Rel(root, plan)
		if err != nil {
			t.Fatalf("relative path for %s: %v", plan, err)
		}
		rel = filepath.ToSlash(rel)
		if !listed[rel] {
			t.Fatalf("plan %s is missing from docs/lab/HASHES.md", rel)
		}
	}
	if len(plans) != 5 {
		t.Fatalf("want 5 plan files, found %d", len(plans))
	}
}
