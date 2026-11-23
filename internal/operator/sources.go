package operator

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tetik/internal/ledger"
)

type inboxPost struct {
	Source   string   `json:"source"`
	ID       string   `json:"msg_id"`
	Posted   *int64   `json:"posted_ms"`
	Received *int64   `json:"received_ms"`
	Text     string   `json:"text"`
	Media    []string `json:"media_paths"`
	Reply    *string  `json:"reply_to"`
	Deleted  bool     `json:"deleted"`
	Version  *int64   `json:"version"`
}

type inboxStats struct{ Fetched, Inserted, Versioned, Deleted, Unchanged int }

func runSources(ctx context.Context, command string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(out)
	path := fs.String("db", "var/ledger.sqlite", "ledger database")
	dir := fs.String("dir", "var/x-inbox", "X NDJSON inbox")
	once := false
	if command == "sources-sync" {
		fs.BoolVar(&once, "once", false, "one archival pass")
		fs.StringVar(dir, "x-inbox", *dir, "X NDJSON inbox")
	}
	if err := fs.Parse(args); err != nil {
		return help(err)
	}
	if fs.NArg() != 0 || command == "sources-sync" && !once {
		return errors.New("invalid sources arguments (sync requires --once)")
	}
	if command == "sources-sync" {
		return errors.New("Telegram source synchronization is not enabled; run x-inbox to archive local posts")
	}
	entries, err := os.ReadDir(*dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	db, err := ledger.Open(ctx, *path)
	if err != nil {
		return err
	}
	defer db.Close()
	stats := make(map[string]*inboxStats)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".ndjson" {
			continue
		}
		if err := readInbox(ctx, db.SQL(), filepath.Join(*dir, entry.Name()), stats); err != nil {
			return err
		}
	}
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	return e.Encode(stats)
}

func readInbox(ctx context.Context, db *sql.DB, path string, stats map[string]*inboxStats) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 1<<20)
	for line := 1; scan.Scan(); line++ {
		if len(bytes.TrimSpace(scan.Bytes())) == 0 {
			continue
		}
		var p inboxPost
		d := json.NewDecoder(bytes.NewReader(scan.Bytes()))
		d.DisallowUnknownFields()
		if d.Decode(&p) != nil || d.Decode(new(json.RawMessage)) != io.EOF || !strings.HasPrefix(p.Source, "x:") || strings.TrimSpace(p.ID) == "" || p.Posted == nil || p.Version != nil && *p.Version <= 0 {
			return fmt.Errorf("invalid inbox record %s:%d", filepath.Base(path), line)
		}
		s := stats[p.Source]
		if s == nil {
			s = &inboxStats{}
			stats[p.Source] = s
		}
		s.Fetched++
		if err := archivePost(ctx, tx, p, s); err != nil {
			return err
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

func archivePost(ctx context.Context, tx *sql.Tx, p inboxPost, s *inboxStats) error {
	var latest int64
	var text, media string
	var reply sql.NullString
	var deleted bool
	query := `SELECT version,text,media_paths,reply_to,deleted FROM ext_posts WHERE source=? AND msg_id=?`
	q := query + ` ORDER BY version DESC LIMIT 1`
	args := []any{p.Source, p.ID}
	if p.Version != nil {
		q = query + ` AND version=?`
		args = append(args, *p.Version)
	}
	err := tx.QueryRowContext(ctx, q, args...).Scan(&latest, &text, &media, &reply, &deleted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if p.Media == nil {
		p.Media = []string{}
	}
	m, err := json.Marshal(p.Media)
	if err != nil {
		return err
	}
	next := latest + 1
	if p.Version != nil {
		next = *p.Version
	}
	r := sql.NullString{}
	if p.Reply != nil {
		r = sql.NullString{String: *p.Reply, Valid: true}
	}
	if latest > 0 && p.Deleted {
		if p.Text == "" {
			p.Text = text
		}
		if len(p.Media) == 0 {
			m = []byte(media)
		}
		if p.Reply == nil {
			r = reply
		}
	}
	if latest > 0 && p.Text == text && string(m) == media && r == reply && p.Deleted == deleted {
		s.Unchanged++
		return nil
	}
	if p.Version != nil && latest > 0 {
		return errors.New("conflicting inbox version")
	}
	at := time.Now().UnixMilli()
	if p.Received != nil {
		at = *p.Received
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ext_posts(source,msg_id,version,posted_ms,received_ms,text,media_paths,reply_to,deleted) VALUES (?,?,?,?,?,?,?,?,?)`, p.Source, p.ID, next, *p.Posted, at, p.Text, string(m), r, p.Deleted); err != nil {
		return err
	}
	switch {
	case p.Deleted:
		s.Deleted++
	case next > 1:
		s.Versioned++
	default:
		s.Inserted++
	}
	return nil
}
