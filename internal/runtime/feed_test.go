package runtime

import (
	"encoding/json"
	"testing"
)

func TestCandleVolumeAcceptsExchangeAndFixtureShapes(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int64
		ok   bool
	}{
		{`"1.50000000"`, 150_000_000, true},
		{`"0.00000001"`, 1, true},
		{`0`, 0, true},
		{`"0.000000001"`, 0, false},
		{`"-1.0"`, 0, false},
		{`"abc"`, 0, false},
		{`1.5`, 0, false},
	} {
		got, err := candleVolume(json.RawMessage(tc.raw))
		if tc.ok != (err == nil) || got != tc.want {
			t.Errorf("%s: got %d, %v", tc.raw, got, err)
		}
	}
}
