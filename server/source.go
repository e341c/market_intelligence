// source.go: единственный источник данных - poolsvc.
// Отсюда берутся сделки, из них строятся свечи, поток и сведения о пуле.
package main

import (
	"context"       // отмена запросов
	"encoding/json" // разбор ответа
	"fmt"           // ошибки
	"math"          // максимум и минимум
	"net/http"      // HTTP-клиент
	"sort"          // порядок сделок
	"strings"       // обрезка суффикса подписи
	"sync"          // защита данных
	"time"          // текущее время
)

const (
	// sourceRetention - сколько секунд сделок держим в памяти (5 суток).
	sourceRetention = 5 * 24 * 60 * 60
	// daySec - секунд в сутках.
	daySec = 24 * 60 * 60
	// minPriceUSD - сделки меньше этой суммы не задают цену: из-за округления она искажена.
	minPriceUSD = 0.01
)

// srcSwap - сделка в ответе poolsvc.
type srcSwap struct {
	Sig      string  `json:"sig"`       // подпись транзакции
	Time     int64   `json:"time"`      // unix-время, секунды
	BaseQty  float64 `json:"base_qty"`  // объём базового токена
	QuoteQty float64 `json:"quote_qty"` // объём котируемого токена
	QuoteUSD float64 `json:"quote_usd"` // цена котируемого токена в USD
	IsBuy    bool    `json:"is_buy"`    // покупка базового токена
}

// srcPage - ответ GET /trades.
type srcPage struct {
	Epoch        int64     `json:"epoch"`         // идентификатор запуска poolsvc
	Next         int       `json:"next"`          // номер для следующего запроса
	CoverageFrom int64     `json:"coverage_from"` // с какого времени поток непрерывен
	ReserveUSD   float64   `json:"reserve_usd"`   // ликвидность vault-ов
	Trades       []srcSwap `json:"trades"`        // новые сделки
}

// tick - сделка с вычисленной ценой.
type tick struct {
	t     int64   // время, секунды
	price float64 // цена базового токена в USD
	usd   float64 // объём сделки в USD
	buy   bool    // покупка
	hash  string  // подпись транзакции
}

// source хранит сделки, полученные из poolsvc.
type source struct {
	url  string       // адрес poolsvc, например http://127.0.0.1:8090
	pool string       // адрес пула
	name string       // название пула для интерфейса
	fee  float64      // комиссия пула долей (0.0004 = 0.04%)
	http *http.Client // HTTP-клиент

	mu       sync.RWMutex // защищает поля ниже
	ticks    []tick       // сделки по возрастанию времени
	epoch    int64        // запуск poolsvc, к которому относится next
	next     int          // сколько сделок уже прочитано
	coverage int64        // с этого времени поток непрерывен; 0 - неизвестно
	reserve  float64      // ликвидность пула, USD
}

// ceilTo округляет t вверх до кратного step: (t + step - 1) / step * step.
func ceilTo(t, step int64) int64 { return (t + step - 1) / step * step }

// midPrice убирает комиссию из цены исполнения, чтобы покупки и продажи были на одном уровне.
// Покупка: mid = exec * (1 - fee). Продажа: mid = exec / (1 - fee).
func midPrice(exec, fee float64, buy bool) float64 {
	if buy {
		return exec * (1 - fee)
	}
	return exec / (1 - fee)
}

// fetch запрашивает одну страницу сделок после номера after.
func (s *source) fetch(ctx context.Context, after int) (srcPage, error) {
	var page srcPage
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/trades?after=%d", s.url, after), nil)
	if err != nil {
		return page, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return page, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return page, fmt.Errorf("poolsvc /trades: HTTP %d", resp.StatusCode)
	}
	err = json.NewDecoder(resp.Body).Decode(&page)
	return page, err
}

