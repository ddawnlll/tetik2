package arena

import (
	"fmt"
	"maps"
	"math"
	"slices"

	"tetik/internal/moe"
)

// PaperChange is one net position transition. IDs are scoped to a paper run.
// The hourly simulator never routes orders to a venue.
type PaperChange struct {
	ID         string               `json:"id"`
	Symbol     string               `json:"symbol"`
	Before     moe.Micro100Position `json:"before"`
	After      moe.Micro100Position `json:"after"`
	StopBefore float64              `json:"stop_before"`
	StopAfter  float64              `json:"stop_after"`
}

type BookAudit struct {
	Cash         CashAudit     `json:"cash_v1"`
	Changes      []PaperChange `json:"changes"`
	Orders       int           `json:"orders"`
	Stops        int           `json:"stops"`
	Liquidations int           `json:"liquidations"`
}

func (arm *ArmState) reconcile() error {
	gross := arm.StartUSD + arm.GrossPricePnLUSD + arm.FundingNetUSD - arm.FeesAndSlipUSD
	if arm.Liquidated {
		gross = max(0, gross)
	}
	net := max(0, gross-arm.LLMCostUSD)
	// Reconcile the research simulator to less than a micro-USDT.
	if !(math.Abs(gross-arm.EquityGrossOfLLMUSD) < 1e-7 && math.Abs(net-arm.EquityUSD) < 1e-7) {
		return fmt.Errorf("paper equity mismatch for %s", arm.ArmID)
	}
	return nil
}

func (arm *ArmState) audit(before ArmState, ms int64) (BookAudit, error) {
	audit := BookAudit{Orders: arm.ExecutedOrders - before.ExecutedOrders, Stops: arm.StopOutsCount - before.StopOutsCount, Liquidations: arm.LiquidationEvents - before.LiquidationEvents}
	if err := arm.reconcile(); err != nil {
		return audit, err
	}
	symbols := maps.Clone(before.Positions)
	maps.Copy(symbols, arm.Positions)
	fills := 0
	for _, sym := range slices.Sorted(maps.Keys(symbols)) {
		prev, next := before.Positions[sym], arm.Positions[sym]
		oldStop, newStop := before.Stops[sym], arm.Stops[sym]
		if prev.Qty*next.Qty > 0 && (newStop-oldStop)*next.Qty < 0 {
			return audit, fmt.Errorf("stop widened on %s", sym)
		}
		if next.Qty != 0 && !(newStop > 0 && (next.LastMarkPrice-newStop)*next.Qty > 0) {
			return audit, fmt.Errorf("invalid stop on %s", sym)
		}
		if prev.Qty != next.Qty {
			fills++
		} else if oldStop == newStop {
			continue
		}
		audit.Changes = append(audit.Changes, PaperChange{ID: fmt.Sprintf("%s/%d/%s", arm.ArmID, ms, sym), Symbol: sym, Before: prev, After: next, StopBefore: oldStop, StopAfter: newStop})
	}
	if audit.Liquidations == 0 && fills != audit.Orders+audit.Stops {
		return audit, fmt.Errorf("paper order count mismatch for %s", arm.ArmID)
	}
	return audit, nil
}
