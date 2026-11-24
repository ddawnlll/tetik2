package signals

import (
	"math"
	"sort"
)

// Profile is a 15-minute rolling volume profile on the native 0.10 USDT tick
// grid. Rows are omitted from the JSON; only the three referenced levels are
// published.
type Profile struct {
	POC    string `json:"poc_level"`
	VAH    string `json:"vah_level"`
	VAL    string `json:"val_level"`
	Bucket int    `json:"buckets"`
}

const valueAreaPercent = 70

// addVolumeProfile buckets each closed candle's volume at its close price.
// Candles with no reported volume are skipped; a profile with no volume is
// absent rather than zero-filled.
func addVolumeProfile(bars []Candle, levels map[string]DossierLevel) *Profile {
	buckets := make(map[int64]int64)
	var total, nonzero int64
	for _, c := range bars {
		if c.Volume <= 0 {
			continue
		}
		if buckets[c.Close] > math.MaxInt64-c.Volume || total > math.MaxInt64-c.Volume {
			return nil
		}
		buckets[c.Close] += c.Volume
		total += c.Volume
		nonzero++
	}
	if nonzero == 0 || total <= 0 || len(buckets) == 0 {
		return nil
	}
	prices := make([]int64, 0, len(buckets))
	for price := range buckets {
		prices = append(prices, price)
	}
	sort.Slice(prices, func(i, j int) bool { return prices[i] < prices[j] })
	poc := 0
	for i := 1; i < len(prices); i++ {
		if buckets[prices[i]] > buckets[prices[poc]] {
			poc = i
		}
	}
	target := total/100*valueAreaPercent + (total%100*valueAreaPercent+99)/100
	low, high := poc, poc
	covered := buckets[prices[poc]]
	for covered < target {
		left, right := int64(0), int64(0)
		if low > 0 {
			left = buckets[prices[low-1]]
		}
		if high+1 < len(prices) {
			right = buckets[prices[high+1]]
		}
		if left == 0 && right == 0 {
			break
		}
		if left >= right && low > 0 {
			low--
			covered += left
		} else if high+1 < len(prices) {
			high++
			covered += right
		} else {
			low--
			covered += left
		}
	}
	at := bars[len(bars)-1].CloseMS
	levels["POC"] = DossierLevel{prices[poc], at}
	levels["VAH"] = DossierLevel{prices[high], at}
	levels["VAL"] = DossierLevel{prices[low], at}
	return &Profile{POC: "POC", VAH: "VAH", VAL: "VAL", Bucket: len(prices)}
}
