package replay

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"tetik/internal/ledger"
)

// Side is the shared ledger direction type.
type Side = ledger.Side

const (
	// Long is a buy-side position.
	Long = ledger.Long
	// Short is a sell-side position.
	Short = ledger.Short
)

// FeeSchedule is the maker and taker fee in basis points of notional.
type FeeSchedule struct {
	MakerBPS int64
	TakerBPS int64
}

// NewFeeSchedule builds a fee schedule from two basis-point rates.
func NewFeeSchedule(makerBPS, takerBPS int64) FeeSchedule {
	return FeeSchedule{MakerBPS: makerBPS, TakerBPS: takerBPS}
}

// DefaultFeeSchedule matches the reference runtime defaults.
func DefaultFeeSchedule() FeeSchedule { return FeeSchedule{MakerBPS: 2, TakerBPS: 5} }

// Liquidity says whether a fill rested or crossed.
type Liquidity int

const (
	// MakerLiquidity is a resting limit or take-profit.
	MakerLiquidity Liquidity = iota
	// TakerLiquidity is a market order or a stop.
	TakerLiquidity
)

// Fee returns the fee in micro-USDT for notional, rounded down toward zero.
func (schedule FeeSchedule) Fee(notional int64, liquidity Liquidity) int64 {
	bps := schedule.MakerBPS
	if liquidity == TakerLiquidity {
		bps = schedule.TakerBPS
	}
	value := new(big.Int).Mul(big.NewInt(notional), big.NewInt(bps))
	value.Quo(value, big.NewInt(10_000))
	if value.IsInt64() {
		return value.Int64()
	}
	if value.Sign() < 0 {
		return math.MinInt64
	}
	return math.MaxInt64
}

// MakerFillRule controls how a resting limit order fills.
type MakerFillRule int

const (
	// StrictlyThrough requires price to trade one tick through the level.
	StrictlyThrough MakerFillRule = iota
	// OnTouch fills when price merely touches the level.
	OnTouch
)

// SimConfig mirrors the `[sim]` runtime section.
type SimConfig struct {
	SlippageTicks int64
	MakerFillRule MakerFillRule
}

// DefaultSimConfig matches the reference simulator defaults.
func DefaultSimConfig() SimConfig {
	return SimConfig{SlippageTicks: 1, MakerFillRule: StrictlyThrough}
}

// SimCandle is one candle in ticks.
type SimCandle struct {
	Open  int64
	High  int64
	Low   int64
	Close int64
	At    int64
}

// Contains reports whether price is inside the candle range.
func (c SimCandle) Contains(price int64) bool { return price >= c.Low && price <= c.High }

// Fill is one execution in exact ticks, lots and micro-USDT.
type Fill struct {
	ClientID    string
	Side        Side
	Qty         int64
	Price       int64
	FeeMicroUSD int64
	Realized    int64
	Net         int64
	At          int64
}

// MarshalJSON uses the reference money spellings: price and quantity are
// exact decimal strings, never floats.
func (f Fill) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{
		"client_id":           f.ClientID,
		"side":                string(f.Side),
		"qty":                 FormatQty(f.Qty),
		"price":               FormatPrice(f.Price),
		"fee_micro_usdt":      f.FeeMicroUSD,
		"realized_micro_usdt": f.Realized,
		"net_micro_usdt":      f.Net,
		"at":                  f.At,
	})
}

// SimPosition is one open position.
type SimPosition struct {
	Side  Side
	Qty   int64
	Entry int64
}

// OrderRequest is an order for the replay simulator.
type OrderRequest struct {
	ClientID   string
	Side       Side
	Qty        int64
	Price      *int64
	ReduceOnly bool
}

// AlgoOrderRequest is a stop or take-profit for the simulator.
type AlgoOrderRequest struct {
	ClientID string
	Trigger  int64
	Side     Side
	Qty      int64
	IsStop   bool
}

type orderSpec struct {
	side      Side
	qty       int64
	liquidity Liquidity
}

