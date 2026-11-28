package main

import (
	"testing"

	"github.com/shopspring/decimal"
)

func d(s string) decimal.Decimal {
	v, err := decimal.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return v
}

func TestCeilStep(t *testing.T) {
	cases := []struct{ v, step, want string }{
		{"50", "1", "50"},
		{"50.1", "1", "51"},
		{"1.234", "0.001", "1.234"},
		{"1.2341", "0.001", "1.235"},
		{"0", "1", "0"},
	}
	for _, c := range cases {
		if got := ceilStep(d(c.v), d(c.step)).String(); got != c.want {
			t.Fatalf("ceilStep(%s,%s) = %s, muốn %s", c.v, c.step, got, c.want)
		}
	}
}

func TestFloorToTick(t *testing.T) {
	cases := []struct{ v, tick, want string }{
		{"0.10004", "0.00001", "0.10004"},
		{"0.100049", "0.00001", "0.10004"},
		{"12.987", "0.01", "12.98"},
		{"12.987", "0.1", "12.9"},
	}
	for _, c := range cases {
		if got := floorToTick(d(c.v), d(c.tick)).String(); got != c.want {
			t.Fatalf("floorToTick(%s,%s) = %s, muốn %s", c.v, c.tick, got, c.want)
		}
	}
}

func TestFloorToTickZeroTick(t *testing.T) {
	if got := floorToTick(d("1.23"), decimal.Zero); got.String() != "1.23" {
		t.Fatalf("tick 0 phải giữ nguyên, được %s", got)
	}
}
