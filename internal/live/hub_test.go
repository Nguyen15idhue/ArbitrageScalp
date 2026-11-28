package live

import (
	"testing"

	"github.com/shopspring/decimal"
)

func dec(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestQuoteMidAndSpread(t *testing.T) {
	q := Quote{Bid: dec("100"), Ask: dec("100.10")}
	if got := q.Mid().String(); got != "100.05" {
		t.Fatalf("mid = %s, muốn 100.05", got)
	}
	// spread = 0.10 / 100.05 * 10000 = 9.995 bp
	if got := q.SpreadBP(); got < 9.99 || got > 10.0 {
		t.Fatalf("spread = %f, muốn ~9.995", got)
	}
}

func TestQuoteMidInvalid(t *testing.T) {
	cases := []Quote{
		{},
		{Bid: dec("100")},
		{Bid: dec("101"), Ask: dec("100")},
	}
	for i, q := range cases {
		if !q.Mid().IsZero() {
			t.Fatalf("case %d: mid phải bằng 0, được %s", i, q.Mid())
		}
	}
}

func TestAgeMS(t *testing.T) {
	q := Quote{RecvMS: 1000}
	if got := q.AgeMS(1500); got != 500 {
		t.Fatalf("age = %d, muốn 500", got)
	}
	if got := (Quote{}).AgeMS(1500); got < 1<<40 {
		t.Fatalf("quote rỗng phải rất cũ, được %d", got)
	}
}

func TestHubSetGetAndHealth(t *testing.T) {
	h := NewHub()
	h.SetSpot(Quote{Symbol: "ENAUSDT", Bid: dec("0.1"), Ask: dec("0.1001"), RecvMS: 1000})
	h.SetPerp(Quote{Symbol: "ENAUSDT", Bid: dec("0.1002"), Ask: dec("0.1003"), RecvMS: 1100})

	sq, ok := h.Spot("ENAUSDT")
	if !ok || sq.Venue != "mexc" {
		t.Fatalf("spot quote sai: %+v ok=%v", sq, ok)
	}
	pq, ok := h.Perp("ENAUSDT")
	if !ok || pq.Venue != "binance" {
		t.Fatalf("perp quote sai: %+v ok=%v", pq, ok)
	}
	if _, ok := h.Spot("SUIUSDT"); ok {
		t.Fatal("symbol chưa có không được trả ok")
	}

	health := h.Health(2000)
	if health.SpotUpdates != 1 || health.PerpUpdates != 1 {
		t.Fatalf("updates sai: %+v", health)
	}
	if health.SpotLastAgeMS != 1000 || health.PerpLastAgeMS != 900 {
		t.Fatalf("age sai: %+v", health)
	}
}
