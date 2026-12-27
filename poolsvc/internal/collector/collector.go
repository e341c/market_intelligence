// Package collector догоняет историю пула и передаёт новые сделки дальше.
package collector

import (
	"context" // остановка
	"fmt"     // ошибки
	"log"     // сообщения
	"sort"    // порядок сделок
	"sync"    // защита данных от параллельного доступа
	"time"    // таймер опроса

	"poolsvc/internal/config" // настройки
	"poolsvc/internal/market" // сделки и бары
	"poolsvc/internal/parser" // разбор транзакций
	"poolsvc/internal/rpc"    // клиент RPC
	"poolsvc/internal/store"  // диск
)

// closeDelay - сколько секунд после конца минуты ждать поздние сделки.
const closeDelay = 10

// Event - сообщение для подписчиков.
type Event struct {
	Type string `json:"type"` // swap, bar_update или bar_closed
	Data any    `json:"data"` // Swap или Bar
}

// Collector хранит состояние сбора.
type Collector struct {
	cfg     config.Config // настройки
	rpc     *rpc.Client   // HTTP-клиент
	store   *store.Store  // диск
	publish func(Event)   // раздача событий

	mu       sync.RWMutex    // защищает поля ниже
	swaps    []market.Swap   // все сделки из лога (в памяти)
	seen     map[string]bool // уже записанные подписи
	lastSync time.Time       // время последнего успешного догона
	closed   int64           // начало последнего закрытого бара

	arrival   []market.Swap // сделки в порядке поступления (для /trades)
	epoch     int64         // идентификатор запуска: номера arrival действуют в его пределах
	coverFrom int64         // с этого времени поток непрерывен; 0 - неизвестно
	baseRes   float64       // баланс base vault
	quoteRes  float64       // баланс quote vault
}

// minute возвращает начало минуты: t - (t mod 60).
func minute(t int64) int64 { return t - t%market.Minute }

// New загружает историю с диска и готовит сборщик.
func New(cfg config.Config, c *rpc.Client, s *store.Store, publish func(Event)) (*Collector, error) {
	swaps, err := s.Load()
	if err != nil {
		return nil, err
	}
	col := &Collector{cfg: cfg, rpc: c, store: s, publish: publish, swaps: swaps, seen: map[string]bool{},
		arrival: append([]market.Swap(nil), swaps...), epoch: time.Now().UnixNano()}
	for _, sw := range swaps {
		col.seen[sw.Signature] = true
	}
	// Уже завершённые бары повторно не рассылаем.
	if bars := market.Build(swaps); len(bars) > 0 {
		col.closed = bars[len(bars)-1].T
		if col.closed+market.Minute+closeDelay > time.Now().Unix() {
			col.closed -= market.Minute // последний бар ещё открыт
		}
	}
	return col, nil
}

// Run синхронизируется по уведомлениям WS и по таймеру.
func (c *Collector) Run(ctx context.Context, notify <-chan struct{}) {
	ticker := time.NewTicker(time.Duration(c.cfg.PollSeconds) * time.Second)
	defer ticker.Stop()
	for {
		if err := c.Sync(ctx); err != nil && ctx.Err() == nil {
			log.Println("sync:", err) // checkpoint не сдвинут, повторим позже
		}
		select {
		case <-ctx.Done():
			return
		case <-notify:
		case <-ticker.C:
		}
	}
}

// pending возвращает необработанные подписи от новых к старым.
func (c *Collector) pending(ctx context.Context, last string) ([]rpc.SignatureInfo, error) {
	if last == "" { // первый запуск: берём ограниченный хвост истории
		return c.rpc.Signatures(ctx, c.cfg.Pool, "", "", min(c.cfg.BackfillLimit, rpc.PageLimit))
	}
	var all []rpc.SignatureInfo
	before := "" // граница следующей страницы
	for {
		page, err := c.rpc.Signatures(ctx, c.cfg.Pool, before, last, rpc.PageLimit)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < rpc.PageLimit {
			return all, nil
		}
		before = page[len(page)-1].Signature // следующая страница старше
	}
}

// Sync обрабатывает всё новое после checkpoint, от старых транзакций к новым.
func (c *Collector) Sync(ctx context.Context) error {
	last, err := c.store.Checkpoint()
	if err != nil {
		return err
	}
	sigs, err := c.pending(ctx, last)
	if err != nil {
		return err
	}
	for i := len(sigs) - 1; i >= 0; i-- {
		info := sigs[i]
		if !info.Failed() && !c.seen[info.Signature] {
			tx, err := c.rpc.Transaction(ctx, info.Signature)
			if err != nil {
				return err
			}
			if tx == nil {
				return fmt.Errorf("транзакция %s ещё не доступна", info.Signature)
			}
			if sw, ok := parser.Parse(info.Signature, tx, c.cfg.BaseVault, c.cfg.QuoteVault, c.cfg.QuoteUSD); ok {
				if err := c.add(sw); err != nil {
					return err
				}
			}
		}
		if err := c.store.SaveCheckpoint(info.Signature); err != nil {
			return err
		}
	}
	c.closeBars(time.Now().Unix())
	c.mu.Lock()
	c.lastSync = time.Now()
	c.mu.Unlock()
	return nil
}

