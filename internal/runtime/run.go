package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
	"tetik/internal/binance"
	cfg "tetik/internal/config"
	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/llm"
)

// paperPromptFile is the system prompt of --paper-tools sessions.
const (
	paperPromptFile     = "trader_paper.md"
	candidatePromptFile = "trader_candidate.md"
	candidateSchemaFile = "schemas/paper_decision.json"
)

var promptIncludeRe = regexp.MustCompile(`\{%\s*include\s+"([^"]+)"\s*%\}`)

// loadPromptTemplate reads relPath under promptsDir and recursively expands
// {% include "..." %} directives (bounded depth, no path traversal).
func loadPromptTemplate(promptsDir, relPath string) (string, error) {
	return expandPromptTemplate(os.DirFS(promptsDir), filepath.ToSlash(relPath), 0)
}

func expandPromptTemplate(tree fs.FS, relPath string, depth int) (string, error) {
	if depth > 4 {
		return "", errors.New("prompt include depth exceeded")
	}
	if !fs.ValidPath(relPath) {
		return "", fmt.Errorf("invalid prompt path %q", relPath)
	}
	raw, err := fs.ReadFile(tree, relPath)
	if err != nil {
		return "", err
	}
	text := string(raw)
	var expandErr error
	expanded := promptIncludeRe.ReplaceAllStringFunc(text, func(match string) string {
		if expandErr != nil {
			return ""
		}
		sub := promptIncludeRe.FindStringSubmatch(match)
		if len(sub) != 2 {
			expandErr = fmt.Errorf("malformed include directive %q", match)
			return ""
		}
		part, err := expandPromptTemplate(tree, sub[1], depth+1)
		if err != nil {
			expandErr = err
			return ""
		}
		return strings.TrimRight(part, "\n")
	})
	if expandErr != nil {
		return "", expandErr
	}
	if strings.Contains(expanded, "{%") || strings.Contains(expanded, "%}") {
		return "", fmt.Errorf("unexpanded template directive in %s", relPath)
	}
	return expanded, nil
}

// buildCandidateResponseFormat wraps a JSON Schema document in the OpenAI-
// compatible response_format envelope used by structured candidate evaluation.
func buildCandidateResponseFormat(schemaBytes []byte) (json.RawMessage, error) {
	var schemaObj map[string]any
	if err := json.Unmarshal(schemaBytes, &schemaObj); err != nil || len(schemaObj) == 0 {
		return nil, errors.New("invalid candidate decision JSON schema")
	}
	env := map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name":   "paper_candidate_decision",
			"strict": true,
			"schema": json.RawMessage(schemaBytes),
		},
	}
	return json.Marshal(env)
}

// Run dispatches exchange-related modes. Unverified signed paths fail closed.
func Run(ctx context.Context, command string, args []string, out io.Writer) error {
	switch command {
	case "watchdog":
		return runWatchdog(ctx, args, out)
	case "core":
		if len(args) > 0 && args[0] == "--demo-reconcile" {
			return runDemoRecovery(ctx, args[1:], out, false)
		}
		if len(args) > 0 && args[0] == "--demo-protect" {
			return runDemoRecovery(ctx, args[1:], out, true)
		}
		if len(args) > 0 && args[0] == "--demo-entry" {
			return runDemoEntry(ctx, args[1:], os.Stdin, out)
		}
		if len(args) > 0 && args[0] == "--demo-halt" {
			return runDemoHalt(ctx, args[1:], out)
		}
		if len(args) > 0 && args[0] == "--demo-clear" {
			return runDemoClear(ctx, args[1:], os.Stdin, out)
		}
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			_, err := fmt.Fprintln(out, "Production signed mode is disabled. Demo: tetik core --demo-entry|--demo-reconcile|--demo-protect|--demo-halt|--demo-clear [--dir DIR]")
			return err
		}
		return fmt.Errorf("%s: signed exchange mode is not enabled in the Go build", command)
	case "desk":
		return runDesk(ctx, args, out)
	case "shadow":
		return runShadow(ctx, args, out)
	case "moe-paper":
		return runMoEPaper(ctx, args, out)
	case "micro100-paper":
		return runMicro100Paper(ctx, args, out)
	case "ai-arena":
		return runAIArena(ctx, args, out)
	case "ai-watch":
		return runAIWatch(ctx, args, out)
	case "ai-paper":
		return runAIPaper(ctx, args, out)
	case "ai-dashboard":
		return runAIDashboard(ctx, args, out)
	default:
		return errors.New("unknown runtime mode")
	}
}

