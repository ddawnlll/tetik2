package arena

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"tetik/internal/moe"
)

func TestArchiveUsesOnlyClosedHours(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "bars")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const hour = 3600000
	var raw bytes.Buffer
	for i := int64(0); i < 732; i++ {
		b := rawHourBar{OpenMS: i * hour, Open: 100, Low: 99, High: 101, Close: 100, QuoteVol: 10, TakerBuyQV: 5}
		if i == 730 {
			b.High = 200
			b.Close = 200
		}
		if err := binary.Write(&raw, binary.LittleEndian, b); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 10; i++ {
		sym := fmt.Sprintf("TEST%d", i)
		if i == 0 {
			sym = "BTCUSDT"
		}
		if err := os.WriteFile(filepath.Join(dir, sym+".bin"), raw.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ds, err := LoadResearchDataset(root, 10, 729*hour, 731*hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Times) != 3 || ds.Times[0] != 730*hour || ds.Times[2] != 732*hour {
		t.Fatal(ds.Times)
	}
	first, _, _, _, ok := ds.BuildCausalView(ds.Times[0], 1)
	if !ok || first.Prices["BTCUSDT"] != 100 || first.BTCRegime != "range_chop" {
		t.Fatal("future bar leaked")
	}
	second, _, _, _, ok := ds.BuildCausalView(ds.Times[1], 1)
	if !ok || second.Prices["BTCUSDT"] != 200 || second.BTCRegime != "high_vol_shock" {
		t.Fatal("missing shock at close")
	}
	ds.Bars["BTCUSDT"][729].OpenMS -= hour
	if _, _, _, _, ok := ds.BuildCausalView(ds.Times[0], 1); ok {
		t.Fatal("accepted missing hour")
	}
	if ClassifyBTCRegime(make([]moe.HourlyFlowBar, 720)) != "range_chop" {
		t.Fatal("short history")
	}
}
