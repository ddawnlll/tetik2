// Package config loads typed runtime settings from shipped TOML files.
package config

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"
	"tetik/internal/guard"
)

// DefaultMakerBPS and DefaultTakerBPS match Rust crates/config/src/runtime.rs FeesCfg::default.
const (
	DefaultMakerBPS uint32 = 2
	DefaultTakerBPS uint32 = 5
)

type runtimeFeesFile struct {
	Fees *struct {
		MakerBPS *int64 `toml:"maker_bps"`
		TakerBPS *int64 `toml:"taker_bps"`
	} `toml:"fees"`
}

// LoadFees reads [fees] maker_bps and taker_bps from tetik.toml in dir,
// defaulting to 2 and 5 bps when omitted, matching Rust crates/config/src/runtime.rs.
func LoadFees(dir string) (guard.FeeSchedule, error) {
	data, err := os.ReadFile(filepath.Join(dir, "tetik.toml"))
	if err != nil {
		return guard.FeeSchedule{}, err
	}
	return ParseFees(data)
}

// ParseFees parses [fees] from tetik.toml bytes.
func ParseFees(data []byte) (guard.FeeSchedule, error) {
	var raw runtimeFeesFile
	if err := toml.Unmarshal(data, &raw); err != nil {
		return guard.FeeSchedule{}, err
	}
	fees := guard.FeeSchedule{
		MakerBPS: DefaultMakerBPS,
		TakerBPS: DefaultTakerBPS,
	}
	if raw.Fees != nil {
		if raw.Fees.MakerBPS != nil {
			if *raw.Fees.MakerBPS < 0 || *raw.Fees.MakerBPS > 10_000 {
				return guard.FeeSchedule{}, errors.New("fees.maker_bps out of range")
			}
			fees.MakerBPS = uint32(*raw.Fees.MakerBPS)
		}
		if raw.Fees.TakerBPS != nil {
			if *raw.Fees.TakerBPS < 0 || *raw.Fees.TakerBPS > 10_000 {
				return guard.FeeSchedule{}, errors.New("fees.taker_bps out of range")
			}
			fees.TakerBPS = uint32(*raw.Fees.TakerBPS)
		}
	}
	return fees, nil
}
