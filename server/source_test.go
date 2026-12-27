package main

import (
	"context"           // контекст
	"encoding/json"     // ответ
	"net/http"          // обработчик
	"net/http/httptest" // поддельный poolsvc
	"testing"           // тесты
	"time"              // времена
)

// TestSource проверяет свечи из сделок: пропущенная минута заполняется.
func TestSource(t *testing.T) {
	base := time.Now().Unix()/60*60 - 600 // начало минуты 10 минут назад
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := srcPage{Epoch: 1, Next: 2, CoverageFrom: base, Trades: []srcSwap{}}
		if r.URL.Query().Get("after") == "0" {
			p.Trades = []srcSwap{ // приходят не по порядку
				{Sig: "b", Time: base + 130, BaseQty: 1, QuoteQty: 120, QuoteUSD: 1},
				{Sig: "dust", Time: base + 2, BaseQty: 0.000000011, QuoteQty: 0.000001, QuoteUSD: 1},
				{Sig: "a", Time: base + 1, BaseQty: 2, QuoteQty: 200, QuoteUSD: 1, IsBuy: true}}
		}
		json.NewEncoder(w).Encode(p)
	}))
	defer srv.Close()
	s := &source{url: srv.URL, http: srv.Client()}
	if err := s.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := s.candles(60, 10)
	if len(c) != 3 || c[0].C != 100 || c[1].V != 0 || c[1].C != 100 || c[2].C != 120 {
		t.Fatalf("%+v", c)
	}
	pd, ok := s.poolData(time.Now().Unix())
	if !ok || pd.Pool.Buys24h != 1 || pd.Pool.Sells24h != 2 || pd.Pool.Volume24h < 320 || c[0].H != 100 {
		t.Fatalf("%+v", pd.Pool)
	}
}