// FillSim is a deterministic integer fill simulator.
type FillSim struct {
	config   SimConfig
	fees     FeeSchedule
	orders   map[string]orderSpec
	resting  []OrderRequest
	algos    []AlgoOrderRequest
	position *SimPosition
	fills    []Fill
	feesPaid int64
	realized int64
	mark     *int64
}

// NewFillSim builds a simulator with the given fees and fill rules.
func NewFillSim(fees FeeSchedule, config SimConfig) *FillSim {
	return &FillSim{config: config, fees: fees, orders: map[string]orderSpec{}}
}

// SetMark sets the price the next market fill is judged against.
func (sim *FillSim) SetMark(price int64) { sim.mark = &price }

// Mark returns the current mark price.
func (sim *FillSim) Mark() (int64, bool) {
	if sim.mark == nil {
		return 0, false
	}
	return *sim.mark, true
}

// Position returns the open position, if any.
func (sim *FillSim) Position() *SimPosition { return sim.position }

// Fills returns every fill in execution order.
func (sim *FillSim) Fills() []Fill { return sim.fills }

// FeesMicroUSD returns total fees paid.
func (sim *FillSim) FeesMicroUSD() int64 { return sim.feesPaid }

// RealizedMicroUSD returns gross realized PnL before fees.
func (sim *FillSim) RealizedMicroUSD() int64 { return sim.realized }

// NetMicroUSD returns realized PnL minus every fee.
func (sim *FillSim) NetMicroUSD() int64 { return satSub(sim.realized, sim.feesPaid) }

// Place places a regular order and returns an immediate market fill, if any.
func (sim *FillSim) Place(order OrderRequest, at int64) (*Fill, error) {
	if order.Side != Long && order.Side != Short || order.ClientID == "" {
		return nil, errors.New("invalid order identity")
	}
	if _, exists := sim.orders[order.ClientID]; exists {
		return nil, errors.New("duplicate resting order")
	}
	if order.Qty <= 0 {
		return nil, errors.New("order quantity must be positive")
	}
	if order.Price != nil && *order.Price <= 0 {
		return nil, errors.New("order price must be positive")
	}
	if order.ReduceOnly {
		if sim.position == nil {
			return nil, errors.New("reduce-only order without a position")
		}
		if order.Side != sim.position.Side.Opposite() {
			return nil, errors.New("reduce-only order increases position")
		}
		if order.Qty > sim.position.Qty {
			return nil, errors.New("reduce-only order exceeds the position")
		}
	}
	if order.Price != nil {
		if sim.crosses(order.Side, *order.Price) {
			return nil, errors.New("limit order would cross the book")
		}
		spec := orderSpec{side: order.Side, qty: order.Qty, liquidity: MakerLiquidity}
		sim.orders[order.ClientID] = spec
		sim.resting = append(sim.resting, order)
		return nil, nil
	}
	mark, ok := sim.Mark()
	if !ok {
		return nil, errors.New("no mark price set on the simulator")
	}
	spec := orderSpec{side: order.Side, qty: order.Qty, liquidity: TakerLiquidity}
	price := slipped(order.Side, mark, sim.config.SlippageTicks)
	fill := sim.record(order.ClientID, spec, price, at)
	return &fill, nil
}

// PlaceAlgo places a stop or take-profit and records it as resting.
func (sim *FillSim) PlaceAlgo(order AlgoOrderRequest) error {
	if sim.position == nil || order.Side != sim.position.Side.Opposite() || order.Qty > sim.position.Qty || order.ClientID == "" {
		return errors.New("invalid protective order")
	}
	if _, exists := sim.orders[order.ClientID]; exists {
		return errors.New("duplicate protective order")
	}
	if order.Qty <= 0 {
		return errors.New("algo quantity must be positive")
	}
	if order.Trigger <= 0 {
		return errors.New("algo trigger must be positive")
	}
	liquidity := MakerLiquidity
	if order.IsStop {
		liquidity = TakerLiquidity
	}
	sim.orders[order.ClientID] = orderSpec{side: order.Side, qty: order.Qty, liquidity: liquidity}
	sim.algos = append(sim.algos, order)
	return nil
}

