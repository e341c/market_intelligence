package collector

import (
	"context"           // контекст
	"net/http"          // обработчик
	"net/http/httptest" // поддельный RPC
	"testing"           // тесты
	"time"              // ожидание

	"poolsvc/internal/config" // настройки
	"poolsvc/internal/rpc"    // клиент
	"poolsvc/internal/store"  // диск
)

// TestRepair: обрезанный лог из живого потока восстанавливается по балансам.
func TestRepair(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(fakeRPC))
	defer srv.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Pool: "Czfq3xZZDmsdGdUyrNLtRhGc47cXcZtLG4crryfu44zE", RPCHTTP: srv.URL,
		BaseVault: "BV", QuoteVault: "QV", QuoteUSD: 1}
	col, err := New(cfg, rpc.New(srv.URL, 1000), st, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	in := make(chan rpc.LogMsg, 1)
	in <- rpc.LogMsg{Signature: "sig1", Logs: []string{"Log truncated"}}
	if err := col.RunLogs(ctx, in); err != nil {
		t.Fatal(err)
	}
	p := col.Trades(0, 10)
	if len(p.Trades) != 1 || p.Trades[0].QuoteQty != 300 || !p.Trades[0].IsBuy || p.Trades[0].Time != 1700000000 {
		t.Fatalf("%+v", p.Trades)
	}
}