func runDemoRecovery(ctx context.Context, args []string, out io.Writer, protect bool) error {
	name := "reconcile"
	if protect {
		name = "protect"
	}
	flags := flag.NewFlagSet("core --demo-"+name, flag.ContinueOnError)
	flags.SetOutput(out)
	dir := flags.String("dir", demoDir, "demo state directory, the same for every demo command")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if *dir == "" || flags.NArg() != 0 {
		return errors.New("demo reconciliation requires --dir")
	}
	x, err := binance.OpenDemoExecution(ctx, *dir, time.Now)
	if err != nil {
		return err
	}
	defer x.CloseJournal()
	if protect {
		result, checkErr := protectDemo(ctx, x, demoStopLimit, time.Second)
		return errors.Join(checkErr, json.NewEncoder(out).Encode(map[string]any{"mode": "demo", "operation": "recover_and_protect", "ok": checkErr == nil, "snapshot": result}))
	}
	result, checkErr := x.Recover(ctx)
	return errors.Join(checkErr, json.NewEncoder(out).Encode(map[string]any{"mode": "demo", "exchange_writes": 0, "reconciled": checkErr == nil, "snapshot": result}))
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
	root := fs.String("dir", "", "isolated shadow state directory")
	config := fs.String("config-dir", "config", "configuration directory")
	prompts := fs.String("prompts-dir", "prompts", "prompt directory")
	ledgerPath := fs.String("ledger", "", "optional SQLite ledger path for scenario condition/tilt gating")
	paperActions := fs.Bool("paper-tools", false, "enable guarded simulated Trader actions only")
	role := fs.String("role", "trader", "role in config/models.toml (e.g. trader or trader_muse)")
	scalp := fs.Bool("scalp", false, "with --paper-tools: one model decision on every closed 1m candle (ADR 0025)")
	candidateMode := fs.Bool("candidate-mode", false, "structured JSON candidate evaluation mode (schema-enforced, no trading tools)")
	stopSlippageBPS := fs.Uint("stop-slippage-bps", 0, "adverse stop/time-exit slippage in basis points (0-1000)")
	minTradeThroughBPS := fs.Uint("min-trade-through-bps", 0, "minimum trade-through past passive limit in basis points (0-1000)")
	targetMaker := fs.Bool("target-maker", false, "charge maker fee rate on target exits")
	pendingTTL := fs.Duration("pending-ttl", 0, "resting entry order TTL (e.g. 12h; 0 uses UTC day boundary only)")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 || *minutes < 0 || *minutes > 365*24*60 || *role == "" || *stopSlippageBPS > 1000 || *minTradeThroughBPS > 1000 || *pendingTTL < 0 {
		return errors.New("invalid shadow arguments")
	}
	if *scalp && (!*paperActions || *candidateMode) {
		return errors.New("--scalp requires --paper-tools and no --candidate-mode")
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if *scenario != "none" {
		return runScenario(ctx, *scenario, *config, *ledgerPath, out)
	}
	if os.Getenv("KASA_TOKEN") == "" {
		return errors.New("KASA_TOKEN is required")
	}
	model, effort, maxTokens, prices, budget, client, err := modelFromConfigForRole(*config, *role)
	if err != nil {
		return err
	}
	promptFile := "trader.md"
	var responseFormat json.RawMessage
	if *candidateMode {
		promptFile = candidatePromptFile
		schemaBytes, err := os.ReadFile(filepath.Join(*prompts, candidateSchemaFile))
		if err != nil {
			return err
		}
		responseFormat, err = buildCandidateResponseFormat(schemaBytes)
		if err != nil {
			return err
		}
	} else if *scalp {
		promptFile = scalpPromptFile
	} else if *paperActions {
		promptFile = paperPromptFile
	}
	trader, err := loadPromptTemplate(*prompts, promptFile)
	if err != nil {
		return err
	}
	if *root == "" {
		if *paperActions {
			*root = "var/shadow-tools-go"
		} else {
			*root = os.Getenv("TETIK_SHADOW_DIR")
			if *root == "" {
				*root = "var/shadow-go"
			}
		}
	}
	if err = os.MkdirAll(*root, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(*root, ".shadow.lock"), os.O_CREATE|os.O_WRONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return fmt.Errorf("open shadow lock: %w", err)
	}
	defer lock.Close()
	if info, err := lock.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.New("shadow lock must be a regular file")
	}
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("claim shadow directory: %w", err)
	}
	statePath := ""
	if !*paperActions {
		statePath = os.Getenv("TETIK_SHADOW_STATE")
	}
	if statePath == "" {
		statePath = filepath.Join(*root, "state.json")
	}
	now := time.Now
	started := now()
	p := paper{Wallet: 20_000_000, ToolsMode: *paperActions}
	checkpoint := filepath.Join(*root, "go-paper-state.json")
	checkpointFound := false
	if data, err := readCheckpoint(checkpoint); err == nil {
		checkpointFound = true
		p = paper{}
		if json.Unmarshal(data, &p) != nil || !p.validCheckpoint(started) || p.ToolsMode != *paperActions {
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
	openLedger := ledger.Open
	if *paperActions {
		openLedger = ledger.OpenDurable
	}
	db, err := openLedger(ctx, filepath.Join(*root, "ledger.sqlite"))
	if err != nil {
		return err
	}
	defer db.Close()
	gate := guard.New(db.SQL(), &p, now)
	if *paperActions && !checkpointFound {
		// Only a new isolated account can bootstrap an opening from its seed.
		result, err := db.SQL().ExecContext(ctx, `INSERT INTO guard_state(day_utc,opening_balance_micro_usdt,source,recorded_at_ms)
			SELECT ?,?,'bootstrap',? WHERE NOT EXISTS(SELECT 1 FROM guard_state UNION ALL SELECT 1 FROM events UNION ALL SELECT 1 FROM fills UNION ALL SELECT 1 FROM orders LIMIT 1)`, started.Unix()/86400, p.Wallet, started.UnixMilli())
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("paper checkpoint missing for an existing ledger")
		}
	}
	grc, err := cfg.LoadGuardRuntime(*config)
	if err != nil {
		return err
	}
	gate.EnableConditionGate(grc.Condition, grc.Tilt)
	resilience, err := cfg.LoadResilience(*config)
	if err != nil {
		return err
	}
	wakeOn, err := cfg.LoadWake(*config)
	if err != nil {
		return err
	}
	if *scalp {
		wakeOn = []string{"1m"}
	}
	if grc.Fees != (guard.FeeSchedule{}) {
		p.MakerBPS, p.TakerBPS = grc.Fees.MakerBPS, grc.Fees.TakerBPS
	}
	if visited["stop-slippage-bps"] {
		p.StopSlippageBPS = uint32(*stopSlippageBPS)
	}
	if visited["min-trade-through-bps"] {
		p.MinTradeThroughBPS = uint32(*minTradeThroughBPS)
	}
	if visited["target-maker"] {
		p.TargetMaker = *targetMaker
	}
	var choice *modelSwitch
	if *paperActions && *role == "trader" {
		choice = &modelSwitch{config: *config, root: *root, id: "trader"}
	}
	return runLoop(ctx, time.Duration(*minutes)*time.Minute, out, &shadow{
		choice:          choice,
		resilience:      resilience,
		wakeOn:          wakeOn,
		paperActions:    *paperActions,
		fees:            grc.Fees,
		prices:          prices,
		budget:          budget,
		pendingTTL:      *pendingTTL,
		asyncWake:       true,
		db:              db,
		paper:           &p,
		gate:            gate,
		started:         started,
		now:             now,
		client:          client,
		model:           model,
		role:            *role,
		reasoningEffort: effort,
		maxTokens:       maxTokens,
		candidateMode:   *candidateMode,
		scalp:           *scalp,
		responseFormat:  responseFormat,
		trader:          trader,
		root:            *root,
		checkpoint:      checkpoint,
		statusPath:      statePath,
		feed:            publicFeed{base: "https://fapi.binance.com", http: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}},
	})
}

