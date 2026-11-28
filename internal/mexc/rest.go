package mexc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shopspring/decimal"
)

type APIError struct {
	HTTPStatus int
	Code       int
	Msg        string
	Body       string
}

func (e *APIError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("mexc http=%d code=%d msg=%s", e.HTTPStatus, e.Code, e.Msg)
	}
	return fmt.Sprintf("mexc http=%d body=%s", e.HTTPStatus, e.Body)
}

type Client struct {
	base       string
	key        string
	secret     string
	recvWindow int
	hc         *http.Client
	offsetMS   atomic.Int64
}

func NewClient(base, key, secret string, recvWindow int) *Client {
	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 20,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &Client{
		base:       strings.TrimRight(base, "/"),
		key:        key,
		secret:     secret,
		recvWindow: recvWindow,
		hc:         &http.Client{Transport: tr, Timeout: 20 * time.Second},
	}
}

func (c *Client) NowMS() int64 { return time.Now().UnixMilli() + c.offsetMS.Load() }

func (c *Client) do(ctx context.Context, method, path string, params url.Values, signed bool, out any) error {
	if params == nil {
		params = url.Values{}
	} else {
		cp := url.Values{}
		for k, v := range params {
			cp[k] = append([]string(nil), v...)
		}
		params = cp
	}

	qs := params.Encode()
	if signed {
		params.Set("timestamp", strconv.FormatInt(c.NowMS(), 10))
		if params.Get("recvWindow") == "" {
			params.Set("recvWindow", strconv.Itoa(c.recvWindow))
		}
		qs = params.Encode()
		mac := hmac.New(sha256.New, []byte(c.secret))
		_, _ = mac.Write([]byte(qs))
		qs += "&signature=" + hex.EncodeToString(mac.Sum(nil))
	}

	reqURL := c.base + path
	if qs != "" {
		reqURL += "?" + qs
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ArbitrageScalp/0.1")
	if signed {
		req.Header.Set("X-MEXC-APIKEY", c.key)
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		apiErr := &APIError{HTTPStatus: resp.StatusCode, Body: string(body)}
		var e struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if json.Unmarshal(body, &e) == nil {
			apiErr.Code, apiErr.Msg = e.Code, e.Msg
		}
		return apiErr
	}
	if len(body) == 0 {
		return nil
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		if out != nil {
			return json.Unmarshal(body, out)
		}
		return nil
	}
	if codeRaw, ok := raw["code"]; ok {
		var code int
		if json.Unmarshal(codeRaw, &code) == nil && code != 0 && code != 200 {
			var msg string
			_ = json.Unmarshal(raw["msg"], &msg)
			return &APIError{HTTPStatus: resp.StatusCode, Code: code, Msg: msg, Body: string(body)}
		}
	}
	if out == nil {
		return nil
	}
	if dataRaw, ok := raw["data"]; ok {
		return json.Unmarshal(dataRaw, out)
	}
	return json.Unmarshal(body, out)
}

// SyncClock samples /time and stores a median offset (server - local).
func (c *Client) SyncClock(ctx context.Context) (int64, error) {
	offsets := make([]int64, 0, 5)
	for i := 0; i < 5; i++ {
		before := time.Now().UnixMilli()
		var resp struct {
			ServerTime int64 `json:"serverTime"`
		}
		if err := c.do(ctx, http.MethodGet, "/api/v3/time", nil, false, &resp); err != nil {
			return 0, err
		}
		after := time.Now().UnixMilli()
		offsets = append(offsets, resp.ServerTime-(before+after)/2)
		time.Sleep(100 * time.Millisecond)
	}
	for i := 0; i < len(offsets); i++ {
		for j := i + 1; j < len(offsets); j++ {
			if offsets[j] < offsets[i] {
				offsets[i], offsets[j] = offsets[j], offsets[i]
			}
		}
	}
	med := offsets[len(offsets)/2]
	c.offsetMS.Store(med)
	return med, nil
}

func (c *Client) ServerTime(ctx context.Context) (int64, error) {
	var resp struct {
		ServerTime int64 `json:"serverTime"`
	}
	err := c.do(ctx, http.MethodGet, "/api/v3/time", nil, false, &resp)
	return resp.ServerTime, err
}

type Balance struct {
	Asset     string `json:"asset"`
	Free      string `json:"free"`
	Locked    string `json:"locked"`
	Available string `json:"available"`
}

type Account struct {
	CanTrade    bool      `json:"canTrade"`
	CanWithdraw bool      `json:"canWithdraw"`
	CanDeposit  bool      `json:"canDeposit"`
	AccountType string    `json:"accountType"`
	Balances    []Balance `json:"balances"`
	Permissions []string  `json:"permissions"`
}

func (a *Account) Free(asset string) decimal.Decimal {
	for _, b := range a.Balances {
		if b.Asset == asset {
			d, _ := decimal.NewFromString(b.Free)
			return d
		}
	}
	return decimal.Zero
}

func (c *Client) Account(ctx context.Context) (*Account, error) {
	var a Account
	err := c.do(ctx, http.MethodGet, "/api/v3/account", nil, true, &a)
	return &a, err
}

type TradeFee struct {
	MakerCommission decimal.Decimal `json:"makerCommission"`
	TakerCommission decimal.Decimal `json:"takerCommission"`
}

func (c *Client) TradeFee(ctx context.Context, symbol string) (*TradeFee, error) {
	q := url.Values{"symbol": {symbol}}
	var f TradeFee
	err := c.do(ctx, http.MethodGet, "/api/v3/tradeFee", q, true, &f)
	return &f, err
}

type APIKeyInfo struct {
	Note              string `json:"note"`
	APIKey            string `json:"apikey"`
	Status            string `json:"status"`
	Permissions       string `json:"permissions"`
	IPWhiteList       string `json:"ipWhiteList"`
	CreateTime        string `json:"createTime"`
	RemainingValidity int    `json:"remainingValidity"`
}

func (c *Client) APIKeyInfo(ctx context.Context, accessKey string) (*APIKeyInfo, error) {
	q := url.Values{"accessKey": {accessKey}}
	var info APIKeyInfo
	err := c.do(ctx, http.MethodGet, "/api/v3/apiKeyInfo", q, true, &info)
	return &info, err
}

type SymbolInfo struct {
	Symbol               string   `json:"symbol"`
	Status               string   `json:"status"`
	BaseAsset            string   `json:"baseAsset"`
	QuoteAsset           string   `json:"quoteAsset"`
	BaseAssetPrecision   int      `json:"baseAssetPrecision"`
	QuotePrecision       int      `json:"quotePrecision"`
	QuoteAssetPrecision  int      `json:"quoteAssetPrecision"`
	BaseSizePrecision    string   `json:"baseSizePrecision"`
	QuoteAmountPrecision string   `json:"quoteAmountPrecision"`
	MaxQuoteAmount       string   `json:"maxQuoteAmount"`
	MakerCommission      string   `json:"makerCommission"`
	TakerCommission      string   `json:"takerCommission"`
	OrderTypes           []string `json:"orderTypes"`
	IsSpotTradingAllowed bool     `json:"isSpotTradingAllowed"`
}

type ExchangeInfo struct {
	Symbols []SymbolInfo `json:"symbols"`
}

func (c *Client) ExchangeInfo(ctx context.Context, symbol string) (*ExchangeInfo, error) {
	q := url.Values{}
	if symbol != "" {
		q.Set("symbol", symbol)
	}
	var info ExchangeInfo
	err := c.do(ctx, http.MethodGet, "/api/v3/exchangeInfo", q, false, &info)
	return &info, err
}

type BookTicker struct {
	Symbol   string          `json:"symbol"`
	BidPrice decimal.Decimal `json:"bidPrice"`
	BidQty   decimal.Decimal `json:"bidQty"`
	AskPrice decimal.Decimal `json:"askPrice"`
	AskQty   decimal.Decimal `json:"askQty"`
}

func (c *Client) BookTicker(ctx context.Context, symbol string) (*BookTicker, error) {
	var b BookTicker
	err := c.do(ctx, http.MethodGet, "/api/v3/ticker/bookTicker", url.Values{"symbol": {symbol}}, false, &b)
	return &b, err
}

type Ticker24h struct {
	Symbol      string          `json:"symbol"`
	BidPrice    decimal.Decimal `json:"bidPrice"`
	BidQty      decimal.Decimal `json:"bidQty"`
	AskPrice    decimal.Decimal `json:"askPrice"`
	AskQty      decimal.Decimal `json:"askQty"`
	QuoteVolume decimal.Decimal `json:"quoteVolume"`
	Volume      decimal.Decimal `json:"volume"`
}

func (c *Client) AllTickers(ctx context.Context) ([]Ticker24h, error) {
	var out []Ticker24h
	err := c.do(ctx, http.MethodGet, "/api/v3/ticker/24hr", nil, false, &out)
	return out, err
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
	q := url.Values{"symbol": {symbol}, "limit": {strconv.Itoa(limit)}}
	var raw struct {
		Bids [][2]string `json:"bids"`
		Asks [][2]string `json:"asks"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v3/depth", q, false, &raw); err != nil {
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
	err := c.do(ctx, http.MethodGet, "/api/v3/klines", q, false, &out)
	return out, err
}

type OrderRequest struct {
	Symbol           string
	Side             string
	Type             string
	Quantity         string
	Price            string
	NewClientOrderID string
}

func (r OrderRequest) values() url.Values {
	q := url.Values{
		"symbol":   {r.Symbol},
		"side":     {r.Side},
		"type":     {r.Type},
		"quantity": {r.Quantity},
	}
	if r.Price != "" {
		q.Set("price", r.Price)
	}
	if r.NewClientOrderID != "" {
		q.Set("newClientOrderId", r.NewClientOrderID)
	}
	return q
}

type Order struct {
	Symbol              string `json:"symbol"`
	OrderID             string `json:"orderId"`
	OrderListID         int64  `json:"orderListId"`
	ClientOrderID       string `json:"clientOrderId"`
	Price               string `json:"price"`
	OrigQty             string `json:"origQty"`
	ExecutedQty         string `json:"executedQty"`
	CummulativeQuoteQty string `json:"cummulativeQuoteQty"`
	CumulativeQuoteQty  string `json:"cumulativeQuoteQty"`
	Status              string `json:"status"`
	Type                string `json:"type"`
	Side                string `json:"side"`
	TransactTime        int64  `json:"transactTime"`
}

func (o *Order) AvgPrice() decimal.Decimal {
	q, _ := decimal.NewFromString(firstNonEmpty(o.CummulativeQuoteQty, o.CumulativeQuoteQty))
	x, _ := decimal.NewFromString(o.ExecutedQty)
	if x.IsZero() {
		return decimal.Zero
	}
	return q.Div(x)
}

func (o *Order) Executed() decimal.Decimal {
	d, _ := decimal.NewFromString(o.ExecutedQty)
	return d
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (c *Client) OrderTest(ctx context.Context, req OrderRequest) error {
	return c.do(ctx, http.MethodPost, "/api/v3/order/test", req.values(), true, nil)
}

func (c *Client) PlaceOrder(ctx context.Context, req OrderRequest) (*Order, error) {
	var o Order
	err := c.do(ctx, http.MethodPost, "/api/v3/order", req.values(), true, &o)
	return &o, err
}

func (c *Client) CancelOrder(ctx context.Context, symbol, orderID, clientOrderID string) (*Order, error) {
	q := url.Values{"symbol": {symbol}}
	if orderID != "" {
		q.Set("orderId", orderID)
	}
	if clientOrderID != "" {
		q.Set("origClientOrderId", clientOrderID)
	}
	var o Order
	err := c.do(ctx, http.MethodDelete, "/api/v3/order", q, true, &o)
	return &o, err
}

func (c *Client) GetOrder(ctx context.Context, symbol, orderID, clientOrderID string) (*Order, error) {
	q := url.Values{"symbol": {symbol}}
	if orderID != "" {
		q.Set("orderId", orderID)
	}
	if clientOrderID != "" {
		q.Set("origClientOrderId", clientOrderID)
	}
	var o Order
	err := c.do(ctx, http.MethodGet, "/api/v3/order", q, true, &o)
	return &o, err
}

func (c *Client) OpenOrders(ctx context.Context, symbol string) ([]Order, error) {
	q := url.Values{}
	if symbol != "" {
		q.Set("symbol", symbol)
	}
	var out []Order
	err := c.do(ctx, http.MethodGet, "/api/v3/openOrders", q, true, &out)
	return out, err
}

type MyTrade struct {
	ID              string          `json:"id"`
	OrderID         string          `json:"orderId"`
	Price           decimal.Decimal `json:"price"`
	Qty             decimal.Decimal `json:"qty"`
	QuoteQty        decimal.Decimal `json:"quoteQty"`
	Commission      decimal.Decimal `json:"commission"`
	CommissionAsset string          `json:"commissionAsset"`
	Time            int64           `json:"time"`
	IsMaker         bool            `json:"isMaker"`
}

func (c *Client) MyTrades(ctx context.Context, symbol, orderID string, limit int) ([]MyTrade, error) {
	q := url.Values{"symbol": {symbol}, "limit": {strconv.Itoa(limit)}}
	if orderID != "" {
		q.Set("orderId", orderID)
	}
	var out []MyTrade
	err := c.do(ctx, http.MethodGet, "/api/v3/myTrades", q, true, &out)
	return out, err
}

func (c *Client) PremiumIndex(ctx context.Context, symbol string) (map[string]any, error) {
	q := url.Values{"symbol": {symbol}}
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/v3/ticker/price", q, false, &out)
	return out, err
}
