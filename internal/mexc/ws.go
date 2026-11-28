package mexc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type WSEventFunc func(level, event, msg string, fields map[string]any)

type WSOptions struct {
	URL     string
	Symbol  string
	OnBook  func(WSBookTicker)
	OnEvent WSEventFunc
}

// RunWS keeps a MEXC spot protobuf bookTicker connection alive until ctx ends.
func RunWS(ctx context.Context, opt WSOptions) error {
	if opt.OnEvent == nil {
		opt.OnEvent = func(level, event, msg string, fields map[string]any) {}
	}
	channel := fmt.Sprintf("spot@public.aggre.bookTicker.v3.api.pb@100ms@%s", opt.Symbol)
	backoff := time.Second

	for {
		if ctx.Err() != nil {
			return nil
		}
		err := runWSOnce(ctx, opt, channel)
		if ctx.Err() != nil {
			return nil
		}
		opt.OnEvent("warn", "ws_disconnect", "MEXC WS mất kết nối, sẽ thử lại", map[string]any{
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

func runWSOnce(ctx context.Context, opt WSOptions, channel string) error {
	d := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		Proxy:            http.ProxyFromEnvironment,
	}
	conn, _, err := d.DialContext(ctx, opt.URL, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetReadLimit(4 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	})

	sub := map[string]any{
		"method": "SUBSCRIPTION",
		"params": []string{channel},
		"id":     1,
	}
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

	opt.OnEvent("info", "ws_connected", "MEXC WS đã kết nối", map[string]any{"channel": channel})

	for {
		if ctx.Err() != nil {
			return nil
		}
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))

		if msg[0] == '{' {
			var ack struct {
				ID   int    `json:"id"`
				Code int    `json:"code"`
				Msg  string `json:"msg"`
			}
			if json.Unmarshal(msg, &ack) == nil {
				if ack.Code != 0 {
					opt.OnEvent("error", "ws_ack_error", "MEXC WS từ chối subscription", map[string]any{
						"code": ack.Code, "msg": ack.Msg,
					})
				} else {
					opt.OnEvent("info", "ws_subscribed", "MEXC WS subscription OK", map[string]any{
						"channel": ack.Msg,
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
			bt.Symbol = opt.Symbol
		}
		opt.OnBook(*bt)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
