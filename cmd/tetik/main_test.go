package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestModesFailClosed(t *testing.T) {
	for _, cmd := range []string{"core", "shadow", "watchdog", "cli", "radar", "radar-exec", "dataset", "archive"} {
		t.Run(cmd, func(t *testing.T) {
			var out, errs bytes.Buffer
			if code := run([]string{cmd}, &out, &errs); code == 0 {
				t.Fatalf("%s was allowed to run: %s", cmd, out.String())
			}
			if !strings.Contains(errs.String(), "refusing to start") {
				t.Fatalf("missing explicit disabled message: %s", errs.String())
			}
		})
	}
}
