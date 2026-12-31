package arena

import (
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"

	"tetik/internal/experts"
	"tetik/internal/moe"
)

// CashAudit records signed USDT movements in billionths. Each field is rounded
// independently for reporting. ClosingExact carries the unrounded balance
// across steps as a canonical fraction, so reporting never adds rounding drift.
type CashAudit struct {
	Opening      int64  `json:"opening_nano_usdt"`
	PricePnL     int64  `json:"price_pnl_nano_usdt"`
	Funding      int64  `json:"funding_nano_usdt"`
	Fees         int64  `json:"fees_nano_usdt"`
	Model        int64  `json:"model_nano_usdt"`
	Closing      int64  `json:"closing_nano_usdt"`
	ClosingExact string `json:"closing_usdt_fraction"`
}

// Decimal inputs are the research adapter's serialized observations. No
// exchange quantity or price precision is inferred from those observations.
type amount struct{ *big.Rat }

func ratio(n, d int64) amount          { return amount{big.NewRat(n, d)} }
func (v amount) add(w amount) amount   { return amount{new(big.Rat).Add(v.Rat, w.Rat)} }
func (v amount) sub(w amount) amount   { return amount{new(big.Rat).Sub(v.Rat, w.Rat)} }
func (v amount) mul(w amount) amount   { return amount{new(big.Rat).Mul(v.Rat, w.Rat)} }
func (v amount) abs() amount           { return amount{new(big.Rat).Abs(v.Rat)} }
func (v amount) matches(w amount) bool { return v.sub(w).abs().Cmp(big.NewRat(1, 1_000_000_000)) <= 0 }
func (v amount) nano() (int64, error) {
	scaled := v.mul(ratio(1_000_000_000, 1))
	n, r := new(big.Int), new(big.Int)
	n.QuoRem(scaled.Num(), scaled.Denom(), r)
	if r.Abs(r).Lsh(r, 1).Cmp(scaled.Denom()) >= 0 {
		n.Add(n, big.NewInt(int64(scaled.Sign())))
	}
	if !n.IsInt64() {
		return 0, errors.New("paper cash audit overflow")
	}
	return n.Int64(), nil
}

func observed(value float64) (amount, bool) {
	v, ok := new(big.Rat).SetString(strconv.FormatFloat(value, 'g', -1, 64))
	if !ok {
		return ratio(0, 1), false
	}
	return amount{v}, true
}

// Compare decimal ratios without division. The forward limits are ceilings
// even if the supplied configuration is more permissive.
func lossReached(open, equity, limit float64, maximumPercent int64) bool {
	start, okStart := observed(open)
	current, okCurrent := observed(equity)
	threshold, okLimit := observed(limit)
	if !okStart || !okCurrent || !okLimit || start.Sign() <= 0 || current.Sign() <= 0 || threshold.Sign() <= 0 {
		return true
	}
	if cap := ratio(maximumPercent, 100); threshold.Cmp(cap.Rat) > 0 {
		threshold = cap
	}
	return start.sub(current).Cmp(start.mul(threshold).Rat) >= 0
}

func (c CashAudit) balance() (amount, error) {
	if len(c.ClosingExact) > 2048 {
		return amount{}, errors.New("oversized closing balance")
	}
	v, ok := new(big.Rat).SetString(c.ClosingExact)
	if !ok || v.Sign() < 0 || v.RatString() != c.ClosingExact {
		return amount{}, errors.New("invalid paper closing balance")
	}
	a := amount{v}
	n, err := a.nano()
	if err != nil || n != c.Closing {
		return amount{}, errors.New("inconsistent paper closing balance")
	}
	return a, nil
}

