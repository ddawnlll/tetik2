package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"tetik/i18n"
	"tetik/internal/ledger"
)

type telegramUpdate struct {
	ID      int64 `json:"update_id"`
	Message *struct {
		Date int64  `json:"date"`
		Text string `json:"text"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		From struct {
			ID  int64 `json:"id"`
			Bot bool  `json:"is_bot"`
		} `json:"from"`
	} `json:"message"`
}

type paperTelegram struct {
	db       *ledger.DB
	state    string
	owner    int64
	botID    int64
	endpoint string
	client   *http.Client
	now      func() time.Time
}

func (t paperTelegram) prepare(ctx context.Context) error {
	_, err := t.db.SQL().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS go_telegram_commands(bot_id INTEGER NOT NULL, update_id INTEGER NOT NULL, PRIMARY KEY(bot_id, update_id)) WITHOUT ROWID`)
	return err
}

func (t paperTelegram) action(ctx context.Context, u telegramUpdate, at int64, command, reason string) (string, error) {
	payload, err := paperCommand(at, command, reason)
	if command != "max_size" && err != nil {
		return "", err
	}
	tx, err := t.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, `INSERT INTO go_telegram_commands VALUES(?,?) ON CONFLICT DO NOTHING`, t.botID, u.ID)
	if err != nil {
		return "", err
	}
	n, err := r.RowsAffected()
	if err != nil || n == 0 {
		return "", err
	}
	if command == "max_size" {
		if err := ledger.SetPaperMaxSize(ctx, tx, at, reason, "telegram", nil); err != nil {
			return "", err
		}
	} else {
		compressed, err := ledger.EncodePayload(payload)
		if err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO events(ts_ms,kind,payload) VALUES(?,'human',?)`, at, compressed); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if command == "halt" {
		return i18n.Console("halt_queued"), nil
	}
	if command == "max_size" {
		return i18n.Console("directive_saved"), nil
	}
	return i18n.Console("resume_restart_required"), nil
}

func (t paperTelegram) handle(ctx context.Context, u telegramUpdate) (string, error) {
	m := u.Message
	if u.ID < 0 || m == nil || m.Chat.Type != "private" || m.Chat.ID != t.owner || m.From.ID != t.owner || m.From.Bot || len(m.Text) > 1024 {
		return "", nil
	}
	words := strings.Fields(m.Text)
	if len(words) == 0 {
		return "", nil
	}
	now := t.now()
	switch words[0] {
	case "/halt":
		reason := strings.Join(words[1:], " ")
		if reason == "" {
			reason = i18n.Console("halt_reason")
		}
		return t.action(ctx, u, now.UnixMilli(), "halt", reason)
	case "/resume":
		if len(words) != 1 || m.Date < now.Unix()-300 || m.Date > now.Unix()+5 {
			return i18n.Console("telegram_resume_stale"), nil
		}
		return t.action(ctx, u, now.UnixMilli(), "resume", "")
	case "/directive":
		if len(words) != 3 || words[1] != "max_size" || !validPaperSize(words[2]) {
			return i18n.Console("telegram_paper_help"), nil
		}
		return t.action(ctx, u, now.UnixMilli(), "max_size", words[2])
	case "/status", "/pnl":
		if len(words) != 1 {
			return i18n.Console("telegram_paper_help"), nil
		}
		view, _ := shadowStatus(t.state, now.UnixMilli())
		if !view.Fresh {
			return i18n.Console("telegram_state_stale"), nil
		}
		var state struct {
			Account struct {
				Net *int64 `json:"realized_pnl_micro_usdt"`
			} `json:"account"`
			Guard struct {
				Halted *bool `json:"halted"`
			} `json:"guard"`
		}
		if json.Unmarshal(view.State, &state) != nil || state.Account.Net == nil || state.Guard.Halted == nil {
			return i18n.Console("telegram_state_stale"), nil
		}
		if words[0] == "/pnl" {
			return strings.ReplaceAll(i18n.Console("telegram_paper_pnl"), "{value}", strconv.FormatInt(*state.Account.Net, 10)), nil
		}
		brake, err := t.db.OwnerHalt(ctx)
		if err != nil {
			return "", err
		}
		if *state.Guard.Halted || brake == ledger.OwnerHaltHalted {
			return i18n.Console("status_halted"), nil
		}
		return i18n.Console("status_running"), nil
	default:
		return i18n.Console("telegram_paper_help"), nil
	}
}

func (t paperTelegram) request(ctx context.Context, method string, args any, dst any) error {
	body, err := json.Marshal(args)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid Telegram request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return errors.New("Telegram transport failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Telegram HTTP %d", resp.StatusCode)
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("invalid Telegram response size")
	}
	var wire struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(data, &wire) != nil || !wire.OK {
		return errors.New("Telegram request rejected")
	}
	if dst != nil && json.Unmarshal(wire.Result, dst) != nil {
		return errors.New("invalid Telegram result")
	}
	return nil
}

func (t paperTelegram) poll(ctx context.Context, out io.Writer, once bool) error {
	if err := t.prepare(ctx); err != nil {
		return err
	}
	var next int64
	for ctx.Err() == nil {
		var updates []telegramUpdate
		wait := 20
		if once {
			wait = 0
		}
		err := t.request(ctx, "getUpdates", map[string]any{"timeout": wait, "offset": next, "limit": 50, "allowed_updates": []string{"message"}}, &updates)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if updates == nil || len(updates) > 50 {
			return errors.New("invalid Telegram update batch")
		}
		var replies []string
		for _, u := range updates {
			if u.ID < next || u.ID == math.MaxInt64 {
				return errors.New("Telegram update order invalid")
			}
			reply, err := t.handle(ctx, u)
			if err != nil {
				return err
			}
			next = u.ID + 1
			if reply != "" {
				replies = append(replies, reply)
			}
		}
		replyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		for _, reply := range replies {
			if err := t.request(replyCtx, "sendMessage", map[string]any{"chat_id": t.owner, "text": reply}, nil); err != nil {
				fmt.Fprintln(out, "Telegram reply not delivered; check paper ledger")
				break
			}
		}
		cancel()
		if once {
			return nil
		}
	}
	return nil
}

func runTelegram(ctx context.Context, args []string, out io.Writer) error {
	f := flag.NewFlagSet("telegram", flag.ContinueOnError)
	f.SetOutput(out)
	root := f.String("paper-controls", "", "existing isolated Go paper-tools directory")
	once := f.Bool("once", false, "read one update batch")
	if err := f.Parse(args); err != nil {
		return help(err)
	}
	if *root == "" || f.NArg() != 0 {
		return errors.New("telegram: --paper-controls is required")
	}
	owner, err := strconv.ParseInt(os.Getenv("TELEGRAM_OWNER_CHAT_ID"), 10, 64)
	if err != nil || owner <= 0 {
		return errors.New("Telegram requires a positive private owner chat ID")
	}
	token := os.Getenv("TELEGRAM_BOT_TOKEN")
	bot, secret, ok := strings.Cut(token, ":")
	id, err := strconv.ParseInt(bot, 10, 64)
	if !ok || err != nil || id <= 0 || len(secret) < 16 || len(secret) > 128 || strings.Trim(secret, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		return errors.New("invalid Telegram bot token")
	}
	db, path, err := openPaperControls(ctx, *root)
	if err != nil {
		return err
	}
	defer db.Close()
	t := paperTelegram{db: db, state: path, owner: owner, botID: id, now: time.Now, endpoint: "https://api.telegram.org/bot" + token, client: &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	return t.poll(ctx, out, *once)
}
