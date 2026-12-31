// Package operator implements offline validation, administration and read-only status.
package operator

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"tetik/internal/binance"
	cfgpkg "tetik/internal/config"
	"tetik/internal/fixed"
	"tetik/internal/learning"
	"tetik/internal/ledger"
)

var shipped = [...]string{"envelope.toml", "tetik.toml", "models.toml", "setups.toml", "sources.toml", "risk_policy.seed.toml"}

type runtimeConfig struct {
	Runtime struct {
		Symbol  string `toml:"symbol"`
		Env     string `toml:"env"`
		Ledger  string `toml:"ledger_path"`
		Console string `toml:"console_bind"`
	} `toml:"runtime"`
}

type envelopeConfig struct {
	Symbol                   *string  `toml:"symbol"`
	MarginMode               *string  `toml:"margin_mode"`
	PositionMode             *string  `toml:"position_mode"`
	MaxLeverage              *int64   `toml:"max_leverage"`
	CrashStopFractionOfLiq   *float64 `toml:"crash_stop_fraction_of_liq"`
	DailyLossBreakerPct      *float64 `toml:"daily_loss_breaker_pct"`
	MaintenanceMarginRate    *float64 `toml:"maintenance_margin_rate"`
	MaxPriceAgeMS            *int64   `toml:"max_price_age_ms"`
	PolicyChangeRequiresFlat *bool    `toml:"policy_change_requires_flat"`
}

type seedPolicyConfig struct {
	Sizing struct {
		RiskPerTradePct *float64 `toml:"risk_per_trade_pct"`
		MaxLeverage     *int64   `toml:"max_leverage"`
	} `toml:"sizing"`
	Limits struct {
		DailyLossPct *float64 `toml:"daily_loss_pct"`
	} `toml:"limits"`
}

func validateEnvelope(file []byte) (envelopeConfig, error) {
	var env envelopeConfig
	dec := toml.NewDecoder(bytes.NewReader(file))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return env, fmt.Errorf("invalid envelope.toml: %w", err)
	}
	if env.Symbol == nil || *env.Symbol != "BTCUSDT" {
		return env, errors.New("owner envelope mismatch: symbol")
	}
	if env.MarginMode == nil || *env.MarginMode != "isolated" {
		return env, errors.New("owner envelope mismatch: margin_mode")
	}
	if env.PositionMode == nil || *env.PositionMode != "one_way" {
		return env, errors.New("owner envelope mismatch: position_mode")
	}
	if env.MaxLeverage == nil || *env.MaxLeverage < 1 || *env.MaxLeverage > 20 {
		return env, errors.New("owner envelope mismatch: max_leverage")
	}
	if env.CrashStopFractionOfLiq == nil || math.IsNaN(*env.CrashStopFractionOfLiq) || math.IsInf(*env.CrashStopFractionOfLiq, 0) || *env.CrashStopFractionOfLiq <= 0 || *env.CrashStopFractionOfLiq >= 1 {
		return env, errors.New("owner envelope mismatch: crash_stop_fraction_of_liq")
	}
	if env.DailyLossBreakerPct == nil || math.IsNaN(*env.DailyLossBreakerPct) || math.IsInf(*env.DailyLossBreakerPct, 0) || *env.DailyLossBreakerPct <= 0 || *env.DailyLossBreakerPct > 25 {
		return env, errors.New("owner envelope mismatch: daily_loss_breaker_pct")
	}
	if env.MaxPriceAgeMS == nil || *env.MaxPriceAgeMS <= 0 {
		return env, errors.New("owner envelope mismatch: max_price_age_ms")
	}
	if env.PolicyChangeRequiresFlat == nil {
		return env, errors.New("owner envelope mismatch: policy_change_requires_flat")
	}
	if env.MaintenanceMarginRate != nil {
		r := *env.MaintenanceMarginRate
		if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 || r >= 1 {
			return env, errors.New("owner envelope mismatch: maintenance_margin_rate")
		}
	}
	return env, nil
}

