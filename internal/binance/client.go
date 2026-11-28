package binance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

type Client struct {
	base string
	hc   *http.Client
}

func NewClient(base string) *Client {
	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 20,
		IdleConnTimeout:     90 * time.Second,
	}
	return &Client{
		base: strings.TrimRight(base, "/"),
		hc:   &http.Client{Transport: tr, Timeout: 20 * time.Second},
	}
}

func (c *Client) get(ctx context.Context, path string, params url.Values, out any) error {
	u := c.base + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ArbitrageScalp/0.1")
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("binance http=%d body=%s", resp.StatusCode, string(body[:min(len(body), 300)]))
	}
	return json.Unmarshal(body, out)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type FundingInfo struct {
	Symbol                 string `json:"symbol"`
	FundingIntervalHours   int    `json:"fundingIntervalHours"`
	AdjustedFundingRateCap string `json:"adjustedFundingRateCap"`
}

func (c *Client) FundingInfo(ctx context.Context) ([]FundingInfo, error) {
	var out []FundingInfo
	err := c.get(ctx, "/fapi/v1/fundingInfo", nil, &out)
	return out, err
}

type SymbolInfo struct {
	Symbol            string         `json:"symbol"`
	Status            string         `json:"status"`
	ContractType      string         `json:"contractType"`
	QuoteAsset        string         `json:"quoteAsset"`
	PricePrecision    int            `json:"pricePrecision"`
	QuantityPrecision int            `json:"quantityPrecision"`
	Filters           []SymbolFilter `json:"filters"`
}

type SymbolFilter struct {
	FilterType string `json:"filterType"`
	TickSize   string `json:"tickSize"`
	StepSize   string `json:"stepSize"`
	MinQty     string `json:"minQty"`
	Notional   string `json:"notional"`
}

type ExchangeInfo struct {
	Symbols []SymbolInfo `json:"symbols"`
}

func (c *Client) ExchangeInfo(ctx context.Context) (*ExchangeInfo, error) {
	var out ExchangeInfo
	err := c.get(ctx, "/fapi/v1/exchangeInfo", nil, &out)
	return &out, err
}

type Ticker24h struct {
	Symbol      string          `json:"symbol"`
	QuoteVolume decimal.Decimal `json:"quoteVolume"`
	Volume      decimal.Decimal `json:"volume"`
	LastPrice   decimal.Decimal `json:"lastPrice"`
	// Count is the number of trades in the window. High volume with very few
	// trades means a dead book carrying one whale, which will not fill a maker
	// order.
	Count int64 `json:"count"`
}

func (c *Client) Ticker24h(ctx context.Context) ([]Ticker24h, error) {
	var out []Ticker24h
	err := c.get(ctx, "/fapi/v1/ticker/24hr", nil, &out)
	return out, err
}

type BookTicker struct {
	Symbol   string          `json:"symbol"`
	BidPrice decimal.Decimal `json:"bidPrice"`
	BidQty   decimal.Decimal `json:"bidQty"`
	AskPrice decimal.Decimal `json:"askPrice"`
	AskQty   decimal.Decimal `json:"askQty"`
}

func (c *Client) BookTickers(ctx context.Context) ([]BookTicker, error) {
	var out []BookTicker
	err := c.get(ctx, "/fapi/v1/ticker/bookTicker", nil, &out)
	return out, err
}

func (c *Client) BookTicker(ctx context.Context, symbol string) (*BookTicker, error) {
	var out BookTicker
	err := c.get(ctx, "/fapi/v1/ticker/bookTicker", url.Values{"symbol": {symbol}}, &out)
	return &out, err
}

type DepthLevel struct {
	Price decimal.Decimal
	Qty   decimal.Decimal
}

type Depth struct {
	Bids []DepthLevel
	Asks []DepthLevel
}

func (c *Client) Depth(ctx context.Context, symbol string, limit int) (*Depth, error) {
	var raw struct {
		Bids [][2]string `json:"bids"`
		Asks [][2]string `json:"asks"`
	}
	err := c.get(ctx, "/fapi/v1/depth", url.Values{"symbol": {symbol}, "limit": {strconv.Itoa(limit)}}, &raw)
	if err != nil {
		return nil, err
	}
	d := &Depth{}
	for _, lv := range raw.Bids {
		p, _ := decimal.NewFromString(lv[0])
		q, _ := decimal.NewFromString(lv[1])
		d.Bids = append(d.Bids, DepthLevel{Price: p, Qty: q})
	}
	for _, lv := range raw.Asks {
		p, _ := decimal.NewFromString(lv[0])
		q, _ := decimal.NewFromString(lv[1])
		d.Asks = append(d.Asks, DepthLevel{Price: p, Qty: q})
	}
	return d, nil
}

type Kline struct {
	OpenTime    int64
	Open        decimal.Decimal
	High        decimal.Decimal
	Low         decimal.Decimal
	Close       decimal.Decimal
	Volume      decimal.Decimal
	CloseTime   int64
	QuoteVolume decimal.Decimal
}

func (k *Kline) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if len(raw) < 8 {
		return fmt.Errorf("kline: expected >=8 fields, got %d", len(raw))
	}
	if err := json.Unmarshal(raw[0], &k.OpenTime); err != nil {
		return err
	}
	parse := func(i int) decimal.Decimal {
		var s string
		_ = json.Unmarshal(raw[i], &s)
		d, _ := decimal.NewFromString(s)
		return d
	}
	k.Open, k.High, k.Low, k.Close, k.Volume = parse(1), parse(2), parse(3), parse(4), parse(5)
	if err := json.Unmarshal(raw[6], &k.CloseTime); err != nil {
		return err
	}
	k.QuoteVolume = parse(7)
	return nil
}

func (c *Client) Klines(ctx context.Context, symbol, interval string, startMS, endMS int64, limit int) ([]Kline, error) {
	q := url.Values{
		"symbol":   {symbol},
		"interval": {interval},
		"limit":    {strconv.Itoa(limit)},
	}
	if startMS > 0 {
		q.Set("startTime", strconv.FormatInt(startMS, 10))
	}
	if endMS > 0 {
		q.Set("endTime", strconv.FormatInt(endMS, 10))
	}
	var out []Kline
	err := c.get(ctx, "/fapi/v1/klines", q, &out)
	return out, err
}

type PremiumIndex struct {
	Symbol          string          `json:"symbol"`
	MarkPrice       decimal.Decimal `json:"markPrice"`
	IndexPrice      decimal.Decimal `json:"indexPrice"`
	LastFundingRate decimal.Decimal `json:"lastFundingRate"`
	NextFundingTime int64           `json:"nextFundingTime"`
	Time            int64           `json:"time"`
}

func (c *Client) PremiumIndex(ctx context.Context, symbol string) (*PremiumIndex, error) {
	var out PremiumIndex
	err := c.get(ctx, "/fapi/v1/premiumIndex", url.Values{"symbol": {symbol}}, &out)
	return &out, err
}
