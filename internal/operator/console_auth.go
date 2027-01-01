package operator

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"tetik/i18n"
)

const (
	consoleSessionTTL    = 12 * time.Hour
	consoleMaxSessions   = 32
	consoleLoginWindow   = time.Minute
	consoleMaxLoginFails = 5
)

type consoleAuth struct {
	hasToken  bool
	tokenHash [32]byte
	hasLogin  bool
	userHash  [32]byte
	passHash  [32]byte
	clock     func() time.Time

	mu       sync.Mutex
	sessions map[[32]byte]int64 // sha256(token) -> expires_at_ms
	failedAt []int64            // recent failed login timestamps (ms)
}

func validateConsoleAuthEnv(token, user, password string) error {
	if (user == "") != (password == "") {
		return errors.New("KASA_USER and KASA_PASSWORD must both be set")
	}
	if token == "" && user == "" {
		return errors.New("KASA_TOKEN or KASA_USER and KASA_PASSWORD is required")
	}
	return nil
}

func newConsoleAuth(token, user, password string, clock func() time.Time) *consoleAuth {
	if clock == nil {
		clock = time.Now
	}
	a := &consoleAuth{
		clock:    clock,
		sessions: make(map[[32]byte]int64),
	}
	if token != "" {
		a.hasToken = true
		a.tokenHash = sha256.Sum256([]byte(token))
	}
	if user != "" && password != "" {
		a.hasLogin = true
		a.userHash = sha256.Sum256([]byte(user))
		a.passHash = sha256.Sum256([]byte(password))
	}
	return a
}

func (a *consoleAuth) verifyBearer(received string) bool {
	if received == "" {
		return false
	}
	actual := sha256.Sum256([]byte(received))
	if a.hasToken && subtle.ConstantTimeCompare(a.tokenHash[:], actual[:]) == 1 {
		return true
	}
	if !a.hasLogin {
		return false
	}
	now := a.clock().UnixMilli()
	a.mu.Lock()
	defer a.mu.Unlock()
	exp, ok := a.sessions[actual]
	if !ok {
		return false
	}
	if now >= exp {
		delete(a.sessions, actual)
		return false
	}
	return true
}

func (a *consoleAuth) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !a.hasLogin {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": i18n.Console("not_found")})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	now := a.clock().UnixMilli()
	cutoff := now - consoleLoginWindow.Milliseconds()

	a.mu.Lock()
	a.pruneFailuresLocked(cutoff)
	if len(a.failedAt) >= consoleMaxLoginFails {
		a.mu.Unlock()
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": i18n.Console("too_many_attempts")})
		return
	}
	a.mu.Unlock()

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || body.Username == "" || body.Password == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	uHash := sha256.Sum256([]byte(body.Username))
	pHash := sha256.Sum256([]byte(body.Password))
	uOK := subtle.ConstantTimeCompare(a.userHash[:], uHash[:])
	pOK := subtle.ConstantTimeCompare(a.passHash[:], pHash[:])
	if (uOK & pOK) != 1 {
		a.mu.Lock()
		a.pruneFailuresLocked(cutoff)
		a.failedAt = append(a.failedAt, now)
		a.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": i18n.Console("invalid_credentials")})
		return
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	tok := hex.EncodeToString(raw[:])
	tokHash := sha256.Sum256([]byte(tok))
	expiresAt := now + consoleSessionTTL.Milliseconds()

	a.mu.Lock()
	a.pruneSessionsLocked(now)
	if len(a.sessions) >= consoleMaxSessions {
		var oldestKey [32]byte
		var oldestExp int64
		first := true
		for k, exp := range a.sessions {
			if first || exp < oldestExp {
				oldestKey, oldestExp, first = k, exp, false
			}
		}
		if !first {
			delete(a.sessions, oldestKey)
		}
	}
	a.sessions[tokHash] = expiresAt
	a.mu.Unlock()

	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"token":         tok,
		"expires_at_ms": expiresAt,
	})
}

func (a *consoleAuth) handleLogout(w http.ResponseWriter, r *http.Request, received string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if received != "" {
		h := sha256.Sum256([]byte(received))
		a.mu.Lock()
		delete(a.sessions, h)
		a.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *consoleAuth) pruneFailuresLocked(cutoff int64) {
	kept := a.failedAt[:0]
	for _, ts := range a.failedAt {
		if ts > cutoff {
			kept = append(kept, ts)
		}
	}
	a.failedAt = kept
}

func (a *consoleAuth) pruneSessionsLocked(now int64) {
	for k, exp := range a.sessions {
		if now >= exp {
			delete(a.sessions, k)
		}
	}
}