func readCheckpoint(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 256 << 10
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("invalid Go paper checkpoint file")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return nil, errors.New("Go paper checkpoint exceeds size limit")
	}
	return data, err
}

func modelFromConfig(dir string) (string, string, llm.Prices, *llm.Client, error) {
	model, effort, _, prices, _, client, err := modelFromConfigForRole(dir, "trader")
	return model, effort, prices, client, err
}

type priceTOML struct {
	Input          float64 `toml:"input"`
	Output         float64 `toml:"output"`
	CacheRead      float64 `toml:"cache_read"`
	PeakMultiplier float64 `toml:"peak_multiplier"`
}

func (p priceTOML) toLLMPrices() llm.Prices {
	toMicro := func(usdPerM float64) uint64 {
		if usdPerM <= 0 {
			return 0
		}
		return uint64(usdPerM*1_000_000 + 0.5)
	}
	mult := uint64(1)
	if p.PeakMultiplier >= 1 {
		mult = uint64(p.PeakMultiplier + 0.5)
	}
	return llm.Prices{
		Input:          toMicro(p.Input),
		Cache:          toMicro(p.CacheRead),
		Output:         toMicro(p.Output),
		PeakMultiplier: mult,
	}
}

func modelFromConfigForRole(dir, role string) (string, string, int, llm.Prices, llm.Budget, *llm.Client, error) {
	return loadModel(dir, role, cfg.ModelChoice{})
}

