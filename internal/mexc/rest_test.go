package mexc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func testClient(url string) *Client {
	return &Client{base: url, hc: &http.Client{}}
}

func TestDoHTTP200WithErrorCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":30005,"msg":"Oversold"}`))
	}))
	defer srv.Close()

	var out map[string]any
	err := testClient(srv.URL).do(context.Background(), http.MethodGet, "/x", nil, false, &out)
	if err == nil {
		t.Fatal("expected APIError")
	}
	ae, ok := err.(*APIError)
	if !ok || ae.Code != 30005 || ae.Msg != "Oversold" {
		t.Fatalf("unexpected error: %#v", err)
	}
}

func TestDoUnwrapsData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"makerCommission":0,"takerCommission":0.0005}}`))
	}))
	defer srv.Close()

	var out struct {
		MakerCommission float64 `json:"makerCommission"`
		TakerCommission float64 `json:"takerCommission"`
	}
	if err := testClient(srv.URL).do(context.Background(), http.MethodGet, "/x", nil, false, &out); err != nil {
		t.Fatalf("do: %v", err)
	}
	if out.TakerCommission != 0.0005 {
		t.Fatalf("taker = %v", out.TakerCommission)
	}
}

func TestDoHTTP400(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":700007,"msg":"no permission"}`))
	}))
	defer srv.Close()

	err := testClient(srv.URL).do(context.Background(), http.MethodPost, "/x", nil, false, nil)
	ae, ok := err.(*APIError)
	if !ok || ae.HTTPStatus != 400 || ae.Code != 700007 {
		t.Fatalf("unexpected: %#v", err)
	}
}
