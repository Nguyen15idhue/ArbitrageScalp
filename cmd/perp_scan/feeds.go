package main

import (
	"context"
	"fmt"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/binance"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/live"
	"github.com/Nguyen15idhue/ArbitrageScalp/internal/mexc"
)

// mexcRunMulti feeds MEXC spot top-of-book into the hub. It is the only MEXC
// data source in the hot path; REST is not used at all.
func mexcRunMulti(ctx context.Context, cfg *config.Config, symbols []string, hub *live.Hub) error {
	return mexc.RunMultiWS(ctx, mexc.MultiOptions{
		URL:     cfg.MEXCWSURL,
		Symbols: symbols,
		OnBook: func(symbol string, bt mexc.WSBookTicker) {
			ts := bt.SendTime
			if ts == 0 {
				ts = bt.CreateTime
			}
			hub.SetSpot(live.Quote{
				Symbol: symbol, TimeMS: ts,
				Bid: bt.BidPrice, Ask: bt.AskPrice,
				BidQty: bt.BidQuantity, AskQty: bt.AskQuantity,
			})
		},
		OnEvent: func(level, event, msg string, fields map[string]any) {
			fmt.Printf("%s [%s] %s %v\n", time.Now().UTC().Format("15:04:05"), level, msg, fields)
		},
	})
}

// binanceRunPerpMulti feeds Binance USDⓈ-M perp top-of-book into the hub.
func binanceRunPerpMulti(ctx context.Context, cfg *config.Config, symbols []string, hub *live.Hub) error {
	return binance.RunPerpWSMulti(ctx, cfg.BinanceWSURL, symbols,
		func(symbol string, t binance.PerpTick) {
			hub.SetPerp(live.Quote{
				Symbol: symbol, TimeMS: t.TimeMS,
				Bid: t.Bid, Ask: t.Ask,
				BidQty: t.BidQty, AskQty: t.AskQty,
			})
		},
		func(symbol string, tsMS int64) {
			hub.AddTrade(symbol, tsMS)
		},
		func(level, event, msg string, fields map[string]any) {
			fmt.Printf("%s [%s] %s %v\n", time.Now().UTC().Format("15:04:05"), level, msg, fields)
		})
}