// Cancel removes one order by client id.
func (sim *FillSim) Cancel(clientID string) error {
	if _, ok := sim.orders[clientID]; !ok {
		return fmt.Errorf("unknown order %q", clientID)
	}
	delete(sim.orders, clientID)
	resting := sim.resting[:0]
	for _, order := range sim.resting {
		if order.ClientID != clientID {
			resting = append(resting, order)
		}
	}
	sim.resting = resting
	algos := sim.algos[:0]
	for _, algo := range sim.algos {
		if algo.ClientID != clientID {
			algos = append(algos, algo)
		}
	}
	sim.algos = algos
	return nil
}

// Step advances the market one candle and records every fill it produces.
func (sim *FillSim) Step(candle SimCandle) []Fill {
	sim.SetMark(candle.Close)
	var produced []Fill
	// Only protection on a position already open at the start of this bar
	// can trigger. Stops win ambiguity. A gap through a stop fills adversely.
	for _, stop := range []bool{true, false} {
		for _, algo := range append([]AlgoOrderRequest(nil), sim.algos...) {
			if algo.IsStop != stop || sim.position == nil || algo.Side != sim.position.Side.Opposite() {
				continue
			}
			trigger := algo.Trigger
			crossed := candle.High >= trigger
			if (algo.Side == Short) == stop {
				crossed = candle.Low <= trigger
			}
			if !crossed || sim.Cancel(algo.ClientID) != nil {
				continue
			}
			price, liquidity := trigger, MakerLiquidity
			if stop {
				if candle.Open > 0 {
					if algo.Side == Short {
						price = min(price, candle.Open)
					} else {
						price = max(price, candle.Open)
					}
				}
				price = max(1, slipped(algo.Side, price, sim.config.SlippageTicks))
				liquidity = TakerLiquidity
			}
			spec := orderSpec{side: algo.Side, qty: min(sim.position.Qty, algo.Qty), liquidity: liquidity}
			produced = append(produced, sim.record(algo.ClientID, spec, price, candle.At))
		}
	}
	// Then resting limit orders.
	resting := append([]OrderRequest(nil), sim.resting...)
	for _, order := range resting {
		if order.Price == nil || !sim.limitFills(order.Side, *order.Price, candle) {
			continue
		}
		if err := sim.Cancel(order.ClientID); err != nil {
			continue
		}
		if order.ReduceOnly {
			if sim.position == nil || order.Side != sim.position.Side.Opposite() {
				continue
			}
			order.Qty = min(order.Qty, sim.position.Qty)
		}
		spec := orderSpec{side: order.Side, qty: order.Qty, liquidity: MakerLiquidity}
		produced = append(produced, sim.record(order.ClientID, spec, *order.Price, candle.At))
	}
	return produced
}

func (sim *FillSim) crosses(side Side, price int64) bool {
	mark, ok := sim.Mark()
	if !ok {
		return false
	}
	if side == Long {
		return price > mark
	}
	return price < mark
}

func (sim *FillSim) limitFills(side Side, price int64, candle SimCandle) bool {
	if sim.config.MakerFillRule == OnTouch {
		if side == Long {
			return candle.Low <= price
		}
		return candle.High >= price
	}
	if side == Long {
		return candle.Low < price-1
	}
	return candle.High > price+1
}

