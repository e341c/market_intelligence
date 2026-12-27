package collector

import (
	"context"           // контекст
	"encoding/base64"   // событие в логах
	"encoding/binary"   // числа
	"encoding/json"     // ответы
	"net/http"          // обработчик
	"net/http/httptest" // поддельный RPC
	"testing"           // тесты
	"time"              // времена блоков

	"crypto/sha256" // дискриминатор

	"poolsvc/internal/config" // настройки
	"poolsvc/internal/parser" // программа и адрес
	"poolsvc/internal/rpc"    // клиент
	"poolsvc/internal/store"  // диск
)

// TestBackfill проверяет догрузку: одна сделка за последний час и одна слишком старая.
func TestBackfill(t *testing.T) {
	const poolAddr = "Czfq3xZZDmsdGdUyrNLtRhGc47cXcZtLG4crryfu44zE"
	pool, _ := parser.DecodeAddress(poolAddr)
	ev := make([]byte, 121) // событие Traded
	h := sha256.Sum256([]byte("event:Traded"))
	copy(ev, h[:8])
	copy(ev[8:], pool)
	binary.LittleEndian.PutUint64(ev[73:], 300_000_000)   // 300 USDC
	binary.LittleEndian.PutUint64(ev[81:], 2_000_000_000) // 2 SOL
	now := time.Now().Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"` // метод
		}
		json.NewDecoder(r.Body).Decode(&req)
		var result any
		if req.Method == "getSignaturesForAddress" {
			result = []any{map[string]any{"signature": "new", "blockTime": now - 60}, map[string]any{"signature": "old", "blockTime": now - 7200}}
		} else {
			result = map[string]any{"slot": 1, "blockTime": now - 60, "meta": map[string]any{"logMessages": []string{
				"Program " + parser.WhirlpoolProgram + " invoke [1]",
				"Program data: " + base64.StdEncoding.EncodeToString(ev)}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"result": result})
	}))
	defer srv.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Pool: poolAddr, BaseDecimals: 9, QuoteDecimals: 6, QuoteUSD: 1, BackfillHours: 1}
	col, err := New(cfg, rpc.New(srv.URL, 1000), st, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	in := make(chan rpc.LogMsg, 1)
	in <- rpc.LogMsg{Up: true}
	if err := col.RunLogs(ctx, in); err != nil {
		t.Fatal(err)
	}
	p := col.Trades(0, 10)
	if len(p.Trades) != 1 || p.Trades[0].QuoteQty != 300 || p.CoverageFrom > now-3500 || p.CoverageFrom == 0 {
		t.Fatalf("%+v", p)
	}
}