// add сначала пишет сделку на диск, затем обновляет память и рассылает.
func (c *Collector) add(sw market.Swap) error {
	// Переход в новую минуту закрывает предыдущие бары.
	c.closeBars(minute(sw.Time) + closeDelay)
	if err := c.store.Append(sw); err != nil {
		return err
	}
	c.mu.Lock()
	c.swaps = append(c.swaps, sw)
	// Если сделка оказалась раньше предыдущей, восстанавливаем порядок по времени.
	if n := len(c.swaps); n > 1 && c.swaps[n-1].Time < c.swaps[n-2].Time {
		c.sortSwaps()
	}
	c.arrival = append(c.arrival, sw)
	c.seen[sw.Signature] = true
	cur := c.minuteBar(minute(sw.Time)) // текущее состояние бара
	c.mu.Unlock()
	c.publish(Event{"swap", sw})
	c.publish(Event{"bar_update", cur})
	return nil
}

// minuteBar строит бар минуты t; вызывать под мьютексом.
func (c *Collector) minuteBar(t int64) market.Bar {
	// i - первая сделка этой минуты; сделки добавляются по порядку, идём с конца.
	i := len(c.swaps)
	for i > 0 && c.swaps[i-1].Time >= t {
		i--
	}
	var part []market.Swap // сделки нужной минуты
	for _, s := range c.swaps[i:] {
		if minute(s.Time) == t {
			part = append(part, s)
		}
	}
	if b := market.Build(part); len(b) > 0 {
		return b[0]
	}
	return market.Bar{T: t}
}

// closeBars рассылает bar_closed для минут, завершившихся к моменту now.
func (c *Collector) closeBars(now int64) {
	// Бар готов, если t + 60 + closeDelay <= now, то есть t <= limit.
	limit := now - market.Minute - closeDelay
	var done []market.Bar // закрытые сейчас бары
	c.mu.Lock()
	for i := len(c.swaps) - 1; i >= 0 && minute(c.swaps[i].Time) > c.closed; i-- {
		t := minute(c.swaps[i].Time)
		if t <= limit && (len(done) == 0 || done[0].T != t) {
			done = append([]market.Bar{c.minuteBar(t)}, done...)
		}
	}
	if len(done) > 0 {
		c.closed = done[len(done)-1].T
	}
	c.mu.Unlock()
	for _, b := range done {
		c.publish(Event{"bar_closed", b})
	}
}

// History возвращает закрытые бары таймфрейма tf (секунды) в интервале [from, to].
func (c *Collector) History(tf, from, to int64) []market.Bar {
	c.mu.RLock()
	bars := market.Build(c.swaps)
	c.mu.RUnlock()
	// now - граница, до которой интервалы считаются завершёнными.
	now := time.Now().Unix() - closeDelay
	out := []market.Bar{}
	for _, b := range market.Resample(bars, tf) {
		if b.T >= from && b.T <= to && b.T+tf <= now {
			out = append(out, b)
		}
	}
	return out
}

// Health возвращает число сделок и возраст последней синхронизации в секундах (-1 - ещё не было).
func (c *Collector) Health() (int, float64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.lastSync.IsZero() {
		return len(c.swaps), -1
	}
	return len(c.swaps), time.Since(c.lastSync).Seconds()
}

// sortSwaps упорядочивает сделки по времени; вызывать под мьютексом.
func (c *Collector) sortSwaps() {
	sort.SliceStable(c.swaps, func(i, j int) bool { return c.swaps[i].Time < c.swaps[j].Time })
}

// Page - ответ /trades.
type Page struct {
	Epoch        int64         `json:"epoch"`         // сменился - читать заново с 0
	Next         int           `json:"next"`          // номер для следующего запроса
	CoverageFrom int64         `json:"coverage_from"` // с этого времени поток непрерывен; 0 - неизвестно
	ReserveUSD   float64       `json:"reserve_usd"`   // стоимость двух vault-ов; 0 - неизвестно
	Trades       []market.Swap `json:"trades"`        // сделки в порядке поступления
}

// Trades возвращает до limit сделок, поступивших после номера after.
func (c *Collector) Trades(after, limit int) Page {
	c.mu.RLock()
	defer c.mu.RUnlock()
	after = max(0, min(after, len(c.arrival)))
	end := min(after+limit, len(c.arrival)) // конец страницы
	p := Page{Epoch: c.epoch, Next: end, CoverageFrom: c.coverFrom,
		Trades: append([]market.Swap{}, c.arrival[after:end]...)}
	if n := len(c.swaps); n > 0 && c.baseRes > 0 {
		// reserve_usd = base * последняя цена + quote * цена quote.
		p.ReserveUSD = c.baseRes*c.swaps[n-1].Price() + c.quoteRes*c.cfg.QuoteUSD
	}
	return p
}
