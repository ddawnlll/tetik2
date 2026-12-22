package marketdata

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type klineRow struct {
	openMS          int64
	closeMS         int64
	openE8          int64
	highE8          int64
	lowE8           int64
	closeE8         int64
	volumeE4        int64
	quoteVolumeE8   int64
	trades          int64
	takerBuyBaseE4  int64
	takerBuyQuoteE8 int64
}

type fundingRow struct {
	fundingMS int64
	ratePPB   int64
}

func parseKlineCSV(text string) ([]klineRow, error) {
	var rows []klineRow
	var previousOpen *int64
	for index, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if index == 0 && strings.HasPrefix(line, "open_time,") {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) != 12 {
			return nil, fmt.Errorf("decode: kline line %d: expected 12 fields, got %d", index+1, len(fields))
		}
		openMS, err := parseMilliseconds(fields[0], index)
		if err != nil {
			return nil, err
		}
		closeMS, err := parseMilliseconds(fields[6], index)
		if err != nil {
			return nil, err
		}
		if closeMS < openMS {
			return nil, fmt.Errorf("decode: kline line %d: close time %d is before open time %d", index+1, closeMS, openMS)
		}
		if previousOpen != nil && openMS <= *previousOpen {
			return nil, fmt.Errorf("decode: kline line %d: open time %d is not increasing", index+1, openMS)
		}
		previousOpen = &openMS
		open, err := parsePrice(fields[1], index)
		if err != nil {
			return nil, err
		}
		high, err := parsePrice(fields[2], index)
		if err != nil {
			return nil, err
		}
		low, err := parsePrice(fields[3], index)
		if err != nil {
			return nil, err
		}
		closePrice, err := parsePrice(fields[4], index)
		if err != nil {
			return nil, err
		}
		volume, err := parseQuantity(fields[5], index)
		if err != nil {
			return nil, err
		}
		scaled, err := parseScaledField(fields[7], index)
		if err != nil {
			return nil, err
		}
		trades, err := strconv.ParseUint(fields[8], 10, 32)
		if err != nil {
			return nil, fmt.Errorf("decode: kline line %d: bad trade count", index+1)
		}
		takerBase, err := parseQuantity(fields[9], index)
		if err != nil {
			return nil, err
		}
		takerQuote, err := parseScaledField(fields[10], index)
		if err != nil {
			return nil, err
		}
		rows = append(rows, klineRow{
			openMS: openMS, closeMS: closeMS, openE8: open, highE8: high, lowE8: low,
			closeE8: closePrice, volumeE4: volume, quoteVolumeE8: scaled,
			trades: int64(trades), takerBuyBaseE4: takerBase, takerBuyQuoteE8: takerQuote,
		})
	}
	return rows, nil
}

func parseFundingCSV(text string) ([]fundingRow, error) {
	var rows []fundingRow
	var previousTime *int64
	for index, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if index == 0 && strings.HasPrefix(line, "calc_time,") {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) != 3 {
			return nil, fmt.Errorf("decode: funding line %d: expected 3 fields, got %d", index+1, len(fields))
		}
		fundingMS, err := parseMilliseconds(fields[0], index)
		if err != nil {
			return nil, err
		}
		if _, err := strconv.ParseUint(fields[1], 10, 32); err != nil {
			return nil, fmt.Errorf("decode: funding line %d: bad interval", index+1)
		}
		if previousTime != nil && fundingMS <= *previousTime {
			return nil, fmt.Errorf("decode: funding line %d: time %d is not increasing", index+1, fundingMS)
		}
		previousTime = &fundingMS
		rate, err := scaledParse(fields[2], scale9)
		if err != nil {
			return nil, fmt.Errorf("decode: funding line %d: %w", index+1, err)
		}
		rows = append(rows, fundingRow{fundingMS: fundingMS, ratePPB: rate})
	}
	return rows, nil
}

func parseMilliseconds(text string, index int) (int64, error) {
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("decode: line %d: bad millisecond timestamp", index+1)
	}
	return value, nil
}

func parsePrice(text string, index int) (int64, error) {
	value, err := scaledParse(text, scale8)
	if err != nil {
		return 0, fmt.Errorf("decode: line %d: %w", index+1, err)
	}
	if value <= 0 {
		return 0, fmt.Errorf("decode: line %d: price must be positive, got %q", index+1, text)
	}
	return value, nil
}

// parseQuantity reads a base volume. The archive prints some of them as floats,
// such as 108824285.69999999, so a value within 1e-7 of four decimals is
// rounded. Anything else with more decimals is refused.
func parseQuantity(text string, index int) (int64, error) {
	value, err := scaledParse(text, 4)
	if err != nil {
		if fine, fineErr := parseVolumeE8(text); fineErr == nil && fine >= 0 {
			const unit, artifact = 10_000, 10
			if rest := fine % unit; rest <= artifact || rest >= unit-artifact {
				value, err = (fine+artifact)/unit, nil
			}
		}
	}
	if err != nil {
		return 0, fmt.Errorf("decode: line %d: %w", index+1, err)
	}
	if value < 0 {
		return 0, fmt.Errorf("decode: line %d: quantity must not be negative", index+1)
	}
	return value, nil
}

// parseVolumeE8 rounds a volume to eight decimals. The archive prints some as
// floats with more, such as 10614350.699189998. Prices never come here.
func parseVolumeE8(text string) (int64, error) {
	exact, strict := scaledParse(text, scale8)
	point := strings.IndexByte(text, '.')
	if strict == nil || point < 0 || len(text)-point-1 <= 8 {
		return exact, strict
	}
	for _, c := range text[point+1:] {
		if c < '0' || c > '9' {
			return 0, strict
		}
	}
	value, err := scaledParse(text[:point+9], scale8)
	if err != nil || value < 0 || value == math.MaxInt64 || strings.HasPrefix(text, "-") {
		return 0, strict
	}
	if text[point+9] >= '5' {
		value++
	}
	return value, nil
}

func parseScaledField(text string, index int) (int64, error) {
	value, err := parseVolumeE8(text)
	if err != nil {
		return 0, fmt.Errorf("decode: line %d: %w", index+1, err)
	}
	if value < 0 {
		return 0, fmt.Errorf("decode: line %d: volume must not be negative", index+1)
	}
	return value, nil
}
