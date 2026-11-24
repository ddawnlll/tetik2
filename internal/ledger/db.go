// Package ledger owns the append-only SQLite event log, trade record and
// migration policy shared with the legacy Rust harness.
//
// The schema and the migration files are byte-for-byte compatible with
// crates/ledger in the reference repository: rows written by either harness
// can be read by the other. Event payloads stay zstd-compressed canonical JSON
// exactly as the reference writer stores them.
package ledger

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

// LatestVersion is the newest schema version this package ships.
const LatestVersion = "0005"

//go:embed migrations/*.sql
var migrationFiles embed.FS

type migration struct {
	version string
	sql     string
}

func loadMigrations() ([]migration, error) {
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	migrations := make([]migration, 0, len(names))
	for _, name := range names {
		text, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			return nil, err
		}
		version := strings.SplitN(name, "_", 2)[0]
		if len(version) != 4 {
			return nil, fmt.Errorf("ledger migration %q has no version prefix", name)
		}
		migrations = append(migrations, migration{version: version, sql: string(text)})
	}
	return migrations, nil
}

// DB is one open ledger connection. Writes are serialized by database/sql.
type DB struct {
	sql  *sql.DB
	path string
}

// Path returns the database path.
func (db *DB) Path() string { return db.path }

// SQL exposes the underlying handle for compatible components such as guard.
func (db *DB) SQL() *sql.DB { return db.sql }

// Close closes the database.
func (db *DB) Close() error {
	if db == nil || db.sql == nil {
		return nil
	}
	return db.sql.Close()
}

func ensureParent(path string) error {
	parent := filepath.Dir(path)
	if parent == "" || parent == "." {
		return nil
	}
	return os.MkdirAll(parent, 0o755)
}

func fileDSN(path, mode string, durable bool) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	params := url.Values{"mode": {mode}, "_pragma": {"busy_timeout(5000)"}}
	if mode != "ro" {
		sync := "synchronous(NORMAL)"
		if durable {
			sync = "synchronous(FULL)"
		}
		params["_pragma"] = append(params["_pragma"], sync, "foreign_keys(ON)")
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: params.Encode()}
	return u.String(), nil
}

// Migrate creates or upgrades the database at path and returns its version.
func Migrate(ctx context.Context, path string) (string, error) {
	db, err := Open(ctx, path)
	if err != nil {
		return "", err
	}
	defer db.Close()
	return LatestVersion, nil
}

// Open opens a writable ledger, applies pending migrations and returns it.
func Open(ctx context.Context, path string) (*DB, error) {
	return openWritable(ctx, path, false)
}

// OpenDurable uses full SQLite synchronization for owner controls and state
// that must outlast a separately fsynced checkpoint.
func OpenDurable(ctx context.Context, path string) (*DB, error) {
	return openWritable(ctx, path, true)
}

func openWritable(ctx context.Context, path string, durable bool) (*DB, error) {
	if path == "" {
		return nil, errors.New("ledger path is empty")
	}
	if err := ensureParent(path); err != nil {
		return nil, err
	}
	dsn, err := fileDSN(path, "rwc", durable)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA journal_mode=WAL`); err != nil {
		db.Close()
		return nil, fmt.Errorf("ledger pragmas: %w", err)
	}
	if err := applyMigrations(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &DB{sql: db, path: path}, nil
}

func applyMigrations(ctx context.Context, db *sql.DB) error {
	migrations, err := loadMigrations()
	if err != nil {
		return fmt.Errorf("ledger migrations: %w", err)
	}
	if _, err := db.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_ms INTEGER NOT NULL
		);`); err != nil {
		return fmt.Errorf("ledger migration table: %w", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		return fmt.Errorf("ledger migration versions: %w", err)
	}
	applied := map[string]bool{}
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return err
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, m := range migrations {
		if applied[m.version] {
			continue
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			tx.Rollback()
			return fmt.Errorf("ledger migration %s: %w", m.version, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, applied_ms) VALUES (?, ?)`,
			m.version, nowMillis()); err != nil {
			tx.Rollback()
			return fmt.Errorf("ledger migration %s record: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("ledger migration %s commit: %w", m.version, err)
		}
	}
	return nil
}

// Validate opens path read-only and verifies every shipped migration is
// recorded and that no unknown future schema version is present. It never
// writes to the database.
func Validate(ctx context.Context, path string) (string, error) {
	db, err := openReadOnly(ctx, path)
	if err != nil {
		return "", err
	}
	defer db.Close()
	return validateHandle(ctx, db)
}

// OpenReadOnly opens an existing ledger without applying migrations or writing
// to the file. It validates the schema before returning the handle.
func OpenReadOnly(ctx context.Context, path string) (*DB, error) {
	db, err := openReadOnly(ctx, path)
	if err != nil {
		return nil, err
	}
	if _, err := validateHandle(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &DB{sql: db, path: path}, nil
}

func openReadOnly(ctx context.Context, path string) (*sql.DB, error) {
	if path == "" {
		return nil, errors.New("ledger path is empty")
	}
	if info, err := os.Stat(path); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, errors.New("ledger path must be a regular file")
	}
	dsn, err := fileDSN(path, "ro", false)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Validate checks the schema of an open ledger.
func (db *DB) Validate(ctx context.Context) (string, error) {
	return validateHandle(ctx, db.sql)
}

func validateHandle(ctx context.Context, db *sql.DB) (string, error) {
	rows, err := db.QueryContext(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		return "", fmt.Errorf("ledger schema is unreadable: %w", err)
	}
	defer rows.Close()
	known := map[string]bool{}
	migrations, err := loadMigrations()
	if err != nil {
		return "", err
	}
	for _, m := range migrations {
		known[m.version] = true
	}
	seen := make([]string, 0, len(migrations))
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			return "", err
		}
		if !known[version] {
			return "", fmt.Errorf("ledger has unknown schema version %q", version)
		}
		seen = append(seen, version)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(seen) != len(migrations) {
		return "", fmt.Errorf("ledger is at schema %v, want %s", seen, LatestVersion)
	}
	return LatestVersion, nil
}