// loadModel reads the role from models.toml. A non-zero choice replaces its
// model and effort; the limits of the model still come from the file.
func loadModel(dir, role string, choice cfg.ModelChoice) (string, string, int, llm.Prices, llm.Budget, *llm.Client, error) {
	fail := func(err error) (string, string, int, llm.Prices, llm.Budget, *llm.Client, error) {
		return "", "", 0, llm.Prices{}, llm.Budget{}, nil, err
	}
	var file struct {
		Roles map[string]struct {
			Model     string `toml:"model"`
			Effort    string `toml:"effort"`
			MaxTokens int    `toml:"max_tokens"`
		} `toml:"roles"`
		Models map[string]struct {
			Provider  string     `toml:"provider"`
			MaxTokens int        `toml:"max_tokens"`
			Price     *priceTOML `toml:"price_per_mtok"`
		} `toml:"models"`
		Providers map[string]struct {
			Base     string     `toml:"base_url"`
			Key      string     `toml:"api_key_env"`
			Parallel int        `toml:"max_concurrency"`
			Price    *priceTOML `toml:"price_per_mtok"`
			MaxCalls struct {
				FiveHours int64 `toml:"5h"`
				Week      int64 `toml:"7d"`
				Month     int64 `toml:"30d"`
			} `toml:"max_calls"`
		} `toml:"providers"`
	}
	blob, err := os.ReadFile(filepath.Join(dir, "models.toml"))
	if err != nil {
		return fail(err)
	}
	if err = toml.Unmarshal(blob, &file); err != nil {
		return fail(err)
	}
	roleCfg := file.Roles[role]
	if choice != (cfg.ModelChoice{}) {
		roleCfg.Model, roleCfg.Effort, roleCfg.MaxTokens = choice.Model, choice.Effort, 0
	}
	model := roleCfg.Model
	modelCfg := file.Models[model]
	provider := modelCfg.Provider
	p := file.Providers[provider]
	budget := llm.DefaultBudget()
	// 90s accommodates high/max reasoning models (e.g. Muse Ember 1.1 Max) safely
	// because asyncWake never blocks the 5s candle/breaker protection loop.
	timeout := 90 * time.Second
	switch {
	case model == "":
		return fail(errors.New("model role is not configured"))
	case provider == "opencode-go":
	case provider == "gemini-app":
		// A flat subscription behind a local gateway: no price, so calls are capped.
		if budget, err = llm.CallBudget(provider, p.MaxCalls.FiveHours, p.MaxCalls.Week, p.MaxCalls.Month); err != nil {
			return fail(err)
		}
		timeout = 180 * time.Second // the gateway's own limit; a live call took 69s
	default:
		return fail(errors.New("the role needs a model provider with a usage budget"))
	}
	if os.Getenv(p.Key) == "" {
		return fail(errors.New("model provider credential missing"))
	}
	var prices llm.Prices
	if modelCfg.Price != nil {
		prices = modelCfg.Price.toLLMPrices()
	} else if p.Price != nil {
		prices = p.Price.toLLMPrices()
	}
	maxTokens := roleCfg.MaxTokens
	if maxTokens <= 0 {
		maxTokens = modelCfg.MaxTokens
	}
	if maxTokens <= 0 {
		if normalizedEffort(roleCfg.Effort) == "max" {
			maxTokens = 16384
		} else {
			maxTokens = 12288
		}
	}
	client, err := llm.New(p.Base, p.Key, timeout, max(1, p.Parallel))
	return model, roleCfg.Effort, maxTokens, prices, budget, client, err
}

