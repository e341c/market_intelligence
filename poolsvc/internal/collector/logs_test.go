package collector

import (
	"context"           // остановка
	"crypto/sha256"     // дискриминатор
	"encoding/base64"   // данные события
	"encoding/binary"   // числа
	"net/http"          // обработчик
	"net/http/httptest" // тестовый сервер
	"strings"           // ws-адрес
	"testing"           // тесты
	"time"              // ожидание

	"github.com/gorilla/websocket" // поддельный WS

	"poolsvc/internal/config" // настройки
	"poolsvc/internal/parser" // адреса и программа
	"poolsvc/internal/rpc"    // подписка
	"poolsvc/internal/store"  // диск
)

// TestLogs проверяет путь WS -> событие Traded -> лог: покупка 2 SOL за 300 USDC.
func TestLogs(t *testing.T) {
	const poolAddr = "Czfq3xZZDmsdGdUyrNLtRhGc47cXcZtLG4crryfu44zE"
	pool, ok := parser.DecodeAddress(poolAddr)
	if !ok {
		t.Fatal("адрес")
	}
	ev := make([]byte, 121) // событие Traded
	h := sha256.Sum256([]byte("event:Traded"))
	copy(ev, h[:8])
	copy(ev[8:], pool)
	binary.LittleEndian.PutUint64(ev[73:], 300_000_000)   // вход: 300 USDC
	binary.LittleEndian.PutUint64(ev[81:], 2_000_000_000) // выход: 2 SOL
	data := "Program data: " + base64.StdEncoding.EncodeToString(ev)
	logs := []string{"Program " + parser.WhirlpoolProgram + " invoke [1]", data,
		"Program " + parser.WhirlpoolProgram + " success", data} // вторая копия вне программы игнорируется

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.ReadMessage() // запрос подписки
		conn.WriteJSON(map[string]any{"params": map[string]any{"result": map[string]any{
			"context": map[string]any{"slot": 7},
			"value":   map[string]any{"signature": "s", "err": nil, "logs": logs}}}})
		conn.ReadMessage() // ждём закрытия клиентом
	}))
	defer srv.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Pool: poolAddr, BaseDecimals: 9, QuoteDecimals: 6, QuoteUSD: 1}
	col, err := New(cfg, nil, st, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	in := make(chan rpc.LogMsg, 1)
	go rpc.SubscribeLogs(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), poolAddr, in)
	if err := col.RunLogs(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err := st.Load()
	if err != nil || len(got) != 1 || got[0].BaseQty != 2 || got[0].QuoteQty != 300 || !got[0].IsBuy {
		t.Fatalf("сделки: %+v %v", got, err)
	}
}