func validateConfig(root string) (runtimeConfig, error) {
	var cfg runtimeConfig
	var env envelopeConfig
	var pol seedPolicyConfig
	for _, name := range shipped {
		file, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return cfg, err
		}
		var value map[string]any
		if err = toml.Unmarshal(file, &value); err != nil || len(value) == 0 {
			return cfg, fmt.Errorf("invalid %s", name)
		}
		switch name {
		case "tetik.toml":
			if err = toml.Unmarshal(file, &cfg); err != nil {
				return cfg, errors.New("invalid runtime config")
			}
		case "envelope.toml":
			env, err = validateEnvelope(file)
			if err != nil {
				return cfg, err
			}
		case "risk_policy.seed.toml":
			if err = toml.Unmarshal(file, &pol); err != nil {
				return cfg, errors.New("invalid risk policy")
			}
		}
	}
	if cfg.Runtime.Symbol != *env.Symbol || cfg.Runtime.Env != "demo" && cfg.Runtime.Env != "live" || cfg.Runtime.Ledger == "" || cfg.Runtime.Console == "" {
		return cfg, errors.New("invalid runtime settings")
	}
	if pol.Sizing.MaxLeverage == nil || *pol.Sizing.MaxLeverage < 1 || *pol.Sizing.MaxLeverage > *env.MaxLeverage {
		return cfg, errors.New("risk_policy max_leverage exceeds envelope")
	}
	if pol.Limits.DailyLossPct == nil || math.IsNaN(*pol.Limits.DailyLossPct) || math.IsInf(*pol.Limits.DailyLossPct, 0) || *pol.Limits.DailyLossPct <= 0 || *pol.Limits.DailyLossPct > *env.DailyLossBreakerPct {
		return cfg, errors.New("risk_policy daily_loss_pct exceeds envelope")
	}
	if pol.Sizing.RiskPerTradePct == nil || math.IsNaN(*pol.Sizing.RiskPerTradePct) || math.IsInf(*pol.Sizing.RiskPerTradePct, 0) || *pol.Sizing.RiskPerTradePct <= 0 || *pol.Sizing.RiskPerTradePct > 100 {
		return cfg, errors.New("risk_policy risk_per_trade_pct invalid")
	}
	return cfg, nil
}

// Run dispatches one operator command. Production readiness remains disabled.
func Run(ctx context.Context, command string, args []string, out io.Writer) error {
	if command == "guard" {
		if len(args) == 0 || args[0] != "set-opening" {
			return errors.New("usage: tetik guard set-opening (--usdt AMOUNT | --micro-usdt N)")
		}
		return setOpening(ctx, args[1:], out)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(out)
	parse := func() error { return flags.Parse(args) }
	switch command {
	case "doctor":
		only := flags.Bool("config-only", false, "check six shipped configuration files offline")
		demo := flags.Bool("demo-readiness", false, "read-only demo clock, filters, position and protection check")
		risk := flags.Bool("demo-risk", false, "read-only demo opening equity reconstruction")
		dir := flags.String("config-dir", "config", "configuration directory")
		ledgerFlag := flags.String("ledger", "", "optional SQLite ledger path for condition status")
		if err := parse(); err != nil {
			return help(err)
		}
		if flags.NArg() != 0 || *only && (*demo || *risk) || *demo && *risk {
			return errors.New("unexpected doctor argument")
		}
		cfg, err := validateConfig(*dir)
		if err != nil {
			return err
		}
		grc, err := cfgpkg.LoadGuardRuntime(*dir)
		if err != nil {
			return err
		}
		if *demo || *risk {
			if cfg.Runtime.Env != "demo" {
				return errors.New("demo readiness requires runtime.env=demo")
			}
			x, err := binance.NewDemo(time.Now)
			if err != nil {
				return err
			}
			if *risk {
				probe, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				opening, err := x.Reconstruct(probe)
				if err != nil {
					return err
				}
				return json.NewEncoder(out).Encode(map[string]any{"mode": "demo", "exchange_writes": 0, "opening_micro_usdt": opening})
			}
			report, checkErr := x.CheckReadiness(ctx)
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return errors.Join(checkErr, enc.Encode(report))
		}
		if !*only {
			return errors.New("signed exchange readiness checks are not enabled in the Go build")
		}
		if _, err = fmt.Fprintf(out, "config OK (%d files)\n", len(shipped)); err != nil {
			return err
		}
		ledgerPath := *ledgerFlag
		if ledgerPath == "" {
			ledgerPath = cfg.Runtime.Ledger
		}
		return writeDoctorCondition(ctx, out, ledgerPath, grc, time.Now().UTC())
	case "migrate":
		path := flags.String("db", "", "ledger SQLite path")
		if err := parse(); err != nil {
			return help(err)
		}
		if *path == "" && flags.NArg() == 1 {
			*path = flags.Arg(0)
		} else if flags.NArg() != 0 {
			return errors.New("unexpected migrate argument")
		}
		if *path == "" {
			return errors.New("migrate: --db is required")
		}
		v, err := ledger.Migrate(ctx, *path)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "migrated to %s\n", v)
		return err
	case "prompts-check":
		dir := flags.String("dir", "prompts", "prompt directory")
		if err := parse(); err != nil {
			return help(err)
		}
		if flags.NArg() != 0 {
			return errors.New("unexpected prompt argument")
		}
		return checkPrompts(*dir, out)
	case "console":
		return serve(ctx, args, out)
	case "telegram":
		return runTelegram(ctx, args, out)
	case "lessons":
		if len(args) > 0 && slices.Contains([]string{"create", "reinforce", "import", "revoke"}, args[0]) {
			return editLessons(ctx, args[0], args[1:], out)
		}
		path := flags.String("db", "", "existing ledger path, opened read-only")
		scope := flags.String("scope", "", "optional exact lesson scope")
		limit := flags.Int("limit", 20, "maximum lesson rows (1-100)")
		if err := parse(); err != nil {
			return help(err)
		}
		if *path == "" || flags.NArg() != 0 {
			return errors.New("lessons: --db is required")
		}
		db, err := ledger.OpenReadOnly(ctx, *path)
		if err != nil {
			return err
		}
		defer db.Close()
		rows, err := learning.Recall(ctx, db, *scope, *limit)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(rows)
	case "news-sync":
		return runNews(ctx, args, out)
	case "sources-sync", "x-inbox":
		return runSources(ctx, command, args, out)
	default:
		return errors.New("unknown operator command")
	}
}

