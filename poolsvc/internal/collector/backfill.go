package collector

import (
	"context" // остановка
	"errors"  // своя ошибка
	"log"     // сообщения
	"time"    // паузы

	"poolsvc/internal/market" // сделки
	"poolsvc/internal/parser" // разбор событий
	"poolsvc/internal/rpc"    // клиент RPC
)

const (
	// batchSize - сколько транзакций обработать до передачи пачки.
	batchSize = 100
	// retryDelay - пауза после ошибки RPC.
	retryDelay = 5 * time.Second
	// reserveEvery - как часто читать балансы vault-ов.
	reserveEvery = 5 * time.Minute
)

// errNotReady - провайдер ещё не отдаёт транзакцию.
var errNotReady = errors.New("транзакция ещё не доступна")

// batch - порция истории.
type batch struct {
	gen    int           // номер догрузки
	swaps  []market.Swap // найденные сделки
	covers int64         // время самой старой обработанной транзакции
}

// retry повторяет f до успеха; false, если догрузку отменили.
func retry(ctx context.Context, f func() error) bool {
	for {
		err := f()
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		log.Println("backfill:", err)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(retryDelay):
		}
	}
}

// has сообщает, записана ли уже транзакция.
func (c *Collector) has(sig string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.seen[sig]
}

// backfill идёт от новых транзакций к старым, пока не покроет BackfillHours.
func (c *Collector) backfill(ctx context.Context, gen int, out chan<- batch) {
	pool, _ := parser.DecodeAddress(c.cfg.Pool) // адрес уже проверен в RunLogs
	// Граница истории: target = сейчас - hours * 3600.
	target := time.Now().Unix() - int64(c.cfg.BackfillHours)*3600
	b := batch{gen: gen, covers: time.Now().Unix()}
	// send отдаёт накопленную пачку основному потоку.
	send := func() bool {
		select {
		case out <- b:
			b.swaps = nil
			return true
		case <-ctx.Done():
			return false
		}
	}
	before := "" // граница следующей страницы подписей
	count := 0   // обработано транзакций с прошлой передачи
	for {
		var page []rpc.SignatureInfo // подписи от новых к старым
		if !retry(ctx, func() (err error) {
			page, err = c.rpc.Signatures(ctx, c.cfg.Pool, before, "", rpc.PageLimit)
			return err
		}) {
			return
		}
		for _, info := range page {
			if info.BlockTime > 0 && info.BlockTime < target {
				b.covers = target
				send()
				log.Println("backfill: история загружена")
				return
			}
			if !info.Failed() && !c.has(info.Signature) {
				var tx *rpc.Transaction // загруженная транзакция
				if !retry(ctx, func() (err error) {
					tx, err = c.rpc.Transaction(ctx, info.Signature)
					if err == nil && (tx == nil || tx.Meta == nil) {
						err = errNotReady
					}
					return err
				}) {
					return
				}
				var swaps []market.Swap // сделки этой транзакции
				if truncated(tx.Meta.LogMessages) && c.canRepair() {
					swaps = c.fromBalances(info.Signature, tx)
				} else {
					swaps = parser.ParseOrca(tx.Meta.LogMessages, info.Signature, pool, c.cfg.BaseDecimals, c.cfg.QuoteDecimals)
				}
				for _, sw := range swaps {
					sw.Slot, sw.Time, sw.QuoteUSD = tx.Slot, tx.BlockTime, c.cfg.QuoteUSD
					b.swaps = append(b.swaps, sw)
				}
				count++
			}
			if info.BlockTime > 0 {
				b.covers = info.BlockTime
			}
			if count >= batchSize {
				count = 0
				if !send() {
					return
				}
				log.Println("backfill: история с", time.Unix(b.covers, 0).Format("02.01 15:04"))
			}
		}
		if len(page) < rpc.PageLimit { // история адреса закончилась
			send()
			return
		}
		before = page[len(page)-1].Signature
		if !send() {
			return
		}
	}
}

// addHistory записывает пачку истории и сдвигает границу полноты.
func (c *Collector) addHistory(b batch) error {
	var fresh []market.Swap // только новые сделки
	for _, sw := range b.swaps {
		if c.has(sw.Signature) {
			continue
		}
		if err := c.store.Append(sw); err != nil {
			return err
		}
		fresh = append(fresh, sw)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, sw := range fresh {
		c.seen[sw.Signature] = true
	}
	c.swaps = append(c.swaps, fresh...)
	c.arrival = append(c.arrival, fresh...)
	c.sortSwaps() // один раз на пачку
	c.coverFrom = b.covers
	return nil
}

// setCoverage задаёт границу непрерывного потока.
func (c *Collector) setCoverage(t int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.coverFrom = t
}

// pollReserves периодически читает балансы vault-ов (для ликвидности пула).
func (c *Collector) pollReserves(ctx context.Context) {
	ticker := time.NewTicker(reserveEvery)
	defer ticker.Stop()
	for {
		base, err1 := c.rpc.TokenAmount(ctx, c.cfg.BaseVault)
		quote, err2 := c.rpc.TokenAmount(ctx, c.cfg.QuoteVault)
		if err1 == nil && err2 == nil {
			c.mu.Lock()
			c.baseRes, c.quoteRes = base, quote
			c.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
