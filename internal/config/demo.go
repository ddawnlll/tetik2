package config

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// DemoConfirmMin is how many demo trades the owner must confirm one by one. The
// configuration may raise it, never lower it.
const DemoConfirmMin = 10

// Demo holds the settings of core --demo-entry.
type Demo struct {
	MakerTimeout time.Duration
	ConfirmFirst int
	Poll         time.Duration
}

// LoadDemo reads [runtime], [exec], [timeouts] and [demo] from tetik.toml in dir.
func LoadDemo(dir string) (Demo, error) {
	data, err := os.ReadFile(filepath.Join(dir, "tetik.toml"))
	if err != nil {
		return Demo{}, err
	}
	return ParseDemo(data)
}

// ParseDemo refuses every missing key and every value that the demo entry does
// not implement (docs/adr/0015-one-demo-entry-path.md, "Config keys").
func ParseDemo(data []byte) (Demo, error) {
	var raw struct {
		Runtime struct {
			Env string `toml:"env"`
		} `toml:"runtime"`
		Exec struct {
			PostOnly      bool   `toml:"post_only_entries"`
			MakerTimeoutS int64  `toml:"maker_timeout_s"`
			Fallback      string `toml:"maker_fallback"`
		} `toml:"exec"`
		Timeouts struct {
			StopAfterFillS int64 `toml:"stop_after_fill_s"`
		} `toml:"timeouts"`
		Demo struct {
			ConfirmFirst int64 `toml:"confirm_first_trades"`
			PollMS       int64 `toml:"poll_ms"`
		} `toml:"demo"`
	}
	if err := toml.Unmarshal(data, &raw); err != nil {
		return Demo{}, err
	}
	switch {
	case raw.Runtime.Env != "demo":
		return Demo{}, errors.New(`runtime.env must be "demo"`)
	case !raw.Exec.PostOnly:
		return Demo{}, errors.New("exec.post_only_entries must be true")
	case raw.Exec.Fallback != "cancel":
		return Demo{}, errors.New(`exec.maker_fallback must be "cancel"`)
	case raw.Exec.MakerTimeoutS < 1 || raw.Exec.MakerTimeoutS > 3600:
		return Demo{}, errors.New("exec.maker_timeout_s must be 1 to 3600")
	case raw.Timeouts.StopAfterFillS != 5:
		return Demo{}, errors.New("timeouts.stop_after_fill_s must be 5")
	case raw.Demo.ConfirmFirst < DemoConfirmMin || raw.Demo.ConfirmFirst > 1_000_000:
		return Demo{}, errors.New("demo.confirm_first_trades must be at least 10")
	case raw.Demo.PollMS < 500 || raw.Demo.PollMS > 5000:
		return Demo{}, errors.New("demo.poll_ms must be 500 to 5000")
	}
	return Demo{
		MakerTimeout: time.Duration(raw.Exec.MakerTimeoutS) * time.Second,
		ConfirmFirst: int(raw.Demo.ConfirmFirst),
		Poll:         time.Duration(raw.Demo.PollMS) * time.Millisecond,
	}, nil
}
