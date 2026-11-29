package binance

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
	"sync"
	"sync/atomic"
	"time"

	"github.com/shopspring/decimal"
)

type TradeAPIError struct {
	HTTPStatus int
	Code       int
	Msg        string
}

func (e *TradeAPIError) Error() string {
	return fmt.Sprintf("binance http=%d code=%d msg=%s", e.HTTPStatus, e.Code, e.Msg)
}

type TradeClient struct {
	base     string
	key      string
	secret   string
	recv     int
	hc       *http.Client
	offsetMS atomic.Int64
	mu       sync.Mutex
}

func NewTradeClient(base, key, secret string, recvWindow int) *TradeClient {
	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 20,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &TradeClient{
		base: strings.TrimRight(base, "/"), key: key, secret: secret, recv: recvWindow,
		hc: &http.Client{Transport: tr, Timeout: 20 * time.Second},
	}
}

func (c *TradeClient) NowMS() int64 { return time.Now().UnixMilli() + c.offsetMS.Load() }

func (c *TradeClient) do(ctx context.Context, method, path string, params url.Values, signed bool, out any) error {
	if params == nil {
		params = url.Values{}
	} else {
		cp := url.Values{}
		for k, v := range params {
			cp[k] = append([]string(nil), v...)
		}
		params = cp
	}
	if signed {
		params.Set("timestamp", strconv.FormatInt(c.NowMS(), 10))
		if params.Get("recvWindow") == "" {
			params.Set("recvWindow", strconv.Itoa(c.recv))
		}
	}
	qs := params.Encode()
	urlStr := c.base + path
	if qs != "" {
		urlStr += "?" + qs
	}
	headers := map[string]string{"Accept": "application/json", "User-Agent": "ArbitrageScalp/0.1"}
	if signed {
		mac := hmac.New(sha256.New, []byte(c.secret))
		_, _ = mac.Write([]byte(qs))
		sig := hex.EncodeToString(mac.Sum(nil))
		if qs != "" {
			urlStr += "&"
		} else {
			urlStr += "?"
		}
		urlStr += "signature=" + sig
		headers["X-MBX-APIKEY"] = c.key
	}
	var body io.Reader
	if method == http.MethodPost || method == http.MethodDelete {
		body = strings.NewReader("")
	}
	req, err := http.NewRequestWithContext(ctx, method, urlStr, body)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		e := &TradeAPIError{HTTPStatus: resp.StatusCode}
		var x struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if json.Unmarshal(b, &x) == nil {
			e.Code, e.Msg = x.Code, x.Msg
		}
		return e
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func (c *TradeClient) SyncClock(ctx context.Context) (int64, error) {
	var offs []int64
	for i := 0; i < 5; i++ {
		before := time.Now().UnixMilli()
		var x struct {
			ServerTime int64 `json:"serverTime"`
		}
		if err := c.do(ctx, http.MethodGet, "/fapi/v1/time", nil, false, &x); err != nil {
			return 0, err
		}
		after := time.Now().UnixMilli()
		offs = append(offs, x.ServerTime-(before+after)/2)
		time.Sleep(80 * time.Millisecond)
	}
	for i := 0; i < len(offs); i++ {
		for j := i + 1; j < len(offs); j++ {
			if offs[j] < offs[i] {
				offs[i], offs[j] = offs[j], offs[i]
			}
		}
	}
	med := offs[len(offs)/2]
	c.offsetMS.Store(med)
	return med, nil
}

type TradeAsset struct {
	Asset            string `json:"asset"`
	WalletBalance    string `json:"walletBalance"`
	AvailableBalance string `json:"availableBalance"`
}

type TradePosition struct {
	Symbol        string `json:"symbol"`
	PositionAmt   string `json:"positionAmt"`
	EntryPrice    string `json:"entryPrice"`
	Leverage      string `json:"leverage"`
	UnrealizedPnL string `json:"unRealizedProfit"`
	PositionSide  string `json:"positionSide"`
}

type TradeAccount struct {
	CanTrade    bool            `json:"canTrade"`
	FeeTier     int             `json:"feeTier"`
	TotalWallet string          `json:"totalWalletBalance"`
	Available   string          `json:"availableBalance"`
	Assets      []TradeAsset    `json:"assets"`
	Positions   []TradePosition `json:"positions"`
}

func (a *TradeAccount) USDT() (wallet, available decimal.Decimal) {
	for _, x := range a.Assets {
		if x.Asset == "USDT" {
			w, _ := decimal.NewFromString(x.WalletBalance)
			v, _ := decimal.NewFromString(x.AvailableBalance)
			return w, v
		}
	}
	return decimal.Zero, decimal.Zero
}

func (c *TradeClient) Account(ctx context.Context) (*TradeAccount, error) {
	var a TradeAccount
	err := c.do(ctx, http.MethodGet, "/fapi/v2/account", nil, true, &a)
	return &a, err
}

func (c *TradeClient) SetLeverage(ctx context.Context, symbol string, leverage int) error {
	q := url.Values{"symbol": {symbol}, "leverage": {strconv.Itoa(leverage)}}
	return c.do(ctx, http.MethodPost, "/fapi/v1/leverage", q, true, nil)
}

type CommissionRate struct {
	Maker decimal.Decimal `json:"makerCommissionRate"`
	Taker decimal.Decimal `json:"takerCommissionRate"`
}

func (c *TradeClient) CommissionRate(ctx context.Context, symbol string) (*CommissionRate, error) {
	var r CommissionRate
	err := c.do(ctx, http.MethodGet, "/fapi/v1/commissionRate", url.Values{"symbol": {symbol}}, true, &r)
	return &r, err
}

type OrderRequest struct {
	Symbol           string
	Side             string
	Type             string
	TimeInForce      string
	Quantity         string
	Price            string
	NewClientOrderID string
	ReduceOnly       bool
}

func (r OrderRequest) values() url.Values {
	q := url.Values{
		"symbol":   {r.Symbol},
		"side":     {r.Side},
		"type":     {r.Type},
		"quantity": {r.Quantity},
	}
	if r.TimeInForce != "" {
		q.Set("timeInForce", r.TimeInForce)
	}
	if r.Price != "" {
		q.Set("price", r.Price)
	}
	if r.NewClientOrderID != "" {
		q.Set("newClientOrderId", r.NewClientOrderID)
	}
	if r.ReduceOnly {
		q.Set("reduceOnly", "true")
	}
	return q
}

type TradeOrder struct {
	Symbol        string `json:"symbol"`
	OrderID       int64  `json:"orderId"`
	ClientOrderID string `json:"clientOrderId"`
	Price         string `json:"price"`
	AvgPrice      string `json:"avgPrice"`
	OrigQty       string `json:"origQty"`
	ExecutedQty   string `json:"executedQty"`
	Status        string `json:"status"`
	Type          string `json:"type"`
	Side          string `json:"side"`
	UpdateTime    int64  `json:"updateTime"`
}

func (o *TradeOrder) Executed() decimal.Decimal {
	d, _ := decimal.NewFromString(o.ExecutedQty)
	return d
}

func (c *TradeClient) PlaceOrder(ctx context.Context, r OrderRequest) (*TradeOrder, error) {
	var o TradeOrder
	err := c.do(ctx, http.MethodPost, "/fapi/v1/order", r.values(), true, &o)
	return &o, err
}

func (c *TradeClient) CancelOrder(ctx context.Context, symbol string, orderID int64) (*TradeOrder, error) {
	q := url.Values{"symbol": {symbol}, "orderId": {strconv.FormatInt(orderID, 10)}}
	var o TradeOrder
	err := c.do(ctx, http.MethodDelete, "/fapi/v1/order", q, true, &o)
	return &o, err
}

func (c *TradeClient) GetOrder(ctx context.Context, symbol string, orderID int64) (*TradeOrder, error) {
	q := url.Values{"symbol": {symbol}, "orderId": {strconv.FormatInt(orderID, 10)}}
	var o TradeOrder
	err := c.do(ctx, http.MethodGet, "/fapi/v1/order", q, true, &o)
	return &o, err
}

func (c *TradeClient) OpenOrders(ctx context.Context, symbol string) ([]TradeOrder, error) {
	q := url.Values{}
	if symbol != "" {
		q.Set("symbol", symbol)
	}
	var out []TradeOrder
	err := c.do(ctx, http.MethodGet, "/fapi/v1/openOrders", q, true, &out)
	return out, err
}

type UserTrade struct {
	ID              int64           `json:"id"`
	OrderID         int64           `json:"orderId"`
	Symbol          string          `json:"symbol"`
	Price           decimal.Decimal `json:"price"`
	Qty             decimal.Decimal `json:"qty"`
	QuoteQty        decimal.Decimal `json:"quoteQty"`
	Commission      decimal.Decimal `json:"commission"`
	CommissionAsset string          `json:"commissionAsset"`
	Maker           bool            `json:"maker"`
	Time            int64           `json:"time"`
}

func (c *TradeClient) UserTrades(ctx context.Context, symbol string, orderID int64, limit int) ([]UserTrade, error) {
	q := url.Values{"symbol": {symbol}, "limit": {strconv.Itoa(limit)}}
	if orderID != 0 {
		q.Set("orderId", strconv.FormatInt(orderID, 10))
	}
	var out []UserTrade
	err := c.do(ctx, http.MethodGet, "/fapi/v1/userTrades", q, true, &out)
	return out, err
}

type PositionRisk struct {
	Symbol        string `json:"symbol"`
	PositionAmt   string `json:"positionAmt"`
	EntryPrice    string `json:"entryPrice"`
	MarkPrice     string `json:"markPrice"`
	Leverage      string `json:"leverage"`
	UnrealizedPnL string `json:"unRealizedProfit"`
	MarginType    string `json:"marginType"`
}

func (c *TradeClient) PositionRisk(ctx context.Context, symbol string) ([]PositionRisk, error) {
	q := url.Values{}
	if symbol != "" {
		q.Set("symbol", symbol)
	}
	var out []PositionRisk
	err := c.do(ctx, http.MethodGet, "/fapi/v2/positionRisk", q, true, &out)
	return out, err
}

func (c *TradeClient) BookTicker(ctx context.Context, symbol string) (*BookTicker, error) {
	var b BookTicker
	err := c.do(ctx, http.MethodGet, "/fapi/v1/ticker/bookTicker", url.Values{"symbol": {symbol}}, false, &b)
	return &b, err
}

func (c *TradeClient) ExchangeInfo(ctx context.Context, symbol string) (*ExchangeInfo, error) {
	var e ExchangeInfo
	err := c.do(ctx, http.MethodGet, "/fapi/v1/exchangeInfo", url.Values{"symbol": {symbol}}, false, &e)
	return &e, err
}