// Rebuild settlement from positions, market evidence and review receipts.
// Neither the book's computed order fees nor its PnL counters are inputs.
func (a *Arena) settle(before, after *ArmState, view experts.MarketView, windows map[string][]moe.HourlyFlowBar, funding map[string]float64) (CashAudit, error) {
	var out CashAudit
	var bad bool
	zero := ratio(0, 1)
	read := func(value float64) amount {
		r, ok := observed(value)
		if !ok {
			bad = true
			return zero
		}
		return r
	}
	opening := read(before.StartUSD)
	if before.TotalSteps > 0 {
		var err error
		opening, err = a.Audit[before.ArmID].Cash.balance()
		if err != nil {
			return out, err
		}
	}
	if !opening.matches(read(before.EquityUSD)) {
		return out, errors.New("opening equity mismatch")
	}
	pnl, fund, fees, model := zero, zero, zero, zero
	symbols := maps.Clone(before.Positions)
	maps.Copy(symbols, after.Positions)
	liquidating := after.Liquidated && !before.Liquidated
	stops := 0
	for _, sym := range slices.Sorted(maps.Keys(symbols)) {
		p, next := before.Positions[sym], after.Positions[sym]
		q, newQty, mark, closePx := read(p.Qty), read(next.Qty), read(p.LastMarkPrice), read(view.Prices[sym])
		if closePx.Sign() <= 0 {
			return out, fmt.Errorf("missing mark for %s", sym)
		}
		price := closePx
		stopped := false
		if q.Sign() != 0 {
			fr, known := funding[sym]
			if !known || len(windows[sym]) == 0 {
				return out, fmt.Errorf("missing settlement evidence for %s", sym)
			}
			fund = fund.sub(q.mul(closePx).mul(read(fr)))
			stop := read(before.Stops[sym])
			if stop.Sign() <= 0 {
				return out, fmt.Errorf("missing prior stop on %s", sym)
			}
			for _, bar := range windows[sym] {
				if q.Sign() > 0 && read(bar.Low).Cmp(stop.Rat) > 0 || q.Sign() < 0 && read(bar.High).Cmp(stop.Rat) < 0 {
					continue
				}
				base := stop
				if open := read(bar.Open); open.Cmp(stop.Rat)*q.Sign() < 0 {
					base = open
				}
				price = base.mul(ratio(1, 1).sub(read(a.Config.StopSlippageBPS).mul(ratio(int64(q.Sign()), 10000))))
				stopped = true
				stops++
				if newQty.Sign() != 0 {
					return out, fmt.Errorf("stop left exposure on %s", sym)
				}
				break
			}
			pnl = pnl.add(q.mul(price.sub(mark)))
			if liquidating {
				fees = fees.add(q.mul(mark).abs().mul(read(a.Config.LiqFeeRate)))
			}
		}
		if newQty.Sign() != 0 && (!newQty.mul(closePx).matches(read(next.NotionalUSD)) || next.LastMarkPrice != view.Prices[sym]) {
			return out, fmt.Errorf("position mark mismatch on %s", sym)
		}
		if liquidating && !stopped {
			continue
		}
		turnover := newQty.sub(q).abs().mul(price)
		if turnover.Sign() != 0 {
			adv, ok := view.ADV30[sym]
			if !ok || !(adv > 0) {
				return out, fmt.Errorf("missing liquidity for %s", sym)
			}
			rate := read(advCostRate(adv, a.Config))
			fees = fees.add(turnover.mul(rate))
		}
	}
	if stops != after.StopOutsCount-before.StopOutsCount {
		return out, errors.New("stop settlement mismatch")
	}
	if after.WakeEvents != before.WakeEvents {
		if after.WakeEvents != before.WakeEvents+1 || len(after.TurnLogs) != len(before.TurnLogs)+1 {
			return out, errors.New("missing review receipt")
		}
		model = read(after.TurnLogs[len(after.TurnLogs)-1].CashCostUSD)
	}
	closing := opening.add(pnl).add(fund).sub(fees).sub(model)
	if closing.Sign() < 0 {
		closing = zero
	}
	for _, entry := range []struct {
		name            string
		value, reported amount
		dest            *int64
	}{
		{"opening", opening, read(before.EquityUSD), &out.Opening},
		{"price", pnl, read(after.GrossPricePnLUSD).sub(read(before.GrossPricePnLUSD)), &out.PricePnL},
		{"funding", fund, read(after.FundingNetUSD).sub(read(before.FundingNetUSD)), &out.Funding},
		{"fees", fees, read(after.FeesAndSlipUSD).sub(read(before.FeesAndSlipUSD)), &out.Fees},
		{"model", model, read(after.LLMCostUSD).sub(read(before.LLMCostUSD)), &out.Model},
		{"closing", closing, read(after.EquityUSD), &out.Closing},
	} {
		if bad || model.Sign() < 0 || fees.Sign() < 0 || !entry.value.matches(entry.reported) {
			return out, fmt.Errorf("paper %s settlement mismatch", entry.name)
		}
		n, err := entry.value.nano()
		if err != nil {
			return out, err
		}
		*entry.dest = n
	}
	out.ClosingExact = closing.RatString()
	return out, nil
}
