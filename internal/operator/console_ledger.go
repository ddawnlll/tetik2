package operator

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"tetik/internal/ledger"
)

const boardColumns = `id,desk_id,ts_ms AS at,author,type AS kind,round,CASE WHEN length(CAST(body_json AS BLOB)) <= 8192 THEN body_json END AS body`

func serveLedgerPanel(w http.ResponseWriter, r *http.Request, read *ledger.DB, shadowPath string, now time.Time) bool {
	path := r.URL.Path
	desk := strings.HasPrefix(path, "/api/desk/")
	if !desk && path != "/api/episodes" && path != "/api/board" && path != "/api/posts" && path != "/api/sources" && path != "/api/learn" && path != "/api/state" && path != "/api/system" {
		return false
	}
	db := read.SQL()
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return true
	}
	limit := 100
	if param := r.URL.Query().Get("limit"); param != "" {
		n, err := strconv.ParseUint(param, 10, 64)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		limit = int(max(uint64(1), min(n, uint64(500))))
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var result any
	var err error
	switch path {
	case "/api/episodes":
		result, err = panelRows(ctx, db, `SELECT id,opened_ms AS opened_at,closed_ms AS closed_at,pnl_micro_usd AS net_micro_usdt,COALESCE(setup_id,'') AS setup,side,r_multiple FROM episodes ORDER BY opened_ms DESC,id DESC LIMIT ?`, limit)
	case "/api/board":
		result, err = panelRows(ctx, db, `SELECT `+boardColumns+` FROM board ORDER BY id DESC LIMIT ?`, limit)
	case "/api/posts":
		result, err = panelRows(ctx, db, `SELECT source,msg_id AS id,posted_ms AS at,text FROM ext_posts AS p WHERE deleted=0 AND version=(SELECT MAX(version) FROM ext_posts AS q WHERE q.source=p.source AND q.msg_id=p.msg_id) ORDER BY posted_ms DESC,source,msg_id LIMIT ?`, limit)
	case "/api/sources":
		result, err = panelRows(ctx, db, `SELECT source,mode,calls,timely_r_mean,followable_r_mean,followable_r_lcb,halflife_s,deleted_or_edited,updated_ms AS updated_at FROM source_cards ORDER BY source LIMIT 500`)
	case "/api/learn":
		result, err = learningPanel(ctx, db)
	case "/api/state":
		result, err = statePanel(ctx, read, shadowFor(shadowPath, now))
	case "/api/system":
		result, err = systemPanel(ctx, read, shadowFor(shadowPath, now))
	default:
		id, parseErr := strconv.ParseInt(strings.TrimPrefix(path, "/api/desk/"), 10, 64)
		if parseErr != nil || id <= 0 {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		result, err = deskPanel(ctx, db, id)
		if result == nil && err == nil {
			w.WriteHeader(http.StatusNotFound)
			return true
		}
	}
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	payload, err := json.Marshal(result)
	if err != nil || len(payload) > 8<<20 {
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	_, _ = w.Write(payload)
	return true
}

type panelQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func panelRows(ctx context.Context, db panelQuery, query string, args ...any) ([]map[string]any, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values, ptrs := make([]any, len(cols)), make([]any, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	result := make([]map[string]any, 0)
	var textBytes int
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(cols))
		for i, col := range cols {
			v := values[i]
			if text, ok := v.(string); ok {
				if len(text) > (4<<20)-textBytes {
					return nil, errors.New("ledger panel exceeds byte limit")
				}
				textBytes += len(text)
			}
			if col == "body" {
				v = nil
				if raw, ok := values[i].(string); ok && json.Valid([]byte(raw)) {
					v = json.RawMessage(raw)
				}
			}
			row[col] = v
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func learningPanel(ctx context.Context, db *sql.DB) (map[string]any, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	out := make(map[string]any, 3)
	for key, query := range map[string]string{
		"lessons":     `SELECT id,text,scope,status,support,contradict FROM lessons ORDER BY id LIMIT 500`,
		"arms":        `SELECT id,description,started_ms AS started_at,status FROM arms ORDER BY id LIMIT 500`,
		"experiments": `SELECT id,hypothesis,metric,expected,result FROM experiments ORDER BY id LIMIT 500`,
	} {
		out[key], err = panelRows(ctx, tx, query)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func deskPanel(ctx context.Context, db *sql.DB, id int64) (any, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	desks, err := panelRows(ctx, tx, `SELECT id,trigger_id,dossier_id,started_ms AS started_at,ended_ms AS ended_at,decision FROM desks WHERE id=?`, id)
	if err != nil || len(desks) == 0 {
		return nil, err
	}
	board, err := panelRows(ctx, tx, `SELECT `+boardColumns+` FROM board WHERE desk_id=? ORDER BY id LIMIT 500`, id)
	if err != nil {
		return nil, err
	}
	verdicts, err := panelRows(ctx, tx, `SELECT role,model,direction,p_win,round,outcome_hit FROM verdicts WHERE desk_id=? ORDER BY id LIMIT 500`, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"desk": desks[0], "board": board, "verdicts": verdicts}, nil
}
