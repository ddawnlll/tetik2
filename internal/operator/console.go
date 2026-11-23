package operator

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"tetik/i18n"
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
	expected := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		received, valid := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		actual := sha256.Sum256([]byte(received))
		if !valid || token == "" || subtle.ConstantTimeCompare(expected[:], actual[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Kasa"`)
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": i18n.Console("unauthorized")})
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

func serve(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("console", flag.ContinueOnError)
	flags.SetOutput(out)
	bind := flags.String("bind", "127.0.0.1:8080", "loopback listen address")
	path := flags.String("state", os.Getenv("TETIK_SHADOW_STATE"), "shadow status JSON")
	if err := flags.Parse(args); err != nil {
		return help(err)
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected console argument")
	}
	if *path == "" {
		*path = "var/shadow-go/state.json"
	}
	host, _, err := net.SplitHostPort(*bind)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("console requires a numeric loopback bind")
	}
	token := os.Getenv("KASA_TOKEN")
	if token == "" {
		return errors.New("KASA_TOKEN is required")
	}
	listener, err := net.Listen("tcp", *bind)
	if err != nil {
		return err
	}
	defer listener.Close()
	srv := &http.Server{Handler: consoleHandler(token, *path, time.Now), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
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
