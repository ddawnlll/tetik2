package binance

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"tetik/internal/fixed"
	"tetik/internal/guard"
)

var _ guard.RecoverySource = (*Demo)(nil)
var _ guard.Evidence = (*Demo)(nil)

type riskAccount struct {
	MultiAsset *bool `json:"multiAssetsMargin"`
	Assets     []struct {
		Asset      string `json:"asset"`
		Wallet     string `json:"walletBalance"`
		Unrealized string `json:"unrealizedProfit"`
		Updated    *int64 `json:"updateTime"`
	} `json:"assets"`
	Positions []struct {
		Symbol  string `json:"symbol"`
		Side    string `json:"positionSide"`
		Amount  string `json:"positionAmt"`
		Updated *int64 `json:"updateTime"`
	} `json:"positions"`
}

func (d *Demo) readRiskAccount(ctx context.Context) (guard.RecoveryAccount, guard.Balance, error) {
	var account guard.RecoveryAccount
	var bal guard.Balance
	if _, err := d.clockSkew(ctx); err != nil {
		return account, bal, err
	}
	bal.Observed = d.now()
	var wire riskAccount
	if err := d.signed(ctx, http.MethodGet, "/fapi/v2/account", url.Values{}, &wire); err != nil {
		return account, bal, err
	}
	if wire.MultiAsset == nil || *wire.MultiAsset {
		return account, bal, errors.New("risk evidence requires explicit single-asset margin")
	}
	assets, positions := 0, 0
	for _, a := range wire.Assets {
		if a.Asset != "USDT" {
			continue
		}
		var e1, e2 error
		bal.Wallet, e1 = microUSDT(a.Wallet, false)
		bal.Unrealized, e2 = microUSDT(a.Unrealized, false)
		if e1 != nil || e2 != nil || bal.Wallet < 0 || a.Updated == nil || *a.Updated < 0 {
			return account, bal, errors.New("invalid exact USDT risk balance")
		}
		account.Wallet = bal.Wallet
		account.UpdatedMS = max(account.UpdatedMS, *a.Updated)
		assets++
	}
	for _, p := range wire.Positions {
		if p.Symbol == guard.Symbol && p.Side == "BOTH" {
			lots, err := fixed.Parse(p.Amount, 3)
			if err != nil || p.Updated == nil || *p.Updated < 0 {
				return account, bal, errors.New("invalid BTCUSDT risk position")
			}
			account.Position = lots
			account.UpdatedMS = max(account.UpdatedMS, *p.Updated)
			positions++
		} else if !equalsUnits(p.Amount, 8, 0) {
			return account, bal, errors.New("unmanaged position in demo risk evidence")
		}
	}
	if assets != 1 || positions != 1 || account.UpdatedMS > d.now().UnixMilli() {
		return account, bal, errors.New("incomplete or future risk account evidence")
	}
	if _, err := d.clockSkew(ctx); err != nil {
		return account, bal, err
	}
	if age := d.now().Sub(bal.Observed); age < 0 || age > guard.MaxAge {
		return account, bal, errors.New("stale demo risk account evidence")
	}
	return account, bal, nil
}

func (d *Demo) Account(ctx context.Context) (guard.RecoveryAccount, error) {
	a, _, err := d.readRiskAccount(ctx)
	return a, err
}

func (d *Demo) Balance(ctx context.Context) (guard.Balance, error) {
	_, b, err := d.readRiskAccount(ctx)
	return b, err
}

func (d *Demo) Reconstruct(ctx context.Context) (int64, error) {
	return guard.Reconstruct(ctx, d, d.now)
}

type riskIncome struct {
	Kind   string `json:"incomeType"`
	Amount string `json:"income"`
	Asset  string `json:"asset"`
	Time   int64  `json:"time"`
	ID     *int64 `json:"tranId"`
}

type riskFill struct {
	ID       *int64 `json:"id"`
	Time     int64  `json:"time"`
	Side     string `json:"side"`
	Position string `json:"positionSide"`
	Quantity string `json:"qty"`
	Symbol   string `json:"symbol"`
}