func help(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func setOpening(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("guard set-opening", flag.ContinueOnError)
	flags.SetOutput(out)
	micro := flags.String("micro-usdt", "", "opening equity in micro-USDT")
	usdt := flags.String("usdt", "", "opening equity in USDT")
	path := flags.String("db", "", "existing ledger SQLite path")
	dir := flags.String("config-dir", "config", "configuration directory")
	if err := flags.Parse(args); err != nil {
		return help(err)
	}
	if (*micro == "") == (*usdt == "") || flags.NArg() != 0 {
		return errors.New("provide exactly one opening balance")
	}
	var amount int64
	var err error
	if *micro != "" {
		amount, err = strconv.ParseInt(*micro, 10, 64)
	} else {
		amount, err = fixed.Parse(*usdt, 6)
	}
	if err != nil || amount <= 0 {
		return errors.New("invalid opening balance")
	}
	cfg, err := validateConfig(*dir)
	if err != nil {
		return err
	}
	if *path == "" {
		*path = cfg.Runtime.Ledger
	}
	abs, err := filepath.Abs(*path)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	now := time.Now()
	day := now.Unix() / 86400
	if now.Unix()%86400 < 0 {
		day--
	}
	_, err = db.ExecContext(ctx, `INSERT INTO guard_state(day_utc,opening_balance_micro_usdt,source,recorded_at_ms) VALUES (?,?,'owner_set',?) ON CONFLICT(day_utc) DO UPDATE SET opening_balance_micro_usdt=excluded.opening_balance_micro_usdt,source=excluded.source,recorded_at_ms=excluded.recorded_at_ms`, day, amount, now.UnixMilli())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "owner opening set: day %d micro-USDT %d recorded at %d\n", day, amount, now.UnixMilli())
	return err
}

func checkPrompts(root string, out io.Writer) error {
	tree := os.DirFS(root)
	blob, err := fs.ReadFile(tree, "templates.toml")
	if err != nil {
		return err
	}
	var manifest struct {
		Templates []string `toml:"templates"`
	}
	if err = toml.Unmarshal(blob, &manifest); err != nil || len(manifest.Templates) == 0 {
		return errors.New("invalid prompt manifest")
	}
	found := make(map[string]bool)
	for _, name := range manifest.Templates {
		if !fs.ValidPath(name) || !strings.HasSuffix(name, ".md") || found[name] {
			return errors.New("invalid or duplicate template path")
		}
		found[name] = true
		text, err := fs.ReadFile(tree, name)
		if err != nil || len(text) == 0 {
			return fmt.Errorf("unreadable prompt %s", name)
		}
		if strings.Count(string(text), "{{") != strings.Count(string(text), "}}") || strings.Count(string(text), "{%") != strings.Count(string(text), "%}") {
			return fmt.Errorf("unbalanced template %s", name)
		}
	}
	files, schemas := 0, 0
	err = fs.WalkDir(tree, ".", func(name string, ent fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ent.IsDir() {
			return nil
		}
		if ent.Type()&fs.ModeSymlink != 0 {
			return errors.New("symlink in prompt tree")
		}
		files++
		if strings.HasPrefix(name, "schemas/") && strings.HasSuffix(name, ".json") {
			data, err := fs.ReadFile(tree, name)
			if err != nil {
				return err
			}
			var schema map[string]any
			if json.Unmarshal(data, &schema) != nil || len(schema) == 0 {
				return fmt.Errorf("invalid schema %s", name)
			}
			schemas++
		}
		return nil
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "prompts OK (%d files, %d templates, %d schemas)\n", files, len(found), schemas)
	return err
}
