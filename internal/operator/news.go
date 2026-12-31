package operator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"tetik/internal/ledger"
)

const (
	newsFeedLimit = 2 << 20
	newsMaxItems  = 60
	newsMaxAge    = 7 * 24 * time.Hour
)

var (
	htmlTag    = regexp.MustCompile(`<[^>]*>`)
	whitespace = regexp.MustCompile(`\s+`)
)

type newsFeed struct {
	ID   string `toml:"id"`
	Kind string `toml:"kind"`
	URL  string `toml:"url"`
	Mode string `toml:"mode"`
}

// loadNewsFeeds returns the public RSS entries. Channels that need an account
// stay with their own importers.
func loadNewsFeeds(dir string) ([]newsFeed, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "sources.toml"))
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Source []newsFeed `toml:"source"`
	}
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	var feeds []newsFeed
	seen := map[string]bool{}
	for _, f := range cfg.Source {
		if f.Kind != "rss" {
			continue
		}
		u, err := url.Parse(f.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || !strings.HasPrefix(f.ID, "rss:") || f.Mode != "context" || seen[f.ID] {
			return nil, fmt.Errorf("invalid rss source %q: it needs an https url, a unique rss: id and context mode", f.ID)
		}
		seen[f.ID] = true
		feeds = append(feeds, f)
	}
	if len(feeds) == 0 {
		return nil, errors.New("no rss source configured")
	}
	return feeds, nil
}

func plainText(s string, limit int) string {
	s = strings.TrimSpace(whitespace.ReplaceAllString(html.UnescapeString(htmlTag.ReplaceAllString(html.UnescapeString(s), " ")), " "))
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit])) + "…"
	}
	return s
}

func parseFeed(data []byte, id string, now time.Time) ([]inboxPost, error) {
	var doc struct {
		Items []struct {
			Title string `xml:"title"`
			Link  string `xml:"link"`
			GUID  string `xml:"guid"`
			Date  string `xml:"pubDate"`
			Text  string `xml:"description"`
		} `xml:"channel>item"`
	}
	if err := xml.NewDecoder(bytes.NewReader(data)).Decode(&doc); err != nil {
		return nil, errors.New("invalid rss document")
	}
	if len(doc.Items) == 0 {
		return nil, errors.New("rss document has no items")
	}
	var posts []inboxPost
	for _, item := range doc.Items[:min(len(doc.Items), newsMaxItems)] {
		title := plainText(item.Title, 300)
		var posted time.Time
		var err error
		for _, layout := range []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST"} {
			if posted, err = time.Parse(layout, strings.TrimSpace(item.Date)); err == nil {
				break
			}
		}
		if title == "" || err != nil || posted.After(now.Add(10*time.Minute)) || now.Sub(posted) > newsMaxAge {
			continue
		}
		text := title
		if body := plainText(item.Text, 600); body != "" && body != title {
			text += "\n" + body
		}
		key := strings.TrimSpace(item.GUID)
		if key == "" {
			key = strings.TrimSpace(item.Link)
		}
		if key == "" {
			key = title
		}
		at, received := posted.UnixMilli(), now.UnixMilli()
		posts = append(posts, inboxPost{Source: id, ID: fmt.Sprintf("%x", sha256.Sum256([]byte(key)))[:24], Posted: &at, Received: &received, Text: text})
	}
	return posts, nil
}

func fetchFeed(ctx context.Context, client *http.Client, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tetik-news/0.1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("rss transport failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rss HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, newsFeedLimit+1))
	if err != nil || len(data) > newsFeedLimit {
		return nil, errors.New("rss response is unreadable or too large")
	}
	return data, nil
}

func syncFeed(ctx context.Context, db *ledger.DB, client *http.Client, f newsFeed, now time.Time) (inboxStats, error) {
	var stats inboxStats
	data, err := fetchFeed(ctx, client, f.URL)
	if err != nil {
		return stats, err
	}
	posts, err := parseFeed(data, f.ID, now)
	if err != nil {
		return stats, err
	}
	tx, err := db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return stats, err
	}
	defer tx.Rollback()
	for _, p := range posts {
		stats.Fetched++
		if err := archivePost(ctx, tx, p, &stats); err != nil {
			return stats, err
		}
	}
	// A new card starts unmeasured. An audited card keeps its numbers and mode.
	if _, err := tx.ExecContext(ctx, `INSERT INTO source_cards(source,mode,calls,deleted_or_edited,updated_ms) VALUES (?,'context',0,0,?) ON CONFLICT(source) DO UPDATE SET updated_ms=excluded.updated_ms`, f.ID, now.UnixMilli()); err != nil {
		return stats, err
	}
	return stats, tx.Commit()
}

// runNews archives public RSS headlines as untrusted context. It never creates a
// signal, a call or an order.
func runNews(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("news-sync", flag.ContinueOnError)
	fs.SetOutput(out)
	path := fs.String("db", "", "existing ledger database")
	config := fs.String("config-dir", "config", "configuration directory")
	every := fs.Duration("every", 0, "repeat with this pause (at least 1m); zero runs once")
	if err := fs.Parse(args); err != nil {
		return help(err)
	}
	if fs.NArg() != 0 || *path == "" || *every != 0 && *every < time.Minute {
		return errors.New("news-sync requires --db and --every of at least 1m")
	}
	feeds, err := loadNewsFeeds(*config)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(*path); err != nil || !info.Mode().IsRegular() {
		return errors.New("news-sync requires an existing ledger file")
	}
	db, err := ledger.OpenDurable(ctx, *path)
	if err != nil {
		return err
	}
	defer db.Close()
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 3 || r.URL.Scheme != "https" {
			return errors.New("rss redirect refused")
		}
		return nil
	}}
	for {
		failed := 0
		for _, f := range feeds {
			stats, err := syncFeed(ctx, db, client, f, time.Now())
			line := map[string]any{"source": f.ID, "stats": stats}
			if err != nil {
				failed++
				line["error"] = err.Error()
			}
			if err != nil || stats.Inserted+stats.Versioned > 0 {
				_ = json.NewEncoder(out).Encode(line)
			}
		}
		if *every == 0 {
			if failed == len(feeds) {
				return errors.New("every rss source failed")
			}
			return nil
		}
		timer := time.NewTimer(*every)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}
