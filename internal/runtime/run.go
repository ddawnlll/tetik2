package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/llm"
)

// Run dispatches exchange-related modes. Unverified signed paths fail closed.
func Run(ctx context.Context, command string, args []string, out io.Writer) error {
	switch command {
	case "watchdog":
		return runWatchdog(ctx, args, out)
	case "core":
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			_, err := fmt.Fprintf(out, "tetik %s: signed exchange mode is not enabled in the Go build\n", command)
			return err
		}
		return fmt.Errorf("%s: signed exchange mode is not enabled in the Go build", command)
	case "shadow":
		return runShadow(ctx, args, out)
	default:
		return errors.New("unknown runtime mode")
	}
}

func atomicJSON(path string, v any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tetik-json-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	defer f.Close()
	e := json.NewEncoder(f)
	e.SetIndent("", "  ")
	if err = e.Encode(v); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func runShadow(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("shadow", flag.ContinueOnError)
	fs.SetOutput(out)
	minutes := fs.Int("minutes", 0, "stop after this many minutes (zero runs until interrupted)")
	scenario := fs.String("scenario", "none", "none, entry-tp, entry-sl, or same-candle")
	root := fs.String("dir", os.Getenv("TETIK_SHADOW_DIR"), "isolated shadow state directory")
	config := fs.String("config-dir", "config", "configuration directory")
	prompts := fs.String("prompts-dir", "prompts", "prompt directory")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 || *minutes < 0 || *minutes > 365*24*60 {
		return errors.New("invalid shadow arguments")
	}
	if *scenario != "none" {
		return runScenario(*scenario, out)
	}
	if os.Getenv("KASA_TOKEN") == "" {
		return errors.New("KASA_TOKEN is required")
	}
	model, client, err := modelFromConfig(*config)
	if err != nil {
		return err
	}
	trader, err := os.ReadFile(filepath.Join(*prompts, "trader.md"))
	if err != nil {
		return err
	}
	if *root == "" {
		*root = "var/shadow-go"
	}
	if err = os.MkdirAll(*root, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(*root, ".shadow.lock"), os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("open shadow lock: %w", err)
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("claim shadow directory: %w", err)
	}
	statePath := os.Getenv("TETIK_SHADOW_STATE")
	if statePath == "" {
		statePath = filepath.Join(*root, "state.json")
	}
	now := time.Now
	started := now()
	p := paper{Wallet: 20_000_000}
	checkpoint := filepath.Join(*root, "go-paper-state.json")
	if data, err := os.ReadFile(checkpoint); err == nil {
		if json.Unmarshal(data, &p) != nil || p.Mark < 0 || p.LastCandle > started.UnixMilli() {
			return errors.New("invalid Go paper checkpoint")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Stat(filepath.Join(*root, "paper-state.json")); err == nil {
		return errors.New("Rust paper checkpoint present: choose a fresh Go shadow directory")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	db, err := ledger.Open(ctx, filepath.Join(*root, "ledger.sqlite"))
	if err != nil {
		return err
	}
	defer db.Close()
	gate := guard.New(db.SQL(), &p, now)
	return runLoop(ctx, time.Duration(*minutes)*time.Minute, out, shadow{
		db: db, paper: &p, gate: gate, started: started, now: now, client: client, model: model, trader: string(trader), root: *root, checkpoint: checkpoint, statusPath: statePath,
		feed: publicFeed{base: "https://fapi.binance.com", http: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}},
	})
}

func modelFromConfig(dir string) (string, *llm.Client, error) {
	var cfg struct {
		Roles map[string]struct {
			Model string `toml:"model"`
		} `toml:"roles"`
		Models map[string]struct {
			Provider string `toml:"provider"`
		} `toml:"models"`
		Providers map[string]struct {
			Base     string `toml:"base_url"`
			Key      string `toml:"api_key_env"`
			Parallel int    `toml:"max_concurrency"`
		} `toml:"providers"`
	}
	blob, err := os.ReadFile(filepath.Join(dir, "models.toml"))
	if err != nil {
		return "", nil, err
	}
	if err = toml.Unmarshal(blob, &cfg); err != nil {
		return "", nil, err
	}
	model := cfg.Roles["trader"].Model
	provider := cfg.Models[model].Provider
	if model == "" || provider != "opencode-go" {
		return "", nil, errors.New("shadow requires the budgeted opencode-go trader provider")
	}
	p := cfg.Providers[provider]
	if os.Getenv(p.Key) == "" {
		return "", nil, errors.New("model provider credential missing")
	}
	client, err := llm.New(p.Base, p.Key, 45*time.Second, max(1, p.Parallel))
	return model, client, err
}

func runScenario(name string, out io.Writer) error {
	c := candle{At: 1, Open: 730000, High: 739000, Low: 725000, Close: 730000}
	switch name {
	case "entry-tp":
		c.Low = 729500
		c.Close = 738000
	case "entry-sl":
		c.High = 731000
		c.Close = 726000
	case "same-candle":
	default:
		return errors.New("unknown shadow scenario")
	}
	p := paper{Wallet: 20_000_000}
	order := guard.Order{Direction: 1, Lots: 1, Entry: 730000, Stop: 726000, Target: 738000, Leverage: 20, Kind: "market"}
	var preflight guard.Preflight
	at := time.UnixMilli(1)
	if !preflight.Grant(order, guard.PreflightView{ATR15Ticks: 1000}, at).Allowed() || !preflight.Take(order, 0, at) {
		return errors.New("scenario preflight failed")
	}
	if err := p.enter(order, order.Entry, false); err != nil {
		return err
	}
	if err := p.apply(c); err != nil {
		return err
	}
	if p.Position != nil || p.Fills != 2 {
		return errors.New("scenario did not flatten")
	}
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	return e.Encode(map[string]any{"mode": "shadow", "scenario": name, "signed_endpoints": 0, "paper_fills": p.Fills, "wallet_micro_usdt": p.Wallet, "realized_pnl_micro_usdt": p.Realized, "fees_paid_micro_usdt": p.Fees, "open_position_lots": 0})
}
