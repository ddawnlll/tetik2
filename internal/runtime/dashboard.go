package runtime

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed dashboard.html
var dashboardHTML []byte

// runAIDashboard serves a strictly read-only, loopback-only local monitoring UI
// for Tetik2 paper runs and arena reports. It reads no credentials and sends no
// exchange or LLM requests.
func runAIDashboard(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ai-dashboard", flag.ContinueOnError)
	fs.SetOutput(out)
	addr := fs.String("addr", "127.0.0.1:8787", "loopback listen address (host:port)")
	paperDir := fs.String("dir", "var/ai-paper-v1", "supervised paper state directory")
	arenaDir := fs.String("arena-dir", "var", "root directory scanned for arena_report.json files")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected dashboard arguments")
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return fmt.Errorf("invalid --addr: %w", err)
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return errors.New("dashboard must bind strictly to loopback (127.0.0.1, localhost, or ::1)")
	}

	mux := newDashboardHandler(*paperDir, *arenaDir)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Tetik2 read-only dashboard listening on http://%s (exchange_writes=0)\n", ln.Addr().String())
	errCh := make(chan error, 1)
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	case serveErr := <-errCh:
		return serveErr
	}
}

func newDashboardHandler(paperDir, arenaDir string) http.Handler {
	mux := http.NewServeMux()
	setHeaders := func(w http.ResponseWriter, contentType string) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'")
	}

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		setHeaders(w, "text/html; charset=utf-8")
		_, _ = w.Write(dashboardHTML)
	})

	mux.HandleFunc("GET /api/sources", func(w http.ResponseWriter, r *http.Request) {
		setHeaders(w, "application/json; charset=utf-8")
		sources := discoverDashboardSources(paperDir, arenaDir)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"generated_utc":   time.Now().UTC(),
			"exchange_writes": 0,
			"sources":         sources,
		})
	})

	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		setHeaders(w, "application/json; charset=utf-8")
		sourceID := strings.TrimSpace(r.URL.Query().Get("source"))
		sources := discoverDashboardSources(paperDir, arenaDir)
		if len(sources) == 0 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"generated_utc":   time.Now().UTC(),
				"exchange_writes": 0,
				"paper_health":    probePaperHealth(paperDir, time.Now().UTC()),
				"empty":           true,
			})
			return
		}
		var chosen *dashboardSource
		for i := range sources {
			if sources[i].ID == sourceID {
				chosen = &sources[i]
				break
			}
		}
		if chosen == nil {
			chosen = &sources[0]
		}
		raw, err := os.ReadFile(chosen.path)
		if err != nil {
			http.Error(w, "failed to read selected report", http.StatusInternalServerError)
			return
		}
		if !json.Valid(raw) {
			http.Error(w, "selected report is invalid JSON", http.StatusInternalServerError)
			return
		}
		resp := map[string]any{
			"generated_utc":   time.Now().UTC(),
			"exchange_writes": 0,
			"source":          chosen,
			"paper_health":    probePaperHealth(paperDir, time.Now().UTC()),
			"data":            json.RawMessage(raw),
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		setHeaders(w, "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "mode": "read_only", "exchange_writes": 0})
	})

	return mux
}

type dashboardSource struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	Kind      string    `json:"kind"` // "paper" | "arena"
	UpdatedAt time.Time `json:"updated_at"`
	path      string
}

func discoverDashboardSources(paperDir, arenaDir string) []dashboardSource {
	var out []dashboardSource
	seen := map[string]bool{}
	add := func(id, label, kind, path string) {
		abs, err := filepath.Abs(path)
		if err != nil || seen[abs] {
			return
		}
		fi, err := os.Stat(abs)
		if err != nil || fi.IsDir() || fi.Size() == 0 {
			return
		}
		seen[abs] = true
		out = append(out, dashboardSource{
			ID:        id,
			Label:     label,
			Kind:      kind,
			UpdatedAt: fi.ModTime().UTC(),
			path:      abs,
		})
	}

	if paperDir != "" {
		add("paper:live", "Canlı Paper ("+filepath.Base(paperDir)+")", "paper", filepath.Join(paperDir, "dashboard_state.json"))
		if len(out) == 0 {
			add("paper:report", "Canlı Paper Rapor ("+filepath.Base(paperDir)+")", "paper", filepath.Join(paperDir, "report.json"))
		}
	}
	if arenaDir != "" {
		// Scan only 2 levels deep so discovery stays bounded and fast.
		entries, err := os.ReadDir(arenaDir)
		if err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				name := ent.Name()
				if name == "research" {
					continue
				}
				cand := filepath.Join(arenaDir, name, "arena_report.json")
				if fi, statErr := os.Stat(cand); statErr == nil && !fi.IsDir() && fi.Size() > 0 {
					add("arena:"+name, "Arena: "+name, "arena", cand)
				}
				candDash := filepath.Join(arenaDir, name, "dashboard_state.json")
				if fi, statErr := os.Stat(candDash); statErr == nil && !fi.IsDir() && fi.Size() > 0 {
					add("paper:"+name, "Paper: "+name, "paper", candDash)
				}
			}
		}
		// Direct arena_report.json if arenaDir points directly to one run folder.
		add("arena:direct", "Arena: "+filepath.Base(arenaDir), "arena", filepath.Join(arenaDir, "arena_report.json"))
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == "paper"
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

func probePaperHealth(dir string, now time.Time) map[string]any {
	watch, watchErr := paperLockHeld(dir, "watch.lock")
	worker, workerErr := paperLockHeld(dir, "paper.lock")
	halt := paperRunning(dir) != nil
	raw, readErr := os.ReadFile(filepath.Join(dir, "report.json"))
	reportValid := readErr == nil && validatePaperReport(raw, now) == nil
	return map[string]any{
		"dir":                dir,
		"supervisor_lock":    watch && watchErr == nil,
		"worker_lock":        worker && workerErr == nil,
		"halt_or_unreadable": halt,
		"report_valid":       reportValid,
		"ready":              watch && worker && reportValid && !halt && watchErr == nil && workerErr == nil,
	}
}
