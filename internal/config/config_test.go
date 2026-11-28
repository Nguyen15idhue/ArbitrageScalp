package config

import (
	"testing"

	"github.com/shopspring/decimal"
)

func valid() *Config {
	return &Config{
		MEXCAPIKey:      "key",
		MEXCSecret:      "secret",
		Symbol:          "TAOUSDT",
		SizeUSDT:        decimal.NewFromInt(40),
		MaxNotionalUSDT: decimal.NewFromInt(100),
		IntervalMS:      2000,
		TimeoutMS:       1500,
		MaxOpenOrders:   1,
		Mode:            "random",
		SideMode:        "buy",
	}
}

func TestValidateOK(t *testing.T) {
	if err := valid().Validate(); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
}

func TestValidateOverlap(t *testing.T) {
	c := valid()
	c.IntervalMS = 1000
	if err := c.Validate(); err == nil {
		t.Fatal("expected overlap error")
	}
}

func TestValidateMissingSymbol(t *testing.T) {
	c := valid()
	c.Symbol = ""
	if err := c.Validate(); err == nil {
		t.Fatal("expected symbol error")
	}
}

func TestValidateSizeOverMax(t *testing.T) {
	c := valid()
	c.SizeUSDT = decimal.NewFromInt(200)
	if err := c.Validate(); err == nil {
		t.Fatal("expected max notional error")
	}
}
