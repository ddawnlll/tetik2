package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDemoConfig(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "config", "tetik.toml"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseDemo(data)
	if want := (Demo{MakerTimeout: 20 * time.Second, ConfirmFirst: 10, Poll: time.Second}); err != nil || got != want {
		t.Fatalf("%+v %v", got, err)
	}
	for _, change := range [][2]string{
		{`env = "demo"`, `env = "live"`},
		{`env = "demo"`, ``},
		{`post_only_entries = true`, `post_only_entries = false`},
		{`maker_fallback = "cancel"`, `maker_fallback = "taker"`},
		{`maker_timeout_s = 20`, `maker_timeout_s = 0`},
		{`stop_after_fill_s = 5`, `stop_after_fill_s = 60`},
		{`confirm_first_trades = 10`, `confirm_first_trades = 9`},
		{`confirm_first_trades = 10`, ``},
		{`poll_ms = 1000 `, `poll_ms = 60000 `},
	} {
		text := string(data)
		if strings.Count(text, change[0]) != 1 {
			t.Fatalf("%q is not in the file once", change[0])
		}
		if _, err := ParseDemo([]byte(strings.Replace(text, change[0], change[1], 1))); err == nil {
			t.Errorf("%q was accepted", change[1])
		}
	}
}
