// Package parser превращает транзакцию в сделку по изменению балансов vault-ов.
package parser

import (
	"math"    // модуль и степень десяти
	"strconv" // разбор суммы

	"poolsvc/internal/market" // тип Swap
	"poolsvc/internal/rpc"    // тип Transaction
)

// balance возвращает баланс аккаунта idx в целых токенах (0, если записи нет).
func balance(list []rpc.TokenBalance, idx int) float64 {
	for _, b := range list {
		if b.AccountIndex == idx {
			raw, err := strconv.ParseFloat(b.UITokenAmount.Amount, 64)
			if err != nil {
				return 0
			}
			// tokens = raw / 10^decimals.
			return raw / math.Pow10(b.UITokenAmount.Decimals)
		}
	}
	return 0
}

// Parse возвращает сделку и true, если транзакция является свопом в пуле.
// Несколько свопов в одной транзакции объединяются по чистому изменению.
func Parse(sig string, tx *rpc.Transaction, baseVault, quoteVault string, quoteUSD float64) (market.Swap, bool) {
	var none market.Swap // пустой результат для "не сделка"
	if tx == nil || tx.Meta == nil || (len(tx.Meta.Err) > 0 && string(tx.Meta.Err) != "null") {
		return none, false
	}
	// Полный список ключей: статические, затем writable и readonly из lookup-таблиц.
	keys := append([]string(nil), tx.Transaction.Message.AccountKeys...)
	keys = append(keys, tx.Meta.LoadedAddresses.Writable...)
	keys = append(keys, tx.Meta.LoadedAddresses.Readonly...)
	base, quote := -1, -1 // индексы vault-ов в списке ключей
	for i, k := range keys {
		switch k {
		case baseVault:
			base = i
		case quoteVault:
			quote = i
		}
	}
	if base < 0 || quote < 0 {
		return none, false
	}
	// delta = баланс после - баланс до.
	db := balance(tx.Meta.PostTokenBalances, base) - balance(tx.Meta.PreTokenBalances, base)
	dq := balance(tx.Meta.PostTokenBalances, quote) - balance(tx.Meta.PreTokenBalances, quote)
	// У свопа знаки разные; одинаковые знаки - это ликвидность, ноль - не сделка.
	if db*dq >= 0 {
		return none, false
	}
	return market.Swap{Signature: sig, Slot: tx.Slot, Time: tx.BlockTime,
		BaseQty: math.Abs(db), QuoteQty: math.Abs(dq), QuoteUSD: quoteUSD,
		IsBuy: dq > 0, // quote пришёл в пул - купили base
	}, true
}
