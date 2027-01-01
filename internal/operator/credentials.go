package operator

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"tetik/i18n"
)

// Files of the credential store. Model and exchange secrets stay in separate
// files, so a paper or shadow unit can load the first without the second.
const (
	modelSecretsFile = "model.env"
	demoSecretsFile  = "binance-demo.env"
	secretsFileLimit = 8 << 10
	secretMinLen     = 8
	secretMaxLen     = 512
	// A hint is only shown for keys long enough that four characters reveal little.
	secretHintMinLen = 20
)

var (
	errSecretStore = errors.New("credential store is unusable")
	errSecretValue = errors.New("credential value is invalid")
)

// credentialSpec maps one entry of the setup window to fixed variable names. The
// client never chooses a variable or file name.
type credentialSpec struct {
	id        string
	file      string
	keyEnv    string
	secretEnv string // empty when the credential has only one part
}

var credentialSpecs = []credentialSpec{
	{id: "opencode-go", file: modelSecretsFile, keyEnv: "OPENCODE_GO_API_KEY"},
	{id: "gemini-app", file: modelSecretsFile, keyEnv: "GEMINI_GATEWAY_KEY"},
	{id: "deepseek-direct", file: modelSecretsFile, keyEnv: "DEEPSEEK_API_KEY"},
	{id: "cliproxy", file: modelSecretsFile, keyEnv: "CLIPROXY_API_KEY"},
	{id: "binance-demo", file: demoSecretsFile, keyEnv: "TETIK_DEMO_API_KEY", secretEnv: "TETIK_DEMO_API_SECRET"},
}

// credentialStatus never contains a stored value, only the end of a long key.
type credentialStatus struct {
	ID         string `json:"id"`
	Configured bool   `json:"configured"`
	Hint       string `json:"hint"`
	UpdatedMS  *int64 `json:"updated_ms"`
}

// credentialStore keeps owner-entered API keys in systemd EnvironmentFile format.
type credentialStore struct {
	dir string
	mu  sync.Mutex
}

// openCredentialStore requires a private directory that belongs to this user.
func openCredentialStore(dir string) (*credentialStore, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &credentialStore{dir: dir}
	if err := s.checkDir(); err != nil {
		return nil, err
	}
	for _, file := range []string{modelSecretsFile, demoSecretsFile} {
		if _, _, err := s.read(file); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *credentialStore) checkDir() error {
	var st unix.Stat_t
	if err := unix.Lstat(s.dir, &st); err != nil {
		return fmt.Errorf("%w: %w", errSecretStore, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0o077 != 0 || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%w: directory must be owned by this user with mode 0700", errSecretStore)
	}
	return nil
}

func knownSecretName(file, name string) bool {
	return slices.ContainsFunc(credentialSpecs, func(c credentialSpec) bool {
		return c.file == file && (name == c.keyEnv || c.secretEnv != "" && name == c.secretEnv)
	})
}

// validSecret accepts only characters that need no quoting in an environment
// file or a shell, so a value can never add a second variable.
func validSecret(value string) bool {
	if len(value) < secretMinLen || len(value) > secretMaxLen {
		return false
	}
	for _, c := range []byte(value) {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.:/+=", c) >= 0) {
			return false
		}
	}
	return true
}

// read returns an empty map for a missing file and refuses anything that this
// store did not write. Errors never quote the content.
func (s *credentialStore) read(file string) (map[string]string, time.Time, error) {
	values := map[string]string{}
	f, err := os.OpenFile(filepath.Join(s.dir, file), os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return values, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: cannot open %s", errSecretStore, file)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > secretsFileLimit {
		return nil, time.Time{}, fmt.Errorf("%w: %s must be a regular file with mode 0600", errSecretStore, file)
	}
	data, err := io.ReadAll(io.LimitReader(f, secretsFileLimit+1))
	if err != nil || len(data) > secretsFileLimit {
		return nil, time.Time{}, fmt.Errorf("%w: cannot read %s", errSecretStore, file)
	}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		_, duplicate := values[name]
		if !ok || duplicate || !knownSecretName(file, name) || !validSecret(value) {
			return nil, time.Time{}, fmt.Errorf("%w: unexpected line in %s", errSecretStore, file)
		}
		values[name] = value
	}
	return values, info.ModTime(), nil
}