type scenarioEvidence struct {
	wallet int64
	at     time.Time
}

func (e scenarioEvidence) Balance(context.Context) (guard.Balance, error) {
	return guard.Balance{Wallet: e.wallet, Observed: e.at}, nil
}

func (e scenarioEvidence) Reconstruct(context.Context) (int64, error) { return e.wallet, nil }

func runScenario(ctx context.Context, name, configDir, ledgerPath string, out io.Writer) error {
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
	grc, err := cfg.LoadGuardRuntime(configDir)
	if err != nil {
		if ledgerPath != "" {
			return err
		}
		grc = cfg.GuardRuntimeConfig{
			Fees:      cfg.DefaultFees(),
			Condition: cfg.DefaultConditionConfig(),
			Tilt:      cfg.DefaultTiltConfig(),
		}
	}
	if ledgerPath != "" {
		db, err := ledger.Open(ctx, ledgerPath)
		if err != nil {
			return err
		}
		defer db.Close()
		now := time.Now().UTC()
		cond, reasons, _, err := guard.MeasureConditionAndTilt(ctx, db.SQL(), now, grc.Condition, grc.Tilt)
		if err != nil {
			return err
		}
		if reasons == nil {
			reasons = []string{}
		}
		gate := guard.New(db.SQL(), scenarioEvidence{wallet: p.Wallet, at: now}, func() time.Time { return now }).
			EnableConditionGate(grc.Condition, grc.Tilt)
		call := guard.Call{
			Tool: "place_order",
			Args: map[string]json.RawMessage{
				"symbol":   json.RawMessage(`"BTCUSDT"`),
				"side":     json.RawMessage(`"buy"`),
				"qty_lots": json.RawMessage(`1`),
				"price":    json.RawMessage(`730000`),
				"stop":     json.RawMessage(`726000`),
				"leverage": json.RawMessage(`20`),
			},
		}
		v := gate.Admit(ctx, call, guard.Account{Balance: p.Wallet}, guard.Market{Last: 730000, Mark: 730000, Bid: 729999, Ask: 730001, At: now}, guard.DefaultPolicy())
		if !v.Allowed() {
			e := json.NewEncoder(out)
			e.SetIndent("", "  ")
			return e.Encode(map[string]any{
				"mode":                    "shadow",
				"scenario":                name,
				"signed_endpoints":        0,
				"entry_admitted":          false,
				"refusal_clause":          v.Clause,
				"condition":               cond.String(),
				"condition_reasons":       reasons,
				"paper_fills":             0,
				"wallet_micro_usdt":       p.Wallet,
				"realized_pnl_micro_usdt": 0,
				"fees_paid_micro_usdt":    0,
				"open_position_lots":      0,
			})
		}
		if v.Qty > 0 {
			order.Lots = v.Qty
		}
		var preflight guard.Preflight
		if !preflight.Grant(order, guard.PreflightView{ATR15Ticks: 1000, Fees: grc.Fees}, now).Allowed() || !preflight.Take(order, 0, now) {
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
		return e.Encode(map[string]any{
			"mode":                    "shadow",
			"scenario":                name,
			"signed_endpoints":        0,
			"entry_admitted":          true,
			"condition":               cond.String(),
			"condition_reasons":       reasons,
			"paper_fills":             p.Fills,
			"wallet_micro_usdt":       p.Wallet,
			"realized_pnl_micro_usdt": p.Realized,
			"fees_paid_micro_usdt":    p.Fees,
			"open_position_lots":      0,
		})
	}
	var preflight guard.Preflight
	at := time.UnixMilli(1)
	if !preflight.Grant(order, guard.PreflightView{ATR15Ticks: 1000, Fees: grc.Fees}, at).Allowed() || !preflight.Take(order, 0, at) {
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