// sync дочитывает все новые сделки. Вызывается только из цикла hub.run.
func (s *source) sync(ctx context.Context) error {
	added := false // появились ли новые сделки
	for {
		page, err := s.fetch(ctx, s.next)
		if err != nil {
			return err
		}
		s.mu.Lock()
		if page.Epoch != s.epoch { // poolsvc перезапущен: читаем заново
			s.epoch, s.next, s.ticks, s.coverage = page.Epoch, 0, nil, 0
			s.mu.Unlock()
			continue
		}
		for _, w := range page.Trades {
			usd := w.QuoteQty * w.QuoteUSD // объём в USD = quote_qty * quote_usd
			if w.BaseQty <= 0 || usd <= 0 {
				continue
			}
			hash, _, _ := strings.Cut(w.Sig, "#")
			// цена исполнения = объём в USD / объём базового токена, затем убираем комиссию
			s.ticks = append(s.ticks, tick{t: w.Time, price: midPrice(usd/w.BaseQty, s.fee, w.IsBuy), usd: usd, buy: w.IsBuy, hash: hash})
			added = true
		}
		done := page.Next <= s.next || len(page.Trades) == 0 // больше нечего читать
		s.next = page.Next
		if done {
			s.coverage, s.reserve = page.CoverageFrom, page.ReserveUSD
			if added {
				sort.SliceStable(s.ticks, func(i, j int) bool { return s.ticks[i].t < s.ticks[j].t })
			}
			// Отбрасываем сделки старше срока хранения.
			cut := s.from(time.Now().Unix() - sourceRetention)
			s.ticks = s.ticks[cut:]
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
	}
}

// from возвращает индекс первой сделки со временем >= t; вызывать под мьютексом.
func (s *source) from(t int64) int {
	return sort.Search(len(s.ticks), func(i int) bool { return s.ticks[i].t >= t })
}

// candles строит свечи длиной step секунд только по непрерывному участку потока.
// Пустые интервалы: цена равна прошлому close, объём 0. Последняя свеча может быть незавершённой.
func (s *source) candles(step int64, limit int) []Candle {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Candle{}
	if s.coverage == 0 {
		return out
	}
	// Первая свеча должна быть полной, поэтому начало округляем вверх.
	for _, x := range s.ticks[s.from(ceilTo(s.coverage, step)):] {
		if x.usd < minPriceUSD {
			continue // пылевая сделка не должна создавать выбросы в свече
		}
		t := x.t - x.t%step // начало интервала
		// Заполняем пропущенные интервалы перед этой сделкой.
		for n := len(out); n > 0 && out[n-1].T+step < t; n = len(out) {
			p := out[n-1].C
			out = append(out, Candle{T: out[n-1].T + step, O: p, H: p, L: p, C: p})
		}
		if n := len(out); n > 0 && out[n-1].T == t {
			c := &out[n-1]
			c.H, c.L, c.C = math.Max(c.H, x.price), math.Min(c.L, x.price), x.price
			c.V += x.usd // объём свечи - сумма объёмов сделок в USD
			continue
		}
		out = append(out, Candle{T: t, O: x.price, H: x.price, L: x.price, C: x.price, V: x.usd})
	}
	// Свечи без разрывов: open = close предыдущей, high и low расширяются до open.
	for i := 1; i < len(out); i++ {
		c := &out[i]
		c.O = out[i-1].C
		c.H, c.L = math.Max(c.H, c.O), math.Min(c.L, c.O)
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// poolData собирает всё по пулу; false, если непрерывных данных ещё нет.
func (s *source) poolData(now int64) (PoolData, bool) {
	// Свечи: часовые для сигналов, минутные для моделей.
	pd := PoolData{Hourly: s.candles(3600, 100), Minute: s.candles(60, maxCandlesToSend)}
	if len(pd.Minute) == 0 {
		return pd, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := Pool{Address: s.pool, Name: s.name, Dex: "orca", ReserveUSD: s.reserve}
	start := ceilTo(max(s.coverage, now-daySec), 60) // начало окна потока (не более 24 ч)
	var first float64                                // первая цена окна
	for _, x := range s.ticks[s.from(start):] {
		kind := "sell"
		if x.buy {
			kind = "buy"
			p.Buys24h++
		} else {
			p.Sells24h++
		}
		if x.usd >= minPriceUSD { // цену берём только из непылевых сделок
			if first == 0 {
				first = x.price
			}
			p.PriceUSD = x.price
		}
		p.Volume24h += x.usd
		if x.t >= now-3600 {
			p.Volume1h += x.usd
		}
		pd.Trades = append(pd.Trades, Trade{Time: x.t, Kind: kind, USD: x.usd, Hash: x.hash})
	}
	if first > 0 {
		// Изменение цены, % = (последняя / первая - 1) * 100.
		p.PriceChange24h = (p.PriceUSD/first - 1) * 100
	} else {
		p.PriceUSD = pd.Minute[len(pd.Minute)-1].C
	}
	pd.Pool = p
	pd.TradeCoverageFrom = start
	pd.TradeUpdatedAt = now/60*60 - 60 // начало последней завершённой минуты
	return pd, true
}