// write replaces the file atomically, so a reader sees the old or the new set.
func (s *credentialStore) write(file string, values map[string]string) (err error) {
	var body strings.Builder
	body.WriteString("# Written by tetik console. Do not edit while it runs.\n")
	for _, c := range credentialSpecs {
		if c.file != file {
			continue
		}
		for _, name := range []string{c.keyEnv, c.secretEnv} {
			if value := values[name]; name != "" && value != "" {
				body.WriteString(name + "=" + value + "\n")
			}
		}
	}
	// CreateTemp uses mode 0600.
	tmp, err := os.CreateTemp(s.dir, "."+file+"-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.WriteString(body.String()); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(s.dir, file)); err != nil {
		return err
	}
	d, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (s *credentialStore) status() ([]credentialStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkDir(); err != nil {
		return nil, err
	}
	out := make([]credentialStatus, 0, len(credentialSpecs))
	for _, c := range credentialSpecs {
		values, modified, err := s.read(c.file)
		if err != nil {
			return nil, err
		}
		item := credentialStatus{ID: c.id}
		key := values[c.keyEnv]
		if key != "" && (c.secretEnv == "" || values[c.secretEnv] != "") {
			item.Configured = true
			if len(key) >= secretHintMinLen {
				item.Hint = key[len(key)-4:]
			}
			ms := modified.UnixMilli()
			item.UpdatedMS = &ms
		}
		out = append(out, item)
	}
	return out, nil
}

// set stores one credential, or removes it when key and secret are both empty.
func (s *credentialStore) set(c credentialSpec, key, secret string) error {
	remove := key == "" && secret == ""
	if !remove && (!validSecret(key) || c.secretEnv != "" && !validSecret(secret) || c.secretEnv == "" && secret != "") {
		return errSecretValue
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkDir(); err != nil {
		return err
	}
	values, _, err := s.read(c.file)
	if err != nil {
		return err
	}
	delete(values, c.keyEnv)
	delete(values, c.secretEnv)
	if !remove {
		values[c.keyEnv] = key
		if c.secretEnv != "" {
			values[c.secretEnv] = secret
		}
	}
	return s.write(c.file, values)
}

// serve handles /api/setup and /api/setup/{id}. The caller has already checked
// the bearer token.
func (s *credentialStore) serve(w http.ResponseWriter, r *http.Request) {
	fail := func(code int, key string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": i18n.Console(key)})
	}
	reply := func() {
		items, err := s.status()
		if err != nil {
			fail(http.StatusServiceUnavailable, "setup_store_unusable")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"credentials": items, "restart_required": r.Method != http.MethodGet})
	}
	if r.URL.Path == "/api/setup" {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		reply()
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/setup/")
	i := slices.IndexFunc(credentialSpecs, func(c credentialSpec) bool { return c.id == id })
	if i < 0 {
		fail(http.StatusNotFound, "not_found")
		return
	}
	var body struct {
		Key    string `json:"key"`
		Secret string `json:"secret"`
	}
	switch r.Method {
	case http.MethodPost:
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || body.Key == "" {
			fail(http.StatusBadRequest, "setup_invalid_value")
			return
		}
	case http.MethodDelete:
	default:
		w.Header().Set("Allow", "POST, DELETE")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := s.set(credentialSpecs[i], body.Key, body.Secret); errors.Is(err, errSecretValue) {
		fail(http.StatusBadRequest, "setup_invalid_value")
		return
	} else if err != nil {
		fail(http.StatusServiceUnavailable, "setup_store_unusable")
		return
	}
	reply()
}
