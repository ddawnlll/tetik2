package operator

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"tetik/i18n"
	"tetik/internal/fixed"
	"tetik/internal/ledger"
)

type shadowView struct {
	Available bool            `json:"available"`
	Age       *int64          `json:"age_ms"`
	Fresh     bool            `json:"fresh"`
	Path      string          `json:"path"`
	State     json.RawMessage `json:"state"`
	Error     *string         `json:"error"`
}

func shadowStatus(path string, now int64) (shadowView, int) {
	view := shadowView{Path: path}
	fail := func(key string, code int) (shadowView, int) {
		message := i18n.Console(key)
		view.Error = &message
		return view, code
	}
	// Nonblocking open prevents a configured FIFO from wedging a handler before
	// we can validate the opened file. Validate the descriptor, not the path.
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return fail("shadow_missing", 404)
	}
	if err != nil {
		return fail("shadow_unreadable", 503)
	}
	defer f.Close()
	const limit = 256 << 10
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return fail("shadow_unreadable", 503)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return fail("shadow_unreadable", 503)
	}
	var state map[string]json.RawMessage
	if json.Unmarshal(data, &state) != nil || state == nil {
		return fail("shadow_invalid", 503)
	}
	var updated int64
	if raw, ok := state["updated_ms"]; ok && string(raw) != "null" && json.Unmarshal(raw, &updated) == nil {
		if updated > now {
			return fail("shadow_future", 503)
		}
		age := now - updated
		if age < 0 {
			age = math.MaxInt64
		}
		view.Age = &age
		view.Fresh = age <= 90_000
	}
	view.Available = true
	view.State = data
	return view, 200
}

func consoleHandler(token, path string, clock func() time.Time) http.Handler {
	return controlledConsole(token, path, clock, nil)
}

func paperCommand(at int64, command, reason string) ([]byte, error) {
	body := map[string]any{"at": at}
	switch command {
	case "halt":
		body["reason"] = reason
	case "resume":
	default:
		return nil, errors.New("invalid paper owner command")
	}
	return json.Marshal(map[string]any{"human": map[string]any{command: body}})
}

func recordPaperCommand(ctx context.Context, db *ledger.DB, at int64, command, reason string) error {
	payload, err := paperCommand(at, command, reason)
	if err != nil {
		return err
	}
	_, err = db.AppendEvent(ctx, at, "human", payload)
	return err
}

func openPaperControls(ctx context.Context, root string) (*ledger.DB, string, error) {
	root = filepath.Clean(root)
	checkpoint, _ := shadowStatus(filepath.Join(root, "go-paper-state.json"), time.Now().UnixMilli())
	var marker struct {
		ToolsMode bool `json:"tools_mode"`
	}
	if !checkpoint.Available || json.Unmarshal(checkpoint.State, &marker) != nil || !marker.ToolsMode {
		return nil, "", errors.New("operator controls require a Go paper-tools checkpoint")
	}
	controlPath := filepath.Join(root, "ledger.sqlite")
	if info, err := os.Lstat(controlPath); err != nil || !info.Mode().IsRegular() {
		return nil, "", errors.New("operator controls require a regular Go ledger file")
	}
	if _, err := ledger.Validate(ctx, controlPath); err != nil {
		return nil, "", err
	}
	db, err := ledger.OpenDurable(ctx, controlPath)
	return db, filepath.Join(root, "state.json"), err
}

func controlledConsole(token, path string, clock func() time.Time, db *ledger.DB) http.Handler {
	return consoleWithLedger(token, path, clock, db, nil)
}

func consoleWithLedger(token, path string, clock func() time.Time, db, reader *ledger.DB) http.Handler {
	return consoleWithAuth(newConsoleAuth(token, "", "", clock), path, clock, db, reader)
}

func consoleWithAuth(auth *consoleAuth, path string, clock func() time.Time, db, reader *ledger.DB) http.Handler {
	return consoleWithSetup(auth, path, clock, db, reader, nil, nil)
}

