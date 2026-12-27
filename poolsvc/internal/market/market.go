// Package market содержит сделку, минутный бар и пересчёт таймфреймов.
package market

import (
	"math" // максимум и минимум
	"sort" // сортировка сделок и баров
)

// Minute - длина базового бара в секундах.
const Minute = 60

// MinPriceUSD - сделки меньше этой суммы не участвуют в свечах:
// из-за округления сырых сумм их цена может отличаться на десятки процентов.
const MinPriceUSD = 0.01

// PoolFee - комиссия пула долей (0.0004 = 0.04%); задаётся при запуске.
var PoolFee float64

// Swap - одна сделка пула.
type Swap struct {
	Signature string  `json:"sig"`       // подпись транзакции
	Slot      uint64  `json:"slot"`      // слот
	Time      int64   `json:"time"`      // unix-время блока
	BaseQty   float64 `json:"base_qty"`  // объём базового токена > 0
	QuoteQty  float64 `json:"quote_qty"` // объём котируемого токена > 0
	QuoteUSD  float64 `json:"quote_usd"` // цена котируемого токена в USD
	IsBuy     bool    `json:"is_buy"`    // покупка базового токена
}

// SizeUSD - размер сделки в USD: size = quote_qty * quote_usd.
func (s Swap) SizeUSD() float64 { return s.QuoteQty * s.QuoteUSD }

// Price - цена без комиссии, чтобы покупки и продажи были на одном уровне.
// exec = size_usd / base_qty; покупка: exec * (1 - fee), продажа: exec / (1 - fee).
func (s Swap) Price() float64 {
	exec := s.SizeUSD() / s.BaseQty // цена исполнения
	if s.IsBuy {
		return exec * (1 - PoolFee)
	}
	return exec / (1 - PoolFee)
}

// Bar - свеча вместе с потоком ордеров.
type Bar struct {
	T            int64   `json:"t"`              // unix-время начала бара
	Open         float64 `json:"open"`           // цена первой сделки
	High         float64 `json:"high"`           // максимальная цена
	Low          float64 `json:"low"`            // минимальная цена
	Close        float64 `json:"close"`          // цена последней сделки
	Volume       float64 `json:"volume"`         // объём в базовом токене
	Buy          float64 `json:"buy"`            // покупки, USD
	Sell         float64 `json:"sell"`           // продажи, USD
	TradeCount   int     `json:"trade_count"`    // число сделок
	AvgTradeSize float64 `json:"avg_trade_size"` // средний размер, USD
	MaxTradeSize float64 `json:"max_trade_size"` // крупнейшая сделка, USD
}

// merge приклеивает к бару более поздний бар n.
func (b *Bar) merge(n Bar) {
	b.High = math.Max(b.High, n.High) // high = максимум из двух
	b.Low = math.Min(b.Low, n.Low)    // low = минимум из двух
	b.Close = n.Close                 // close берётся из более позднего
	b.Volume += n.Volume              // объёмы складываются
	b.Buy += n.Buy                    // покупки складываются
	b.Sell += n.Sell                  // продажи складываются
	b.TradeCount += n.TradeCount      // счётчики складываются
	b.MaxTradeSize = math.Max(b.MaxTradeSize, n.MaxTradeSize)
	if b.TradeCount > 0 {
		// Средний размер: (buy + sell) / trade_count.
		b.AvgTradeSize = (b.Buy + b.Sell) / float64(b.TradeCount)
	}
}

// fromSwap строит бар из одной сделки с началом t.
func fromSwap(t int64, s Swap) Bar {
	p, size := s.Price(), s.SizeUSD() // цена и размер сделки
	b := Bar{T: t, Open: p, High: p, Low: p, Close: p, Volume: s.BaseQty,
		TradeCount: 1, AvgTradeSize: size, MaxTradeSize: size}
	if s.IsBuy {
		b.Buy = size
	} else {
		b.Sell = size
	}
	return b
}

// Build собирает минутные бары из сделок (порядок внутри слота сохраняется).
func Build(swaps []Swap) []Bar {
	sorted := append([]Swap(nil), swaps...) // копия, чтобы не менять исходный срез
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Slot < sorted[j].Slot })
	byMinute := map[int64]*Bar{}
	for _, s := range sorted {
		if s.SizeUSD() < MinPriceUSD {
			continue // пыль остаётся в сыром логе, но не в свечах
		}
		// Начало минуты: t = time - (time mod 60).
		t := s.Time - s.Time%Minute
		n := fromSwap(t, s)
		if b, ok := byMinute[t]; ok {
			b.merge(n)
		} else {
			byMinute[t] = &n
		}
	}
	out := make([]Bar, 0, len(byMinute))
	for _, b := range byMinute {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out
}

// Resample переводит минутные бары в таймфрейм tf (секунды) и заполняет пустые интервалы.
func Resample(minutes []Bar, tf int64) []Bar {
	var out []Bar
	for _, m := range minutes {
		// Начало интервала: t = m.T - (m.T mod tf).
		t := m.T - m.T%tf
		if n := len(out); n > 0 && out[n-1].T == t {
			out[n-1].merge(m)
			continue
		}
		// Пустые интервалы: цена равна прошлому close, объёмы нулевые.
		for n := len(out); n > 0 && out[n-1].T+tf < t; n = len(out) {
			p := out[n-1].Close
			out = append(out, Bar{T: out[n-1].T + tf, Open: p, High: p, Low: p, Close: p})
		}
		m.T = t
		out = append(out, m)
	}
	// Свечи без разрывов: open = close предыдущей, high и low расширяются до open.
	for i := 1; i < len(out); i++ {
		b := &out[i]
		b.Open = out[i-1].Close
		b.High, b.Low = math.Max(b.High, b.Open), math.Min(b.Low, b.Open)
	}
	return out
}