func (sim *FillSim) record(clientID string, spec orderSpec, price int64, at int64) Fill {
	notional := notionalMicroUSDT(price, spec.qty)
	fee := sim.fees.Fee(notional, spec.liquidity)
	realized, position := applyToPosition(sim.position, spec.side, spec.qty, price)
	if sim.position != nil && (position == nil || position.Side != sim.position.Side) {
		// Old stops, targets and reductions cannot carry into another trade.
		for _, a := range append([]AlgoOrderRequest(nil), sim.algos...) {
			_ = sim.Cancel(a.ClientID)
		}
		for _, o := range append([]OrderRequest(nil), sim.resting...) {
			if o.ReduceOnly {
				_ = sim.Cancel(o.ClientID)
			}
		}
	}
	sim.position = position
	sim.feesPaid = satAdd(sim.feesPaid, fee)
	sim.realized = satAdd(sim.realized, realized)
	fill := Fill{
		ClientID: clientID, Side: spec.side, Qty: spec.qty, Price: price,
		FeeMicroUSD: fee, Realized: realized, Net: satSub(realized, fee), At: at,
	}
	sim.fills = append(sim.fills, fill)
	return fill
}

func slipped(side Side, price, ticks int64) int64 {
	if side == Short {
		return satAdd(price, -ticks)
	}
	return satAdd(price, ticks)
}

func applyToPosition(position *SimPosition, side Side, qty int64, price int64) (int64, *SimPosition) {
	if qty <= 0 {
		return 0, position
	}
	if position == nil {
		open := &SimPosition{Side: side, Qty: qty, Entry: price}
		return 0, open
	}
	if position.Side == side {
		total := satAdd(position.Qty, qty)
		if total <= 0 {
			return 0, position
		}
		weighted := new(big.Int).Mul(big.NewInt(position.Entry), big.NewInt(position.Qty))
		weighted.Add(weighted, new(big.Int).Mul(big.NewInt(price), big.NewInt(qty)))
		weighted.Quo(weighted, big.NewInt(total))
		entry := saturateBig(weighted)
		if entry <= 0 {
			return 0, position
		}
		open := &SimPosition{Side: side, Qty: total, Entry: entry}
		return 0, open
	}
	closing := qty
	if closing > position.Qty {
		closing = position.Qty
	}
	ticks := price - position.Entry
	if position.Side == Short {
		ticks = position.Entry - price
	}
	realized := satMul(satMul(ticks, closing), 100)
	remaining := qty - closing
	openLots := position.Qty - closing
	if openLots > 0 {
		open := *position
		open.Qty = openLots
		return realized, &open
	}
	if remaining > 0 {
		return realized, &SimPosition{Side: side, Qty: remaining, Entry: price}
	}
	return realized, nil
}

func notionalMicroUSDT(price, qty int64) int64 {
	return satMul(satMul(price, qty), 100)
}

func satAdd(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

func satSub(a, b int64) int64 {
	if b == math.MinInt64 {
		if a >= 0 {
			return math.MaxInt64
		}
		return a - b
	}
	return satAdd(a, -b)
}

func satMul(a, b int64) int64 {
	product := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	return saturateBig(product)
}

func saturateBig(value *big.Int) int64 {
	if value.IsInt64() {
		return value.Int64()
	}
	if value.Sign() < 0 {
		return math.MinInt64
	}
	return math.MaxInt64
}

// FormatPrice renders integer ticks as an exact decimal string with one place.
func FormatPrice(ticks int64) string { return formatScaled(ticks, 1) }

// FormatQty renders integer lots as an exact decimal string with three places.
func FormatQty(lots int64) string { return formatScaled(lots, 3) }

func formatScaled(value int64, digits int) string {
	negative := value < 0
	var magnitude uint64
	if negative {
		magnitude = uint64(-(value + 1)) + 1
	} else {
		magnitude = uint64(value)
	}
	scale := uint64(1)
	for i := 0; i < digits; i++ {
		scale *= 10
	}
	prefix := ""
	if negative {
		prefix = "-"
	}
	if digits == 0 {
		return prefix + strconv.FormatUint(magnitude, 10)
	}
	return prefix + strconv.FormatUint(magnitude/scale, 10) + "." +
		padLeft(strconv.FormatUint(magnitude%scale, 10), digits)
}

func padLeft(text string, width int) string {
	if len(text) >= width {
		return text
	}
	return strings.Repeat("0", width-len(text)) + text
}
