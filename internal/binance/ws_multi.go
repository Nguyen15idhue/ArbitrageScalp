package binance

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/shopspring/decimal"
)

const maxStreamsPerConn = 50

// RunPerpWSMulti keeps a Binance USDⓈ-M combined bookTicker stream for many
// symbols on one connection per chunk, until ctx ends.
func RunPerpWSMulti(ctx context.Context, baseURL string, symbols []string, onBook func(symbol string, t PerpTick), onTrade func(symbol string, tsMS int64), onEvent func(level, event, msg string, fields map[string]any)) error {
	if onEvent == nil {
		onEvent = func(level, event, msg string, fields map[string]any) {}
	}
	if onBook == nil {
		return nil
	}
	var chunks [][]string
	for i := 0; i < len(symbols); i += maxStreamsPerConn {
		end := i + maxStreamsPerConn
		if end > len(symbols) {
			end = len(symbols)
		}
		chunks = append(chunks, symbols[i:end])
	}
	var wg sync.WaitGroup
	for _, chunk := range chunks {
		wg.Add(1)
		go func(chunk []string) {
			defer wg.Done()
			url := combinedURL(baseURL, chunk)
			backoff := time.Second
			for {
				if ctx.Err() != nil {
					return
				}
				err := runPerpMultiOnce(ctx, url, onBook, onTrade, onEvent)
				if ctx.Err() != nil {
					return
				}
				onEvent("warn", "perp_ws_disconnect", "Binance perp WS mất kết nối", map[string]any{
					"error": errString(err), "backoff_ms": backoff.Milliseconds(),
				})
				select {
				case <-ctx.Done():
					return
				case <-time.After(backoff):
				}
				if backoff < 30*time.Second {
					backoff *= 2
				}
			}
		}(chunk)
	}
	wg.Wait()
	return nil
}

func combinedURL(baseURL string, symbols []string) string {
	var streams []string
	for _, s := range symbols {
		// @aggTrade is documented but returns nothing on fstream: measured
		// 2026-11-29, a connection subscribed only to <sym>@aggTrade stays silent
		// for minutes while <sym>@trade streams every print. The trade stream is
		// what feeds the trades-per-minute liquidity gate.
		streams = append(streams, strings.ToLower(s)+"@bookTicker", strings.ToLower(s)+"@trade")
	}
	return strings.TrimRight(baseURL, "/") + "/stream?streams=" + strings.Join(streams, "/")
}

func runPerpMultiOnce(ctx context.Context, url string, onBook func(string, PerpTick), onTrade func(string, int64), onEvent func(string, string, string, map[string]any)) error {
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

	onEvent("info", "perp_ws_connected", "Binance perp WS đã kết nối", map[string]any{"url_len": len(url)})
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
			head := msg
			if len(head) > 160 {
				head = head[:160]
			}
			onEvent("info", "perp_ws_msg", "Binance perp WS message", map[string]any{
				"n": msgCount, "bytes": len(msg), "head": string(head),
			})
		}

		var env struct {
			Stream string `json:"stream"`
			Data   struct {
				EventType string `json:"e"`
				EventTime int64  `json:"E"`
				Symbol    string `json:"s"`
				Bid       string `json:"b"`
				BidQty    string `json:"B"`
				Ask       string `json:"a"`
				AskQty    string `json:"A"`
			} `json:"data"`
		}
		if err := json.Unmarshal(msg, &env); err != nil {
			continue
		}
		sym := strings.ToUpper(env.Data.Symbol)
		if sym == "" {
			name, _, _ := strings.Cut(env.Stream, "@")
			sym = strings.ToUpper(name)
		}
		if strings.Contains(env.Stream, "@trade") || strings.HasSuffix(env.Stream, "@aggTrade") {
			if onTrade != nil && sym != "" {
				onTrade(sym, env.Data.EventTime)
			}
			continue
		}
		bid, _ := decimal.NewFromString(env.Data.Bid)
		ask, _ := decimal.NewFromString(env.Data.Ask)
		if sym == "" || bid.IsZero() || ask.IsZero() {
			continue
		}
		bq, _ := decimal.NewFromString(env.Data.BidQty)
		aq, _ := decimal.NewFromString(env.Data.AskQty)
		ts := env.Data.EventTime
		if ts == 0 {
			ts = time.Now().UnixMilli()
		}
		onBook(sym, PerpTick{TimeMS: ts, Bid: bid, Ask: ask, BidQty: bq, AskQty: aq})
	}
}
