package guard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tetik/internal/ledger"
)

type guardGoldenFile struct {
	Cases []struct {
		Name string `json:"name"`
		Gate struct {
			InitMS            int64 `json:"init_ms"`
			AdmitMS           int64 `json:"admit_ms"`
			Halted            bool  `json:"halted"`
			OpeningMicroUSDT  int64 `json:"opening_micro_usdt"`
			DaySeeded         bool  `json:"day_seeded"`
			HasHistory        bool  `json:"has_history"`
			BreakerTripped    bool  `json:"breaker_tripped"`
			BreakerMissing    bool  `json:"breaker_missing"`
			StoreDayErr       bool  `json:"store_day_err"`
			SaveBreakerErr    bool  `json:"save_breaker_err"`
			BalanceOK         bool  `json:"balance_ok"`
			BalanceWallet     int64 `json:"balance_wallet"`
			BalanceUnrealized int64 `json:"balance_unrealized"`
			BalanceObservedMS int64 `json:"balance_observed_ms"`
			ReconstructOK     bool  `json:"reconstruct_ok"`
		} `json:"gate"`
		Call struct {
			Tool      string                     `json:"tool"`
			Arguments map[string]json.RawMessage `json:"arguments"`
		} `json:"call"`
		Account struct {
			BalanceMicroUSDT       int64 `json:"balance_micro_usdt"`
			PositionLots           int64 `json:"position_lots"`
			PositionEntryTicks     int64 `json:"position_entry_ticks"`
			RealizedTodayMicroUSDT int64 `json:"realized_today_micro_usdt"`
		} `json:"account"`
		Market struct {
			LastTicks int64 `json:"last_ticks"`
			MarkTicks int64 `json:"mark_ticks"`
			BidTicks  int64 `json:"bid_ticks"`
			AskTicks  int64 `json:"ask_ticks"`
			AtMS      int64 `json:"at_ms"`
		} `json:"market"`
		Policy struct {
			RiskPerTradePct float64 `json:"risk_per_trade_pct"`
			DailyLossPct    float64 `json:"daily_loss_pct"`
			MaxLeverage     uint32  `json:"max_leverage"`
		} `json:"policy"`
		Expected struct {
			Allowed bool   `json:"allowed"`
			Clause  string `json:"clause"`
		} `json:"expected"`
	} `json:"cases"`
}

type goldenEvidence struct {
	balanceOK     bool
	balance       Balance
	reconstructOK bool
}

func (e goldenEvidence) Balance(context.Context) (Balance, error) {
	if !e.balanceOK {
		return Balance{}, errors.New("exchange timeout")
	}
	return e.balance, nil
}

func (e goldenEvidence) Reconstruct(context.Context) (int64, error) {
	if !e.reconstructOK {
		return 0, errors.New("reconstruction unavailable")
	}
	return 20_000_000, nil
}

func TestRustGoldenGuardVerdicts(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "rust", "guard_verdicts.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var g guardGoldenFile
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}
	if len(g.Cases) < 40 {
		t.Fatalf("expected >=40 guard cases, got %d", len(g.Cases))
	}

	ctx := context.Background()
	for _, tc := range g.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			var sqlDB *sql.DB
			if !tc.Gate.StoreDayErr {
				dbPath := filepath.Join(t.TempDir(), "ledger.sqlite")
				ldb, err := ledger.Open(ctx, dbPath)
				if err != nil {
					t.Fatalf("open ledger: %v", err)
				}
				t.Cleanup(func() { _ = ldb.Close() })
				sqlDB = ldb.SQL()

				if tc.Gate.HasHistory {
					if _, err := sqlDB.ExecContext(ctx, `INSERT INTO events(ts_ms, kind, payload) VALUES (1, 'poll', X'00')`); err != nil {
						t.Fatalf("seed history: %v", err)
					}
				}
				if tc.Gate.DaySeeded {
					day := utcDay(time.UnixMilli(tc.Gate.InitMS))
					if _, err := sqlDB.ExecContext(ctx,
						`INSERT INTO guard_state(day_utc, opening_balance_micro_usdt, source, recorded_at_ms) VALUES (?, ?, 'recorded', ?)`,
						day, tc.Gate.OpeningMicroUSDT, tc.Gate.InitMS); err != nil {
						t.Fatalf("seed guard_state: %v", err)
					}
					if tc.Gate.BreakerMissing {
						// Rust stores breaker separately and returns breaker_state_unavailable
						// when no breaker row exists for the day; Go checks for future day_utc
						// rows in guard_state to produce breaker_state_unavailable.
						if _, err := sqlDB.ExecContext(ctx,
							`INSERT INTO guard_state(day_utc, opening_balance_micro_usdt, source, recorded_at_ms) VALUES (?, ?, 'recorded', ?)`,
							day+1, tc.Gate.OpeningMicroUSDT, tc.Gate.InitMS+86_400_000); err != nil {
							t.Fatalf("seed future guard_state: %v", err)
						}
					}
					if tc.Gate.SaveBreakerErr {
						// Make UPDATE guard_state fail via a SQLite trigger to simulate store write failure.
						if _, err := sqlDB.ExecContext(ctx,
							`CREATE TRIGGER fail_breaker_update BEFORE UPDATE ON guard_state BEGIN SELECT RAISE(ABORT, 'store write failed'); END`); err != nil {
							t.Fatalf("create trigger: %v", err)
						}
					}
				}
			}

			now := time.UnixMilli(tc.Gate.InitMS)
			ev := goldenEvidence{
				balanceOK: tc.Gate.BalanceOK,
				balance: Balance{
					Wallet:     tc.Gate.BalanceWallet,
					Unrealized: tc.Gate.BalanceUnrealized,
					Observed:   time.UnixMilli(tc.Gate.BalanceObservedMS),
				},
				reconstructOK: tc.Gate.ReconstructOK,
			}
			gate := New(sqlDB, ev, func() time.Time { return now })
			if tc.Gate.Halted {
				gate.Halt()
			}
			now = time.UnixMilli(tc.Gate.AdmitMS)

			call := Call{Tool: tc.Call.Tool, Args: tc.Call.Arguments}
			acct := Account{
				Position: tc.Account.PositionLots,
				Entry:    tc.Account.PositionEntryTicks,
				Balance:  tc.Account.BalanceMicroUSDT,
				Realized: tc.Account.RealizedTodayMicroUSDT,
			}
			mkt := Market{
				Last: tc.Market.LastTicks,
				Mark: tc.Market.MarkTicks,
				Bid:  tc.Market.BidTicks,
				Ask:  tc.Market.AskTicks,
				At:   time.UnixMilli(tc.Market.AtMS),
			}
			pol := Policy{
				RiskPct:      int64(math.Round(tc.Policy.RiskPerTradePct * 1_000_000)),
				DailyLossPct: int64(math.Round(tc.Policy.DailyLossPct * 1_000_000)),
				Leverage:     tc.Policy.MaxLeverage,
			}

			got := gate.Admit(ctx, call, acct, mkt, pol)
			if got.Allowed() != tc.Expected.Allowed || got.Clause != tc.Expected.Clause {
				t.Errorf("Admit() = {allowed:%v clause:%q}, want {allowed:%v clause:%q}",
					got.Allowed(), got.Clause, tc.Expected.Allowed, tc.Expected.Clause)
			}
		})
	}
}
