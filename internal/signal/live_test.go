package signal

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/live"
	"github.com/shopspring/decimal"
)

func dec(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return d
}

type fakeSource struct {
	spot, perp live.Quote
	hasSpot    bool
	hasPerp    bool
}

func (f fakeSource) Spot(string) (live.Quote, bool) { return f.spot, f.hasSpot }
func (f fakeSource) Perp(string) (live.Quote, bool) { return f.perp, f.hasPerp }

func TestLiveZ(t *testing.T) {
	// spot mid = 100, perp mid = 100.5 => basis = 0.005
	// median = 0.002, sigma = 0.001 => z = 3
	src := fakeSource{
		spot:    live.Quote{Symbol: "X", Bid: dec("99.9"), Ask: dec("100.1"), RecvMS: 1000},
		perp:    live.Quote{Symbol: "X", Bid: dec("100.4"), Ask: dec("100.6"), RecvMS: 1000},
		hasSpot: true, hasPerp: true,
	}
	m := NewLive(Params{Symbol: "X", Median: 0.002, Sigma: 0.001}, src, 2000, 5000)
	z, _, s, p, err := m.Evaluate(1500)
	if err != nil {
		t.Fatalf("Evaluate lỗi: %v", err)
	}
	if s.Mid().String() != "100" || p.Mid().String() != "100.5" {
		t.Fatalf("mid sai: spot=%s perp=%s", s.Mid(), p.Mid())
	}
	if z < 2.999 || z > 3.001 {
		t.Fatalf("z = %f, muốn 3", z)
	}
}

func TestLiveRejectsStale(t *testing.T) {
	src := fakeSource{
		spot:    live.Quote{Bid: dec("99.9"), Ask: dec("100.1"), RecvMS: 1000},
		perp:    live.Quote{Bid: dec("100.4"), Ask: dec("100.6"), RecvMS: 1000},
		hasSpot: true, hasPerp: true,
	}
	m := NewLive(Params{Symbol: "X", Median: 0, Sigma: 0.001}, src, 2000, 5000)
	if _, _, _, _, err := m.Evaluate(4000); err == nil {
		t.Fatal("quote cũ 3s phải bị loại")
	}
}

// A thin perp book stops updating for a few seconds without anything being
// wrong; that must not be treated like a dead spot feed.
func TestLiveQuietPerpAllowed(t *testing.T) {
	src := fakeSource{
		spot:    live.Quote{Bid: dec("99.9"), Ask: dec("100.1"), RecvMS: 2000},
		perp:    live.Quote{Bid: dec("100.4"), Ask: dec("100.6"), RecvMS: 1000},
		hasSpot: true, hasPerp: true,
	}
	m := NewLive(Params{Symbol: "X", Median: 0.002, Sigma: 0.001}, src, 2000, 5000)
	if _, _, _, _, err := m.Evaluate(3500); err != nil {
		t.Fatalf("perp yên 2,5s vẫn phải dùng được: %v", err)
	}
}

func TestLiveStaleErrorCarriesAge(t *testing.T) {
	src := fakeSource{
		spot:    live.Quote{Bid: dec("99.9"), Ask: dec("100.1"), RecvMS: 5000},
		perp:    live.Quote{Bid: dec("100.4"), Ask: dec("100.6"), RecvMS: 1000},
		hasSpot: true, hasPerp: true,
	}
	m := NewLive(Params{Symbol: "X", Median: 0, Sigma: 0.001}, src, 2000, 5000)
	_, _, _, _, err := m.Evaluate(6100)
	var stale *StaleError
	if !errors.As(err, &stale) {
		t.Fatalf("muốn *StaleError, được %T: %v", err, err)
	}
	if stale.Venue != "perp" || stale.AgeMS != 5100 {
		t.Fatalf("sai nội dung: venue=%s age=%d", stale.Venue, stale.AgeMS)
	}
}

func TestLiveRejectsMissingFeed(t *testing.T) {
	m := NewLive(Params{Symbol: "X", Median: 0, Sigma: 0.001}, fakeSource{}, 2000, 5000)
	if _, _, _, _, err := m.Evaluate(1000); err == nil {
		t.Fatal("thiếu quote phải trả lỗi")
	}
}

func TestLiveZeroSigma(t *testing.T) {
	src := fakeSource{
		spot:    live.Quote{Bid: dec("99.9"), Ask: dec("100.1"), RecvMS: 1000},
		perp:    live.Quote{Bid: dec("100.4"), Ask: dec("100.6"), RecvMS: 1000},
		hasSpot: true, hasPerp: true,
	}
	m := NewLive(Params{Symbol: "X", Median: 0, Sigma: 0}, src, 2000, 5000)
	if _, _, _, _, err := m.Evaluate(1000); err == nil {
		t.Fatal("sigma 0 phải trả lỗi")
	}
}

func TestParamsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "params.json")
	pf := &ParamsFile{
		Version:     ParamsVersion,
		GeneratedMS: time.Now().UnixMilli(),
		Source:      "test",
		Symbols: map[string]Params{
			"ENAUSDT": {Symbol: "ENAUSDT", Median: 0.0012, Sigma: 0.0031, Bars: 1500},
		},
	}
	if err := pf.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := LoadParams(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Symbols["ENAUSDT"].Sigma != 0.0031 || got.Version != ParamsVersion {
		t.Fatalf("round trip sai: %+v", got)
	}
}

func TestLoadParamsMissing(t *testing.T) {
	if _, err := LoadParams(filepath.Join(t.TempDir(), "nope.json")); err == nil {
		t.Fatal("file thiếu phải trả lỗi")
	}
}
