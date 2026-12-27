package collector

import (
	"context"           // контекст вызовов
	"encoding/json"     // ответы поддельного RPC
	"net/http"          // обработчик
	"net/http/httptest" // тестовый сервер
	"testing"           // тесты

	"poolsvc/internal/config" // настройки
	"poolsvc/internal/rpc"    // клиент
	"poolsvc/internal/store"  // диск
)

// fakeRPC имитирует пул с одной покупкой: 2 base за 300 quote.
func fakeRPC(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string `json:"method"` // имя метода
		Params []any  `json:"params"` // параметры
	}
	json.NewDecoder(r.Body).Decode(&req)
	result := `[]` // по умолчанию новых подписей нет
	switch req.Method {
	case "getSignaturesForAddress":
		if req.Params[1].(map[string]any)["until"] == nil {
			result = `[{"signature":"sig1","err":null}]`
		}
	case "getTransaction":
		result = `{"slot":10,"blockTime":1700000000,"transaction":{"message":{"accountKeys":["BV"]}},
		"meta":{"err":null,"loadedAddresses":{"writable":["QV"],"readonly":[]},
		"preTokenBalances":[{"accountIndex":0,"uiTokenAmount":{"amount":"1000","decimals":2}},{"accountIndex":1,"uiTokenAmount":{"amount":"100000","decimals":2}}],
		"postTokenBalances":[{"accountIndex":0,"uiTokenAmount":{"amount":"800","decimals":2}},{"accountIndex":1,"uiTokenAmount":{"amount":"130000","decimals":2}}]}}`
	}
	w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + result + `}`))
}

// TestSync проверяет путь RPC -> parser -> лог -> бар и отсутствие дублей после перезапуска.
func TestSync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(fakeRPC))
	defer srv.Close()
	cfg := config.Config{Pool: "P", BaseVault: "BV", QuoteVault: "QV", QuoteUSD: 1, BackfillLimit: 10}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var events []string // типы разосланных событий
	for run := 0; run < 2; run++ {
		col, err := New(cfg, rpc.New(srv.URL, 1000), st, func(e Event) { events = append(events, e.Type) })
		if err != nil {
			t.Fatal(err)
		}
		if err := col.Sync(context.Background()); err != nil {
			t.Fatal(err)
		}
		bars := col.History(60, 0, 1<<62)
		// Ожидаем: цена 300 / 2 = 150, одна покупка на 300.
		if len(bars) != 1 || bars[0].Close != 150 || bars[0].Buy != 300 || bars[0].TradeCount != 1 {
			t.Fatalf("бары: %+v", bars)
		}
	}
	if len(events) != 3 || events[2] != "bar_closed" {
		t.Fatalf("события: %v", events)
	}
}
