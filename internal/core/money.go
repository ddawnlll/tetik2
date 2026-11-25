// Package core contains fixed-point money types shared by Tetik2 components.
// These types currently model the BTCUSDT-only Rust contracts.
package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

const (
	TicksPerUSDT        = 10
	TickSizeUSDT        = "0.10"
	LotsPerBTC          = 1000
	LotSizeBTC          = "0.001"
	MicroUSDTPerTickLot = 100
)

// Price is the integer number of 0.10 USDT ticks (BTCUSDT only).
type Price int64

// Qty is the integer number of 0.001 BTC lots (BTCUSDT only).
type Qty int64

func PriceFromTicks(v int64) Price { return Price(v) }
func QtyFromLots(v int64) Qty      { return Qty(v) }
func (p Price) Ticks() int64       { return int64(p) }
func (q Qty) Lots() int64          { return int64(q) }
func (p Price) IsPositive() bool   { return p > 0 }
func (q Qty) IsPositive() bool     { return q > 0 }

// ParsePrice rejects inexact literals rather than rounding monetary amounts.
func ParsePrice(s string) (Price, error) {
	n, err := parseScaledDecimal(s, 1)
	return Price(n), err
}

// ParseQty rejects amounts that are not whole lots.
func ParseQty(s string) (Qty, error) {
	n, err := parseScaledDecimal(s, 3)
	return Qty(n), err
}

func (p Price) String() string { return formatScaled(int64(p), 1) }
func (q Qty) String() string   { return formatScaled(int64(q), 3) }

// parseScaledDecimal matches crates/core/src/lib.rs: ASCII digits only,
// optional minus, extra trailing zeros allowed, and i64 bounds.
func parseScaledDecimal(s string, digits int) (int64, error) {
	negative := strings.HasPrefix(s, "-")
	if negative {
		s = s[1:]
	}
	whole, fraction, hasDot := strings.Cut(s, ".")
	if whole == "" || !asciiDigits(whole) || (hasDot && (fraction == "" || !asciiDigits(fraction))) {
		return 0, errors.New("malformed decimal")
	}
	if len(fraction) > digits {
		for _, b := range fraction[digits:] {
			if b != '0' {
				return 0, errors.New("inexact decimal")
			}
		}
		fraction = fraction[:digits]
	}
	for len(fraction) < digits {
		fraction += "0"
	}
	mag := new(big.Int)
	if _, ok := mag.SetString(whole+fraction, 10); !ok {
		return 0, errors.New("malformed decimal")
	}
	if negative {
		mag.Neg(mag)
	}
	if !mag.IsInt64() {
		return 0, errors.New("decimal out of range")
	}
	return mag.Int64(), nil
}

func asciiDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func formatScaled(v int64, digits int) string {
	neg := v < 0
	var mag uint64
	if neg {
		mag = uint64(-(v + 1)) + 1
	} else {
		mag = uint64(v)
	}
	scale := uint64(1)
	for i := 0; i < digits; i++ {
		scale *= 10
	}
	prefix := ""
	if neg {
		prefix = "-"
	}
	if digits == 0 {
		return prefix + strconv.FormatUint(mag, 10)
	}
	return prefix + strconv.FormatUint(mag/scale, 10) + "." + fmt.Sprintf("%0*d", digits, mag%scale)
}

// Round controls how a float price is converted to integer ticks.
type Round int

const (
	RoundDown Round = iota
	RoundUp
	RoundNearest
)

// RoundToTick converts a float price to integer ticks using the requested mode,
// matching Rust core::Price::round_to_tick.
func RoundToTick(raw float64, mode Round) Price {
	scaled := raw * float64(TicksPerUSDT)
	if math.IsNaN(scaled) {
		return 0
	}
	var rounded float64
	switch mode {
	case RoundDown:
		rounded = math.Floor(scaled)
	case RoundUp:
		rounded = math.Ceil(scaled)
	case RoundNearest:
		rounded = math.Round(scaled)
	}
	if rounded >= float64(math.MaxInt64) {
		return Price(math.MaxInt64)
	}
	if rounded <= float64(math.MinInt64) {
		return Price(math.MinInt64)
	}
	return Price(int64(rounded))
}

// FloorFromBTC converts a BTC amount to integer lots, always rounding toward
// zero and never rounding up, matching Rust core::Qty::floor_from_btc.
func FloorFromBTC(btc float64) Qty {
	if math.IsNaN(btc) || math.IsInf(btc, 0) || btc <= 0 {
		return 0
	}
	scaled := math.Floor(btc * float64(LotsPerBTC))
	if scaled >= float64(math.MaxInt64) {
		return Qty(math.MaxInt64)
	}
	lots := int64(scaled)
	for lots > 0 && float64(lots)*0.001 > btc {
		lots--
	}
	return Qty(lots)
}

// CheckedAdd and CheckedSub return ok=false if the operation overflows i64.
func (p Price) CheckedAdd(other Price) (Price, bool) {
	n, ok := checkedAdd(int64(p), int64(other))
	return Price(n), ok
}
func (p Price) CheckedSub(other Price) (Price, bool) {
	n, ok := checkedSub(int64(p), int64(other))
	return Price(n), ok
}
func (q Qty) CheckedAdd(other Qty) (Qty, bool) {
	n, ok := checkedAdd(int64(q), int64(other))
	return Qty(n), ok
}
func (q Qty) CheckedSub(other Qty) (Qty, bool) {
	n, ok := checkedSub(int64(q), int64(other))
	return Qty(n), ok
}
func checkedAdd(a, b int64) (int64, bool) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, false
	}
	return a + b, true
}
func checkedSub(a, b int64) (int64, bool) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, false
	}
	return a - b, true
}
func saturatingMul(a, b int64) int64 {
	result := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	if result.IsInt64() {
		return result.Int64()
	}
	if result.Sign() < 0 {
		return math.MinInt64
	}
	return math.MaxInt64
}

// DiffTicks saturates signed overflow as Rust's saturating_sub does.
func (p Price) DiffTicks(other Price) int64 {
	n, ok := checkedSub(int64(p), int64(other))
	if ok {
		return n
	}
	if p > other {
		return math.MaxInt64
	}
	return math.MinInt64
}

// NotionalMicroUSDT reproduces Rust's two sequential saturating multiplies.
func NotionalMicroUSDT(price Price, qty Qty) int64 {
	return saturatingMul(saturatingMul(price.Ticks(), qty.Lots()), MicroUSDTPerTickLot)
}

func (p Price) MarshalJSON() ([]byte, error) { return json.Marshal(p.String()) }
func (q Qty) MarshalJSON() ([]byte, error)   { return json.Marshal(q.String()) }
func (p *Price) UnmarshalJSON(data []byte) error {
	if len(data) < 2 || data[0] != '"' || data[len(data)-1] != '"' {
		return errors.New("price must be a JSON string")
	}
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	parsed, err := ParsePrice(text)
	if err != nil {
		return err
	}
	*p = parsed
	return nil
}
func (q *Qty) UnmarshalJSON(data []byte) error {
	if len(data) < 2 || data[0] != '"' || data[len(data)-1] != '"' {
		return errors.New("quantity must be a JSON string")
	}
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	parsed, err := ParseQty(text)
	if err != nil {
		return err
	}
	*q = parsed
	return nil
}

var _ json.Marshaler = Price(0)
var _ json.Marshaler = Qty(0)
var _ json.Unmarshaler = (*Price)(nil)
var _ json.Unmarshaler = (*Qty)(nil)
