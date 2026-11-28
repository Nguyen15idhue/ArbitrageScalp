package binance

import (
	"encoding/json"
	"testing"
)

const sampleBookTicker = `{"stream":"adausdt@bookTicker","data":{"e":"bookTicker","u":12267369495890,"s":"ADAUSDT","ps":"ADAUSDT","b":"0.14550","B":"332317","a":"0.14560","A":"551018","T":1795875933567,"E":1795875933568}}`

func TestParseCombinedBookTicker(t *testing.T) {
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
	if err := json.Unmarshal([]byte(sampleBookTicker), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Stream != "adausdt@bookTicker" {
		t.Fatalf("stream = %q", env.Stream)
	}
	if env.Data.Symbol != "ADAUSDT" || env.Data.Bid != "0.14550" || env.Data.Ask != "0.14560" {
		t.Fatalf("data = %+v", env.Data)
	}
	if env.Data.EventTime == 0 {
		t.Fatalf("event time = 0")
	}
}
