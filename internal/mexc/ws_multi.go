package mexc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// maxStreamsPerConn keeps us well under the venue limit of 30 streams per
// connection while still covering every symbol on the watchlist.
const maxStreamsPerConn = 15

// MultiOptions describes a MEXC spot protobuf bookTicker feed over one or more
// websocket connections.
type MultiOptions struct {
	URL     string
	Symbols []string
	// OnBook is called for every decoded bookTicker; symbol is always set.
	OnBook  func(symbol string, bt WSBookTicker)
	OnEvent WSEventFunc
}

// RunMultiWS subscribes every symbol to spot@public.aggre.bookTicker.v3.api.pb
// and keeps the connections alive until ctx ends. Symbols are split across
// connections so each connection stays within maxStreamsPerConn.
func RunMultiWS(ctx context.Context, opt MultiOptions) error {
	if opt.OnEvent == nil {
		opt.OnEvent = func(level, event, msg string, fields map[string]any) {}
	}
	if opt.URL == "" {
		return fmt.Errorf("mexc ws: url rỗng")
	}
	var chunks [][]string
	for i := 0; i < len(opt.Symbols); i += maxStreamsPerConn {
		end := i + maxStreamsPerConn
		if end > len(opt.Symbols) {
			end = len(opt.Symbols)
		}
		chunks = append(chunks, opt.Symbols[i:end])
	}
	if len(chunks) == 0 {
		return fmt.Errorf("mexc ws: không có symbol")
	}
	var wg sync.WaitGroup
	for _, syms := range chunks {
		wg.Add(1)
		go func(syms []string) {
			defer wg.Done()
			runMultiLoop(ctx, opt, syms)
		}(syms)
	}
	wg.Wait()
	return nil
}

func runMultiLoop(ctx context.Context, opt MultiOptions, symbols []string) {
	channels := make([]string, 0, len(symbols))
	for _, s := range symbols {
		channels = append(channels, fmt.Sprintf("spot@public.aggre.bookTicker.v3.api.pb@100ms@%s", strings.ToUpper(s)))
	}
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := runMultiOnce(ctx, opt, channels)
		if ctx.Err() != nil {
			return
		}
		opt.OnEvent("warn", "ws_disconnect", "MEXC WS mất kết nối, sẽ thử lại", map[string]any{
			"streams": len(channels), "error": errString(err), "backoff_ms": backoff.Milliseconds(),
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
}

func runMultiOnce(ctx context.Context, opt MultiOptions, channels []string) error {
	d := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		Proxy:            http.ProxyFromEnvironment,
	}
	conn, _, err := d.DialContext(ctx, opt.URL, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetReadLimit(8 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	})

	sub := map[string]any{"method": "SUBSCRIPTION", "params": channels, "id": 1}
	if err := conn.WriteJSON(sub); err != nil {
		return err
	}

	var writeMu sync.Mutex
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				writeMu.Lock()
				_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
				writeMu.Unlock()
			}
		}
	}()

	opt.OnEvent("info", "ws_connected", "MEXC WS đã kết nối", map[string]any{"streams": len(channels)})

	for {
		if ctx.Err() != nil {
			return nil
		}
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		if len(msg) == 0 {
			continue
		}

		if msg[0] == '{' {
			var ack struct {
				ID   int    `json:"id"`
				Code int    `json:"code"`
				Msg  string `json:"msg"`
			}
			if json.Unmarshal(msg, &ack) == nil {
				switch {
				case ack.Code != 0:
					// MEXC can answer code:0 with a partial subscription; a
					// non-zero code means nothing was subscribed.
					opt.OnEvent("error", "ws_ack_error", "MEXC WS từ chối subscription", map[string]any{
						"code": ack.Code, "msg": ack.Msg, "streams": len(channels),
					})
					return fmt.Errorf("mexc ws ack code=%d msg=%s", ack.Code, ack.Msg)
				case strings.Contains(ack.Msg, "PONG"):
					continue
				default:
					opt.OnEvent("info", "ws_subscribed", "MEXC WS subscription OK", map[string]any{
						"streams": len(channels), "ack": ack.Msg,
					})
				}
			}
			continue
		}

		bt, err := DecodeBookTicker(msg)
		if err != nil {
			opt.OnEvent("warn", "ws_decode_error", "Không decode được bookTicker", map[string]any{
				"error": err.Error(), "bytes": len(msg),
			})
			continue
		}
		if bt.Symbol == "" {
			continue
		}
		opt.OnBook(bt.Symbol, *bt)
	}
}
