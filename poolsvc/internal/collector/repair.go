package collector

import (
	"context" // остановка
	"log"     // сообщения

	"poolsvc/internal/market" // сделка
	"poolsvc/internal/parser" // разбор по балансам
	"poolsvc/internal/rpc"    // транзакция
)

// repairQueue - сколько обрезанных транзакций могут ждать загрузки.
const repairQueue = 1000

// truncated сообщает, обрезал ли узел логи транзакции.
func truncated(logs []string) bool {
	for _, l := range logs {
		if l == "Log truncated" {
			return true
		}
	}
	return false
}

// canRepair - есть ли всё нужное для getTransaction и разбора по vault-ам.
func (c *Collector) canRepair() bool {
	return c.rpc != nil && c.cfg.RPCHTTP != "" && c.cfg.BaseVault != "" && c.cfg.QuoteVault != ""
}

// fromBalances считает сделку по изменению балансов vault-ов (не зависит от логов).
func (c *Collector) fromBalances(sig string, tx *rpc.Transaction) []market.Swap {
	if sw, ok := parser.Parse(sig, tx, c.cfg.BaseVault, c.cfg.QuoteVault, c.cfg.QuoteUSD); ok {
		return []market.Swap{sw}
	}
	return nil
}

// repair загружает обрезанные транзакции, не задерживая живой поток.
func (c *Collector) repair(ctx context.Context, in <-chan string, out chan<- market.Swap) {
	for {
		var sig string // подпись очередной транзакции
		select {
		case <-ctx.Done():
			return
		case sig = <-in:
		}
		var tx *rpc.Transaction // загруженная транзакция
		if !retry(ctx, func() (err error) {
			tx, err = c.rpc.Transaction(ctx, sig)
			if err == nil && (tx == nil || tx.Meta == nil) {
				err = errNotReady
			}
			return err
		}) {
			return
		}
		for _, sw := range c.fromBalances(sig, tx) {
			log.Println("обрезанная сделка восстановлена:", sig)
			select {
			case out <- sw:
			case <-ctx.Done():
				return
			}
		}
	}
}
