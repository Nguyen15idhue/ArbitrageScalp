package mexc

import (
	"testing"
)

func pbVarint(v uint64) []byte {
	var out []byte
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

func pbField(num int, payload []byte) []byte {
	tag := pbVarint(uint64(num)<<3 | 2)
	out := append([]byte{}, tag...)
	out = append(out, pbVarint(uint64(len(payload)))...)
	return append(out, payload...)
}

func pbString(num int, s string) []byte { return pbField(num, []byte(s)) }

func TestDecodeBookTicker(t *testing.T) {
	nested := []byte{}
	nested = append(nested, pbString(1, "184.96")...)
	nested = append(nested, pbString(2, "12.5")...)
	nested = append(nested, pbString(3, "185.01")...)
	nested = append(nested, pbString(4, "8.25")...)
	nested = append(nested, pbString(5, "12345")...)

	msg := []byte{}
	msg = append(msg, pbString(1, "spot@public.aggre.bookTicker.v3.api.pb@100ms@TAOUSDT")...)
	msg = append(msg, pbString(3, "TAOUSDT")...)
	msg = append(msg, pbField(315, nested)...)

	bt, err := DecodeBookTicker(msg)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if bt.Symbol != "TAOUSDT" {
		t.Fatalf("symbol = %q", bt.Symbol)
	}
	if bt.BidPrice.String() != "184.96" || bt.AskPrice.String() != "185.01" {
		t.Fatalf("bid/ask = %s/%s", bt.BidPrice, bt.AskPrice)
	}
	if bt.BidQuantity.String() != "12.5" || bt.AskQuantity.String() != "8.25" {
		t.Fatalf("qty = %s/%s", bt.BidQuantity, bt.AskQuantity)
	}
}

func TestDecodeBookTickerNoBody(t *testing.T) {
	msg := pbString(1, "channel")
	if _, err := DecodeBookTicker(msg); err == nil {
		t.Fatal("expected error when body missing")
	}
}
