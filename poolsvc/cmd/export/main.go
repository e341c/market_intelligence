// Команда export: replay сырого лога в CSV свечей любого таймфрейма.
package main

import (
	"encoding/csv" // формат вывода
	"flag"         // параметры
	"log"          // ошибки
	"os"           // stdout
	"strconv"      // числа в строки
	"time"         // таймфрейм

	"poolsvc/internal/market" // бары
	"poolsvc/internal/store"  // чтение лога
)

// f форматирует дробное число без потери точности.
func f(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// main читает лог и печатает CSV.
func main() {
	dir := flag.String("data", "data", "каталог данных")
	tf := flag.Duration("tf", time.Minute, "таймфрейм: 1m, 5m, 1h")
	fee := flag.Float64("fee", 0.0004, "комиссия пула долей")
	flag.Parse()
	market.PoolFee = *fee
	if *tf < time.Minute || *tf%time.Minute != 0 {
		log.Fatal("tf должен быть кратен минуте")
	}
	st, err := store.Open(*dir)
	if err != nil {
		log.Fatal(err)
	}
	swaps, err := st.Load()
	if err != nil {
		log.Fatal(err)
	}
	sec := int64(tf.Seconds()) // длина бара в секундах
	w := csv.NewWriter(os.Stdout)
	w.Write([]string{"t", "open", "high", "low", "close", "volume", "buy", "sell", "trade_count", "avg_trade_size", "max_trade_size"})
	for _, b := range market.Resample(market.Build(swaps), sec) {
		if b.T+sec > time.Now().Unix() {
			continue // незавершённый бар в обучение не берём
		}
		w.Write([]string{strconv.FormatInt(b.T, 10), f(b.Open), f(b.High), f(b.Low), f(b.Close), f(b.Volume),
			f(b.Buy), f(b.Sell), strconv.Itoa(b.TradeCount), f(b.AvgTradeSize), f(b.MaxTradeSize)})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		log.Fatal(err)
	}
}
