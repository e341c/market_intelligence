// Клиент poolsvc: сделки из своего сборщика -> liveHub для ленты в браузере.
package main

import (
	"context"       // остановка
	"encoding/json" // разбор сообщений
	"log"           // сообщения о соединении
	"strings"       // отрезаем суффикс #n у подписи
	"time"          // таймауты и паузы

	"github.com/gorilla/websocket" // WebSocket-клиент
)

const (
	// poolsvcReadTimeout - после такой тишины соединение считается мёртвым.
	poolsvcReadTimeout = 60 * time.Second
	// poolsvcRetryDelay - пауза перед переподключением.
	poolsvcRetryDelay = 3 * time.Second
)

// poolsvcEvent - сообщение poolsvc; нас интересует только type == "swap".
type poolsvcEvent struct {
	Type string          `json:"type"` // swap, bar_update, bar_closed
	Data json.RawMessage `json:"data"` // содержимое зависит от типа
}

// poolsvcSwap - сделка в формате poolsvc.
type poolsvcSwap struct {
	Sig      string  `json:"sig"`       // подпись транзакции
	Slot     int64   `json:"slot"`      // слот
	Time     int64   `json:"time"`      // unix-время, секунды
	BaseQty  float64 `json:"base_qty"`  // объём базового токена (SOL)
	QuoteQty float64 `json:"quote_qty"` // объём котируемого токена (USDC)
	QuoteUSD float64 `json:"quote_usd"` // цена котируемого токена в USD
	IsBuy    bool    `json:"is_buy"`    // покупка базового токена
}

// toLive переводит сделку poolsvc в формат браузера. Кошелёк poolsvc не отдаёт.
func (s poolsvcSwap) toLive(pool string) liveTrade {
	kind := "sell" // направление относительно базового токена
	if s.IsBuy {
		kind = "buy"
	}
	usd := s.QuoteQty * s.QuoteUSD // объём в USD = quote_qty * quote_usd
	price := 0.0                   // цена базового токена
	if s.BaseQty > 0 {
		price = usd / s.BaseQty // price_usd = usd / base_qty
	}
	hash, _, _ := strings.Cut(s.Sig, "#") // "#1" помечает второй своп той же транзакции
	return liveTrade{
		Pool: pool, Kind: kind, USD: usd, PriceUSD: price,
		BaseAmount: s.BaseQty, QuoteAmount: s.QuoteQty,
		Hash: hash, Block: s.Slot,
		TimeMs: s.Time * 1000, // секунды -> миллисекунды
	}
}

// runPoolsvcStream держит соединение с poolsvc до отмены ctx.
// pool - адрес пула, который собирает poolsvc.
func runPoolsvcStream(ctx context.Context, url, pool string, out *liveHub) {
	for ctx.Err() == nil {
		err := poolsvcOnce(ctx, url, pool, out)
		out.setUpstream(false) // сообщаем браузерам, что поток пропал
		if ctx.Err() != nil {
			return
		}
		log.Printf("poolsvc ws: %v; переподключение через %s", err, poolsvcRetryDelay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(poolsvcRetryDelay):
		}
	}
}

// poolsvcOnce обслуживает одно соединение до первой ошибки.
func poolsvcOnce(ctx context.Context, url, pool string, out *liveHub) error {
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, url, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	// stop закрывает соединение при отмене ctx, чтобы прервать чтение.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	out.setUpstream(true)
	for {
		if err := conn.SetReadDeadline(time.Now().Add(poolsvcReadTimeout)); err != nil {
			return err
		}
		var ev poolsvcEvent // очередное сообщение
		if err := conn.ReadJSON(&ev); err != nil {
			return err
		}
		if ev.Type != "swap" {
			continue
		}
		var s poolsvcSwap // сделка из сообщения
		if err := json.Unmarshal(ev.Data, &s); err != nil {
			log.Printf("poolsvc ws: плохое сообщение: %v", err)
			continue
		}
		out.publish(s.toLive(pool))
	}
}