func (d *Demo) History(ctx context.Context, start, end time.Time) (guard.History, error) {
	var h guard.History
	if start.UnixMilli() <= 0 || start.After(end) || end.After(d.now()) || end.Sub(start) > 24*time.Hour {
		return h, errors.New("invalid demo risk history interval")
	}
	if _, err := d.clockSkew(ctx); err != nil {
		return h, err
	}
	type incomeKey struct {
		kind string
		id   int64
	}
	seen := make(map[incomeKey]bool)
	if err := scanRiskPages(ctx, d, "/fapi/v1/income", start.UnixMilli(), end.UnixMilli(), func(row riskIncome, lo, hi int64) error {
		amount, err := microUSDT(row.Amount, false)
		if err != nil || row.Kind == "" || row.Asset == "" || row.ID == nil || row.Time < lo || row.Time > hi || row.Asset != "USDT" && amount != 0 {
			return errors.New("invalid or unsupported demo income evidence")
		}
		key := incomeKey{row.Kind, *row.ID}
		if seen[key] {
			return errors.New("duplicate demo income evidence")
		}
		seen[key] = true
		h.Income = append(h.Income, guard.Income{Kind: row.Kind + ":" + row.Asset, ID: *row.ID, Amount: amount})
		return nil
	}); err != nil {
		return guard.History{}, err
	}
	fills := make(map[int64]bool)
	if err := scanRiskPages(ctx, d, "/fapi/v1/userTrades", start.UnixMilli(), end.UnixMilli(), func(row riskFill, lo, hi int64) error {
		lots, err := fixed.Parse(row.Quantity, 3)
		side := modelSide(row.Side)
		if err != nil || lots <= 0 || side == 0 || row.Position != "BOTH" || row.Symbol != guard.Symbol || row.ID == nil || *row.ID < 0 || row.Time < lo || row.Time > hi || fills[*row.ID] {
			return errors.New("invalid or duplicate demo trade evidence")
		}
		fills[*row.ID] = true
		h.Fills = append(h.Fills, guard.Fill{ID: *row.ID, Lots: side * lots})
		return nil
	}); err != nil {
		return guard.History{}, err
	}
	if _, err := d.clockSkew(ctx); err != nil {
		return guard.History{}, err
	}
	return h, nil
}

func scanRiskPages[T any](ctx context.Context, d *Demo, endpoint string, start, end int64, take func(T, int64, int64) error) error {
	const pageLimit, maxCalls, maxRows = 1000, 80, 20_000
	type window struct{ lo, hi int64 }
	stack := []window{{start, end}}
	calls, rows := 0, 0
	for len(stack) != 0 {
		if calls >= maxCalls {
			return errors.New("demo risk pagination budget exhausted")
		}
		calls++
		from := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		q := url.Values{"startTime": {strconv.FormatInt(from.lo, 10)}, "endTime": {strconv.FormatInt(from.hi, 10)}, "limit": {"1000"}}
		if endpoint == "/fapi/v1/userTrades" {
			q.Set("symbol", guard.Symbol)
		}
		var page []T
		if err := d.signed(ctx, http.MethodGet, endpoint, q, &page); err != nil {
			return err
		}
		if page == nil || len(page) > pageLimit {
			return errors.New("invalid demo risk history page")
		}
		if len(page) == pageLimit {
			if from.lo == from.hi {
				return errors.New("demo risk history interval cannot be proven complete")
			}
			mid := from.lo + (from.hi-from.lo)/2
			stack = append(stack, window{mid + 1, from.hi}, window{from.lo, mid})
			continue
		}
		rows += len(page)
		if rows > maxRows {
			return errors.New("demo risk history row budget exhausted")
		}
		for _, item := range page {
			if err := take(item, from.lo, from.hi); err != nil {
				return err
			}
		}
	}
	return nil
}