func consoleWithSetup(auth *consoleAuth, path string, clock func() time.Time, db, reader *ledger.DB, secrets *credentialStore, market *marketPanels, extra ...func(http.ResponseWriter, *http.Request) bool) http.Handler {
	ui := webUIHandler()
	devices := newPushRegistry()
	activity := &activityPanel{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api" && !strings.HasPrefix(r.URL.Path, "/api/") {
			ui.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == "/api/login" {
			auth.handleLogin(w, r)
			return
		}
		received, valid := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !valid || !auth.verifyBearer(received) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Kasa"`)
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": i18n.Console("unauthorized")})
			return
		}
		if r.URL.Path == "/api/logout" {
			devices.revokeSession(received)
			auth.handleLogout(w, r, received)
			return
		}
		if r.URL.Path == "/api/devices" {
			devices.handleRegister(w, r, received, clock().UnixMilli())
			return
		}
		if id, ok := strings.CutPrefix(r.URL.Path, "/api/devices/"); ok {
			devices.handleUnregister(w, r, id)
			return
		}
		if r.URL.Path == "/api/notifications" {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			limit := 20
			if param := r.URL.Query().Get("limit"); param != "" {
				n, err := strconv.Atoi(param)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				limit = max(1, min(n, maxNotificationItems))
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			payload, err := notificationsPayload(ctx, reader, path, clock(), r.URL.Query().Get("since"), limit)
			if err != nil {
				if _, parseErr := parseNotificationCursor(r.URL.Query().Get("since")); parseErr != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(payload)
			return
		}
		if secrets != nil && (r.URL.Path == "/api/setup" || strings.HasPrefix(r.URL.Path, "/api/setup/")) {
			secrets.serve(w, r)
			return
		}
		if market != nil && market.serve(w, r) {
			return
		}
		for _, serve := range extra {
			if serve(w, r) {
				return
			}
		}
		if db != nil && (r.URL.Path == "/api/halt" || r.URL.Path == "/api/resume") {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if r.ContentLength != 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			command := strings.TrimPrefix(r.URL.Path, "/api/")
			if err := recordPaperCommand(r.Context(), db, clock().UnixMilli(), command, "kasa"); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			message := i18n.Console("halt_queued")
			if command == "resume" {
				message = i18n.Console("resume_restart_required")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"command": command, "message": message, "restart_required": command == "resume"})
			return
		}
		if db != nil && r.URL.Path == "/api/directive" {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			var body struct {
				Kind    string `json:"kind"`
				Value   string `json:"value"`
				Expires *int64 `json:"expires_at_ms"`
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
			d.DisallowUnknownFields()
			at := clock().UnixMilli()
			if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || body.Kind != "max_size" || !validPaperSize(body.Value) || body.Expires != nil && *body.Expires <= at {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if err := ledger.SetPaperMaxSize(r.Context(), db.SQL(), at, body.Value, "kasa", body.Expires); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": i18n.Console("directive_saved")})
			return
		}
		if reader != nil && r.URL.Path == "/api/activity" {
			activity.serve(w, r, reader)
			return
		}
		if reader != nil && serveLedgerPanel(w, r, reader, path, clock()) {
			return
		}
		if r.URL.Path != "/api/shadow" {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": i18n.Console("not_found")})
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		view, code := shadowStatus(path, clock().UnixMilli())
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(view)
	})
}

func validPaperSize(value string) bool {
	lots, err := fixed.Parse(value, 3)
	return len(value) <= 32 && err == nil && lots > 0
}

func serve(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("console", flag.ContinueOnError)
	flags.SetOutput(out)
	bind := flags.String("bind", "127.0.0.1:8080", "loopback listen address")
	path := flags.String("state", os.Getenv("TETIK_SHADOW_STATE"), "shadow status JSON")
	controls := flags.String("paper-controls", "", "existing isolated Go paper-tools directory for owner halt/resume")
	readPath := flags.String("db", "", "existing Rust or Go ledger for read-only panels")
	radarReport := flags.String("radar-report", "", "report file of `radar live` for the read-only radar panel")
	trendReport := flags.String("sweep-trend-report", "", "report file of `radar sweep-paper --policy trend`; needs --sweep-report")
	sweepReport := flags.String("sweep-report", "", "report file of `radar sweep-paper` for the account comparison")
	modelsConfig := flags.String("models-config", "", "configuration directory of the paper processes; lets the owner pick their models (needs --paper-controls and --secrets-dir)")
	marketData := flags.Bool("market-data", false, "let the console fetch public candles for charts")
	secretsDir := flags.String("secrets-dir", "", "private directory where the setup window stores API keys")
	if err := flags.Parse(args); err != nil {
		return help(err)
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected console argument")
	}
	if *controls != "" && *readPath != "" {
		return errors.New("--db and --paper-controls are mutually exclusive")
	}
	if *path == "" {
		*path = "var/shadow-go/state.json"
	}
	host, _, err := net.SplitHostPort(*bind)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("console requires a numeric loopback bind")
	}
	token := os.Getenv("KASA_TOKEN")
	user := os.Getenv("KASA_USER")
	password := os.Getenv("KASA_PASSWORD")
	if err := validateConsoleAuthEnv(token, user, password); err != nil {
		return err
	}
	var secrets *credentialStore
	if *secretsDir != "" {
		if secrets, err = openCredentialStore(*secretsDir); err != nil {
			return err
		}
	}
	var extra []func(http.ResponseWriter, *http.Request) bool
	if *sweepReport != "" {
		extra = append(extra, sweepPanel(*sweepReport, *trendReport, time.Now))
	}
	if *modelsConfig != "" {
		if secrets == nil || *controls == "" {
			return errors.New("--models-config requires --paper-controls and --secrets-dir")
		}
		extra = append(extra, (&modelPanel{config: *modelsConfig, root: *controls, secrets: secrets}).serve)
	}
	var market *marketPanels
	if *radarReport != "" || *marketData {
		base := ""
		if *marketData {
			base = "https://fapi.binance.com"
		}
		market = newMarketPanels(*radarReport, base, time.Now)
	}
	var db *ledger.DB
	if *controls != "" {
		db, *path, err = openPaperControls(ctx, *controls)
		if err != nil {
			return err
		}
		defer db.Close()
		*readPath = filepath.Join(*controls, "ledger.sqlite")
	}
	var reader *ledger.DB
	if *readPath != "" {
		reader, err = ledger.OpenReadOnly(ctx, *readPath)
		if err != nil {
			return err
		}
		defer reader.Close()
	}
	listener, err := net.Listen("tcp", *bind)
	if err != nil {
		return err
	}
	defer listener.Close()
	auth := newConsoleAuth(token, user, password, time.Now)
	srv := &http.Server{Handler: consoleWithSetup(auth, *path, time.Now, db, reader, secrets, market, extra...), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	stop := context.AfterFunc(ctx, func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	})
	defer stop()
	if _, err := fmt.Fprintf(out, "%s: %s\n", i18n.Console("listening"), listener.Addr()); err != nil {
		return err
	}
	err = srv.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
