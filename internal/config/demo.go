package config

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// DemoLoopConfig holds owner-controlled demo entry loop settings from config/tetik.toml.
type DemoLoopConfig struct {
	// ConfirmEach defaults to true for the first 10 demo trades.
	// Only the owner can set confirm_each = false in config/tetik.toml.
	ConfirmEach           bool
	ConfirmEachExplicitly bool
	ProtectionDeadline    time.Duration
	MakerTimeout          time.Duration
}

// DefaultDemoLoopConfig returns fail-closed defaults matching config/tetik.toml.
func DefaultDemoLoopConfig() DemoLoopConfig {
	return DemoLoopConfig{
		ConfirmEach:        true,
		ProtectionDeadline: 5 * time.Second,
		MakerTimeout:       20 * time.Second,
	}
}

type rawDemoLoopFile struct {
	Demo *struct {
		ConfirmEach *bool `toml:"confirm_each"`
	} `toml:"demo"`
	Timeouts *struct {
		StopAfterFillS *int64 `toml:"stop_after_fill_s"`
	} `toml:"timeouts"`
	Exec *struct {
		MakerTimeoutS *int64 `toml:"maker_timeout_s"`
	} `toml:"exec"`
}

// LoadDemoLoopConfig reads [demo], [timeouts], and [exec] settings from tetik.toml in dir.
func LoadDemoLoopConfig(dir string) (DemoLoopConfig, error) {
	data, err := os.ReadFile(filepath.Join(dir, "tetik.toml"))
	if err != nil {
		return DemoLoopConfig{}, err
	}
	return ParseDemoLoopConfig(data)
}

// ParseDemoLoopConfig parses and validates DemoLoopConfig from tetik.toml bytes.
func ParseDemoLoopConfig(data []byte) (DemoLoopConfig, error) {
	var raw rawDemoLoopFile
	if err := toml.Unmarshal(data, &raw); err != nil {
		return DemoLoopConfig{}, err
	}
	out := DefaultDemoLoopConfig()
	if raw.Demo != nil && raw.Demo.ConfirmEach != nil {
		out.ConfirmEach = *raw.Demo.ConfirmEach
		out.ConfirmEachExplicitly = true
	}
	if raw.Timeouts != nil && raw.Timeouts.StopAfterFillS != nil {
		if *raw.Timeouts.StopAfterFillS <= 0 || *raw.Timeouts.StopAfterFillS > 300 {
			return DemoLoopConfig{}, errors.New("timeouts.stop_after_fill_s out of range")
		}
		out.ProtectionDeadline = time.Duration(*raw.Timeouts.StopAfterFillS) * time.Second
	}
	if raw.Exec != nil && raw.Exec.MakerTimeoutS != nil {
		if *raw.Exec.MakerTimeoutS <= 0 || *raw.Exec.MakerTimeoutS > 3600 {
			return DemoLoopConfig{}, errors.New("exec.maker_timeout_s out of range")
		}
		out.MakerTimeout = time.Duration(*raw.Exec.MakerTimeoutS) * time.Second
	}
	return out, nil
}
