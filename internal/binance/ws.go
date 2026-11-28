package binance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/shopspring/decimal"
)

type PerpTick struct {
	TimeMS int64
	Bid    decimal.Decimal
	Ask    decimal.Decimal
	BidQty decimal.Decimal
	AskQty decimal.Decimal
}

func (t PerpTick) Mid() decimal.Decimal {
	return t.Bid.Add(t.Ask).Div(decimal.NewFromInt(2))
}

type PerpTrade struct {
	TimeMS     int64
	Price      decimal.Decimal
	Qty        decimal.Decimal
	BuyerMaker bool
}

type PerpBook struct {
	mu     sync.RWMutex
	last   PerpTick
	ticks  []PerpTick
	trades []PerpTrade
	max    int
}

func NewPerpBook() *PerpBook { return &PerpBook{max: 20000} }

func (b *PerpBook) Update(t PerpTick) {
	if t.TimeMS == 0 {
		t.TimeMS = time.Now().UnixMilli()
	}
	b.mu.Lock()
	b.last = t
	b.ticks = append(b.ticks, t)
	if len(b.ticks) > b.max {
		b.ticks = append([]PerpTick(nil), b.ticks[len(b.ticks)-b.max:]...)
	}
	b.mu.Unlock()
}

func (b *PerpBook) MidAt(targetMS int64) (decimal.Decimal, int64, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.ticks) == 0 {
		return decimal.Zero, 0, false
	}
	i := sort.Search(len(b.ticks), func(i int) bool { return b.ticks[i].TimeMS > targetMS })
	if i == 0 {
		return b.ticks[0].Mid(), b.ticks[0].TimeMS, true
	}
	t := b.ticks[i-1]
	return t.Mid(), t.TimeMS, true
}

func (b *PerpBook) AddTrade(t PerpTrade) {
	b.mu.Lock()
	b.trades = append(b.trades, t)
	if len(b.trades) > b.max {
		b.trades = append([]PerpTrade(nil), b.trades[len(b.trades)-b.max:]...)
	}
	b.mu.Unlock()
}

func (b *PerpBook) Snapshot() (PerpTick, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.last, b.last.TimeMS != 0
}

func (b *PerpBook) LastUpdateMS() int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.last.TimeMS
}

func (b *PerpBook) TradesBetween(fromMS, toMS int64) []PerpTrade {
	b.mu.RLock()
	defer b.mu.RUnlock()
	var out []PerpTrade
	for _, t := range b.trades {
		if t.TimeMS >= fromMS && t.TimeMS <= toMS {
			out = append(out, t)
		}
	}
	return out
}

// RunPerpWS keeps Binance USDⓈ-M bookTicker + aggTrade alive until ctx ends.
func RunPerpWS(ctx context.Context, baseURL, symbol string, book *PerpBook, onEvent func(level, event, msg string, fields map[string]any)) error {
	if onEvent == nil {
		onEvent = func(level, event, msg string, fields map[string]any) {}
	}
	s := strings.ToLower(symbol)
	url := strings.TrimRight(baseURL, "/") + "/stream?streams=" + s + "@bookTicker/" + s + "@aggTrade"
	backoff := time.Second

	for {
		if ctx.Err() != nil {
			return nil
		}
		err := runPerpOnce(ctx, url, book, onEvent)
		if ctx.Err() != nil {
			return nil
		}
		onEvent("warn", "perp_ws_disconnect", "Binance perp WS mất kết nối", map[string]any{
			"error": errString(err), "backoff_ms": backoff.Milliseconds(),
		})
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func runPerpOnce(ctx context.Context, url string, book *PerpBook, onEvent func(string, string, string, map[string]any)) error {
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second, Proxy: http.ProxyFromEnvironment}
	conn, _, err := d.DialContext(ctx, url, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetReadLimit(8 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(180 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(180 * time.Second))
	})

	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(2 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
			}
		}
	}()

	onEvent("info", "perp_ws_connected", "Binance perp WS đã kết nối", map[string]any{"url": url})
	msgCount := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(180 * time.Second))
		msgCount++
		if msgCount <= 3 {
			onEvent("info", "perp_ws_msg", "Binance perp WS message", map[string]any{
				"n": msgCount, "bytes": len(msg), "head": string(msg[:minInt(len(msg), 120)]),
			})
		}

		var env struct {
			Stream string          `json:"stream"`
			Data   json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(msg, &env); err != nil {
			onEvent("warn", "perp_ws_json_error", err.Error(), map[string]any{"bytes": len(msg)})
			continue
		}
		if len(env.Data) == 0 {
			continue
		}
		switch {
		case strings.HasSuffix(env.Stream, "@bookTicker"):
			var x struct {
				EventType string `json:"e"`
				EventTime int64  `json:"E"`
				Bid       string `json:"b"`
				BidQty    string `json:"B"`
				Ask       string `json:"a"`
				AskQty    string `json:"A"`
			}
			if err := json.Unmarshal(env.Data, &x); err != nil {
				onEvent("warn", "perp_ws_book_parse", err.Error(), nil)
				continue
			}
			bid, _ := decimal.NewFromString(x.Bid)
			ask, _ := decimal.NewFromString(x.Ask)
			bq, _ := decimal.NewFromString(x.BidQty)
			aq, _ := decimal.NewFromString(x.AskQty)
			if bid.IsZero() || ask.IsZero() {
				continue
			}
			book.Update(PerpTick{TimeMS: int64(x.EventTime), Bid: bid, Ask: ask, BidQty: bq, AskQty: aq})
		case strings.HasSuffix(env.Stream, "@aggTrade"):
			var x struct {
				EventType  string `json:"e"`
				Price      string `json:"p"`
				Qty        string `json:"q"`
				TradeTime  int64  `json:"T"`
				BuyerMaker bool   `json:"m"`
			}
			if json.Unmarshal(env.Data, &x) != nil {
				continue
			}
			p, _ := decimal.NewFromString(x.Price)
			q, _ := decimal.NewFromString(x.Qty)
			if p.IsZero() {
				continue
			}
			ts := int64(x.TradeTime)
			if ts == 0 {
				ts = time.Now().UnixMilli()
			}
			book.AddTrade(PerpTrade{TimeMS: ts, Price: p, Qty: q, BuyerMaker: x.BuyerMaker})
		}
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprint(err)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
