package collector

import (
	"context" // остановка
	"errors"  // ошибка настроек
	"log"     // сообщения
	"time"    // таймер закрытия баров

	"poolsvc/internal/market" // сделки
	"poolsvc/internal/parser" // разбор событий
	"poolsvc/internal/rpc"    // уведомления
)

// RunLogs собирает сделки прямо из логов, без HTTP-запросов.
func (c *Collector) RunLogs(ctx context.Context, in <-chan rpc.LogMsg) error {
	pool, ok := parser.DecodeAddress(c.cfg.Pool)
	if !ok {
		return errors.New("неверный адрес пула")
	}
	ticker := time.NewTicker(time.Second) // раз в секунду проверяем, не пора ли закрыть бар
	defer ticker.Stop()
	batches := make(chan batch)             // догруженная история
	cancel := context.CancelFunc(func() {}) // останавливает текущую догрузку
	defer func() { cancel() }()
	gen := 0                                 // номер догрузки: устаревшие пачки отбрасываются
	broken := make(chan string, repairQueue) // обрезанные транзакции
	repaired := make(chan market.Swap)       // восстановленные сделки
	if c.canRepair() {
		go c.repair(ctx, broken, repaired)
	}
	if c.cfg.BackfillHours > 0 && c.cfg.BaseVault != "" && c.cfg.QuoteVault != "" {
		go c.pollReserves(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			c.closeBars(time.Now().Unix())
		case sw := <-repaired:
			if !c.seen[sw.Signature] {
				if err := c.add(sw); err != nil {
					return err
				}
			}
		case b := <-batches:
			if b.gen == gen {
				if err := c.addHistory(b); err != nil {
					return err
				}
			}
		case m := <-in:
			switch {
			case m.Up, m.Down:
				cancel()
				gen++
				c.setCoverage(0)
				if !m.Up {
					continue
				}
				if c.cfg.BackfillHours <= 0 || c.rpc == nil {
					c.setCoverage(time.Now().Unix()) // без догрузки полнота только с этого момента
					continue
				}
				cancel = c.startBackfill(ctx, gen, batches)
			default:
				if err := c.handleLog(m, pool, broken); err != nil {
					return err
				}
			}
		}
	}
}

// handleLog разбирает одно уведомление и сохраняет найденные сделки.
func (c *Collector) handleLog(m rpc.LogMsg, pool []byte, broken chan<- string) error {
	c.mu.Lock()
	c.lastSync = time.Now() // поток жив
	c.mu.Unlock()
	if m.Failed() {
		return nil
	}
	if truncated(m.Logs) {
		if c.canRepair() {
			select {
			case broken <- m.Signature: // сделку посчитаем по балансам
				return nil
			default: // очередь полна: берём то, что осталось в логах
			}
		}
		log.Println("логи обрезаны, возможна потеря сделки:", m.Signature)
	}
	for _, sw := range parser.ParseOrca(m.Logs, m.Signature, pool, c.cfg.BaseDecimals, c.cfg.QuoteDecimals) {
		if c.seen[sw.Signature] {
			continue
		}
		sw.Slot, sw.Time, sw.QuoteUSD = m.Slot, m.Received, c.cfg.QuoteUSD
		if err := c.add(sw); err != nil {
			return err
		}
	}
	return nil
}

// startBackfill запускает догрузку и возвращает функцию её отмены.
func (c *Collector) startBackfill(ctx context.Context, gen int, out chan<- batch) context.CancelFunc {
	bctx, cancel := context.WithCancel(ctx)
	go c.backfill(bctx, gen, out)
	return cancel
}
