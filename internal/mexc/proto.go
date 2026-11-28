package mexc

import (
	"fmt"

	"github.com/shopspring/decimal"
)

type WSBookTicker struct {
	Channel             string
	Symbol              string
	CreateTime          int64
	SendTime            int64
	BidPrice            decimal.Decimal
	BidQuantity         decimal.Decimal
	AskPrice            decimal.Decimal
	AskQuantity         decimal.Decimal
	Version             string
	LastOrderCreateTime int64
}

type pbReader struct {
	b []byte
	i int
}

func (r *pbReader) more() bool { return r.i < len(r.b) }

func (r *pbReader) varint() (uint64, error) {
	var v uint64
	var shift uint
	for {
		if r.i >= len(r.b) {
			return 0, fmt.Errorf("protobuf: truncated varint")
		}
		c := r.b[r.i]
		r.i++
		v |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return v, nil
		}
		shift += 7
		if shift >= 64 {
			return 0, fmt.Errorf("protobuf: varint overflow")
		}
	}
}

func (r *pbReader) bytes() ([]byte, error) {
	n, err := r.varint()
	if err != nil {
		return nil, err
	}
	if n > uint64(len(r.b)-r.i) {
		return nil, fmt.Errorf("protobuf: length %d exceeds buffer", n)
	}
	out := r.b[r.i : r.i+int(n)]
	r.i += int(n)
	return out, nil
}

func (r *pbReader) skip(wire int) error {
	switch wire {
	case 0:
		_, err := r.varint()
		return err
	case 1:
		if r.i+8 > len(r.b) {
			return fmt.Errorf("protobuf: truncated fixed64")
		}
		r.i += 8
		return nil
	case 2:
		_, err := r.bytes()
		return err
	case 5:
		if r.i+4 > len(r.b) {
			return fmt.Errorf("protobuf: truncated fixed32")
		}
		r.i += 4
		return nil
	default:
		return fmt.Errorf("protobuf: unsupported wire type %d", wire)
	}
}

// DecodeBookTicker decodes a PushDataV3ApiWrapper carrying
// PublicAggreBookTickerV3Api (field 315).
func DecodeBookTicker(b []byte) (*WSBookTicker, error) {
	r := &pbReader{b: b}
	out := &WSBookTicker{}
	var nested []byte

	for r.more() {
		tag, err := r.varint()
		if err != nil {
			return nil, err
		}
		field, wire := int(tag>>3), int(tag&7)
		switch field {
		case 1:
			s, err := r.bytes()
			if err != nil {
				return nil, err
			}
			out.Channel = string(s)
		case 3:
			s, err := r.bytes()
			if err != nil {
				return nil, err
			}
			out.Symbol = string(s)
		case 5:
			v, err := r.varint()
			if err != nil {
				return nil, err
			}
			out.CreateTime = int64(v)
		case 6:
			v, err := r.varint()
			if err != nil {
				return nil, err
			}
			out.SendTime = int64(v)
		case 315:
			if wire != 2 {
				return nil, fmt.Errorf("protobuf: body field 315 wire %d", wire)
			}
			nested, err = r.bytes()
			if err != nil {
				return nil, err
			}
		default:
			if err := r.skip(wire); err != nil {
				return nil, err
			}
		}
	}
	if nested == nil {
		return nil, fmt.Errorf("protobuf: no publicAggreBookTicker body")
	}

	nr := &pbReader{b: nested}
	for nr.more() {
		tag, err := nr.varint()
		if err != nil {
			return nil, err
		}
		field, wire := int(tag>>3), int(tag&7)
		switch field {
		case 1, 2, 3, 4, 5:
			s, err := nr.bytes()
			if err != nil {
				return nil, err
			}
			switch field {
			case 1:
				out.BidPrice, _ = decimal.NewFromString(string(s))
			case 2:
				out.BidQuantity, _ = decimal.NewFromString(string(s))
			case 3:
				out.AskPrice, _ = decimal.NewFromString(string(s))
			case 4:
				out.AskQuantity, _ = decimal.NewFromString(string(s))
			case 5:
				out.Version = string(s)
			}
		case 6:
			v, err := nr.varint()
			if err != nil {
				return nil, err
			}
			out.LastOrderCreateTime = int64(v)
		default:
			if err := nr.skip(wire); err != nil {
				return nil, err
			}
		}
	}
	if out.BidPrice.IsZero() || out.AskPrice.IsZero() {
		return nil, fmt.Errorf("protobuf: empty bid/ask")
	}
	return out, nil
}
