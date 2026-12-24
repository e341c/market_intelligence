// qMeridian backend: JSON API для аналитики Solana (пулы, поток сделок,
// волатильность, сигналы модели, симулятор исполнения, кошельки).
// Источник данных: GeckoTerminal для пулов/OHLCV и CoinGecko Pro для trades по диапазону времени.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// Константы
// --------------------------------a-------------------------------------------

const (
	// geckoBase — базовый URL GeckoTerminal для сети Solana.
	geckoBase = "https://api.geckoterminal.com/api/v2/networks/solana"
	// coingeckoProBase — Pro API, нужен для cursor-пагинации сделок по диапазону времени.
	coingeckoProBase = "https://pro-api.coingecko.com/api/v3"
	// wsolMint — mint-адрес wrapped SOL, по нему берём цену SOL в USD.
	wsolMint = "So11111111111111111111111111111111111111112"
	// defaultTrackedPools — сколько топ-пулов (по объёму 24ч) отслеживаем.
	defaultTrackedPools = 1
	// refreshInterval — пауза между циклами обновления снимка данных.
	refreshInterval = 90 * time.Second
	// requestsPerMinute — ниже текущего публичного лимита GeckoTerminal (~10/мин), оставляем запас для браузерных запросов.
	requestsPerMinute = 8
	// tradeWarmup — начальный интервал сделок, необходимый для flow-признаков с окном 60 минут.
	tradeWarmup = time.Hour
	// defaultFeeBps — комиссия пула в базисных пунктах (25 bps = 0.25%) для симулятора.
	defaultFeeBps = 25.0
	// momentumBars — на сколько часовых баров назад считаем импульс цены.
	momentumBars = 6
	// volWindowBars — окно (в часовых барах) для оценки σ часовой доходности.
	volWindowBars = 24
	// momentumShrink — коэффициент «усадки» z-score, чтобы вероятность не была чрезмерно уверенной.
	momentumShrink = 0.5
	// neutralEdge — зона нейтральности: |P(up) - 0.5| < neutralEdge => сигнал neutral.
	neutralEdge = 0.05
	// volBuckets / volBucketSec — 12 столбиков по 5 минут = последний час для графика волатильности.
	volBuckets   = 12
	volBucketSec = 300
	// ohlcvCacheTTL — время жизни кэша «живых» запросов свечей.
	ohlcvCacheTTL = 60 * time.Second
	// proRequestsPerMinute — отдельный лимит для CoinGecko Pro.
	// Всплеск = 240/4 = 60, значит за первую минуту максимум 60 + 240 = 300 запросов.
	proRequestsPerMinute = 240
	// tradeChunks — на сколько параллельных отрезков делим диапазон сделок.
	tradeChunks = 4
)

// ---------------------------------------------------------------------------
// Доменные типы
// ---------------------------------------------------------------------------

// Candle — одна OHLCV-свеча (цены и объём в USD), T — unix-время начала свечи.
type Candle struct {
	T int64   `json:"t"`
	O float64 `json:"o"`
	H float64 `json:"h"`
	L float64 `json:"l"`
	C float64 `json:"c"`
	V float64 `json:"v"`
}

// Pool — метаданные пула ликвидности.
type Pool struct {
	Address        string  `json:"address"`
	Name           string  `json:"name"`
	Dex            string  `json:"dex"`
	PriceUSD       float64 `json:"price_usd"`        // цена базового токена
	ReserveUSD     float64 `json:"reserve_usd"`      // суммарная ликвидность пула в USD
	Volume1h       float64 `json:"volume_1h_usd"`    // объём за 1ч
	Volume24h      float64 `json:"volume_24h_usd"`   // объём за 24ч
	Buys24h        int     `json:"buys_24h"`         // число покупок за 24ч
	Sells24h       int     `json:"sells_24h"`        // число продаж за 24ч
	PriceChange24h float64 `json:"price_change_24h"` // изменение цены за 24ч, %
}

// Trade — одна сделка в пуле.
type Trade struct {
	Time   int64   `json:"time"`
	Kind   string  `json:"kind"` // "buy" или "sell" (относительно базового токена)
	USD    float64 `json:"usd"`
	Wallet string  `json:"wallet"`
	Hash   string  `json:"hash"`
}

// PoolData — всё, что мы держим в памяти по одному пулу.
type PoolData struct {
	Pool              Pool
	Hourly            []Candle // часовые свечи (для сигналов и точности модели)
	Minute            []Candle // минутные свечи (для реализованной волатильности за час)
	Trades            []Trade  // накопленные последние сделки (для потока и кошельков)
	TradeCoverageFrom int64    // первая минута, с которой поток непрерывно известен
	TradeUpdatedAt    int64    // время последнего успешного обновления сделок
}

// Snapshot — согласованный снимок рынка, который читают HTTP-обработчики.
type Snapshot struct {
	UpdatedAt      time.Time
	SolPriceUSD    float64
	Pools          []PoolData
	Predictions    []Prediction      // прогнозы ML-моделей (пусто, если сервис инференса не подключён)
	InferenceError string            // ошибка последнего вызова сервиса инференса
	ModelErrors    map[string]string // причины пропуска прогноза: "модель|пул" -> текст
}

// ---------------------------------------------------------------------------
// Ограничитель частоты запросов (token bucket)
// ---------------------------------------------------------------------------

// limiter выдаёт «токены»: один токен = один разрешённый запрос к внешнему API.
type limiter struct{ tokens chan struct{} }

// newLimiter ограничивает среднюю частоту до rpm и допускает максимум rpm/4 запросов стартового всплеска.
func newLimiter(rpm int) *limiter {
	burst := rpm / 4
	if burst < 1 {
		burst = 1
	}
	l := &limiter{tokens: make(chan struct{}, burst)}
	for i := 0; i < cap(l.tokens); i++ {
		l.tokens <- struct{}{}
	}
	go func() {
		t := time.NewTicker(time.Minute / time.Duration(rpm))
		for range t.C {
			select {
			case l.tokens <- struct{}{}:
			default: // бакет полон — токен выбрасываем
			}
		}
	}()
	return l
}

// wait блокируется, пока не появится токен или не отменится контекст.
func (l *limiter) wait(ctx context.Context) error {
	select {
	case <-l.tokens:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ---------------------------------------------------------------------------
// Клиент GeckoTerminal
// ---------------------------------------------------------------------------

// gecko — HTTP-клиент к GeckoTerminal с ограничителем частоты.
type gecko struct {
	http      *http.Client
	lim       *limiter // бесплатный GeckoTerminal
	proLim    *limiter // CoinGecko Pro
	proAPIKey string
}

// get — GET-запрос к GeckoTerminal через медленный ограничитель.
func (g *gecko) get(ctx context.Context, path string, out any) error {
	return g.getFrom(ctx, g.lim, geckoBase, path, "", out)
}

// getPro — GET-запрос к CoinGecko Pro через быстрый ограничитель.
func (g *gecko) getPro(ctx context.Context, path string, out any) error {
	if g.proAPIKey == "" {
		return fmt.Errorf("COINGECKO_PRO_API_KEY is required for timestamp-ranged trade history")
	}
	return g.getFrom(ctx, g.proLim, coingeckoProBase, path, g.proAPIKey, out)
}

// get выполняет GET path (относительно geckoBase) и декодирует JSON в out.
func retryDelay(value string, attempt int) time.Duration {
	if seconds, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && seconds > 0 {
		d := time.Duration(seconds) * time.Second
		if d > 2*time.Minute {
			return 2 * time.Minute
		}
		return d
	}
	if at, err := http.ParseTime(value); err == nil {
		d := time.Until(at)
		if d > 0 {
			if d > 2*time.Minute {
				return 2 * time.Minute
			}
			return d
		}
	}
	return time.Duration(30*(1<<attempt)) * time.Second
}

// getFrom — общий GET с ожиданием токена lim и повтором при HTTP 429.
func (g *gecko) getFrom(ctx context.Context, lim *limiter, base, path, apiKey string, out any) error {
	for attempt := 0; attempt < 2; attempt++ {
		if err := lim.wait(ctx); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json;version=20230302")
		if apiKey != "" {
			req.Header.Set("x-cg-pro-api-key", apiKey)
		}
		resp, err := g.http.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			delay := retryDelay(resp.Header.Get("Retry-After"), attempt)
			resp.Body.Close()
			if attempt == 1 {
				return fmt.Errorf("gecko %s: HTTP 429 after retry", path)
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("gecko %s: HTTP %d", path, resp.StatusCode)
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return fmt.Errorf("gecko %s: request retries exhausted", path)
}

// fetchTradesParallel делит [from,to] на tradeChunks отрезков и грузит их одновременно.
// Внутри отрезка пагинация по cursor остаётся последовательной.
// Если хотя бы один отрезок не загрузился, возвращает ошибку, чтобы в покрытии не было дыр.
func (g *gecko) fetchTradesParallel(ctx context.Context, addr string, from, to int64) ([]Trade, error) {
	span := to - from + 1 // длина диапазона в секундах, границы включены
	if span <= 600 {      // короткое обновление: делить незачем
		return g.fetchTradesRange(ctx, addr, from, to)
	}
	step := (span + tradeChunks - 1) / tradeChunks // длина отрезка: ceil(span / tradeChunks)
	var parts [tradeChunks][]Trade                 // результаты по порядку отрезков
	var errs [tradeChunks]error                    // ошибки по отрезкам
	var wg sync.WaitGroup
	for i := 0; i < tradeChunks; i++ {
		a := from + int64(i)*step // начало отрезка
		b := min(a+step-1, to)    // конец отрезка, отрезки не пересекаются
		wg.Add(1)
		go func(i int, a, b int64) {
			defer wg.Done()
			parts[i], errs[i] = g.fetchTradesRange(ctx, addr, a, b)
		}(i, a, b)
	}
	wg.Wait()
	var out []Trade
	for i := range parts {
		if errs[i] != nil {
			return nil, errs[i]
		}
		out = append(out, parts[i]...)
	}
	return out, nil
}

// num приводит значение из JSON (число или строка с числом) к float64.
func num(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case string:
		f, _ := strconv.ParseFloat(t, 64)
		return f
	}
	return 0
}

// gPoolsResp — форма ответа /pools (нужные нам поля).
type gPoolsResp struct {
	Data []struct {
		Attributes struct {
			Name      string                    `json:"name"`
			Address   string                    `json:"address"`
			BasePrice any                       `json:"base_token_price_usd"`
			Reserve   any                       `json:"reserve_in_usd"`
			Volume    map[string]any            `json:"volume_usd"`
			Change    map[string]any            `json:"price_change_percentage"`
			Tx        map[string]map[string]any `json:"transactions"`
		} `json:"attributes"`
		Relationships struct {
			Dex struct {
				Data struct {
					ID string `json:"id"`
				} `json:"data"`
			} `json:"dex"`
		} `json:"relationships"`
	} `json:"data"`
}

// fetchPools возвращает до n пулов с наибольшим суточным объёмом.
func (g *gecko) fetchPools(ctx context.Context, n int) ([]Pool, error) {
	var resp gPoolsResp
	if err := g.get(ctx, "/pools?page=1&sort=h24_volume_usd_desc", &resp); err != nil {
		return nil, err
	}
	if len(resp.Data) == 0 {
		// Запасной вариант нужен только если API успешно вернул пустой список.
		if err := g.get(ctx, "/pools?page=1", &resp); err != nil {
			return nil, err
		}
	}
	var out []Pool
	for _, d := range resp.Data {
		a := d.Attributes
		out = append(out, Pool{
			Address:        a.Address,
			Name:           a.Name,
			Dex:            d.Relationships.Dex.Data.ID,
			PriceUSD:       num(a.BasePrice),
			ReserveUSD:     num(a.Reserve),
			Volume1h:       num(a.Volume["h1"]),
			Volume24h:      num(a.Volume["h24"]),
			Buys24h:        int(num(a.Tx["h24"]["buys"])),
			Sells24h:       int(num(a.Tx["h24"]["sells"])),
			PriceChange24h: num(a.Change["h24"]),
		})
	}
	// сортируем по объёму сами — не полагаемся на порядок ответа
	sort.Slice(out, func(i, j int) bool { return out[i].Volume24h > out[j].Volume24h })
	if len(out) > n {
		out = out[:n]
	}
	return out, nil
}

// gOhlcvResp — форма ответа /pools/{addr}/ohlcv/{tf}.
type gOhlcvResp struct {
	Data struct {
		Attributes struct {
			List [][]float64 `json:"ohlcv_list"`
		} `json:"attributes"`
	} `json:"data"`
}

// fetchOHLCV загружает свечи пула и возвращает их по возрастанию времени
// (API отдаёт от новых к старым).
func (g *gecko) fetchOHLCV(ctx context.Context, addr, tf string, agg, limit int) ([]Candle, error) {
	var resp gOhlcvResp
	path := fmt.Sprintf("/pools/%s/ohlcv/%s?aggregate=%d&limit=%d&currency=usd", addr, tf, agg, limit)
	if err := g.get(ctx, path, &resp); err != nil {
		return nil, err
	}
	var out []Candle
	for _, row := range resp.Data.Attributes.List {
		if len(row) < 6 {
			continue
		}
		out = append(out, Candle{T: int64(row[0]), O: row[1], H: row[2], L: row[3], C: row[4], V: row[5]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out, nil
}

// gTradesResp — форма ответа CoinGecko Onchain trades/range.
type gTradesResp struct {
	Data []struct {
		Attributes struct {
			Time string `json:"block_timestamp"`
			Kind string `json:"kind"`
			USD  any    `json:"volume_in_usd"`
			From string `json:"tx_from_address"`
			Hash string `json:"tx_hash"`
		} `json:"attributes"`
	} `json:"data"`
	Meta struct {
		NextCursor string `json:"next_cursor"`
	} `json:"meta"`
}

// fetchTradesRange retrieves every trade in [from,to], following the API cursor.
// The Pro range endpoint supports windows up to 30 days and cursor pagination.
func (g *gecko) fetchTradesRange(ctx context.Context, addr string, from, to int64) ([]Trade, error) {
	if from > to {
		return nil, fmt.Errorf("invalid trades range: from %d is after to %d", from, to)
	}
	var out []Trade
	cursor := ""
	seenCursors := map[string]bool{}
	for {
		query := url.Values{}
		query.Set("from", strconv.FormatInt(from, 10))
		query.Set("to", strconv.FormatInt(to, 10))
		query.Set("per_page", "300")
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		path := fmt.Sprintf("/onchain/networks/solana/pools/%s/trades/range?%s", url.PathEscape(addr), query.Encode())
		var resp gTradesResp
		if err := g.getPro(ctx, path, &resp); err != nil {
			return nil, err
		}
		for _, row := range resp.Data {
			a := row.Attributes
			ts, err := time.Parse(time.RFC3339, a.Time)
			if err != nil {
				continue
			}
			trade := Trade{Time: ts.Unix(), Kind: strings.ToLower(a.Kind), USD: num(a.USD), Wallet: a.From, Hash: a.Hash}
			if trade.Time >= from && trade.Time <= to {
				out = append(out, trade)
			}
		}
		next := resp.Meta.NextCursor
		if next == "" {
			break
		}
		if seenCursors[next] {
			return nil, fmt.Errorf("trades range returned repeated cursor")
		}
		seenCursors[next] = true
		cursor = next
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

// fetchSolPrice возвращает цену SOL в USD.
func (g *gecko) fetchSolPrice(ctx context.Context) (float64, error) {
	var resp struct {
		Data struct {
			Attributes struct {
				Price any `json:"price_usd"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := g.get(ctx, "/tokens/"+wsolMint, &resp); err != nil {
		return 0, err
	}
	return num(resp.Data.Attributes.Price), nil
}

// ---------------------------------------------------------------------------
// Аналитика: доходности, волатильность, сигнал модели, бэктест
// ---------------------------------------------------------------------------

// closes извлекает цены закрытия из свечей.
func closes(c []Candle) []float64 {
	out := make([]float64, len(c))
	for i := range c {
		out[i] = c[i].C
	}
	return out
}

// logReturns считает лог-доходности: r_i = ln(P_i / P_{i-1}).
func logReturns(px []float64) []float64 {
	var r []float64
	for i := 1; i < len(px); i++ {
		if px[i-1] > 0 && px[i] > 0 {
			r = append(r, math.Log(px[i]/px[i-1]))
		} else {
			r = append(r, 0)
		}
	}
	return r
}

// stdDev — выборочное стандартное отклонение: sqrt( Σ(x-mean)² / (n-1) ).
func stdDev(x []float64) float64 {
	n := len(x)
	if n < 2 {
		return 0
	}
	var mean float64
	for _, v := range x {
		mean += v
	}
	mean /= float64(n)
	var ss float64
	for _, v := range x {
		ss += (v - mean) * (v - mean)
	}
	return math.Sqrt(ss / float64(n-1))
}

// median — медиана набора чисел (для чётного n — среднее двух центральных).
func median(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	c := append([]float64(nil), x...)
	sort.Float64s(c)
	m := len(c) / 2
	if len(c)%2 == 1 {
		return c[m]
	}
	return (c[m-1] + c[m]) / 2
}

// normCDF — функция распределения N(0,1): Φ(z) = 0.5 * (1 + erf(z / √2)).
func normCDF(z float64) float64 { return 0.5 * (1 + math.Erf(z/math.Sqrt2)) }

// Signal — результат работы модели для одного момента времени.
type Signal struct {
	ProbUp     float64 // оценка вероятности роста цены на следующем баре
	Bias       string  // bullish / bearish / neutral
	Confidence float64 // max(P(up), 1-P(up)), диапазон 0.5..1
}

// signalAt строит сигнал по ценам px[0..i], не заглядывая в будущее.
//   - σ      = stdDev(лог-доходности за последние volWindowBars баров)
//   - r_k    = ln(P_i / P_{i-k}), k = momentumBars (импульс)
//   - z      = r_k / (σ * √k)   (импульс в единицах ожидаемого разброса за k баров)
//   - P(up)  = Φ(momentumShrink * z)
func signalAt(px []float64, i int) (Signal, bool) {
	if i < volWindowBars || i >= len(px) {
		return Signal{}, false
	}
	if px[i] <= 0 || px[i-momentumBars] <= 0 {
		return Signal{}, false
	}
	sigma := stdDev(logReturns(px[i-volWindowBars : i+1]))
	if sigma <= 0 {
		return Signal{}, false
	}
	rk := math.Log(px[i] / px[i-momentumBars])
	z := rk / (sigma * math.Sqrt(float64(momentumBars)))
	p := normCDF(momentumShrink * z)
	s := Signal{ProbUp: p, Bias: "neutral", Confidence: math.Max(p, 1-p)}
	if p >= 0.5+neutralEdge {
		s.Bias = "bullish"
	} else if p <= 0.5-neutralEdge {
		s.Bias = "bearish"
	}
	return s, true
}

// backtest — walk-forward проверка: на каждом баре i строим сигнал только по
// данным до i и сравниваем направление с реальным движением P_{i+1} vs P_i.
// Нейтральные сигналы не считаются. Точность = hits / total.
func backtest(px []float64) (hits, total int) {
	for i := volWindowBars; i < len(px)-1; i++ {
		s, ok := signalAt(px, i)
		if !ok || s.Bias == "neutral" {
			continue
		}
		up := px[i+1] > px[i]
		total++
		if (s.Bias == "bullish") == up {
			hits++
		}
	}
	return
}

// volStats считает реализованную волатильность за последний час по минутным свечам.
//   - общая RV = sqrt( Σ r² ) по лог-доходностям r за час
//   - по каждому 5-минутному окну: RV_b = sqrt( Σ r² в окне )
//
// Результат в долях (0.01 = 1%). ok=false, если данных слишком мало.
func volStats(c []Candle, now int64) (total float64, buckets [volBuckets]float64, ok bool) {
	cutoff := now - volBuckets*volBucketSec // начало часового окна
	var sumSq [volBuckets]float64
	var all float64
	n := 0
	for i := 1; i < len(c); i++ {
		if c[i].T <= cutoff || c[i].C <= 0 || c[i-1].C <= 0 {
			continue
		}
		r := math.Log(c[i].C / c[i-1].C)
		b := int((c[i].T - cutoff) / volBucketSec)
		if b >= volBuckets {
			b = volBuckets - 1
		}
		sumSq[b] += r * r
		all += r * r
		n++
	}
	if n < 5 {
		return 0, buckets, false
	}
	for b := range buckets {
		buckets[b] = math.Sqrt(sumSq[b])
	}
	return math.Sqrt(all), buckets, true
}

// volLevel переводит часовую RV (в %) в уровень 1..5 для индикатора LOW..HIGH.
func volLevel(pct float64) int {
	switch {
	case pct < 0.2:
		return 1
	case pct < 0.5:
		return 2
	case pct < 1:
		return 3
	case pct < 2:
		return 4
	}
	return 5
}

// ---------------------------------------------------------------------------
// Хаб: фоновое обновление снимка + кэш «живых» запросов
// ---------------------------------------------------------------------------

// hub хранит последний снимок и обновляет его в фоне.
type hub struct {
	g       *gecko
	n       int // сколько пулов отслеживаем
	mu      sync.RWMutex
	snap    *Snapshot
	cmu     sync.Mutex
	cache   map[string]cacheEntry
	inf     *inferenceClient // nil, если INFERENCE_URL не задан
	trk     *tracker         // учёт живой точности прогнозов
	signals *signalStore     // постоянная история выходов моделей и общего сигнала
}

// cacheEntry — запись кэша свечей.
type cacheEntry struct {
	at time.Time
	v  []Candle
}

// snapshot возвращает текущий снимок (nil, пока не завершился первый цикл).
func (h *hub) snapshot() *Snapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.snap
}

// run крутит цикл обновления до отмены контекста.
func (h *hub) run(ctx context.Context) {
	go h.runTradeRefresh(ctx)
	for {
		if err := h.refresh(ctx); err != nil {
			log.Printf("refresh: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(refreshInterval):
		}
	}
}

// refresh собирает новый снимок. Если по пулу запрос не удался,
// берём предыдущие данные этого пула (если они были).
func (h *hub) refresh(ctx context.Context) error {
	pools, err := h.g.fetchPools(ctx, h.n)
	if err != nil {
		return err
	}
	prev := h.snapshot()
	old := map[string]PoolData{}
	sol := 0.0
	if prev != nil {
		sol = prev.SolPriceUSD
		for _, p := range prev.Pools {
			old[p.Pool.Address] = p
		}
	}
	if p, err := h.g.fetchSolPrice(ctx); err == nil && p > 0 {
		sol = p
	}
	var data []PoolData
	for _, p := range pools {
		pd := PoolData{Pool: p}
		o := old[p.Address]
		pd.Trades, pd.TradeCoverageFrom, pd.TradeUpdatedAt = o.Trades, o.TradeCoverageFrom, o.TradeUpdatedAt
		if pd.Hourly, err = h.g.fetchOHLCV(ctx, p.Address, "hour", 1, 100); err != nil {
			log.Printf("hourly %s: %v", p.Name, err)
			pd.Hourly = o.Hourly
		}
		if pd.Minute, err = h.g.fetchOHLCV(ctx, p.Address, "minute", 1, maxCandlesToSend); err != nil {
			log.Printf("minute %s: %v", p.Name, err)
			pd.Minute = o.Minute
		}
		// Fetch the missing interval up to this completed minute. On startup,
		// fetch a full warmup hour; afterwards overlap one minute to catch late data.
		tradeAsOf := time.Now().Unix()/60*60 - 60
		tradeFrom := tradeAsOf - int64(tradeWarmup.Seconds())
		if pd.TradeUpdatedAt > 0 {
			tradeFrom = pd.TradeUpdatedAt - 60
			if pd.TradeCoverageFrom > tradeFrom {
				tradeFrom = pd.TradeCoverageFrom
			}
		}
		if tradeFrom < 0 {
			tradeFrom = 0
		}
		if tradeFrom <= tradeAsOf && pd.TradeUpdatedAt < tradeAsOf {
			freshTrades, tradeErr := h.g.fetchTradesParallel(ctx, p.Address, tradeFrom, tradeAsOf)
			if tradeErr != nil {
				log.Printf("trades range %s [%d,%d]: %v", p.Name, tradeFrom, tradeAsOf, tradeErr)
			} else {
				pd.Trades = mergeTradeHistory(pd.Trades, freshTrades, time.Now().Unix()-24*60*60)
				if pd.TradeCoverageFrom == 0 {
					pd.TradeCoverageFrom = tradeFrom
				}
				pd.TradeUpdatedAt = tradeAsOf
				log.Printf("trades warmup %s: %d trades [%d,%d]", p.Name, len(freshTrades), tradeFrom, tradeAsOf)
			}
		}
		data = append(data, pd)
	}
	now := time.Now()
	// The independent trade poller may have collected newer bars while candles were loading.
	if latest := h.snapshot(); latest != nil {
		latestByAddr := make(map[string]PoolData, len(latest.Pools))
		for _, pd := range latest.Pools {
			latestByAddr[pd.Pool.Address] = pd
		}
		for i := range data {
			if pd, ok := latestByAddr[data[i].Pool.Address]; ok {
				data[i].Trades, data[i].TradeCoverageFrom, data[i].TradeUpdatedAt = pd.Trades, pd.TradeCoverageFrom, pd.TradeUpdatedAt
			}
		}
	}
	preds, skipped, ierr := h.runInference(ctx, data, now, true)
	h.mu.Lock()
	h.snap = &Snapshot{UpdatedAt: now, SolPriceUSD: sol, Pools: data, Predictions: preds, InferenceError: ierr, ModelErrors: skipped}
	h.mu.Unlock()
	log.Printf("snapshot обновлён: %d пулов, SOL=$%.2f", len(data), sol)
	return nil
}

const tradeRefreshInterval = 20 * time.Second

// mergeTradeHistory deduplicates overlapping range queries and retains 24h for dashboard use.
func mergeTradeHistory(old, fresh []Trade, cutoff int64) []Trade {
	seen := make(map[string]Trade, len(old)+len(fresh))
	for _, tr := range append(append([]Trade(nil), old...), fresh...) {
		if tr.Time < cutoff {
			continue
		}
		key := fmt.Sprintf("%d|%s|%.12g|%s|%s", tr.Time, tr.Kind, tr.USD, tr.Wallet, tr.Hash)
		seen[key] = tr
	}
	out := make([]Trade, 0, len(seen))
	for _, tr := range seen {
		out = append(out, tr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out
}

// runTradeRefresh fetches from the last successful timestamp, with a one-minute overlap.
func (h *hub) runTradeRefresh(ctx context.Context) {
	ticker := time.NewTicker(tradeRefreshInterval)
	defer ticker.Stop()
	for {
		if sn := h.snapshot(); sn != nil {
			for _, pool := range sn.Pools {
				asOf := time.Now().Unix()/60*60 - 60
				from := asOf - int64(tradeWarmup.Seconds())
				if pool.TradeUpdatedAt > 0 {
					from = pool.TradeUpdatedAt - 60
					if pool.TradeCoverageFrom > from {
						from = pool.TradeCoverageFrom
					}
				}
				if from < 0 {
					from = 0
				}
				if from > asOf {
					continue
				}
				trades, err := h.g.fetchTradesRange(ctx, pool.Pool.Address, from, asOf)
				if err != nil {
					log.Printf("trades range %s [%d,%d]: %v", pool.Pool.Name, from, asOf, err)
				} else {
					now := time.Now().Unix()
					h.mu.Lock()
					if current := h.snap; current != nil {
						next := *current
						next.Pools = append([]PoolData(nil), current.Pools...)
						for i := range next.Pools {
							if next.Pools[i].Pool.Address == pool.Pool.Address {
								pd := &next.Pools[i]
								pd.Trades = mergeTradeHistory(pd.Trades, trades, now-24*60*60)
								if pd.TradeCoverageFrom == 0 {
									pd.TradeCoverageFrom = from
								}
								if asOf > pd.TradeUpdatedAt {
									pd.TradeUpdatedAt = asOf
								}
								break
							}
						}
						h.snap = &next
					}
					h.mu.Unlock()
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ---------------------------------------------------------------------------
// HTTP-обработчики
// ---------------------------------------------------------------------------

// server объединяет хаб и обработчики.
type server struct{ h *hub }

// writeJSON отправляет значение как JSON с кодом code.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// httpError отправляет ошибку в формате {"error": "..."}.
func httpError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// snap возвращает снимок или отвечает 503, если данные ещё не загружены.
func (s *server) snap(w http.ResponseWriter) *Snapshot {
	sn := s.h.snapshot()
	if sn == nil {
		httpError(w, http.StatusServiceUnavailable, "warming_up: данные ещё загружаются, повторите через несколько секунд")
	}
	return sn
}

// health — проверка живости; фронтенд использует её для статуса «API CONNECTED».
func (s *server) health(w http.ResponseWriter, r *http.Request) {
	sn := s.h.snapshot()
	resp := map[string]any{"status": "ok", "source": "geckoterminal", "ready": sn != nil}
	if sn != nil {
		resp["updated_at"] = sn.UpdatedAt.Unix()
	}
	writeJSON(w, http.StatusOK, resp)
}

// overview — четыре карточки сверху: объём, активные пулы, медианная волатильность, точность модели.
func (s *server) overview(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	var totalVol float64
	active := 0
	var vols []float64
	hits, total := 0, 0
	for _, pd := range sn.Pools {
		totalVol += pd.Pool.Volume24h // сумма суточных объёмов отслеживаемых пулов
		if pd.Pool.Buys24h+pd.Pool.Sells24h > 0 {
			active++ // пул активен, если были сделки за 24ч
		}
		if rv, _, ok := volStats(pd.Minute, sn.UpdatedAt.Unix()); ok {
			vols = append(vols, rv*100) // доля -> проценты
		}
		h, t := backtest(closes(pd.Hourly))
		hits += h
		total += t
	}
	var acc *float64
	if total > 0 {
		a := float64(hits) / float64(total) // точность = верные направления / все ненейтральные сигналы
		acc = &a
	}
	accSource := "baseline_backtest"
	if s.h.trk != nil { // ML подключены: только живая точность прогнозов, пока нет проверенных - null
		accSource = "live_predictions"
		acc, total = nil, 0
		if a, n := s.h.trk.overall(); n > 0 {
			acc = &a
			total = n
		}
	}
	var medVol *float64
	if len(vols) > 0 {
		m := median(vols)
		medVol = &m
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"window":                "24h",
		"scope":                 "tracked_pools",
		"total_volume_usd":      totalVol,
		"active_pools":          active,
		"tracked_pools":         len(sn.Pools),
		"median_volatility_pct": medVol,
		"model_accuracy":        acc,
		"model_samples":         total,
		"accuracy_source":       accSource,
		"sol_price_usd":         sn.SolPriceUSD,
		"updated_at":            sn.UpdatedAt.Unix(),
	})
}

// pools — список отслеживаемых пулов (для выпадающего списка «All pools»).
func (s *server) pools(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	out := make([]Pool, 0, len(sn.Pools))
	for _, pd := range sn.Pools {
		out = append(out, pd.Pool)
	}
	writeJSON(w, http.StatusOK, map[string]any{"pools": out, "updated_at": sn.UpdatedAt.Unix()})
}

// ohlcv — свечи для графика. address = "all" даёт сводную картину по всем пулам:
// объём суммируется, цена — равновзвешенный индекс (старт = 100).
func (s *server) ohlcv(w http.ResponseWriter, r *http.Request) {
	addr := r.PathValue("address")
	if addr == "all" {
		sn := s.snap(w)
		if sn == nil {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"pool": "all", "timeframe": "hour", "aggregate": 1, "price_unit": "index", "volume_unit": "USD",
			"candles": aggregateIndex(sn.Pools), "updated_at": sn.UpdatedAt.Unix(),
		})
		return
	}
	q := r.URL.Query()
	tf := q.Get("timeframe")
	if tf == "" {
		tf = "hour"
	}
	allowed := map[string][]int{"minute": {1, 5, 15}, "hour": {1, 4, 12}, "day": {1}}
	aggs, ok := allowed[tf]
	if !ok {
		httpError(w, http.StatusBadRequest, "timeframe: minute | hour | day")
		return
	}
	agg := 1
	if v := q.Get("aggregate"); v != "" {
		agg, _ = strconv.Atoi(v)
	}
	valid := false
	for _, a := range aggs {
		valid = valid || a == agg
	}
	if !valid {
		httpError(w, http.StatusBadRequest, fmt.Sprintf("aggregate для %s: %v", tf, aggs))
		return
	}
	limit := 100
	if v := q.Get("limit"); v != "" {
		limit, _ = strconv.Atoi(v)
	}
	if limit < 1 || limit > 1000 {
		httpError(w, http.StatusBadRequest, "limit: 1..1000")
		return
	}
	key := fmt.Sprintf("%s|%s|%d|%d", addr, tf, agg, limit)
	candles, hit := s.h.cacheGet(key)
	if !hit {
		var err error
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if candles, err = s.h.g.fetchOHLCV(ctx, addr, tf, agg, limit); err != nil {
			httpError(w, http.StatusBadGateway, err.Error())
			return
		}
		s.h.cacheSet(key, candles)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": addr, "timeframe": tf, "aggregate": agg, "price_unit": "USD", "volume_unit": "USD", "candles": candles,
	})
}

// cacheGet возвращает свечи из кэша, если запись свежее ohlcvCacheTTL.
func (h *hub) cacheGet(key string) ([]Candle, bool) {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	e, ok := h.cache[key]
	if !ok || time.Since(e.at) > ohlcvCacheTTL {
		return nil, false
	}
	return e.v, true
}

// cacheSet кладёт свечи в кэш.
func (h *hub) cacheSet(key string, v []Candle) {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	h.cache[key] = cacheEntry{at: time.Now(), v: v}
}

// aggregateIndex строит сводные часовые свечи по всем пулам.
// Для каждого пула цены нормируются: x' = x / C_first * 100 (C_first — первое закрытие),
// пропущенные часы заполняются последним закрытием (плоская свеча, объём 0).
// Цена индекса в час t = среднее x' по пулам, объём = сумма объёмов.
func aggregateIndex(pools []PoolData) []Candle {
	tsSet := map[int64]bool{}
	for _, p := range pools {
		for _, c := range p.Hourly {
			tsSet[c.T] = true
		}
	}
	var ts []int64
	for t := range tsSet {
		ts = append(ts, t)
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })

	byTs := make([]map[int64]Candle, len(pools))
	base := make([]float64, len(pools)) // C_first каждого пула
	for i, p := range pools {
		byTs[i] = map[int64]Candle{}
		for _, c := range p.Hourly {
			byTs[i][c.T] = c
		}
		if len(p.Hourly) > 0 {
			base[i] = p.Hourly[0].C
		}
	}
	last := make([]float64, len(pools)) // последнее известное закрытие пула
	var out []Candle
	for _, t := range ts {
		var o, h, l, c, v float64
		n := 0
		for i := range pools {
			if base[i] <= 0 {
				continue
			}
			k := 100 / base[i] // множитель нормировки
			cd, ok := byTs[i][t]
			switch {
			case ok:
				last[i] = cd.C
			case last[i] > 0:
				cd = Candle{T: t, O: last[i], H: last[i], L: last[i], C: last[i]} // forward-fill
			default:
				continue // пул ещё не начал торговаться в этом окне
			}
			o += cd.O * k
			h += cd.H * k
			l += cd.L * k
			c += cd.C * k
			v += cd.V
			n++
		}
		if n > 0 {
			f := float64(n) // равновзвешенное среднее по пулам
			out = append(out, Candle{T: t, O: o / f, H: h / f, L: l / f, C: c / f, V: v})
		}
	}
	return out
}

// selectTrades возвращает сделки одного пула (?pool=<адрес>) или всех пулов (по умолчанию).
func selectTrades(sn *Snapshot, pool string) ([]Trade, bool) {
	var out []Trade
	found := pool == "" || pool == "all"
	for _, pd := range sn.Pools {
		if found && (pool == "" || pool == "all") || pd.Pool.Address == pool {
			out = append(out, pd.Trades...)
			if pd.Pool.Address == pool {
				found = true
			}
		}
	}
	return out, found
}

// flow — давление покупателей и продавцов (панель Trade flow).
// BuyRatio = buy_usd / (buy_usd + sell_usd).
func (s *server) flow(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	pool := r.URL.Query().Get("pool")
	trades, ok := selectTrades(sn, pool)
	if !ok {
		httpError(w, http.StatusNotFound, "пул не найден среди отслеживаемых")
		return
	}
	var buy, sell float64
	var from, to int64
	for _, t := range trades {
		if t.Kind == "buy" {
			buy += t.USD
		} else if t.Kind == "sell" {
			sell += t.USD
		}
		if from == 0 || t.Time < from {
			from = t.Time
		}
		if t.Time > to {
			to = t.Time
		}
	}
	ratio := 0.0
	if buy+sell > 0 {
		ratio = buy / (buy + sell)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": orAll(pool), "buy_volume_usd": buy, "sell_volume_usd": sell, "buy_ratio": ratio,
		"net_flow_usd": buy - sell, "trades_analyzed": len(trades), "from": from, "to": to,
		"note":       "считается по последним сделкам, которые отдаёт источник (до ~300 на пул)",
		"updated_at": sn.UpdatedAt.Unix(),
	})
}

// orAll подставляет "all", если пул не указан.
func orAll(p string) string {
	if p == "" {
		return "all"
	}
	return p
}

// volatility — панель Market volatility: 12 столбиков по 5 минут и текущее значение.
// Для каждого пула считается RV, затем берётся медиана по пулам (отдельно для каждого столбика).
func (s *server) volatility(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	var totals []float64
	perBucket := make([][]float64, volBuckets)
	for _, pd := range sn.Pools {
		t, b, ok := volStats(pd.Minute, sn.UpdatedAt.Unix())
		if !ok {
			continue
		}
		totals = append(totals, t*100)
		for i := range b {
			perBucket[i] = append(perBucket[i], b[i]*100)
		}
	}
	if len(totals) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "window": "1h"})
		return
	}
	series := make([]float64, volBuckets)
	for i := range series {
		series[i] = median(perBucket[i]) // медиана по пулам, в %
	}
	cur := median(totals)
	writeJSON(w, http.StatusOK, map[string]any{
		"available": true, "window": "1h", "bucket_seconds": volBucketSec,
		"current_pct": cur, "level": volLevel(cur), "series_pct": series,
		"pools_used": len(totals), "updated_at": sn.UpdatedAt.Unix(),
	})
}

// signals — таблица «Latest model signals» + агрегированная точность.
func (s *server) signals(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	if s.h.inf != nil {
		s.signalsML(w, sn)
		return
	}
	type row struct {
		PoolAddress string  `json:"pool_address"`
		Pool        string  `json:"pool"`
		Bias        string  `json:"bias"`
		Confidence  float64 `json:"confidence"`
		ProbUp      float64 `json:"prob_up"`
		Horizon     string  `json:"horizon"`
		Accuracy    float64 `json:"backtest_accuracy"`
		Samples     int     `json:"backtest_samples"`
		GeneratedAt int64   `json:"generated_at"`
		Model       string  `json:"model"`
	}
	rows := []row{}
	for _, pd := range sn.Pools {
		px := closes(pd.Hourly)
		s, ok := signalAt(px, len(px)-1)
		if !ok {
			continue
		}
		h, t := backtest(px)
		acc := 0.0
		if t > 0 {
			acc = float64(h) / float64(t)
		}
		rows = append(rows, row{pd.Pool.Address, pd.Pool.Name, s.Bias, s.Confidence, s.ProbUp, "1h", acc, t, sn.UpdatedAt.Unix(), "momentum-zscore-v1"})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Confidence > rows[j].Confidence })
	writeJSON(w, http.StatusOK, map[string]any{
		"model": "momentum-zscore-v1", "signals": rows, "updated_at": sn.UpdatedAt.Unix(),
	})
}

// wallets — «Wallet activity»: топ кошельков по объёму среди последних сделок.
// net_usd = buy_usd - sell_usd.
func (s *server) wallets(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	trades, ok := selectTrades(sn, r.URL.Query().Get("pool"))
	if !ok {
		httpError(w, http.StatusNotFound, "пул не найден среди отслеживаемых")
		return
	}
	limit := 10
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 100 {
		limit = v
	}
	type agg struct {
		Wallet   string  `json:"wallet"`
		Trades   int     `json:"trades"`
		BuyUSD   float64 `json:"buy_usd"`
		SellUSD  float64 `json:"sell_usd"`
		NetUSD   float64 `json:"net_usd"`
		Volume   float64 `json:"volume_usd"`
		LastSeen int64   `json:"last_seen"`
	}
	m := map[string]*agg{}
	for _, t := range trades {
		if t.Wallet == "" {
			continue
		}
		a := m[t.Wallet]
		if a == nil {
			a = &agg{Wallet: t.Wallet}
			m[t.Wallet] = a
		}
		a.Trades++
		if t.Kind == "buy" {
			a.BuyUSD += t.USD
		} else {
			a.SellUSD += t.USD
		}
		if t.Time > a.LastSeen {
			a.LastSeen = t.Time
		}
	}
	list := make([]*agg, 0, len(m))
	for _, a := range m {
		a.NetUSD = a.BuyUSD - a.SellUSD
		a.Volume = a.BuyUSD + a.SellUSD
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Volume > list[j].Volume })
	if len(list) > limit {
		list = list[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"wallets": list, "trades_analyzed": len(trades), "updated_at": sn.UpdatedAt.Unix(),
	})
}

// simulate — «Execution simulator»: оценка проскальзывания по модели x*y=k.
//
// Допущения: ликвидность делится поровну между сторонами (R = reserve_usd / 2),
// цена базового токена = P. Для пулов с концентрированной ликвидностью (CLMM)
// это грубая оценка.
//
//	fee    = defaultFeeBps / 10000
//	eff    = notional * (1 - fee)                  — сумма, реально входящая в пул
//	BUY:   tokens = (R/P) * eff / (R + eff);  impact = eff / (R + eff)
//	SELL:  tIn = notional/P; dy = tIn*(1-fee); Y = R/P
//	       outUSD = R * dy / (Y + dy);         impact = dy / (Y + dy)
//	exec   = notional / tokens (buy)  |  outUSD / tIn (sell)
//	slippage = |exec / P - 1|                      — полная стоимость с учётом комиссии
func (s *server) simulate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pool    string  `json:"pool"`
		Side    string  `json:"side"`
		SizeSol float64 `json:"size_sol"`
		SizeUSD float64 `json:"size_usd"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "некорректный JSON")
		return
	}
	sn := s.snap(w)
	if sn == nil {
		return
	}
	var pd *PoolData
	for i := range sn.Pools {
		if sn.Pools[i].Pool.Address == req.Pool {
			pd = &sn.Pools[i]
		}
	}
	if pd == nil {
		httpError(w, http.StatusNotFound, "пул не найден среди отслеживаемых")
		return
	}
	side := strings.ToLower(req.Side)
	if side != "buy" && side != "sell" {
		httpError(w, http.StatusBadRequest, "side: buy | sell")
		return
	}
	notional := req.SizeUSD // размер сделки в USD
	if notional <= 0 && req.SizeSol > 0 {
		if sn.SolPriceUSD <= 0 {
			httpError(w, http.StatusServiceUnavailable, "цена SOL недоступна, передайте size_usd")
			return
		}
		notional = req.SizeSol * sn.SolPriceUSD // SOL -> USD
	}
	if notional <= 0 {
		httpError(w, http.StatusBadRequest, "укажите size_sol или size_usd > 0")
		return
	}
	P := pd.Pool.PriceUSD
	R := pd.Pool.ReserveUSD / 2
	if P <= 0 || R <= 0 {
		httpError(w, http.StatusUnprocessableEntity, "нет данных о цене/резервах пула")
		return
	}
	fee := defaultFeeBps / 10000
	var exec, impact, out float64
	unit := "base_token"
	if side == "buy" {
		eff := notional * (1 - fee)
		impact = eff / (R + eff)
		out = (R / P) * eff / (R + eff)
		exec = notional / out
	} else {
		unit = "USD"
		tIn := notional / P
		dy := tIn * (1 - fee)
		Y := R / P
		impact = dy / (Y + dy)
		out = R * dy / (Y + dy)
		exec = out / tIn
	}
	var warnings []string
	if notional > 0.05*R {
		warnings = append(warnings, "размер сделки больше 5% резерва одной стороны — оценка неточна")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": pd.Pool.Name, "side": side, "model": "constant-product", "notional_usd": notional,
		"spot_price_usd": P, "est_exec_price_usd": exec, "price_impact_pct": impact * 100,
		"slippage_pct": math.Abs(exec/P-1) * 100, "fee_usd": notional * fee, "fee_bps": defaultFeeBps,
		"est_output": out, "output_unit": unit, "reserve_side_usd": R, "warnings": warnings,
	})
}

// ---------------------------------------------------------------------------
// main
// ---------------------------------------------------------------------------

// withCORS разрешает запросы с любого origin (фронтенд хранит base URL в браузере)
// и отвечает на preflight OPTIONS.
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// env возвращает переменную окружения или значение по умолчанию.
func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// dotenvValue reads one simple KEY=value entry without logging its contents.
func dotenvValue(path, key string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) != key {
			continue
		}
		return strings.Trim(strings.TrimSpace(parts[1]), "\\\"'")
	}
	return ""
}

// main настраивает маршруты, запускает фоновое обновление и HTTP-сервер.
// Переменные окружения: PORT (8080), TRACKED_POOLS (6), WEB_DIR (.).
func main() {
	n, err := strconv.Atoi(env("TRACKED_POOLS", strconv.Itoa(defaultTrackedPools)))
	if err != nil || n < 1 || n > 20 {
		n = defaultTrackedPools
	}
	proAPIKey := env("COINGECKO_PRO_API_KEY", dotenvValue(".env", "COINGECKO_PRO_API_KEY"))
	if proAPIKey == "" {
		log.Printf("COINGECKO_PRO_API_KEY отсутствует: time-ranged trades отключены; задайте env или .env")
	}
	h := &hub{
		g:     &gecko{http: &http.Client{Timeout: 15 * time.Second}, lim: newLimiter(requestsPerMinute), proLim: newLimiter(proRequestsPerMinute), proAPIKey: proAPIKey},
		n:     n,
		cache: map[string]cacheEntry{},
	}
	store, err := openSignalStore()
	if err != nil {
		log.Fatalf("signal database: %v", err)
	}
	defer store.db.Close()
	h.signals = store
	if u := os.Getenv("INFERENCE_URL"); u != "" { // например http://localhost:8001
		h.inf = &inferenceClient{base: u, http: &http.Client{Timeout: inferenceTimeout}}
		h.trk = newTracker()
		log.Printf("ML-инференс: %s", u)
	}
	go h.run(context.Background())

	s := &server{h: h}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/overview", s.overview)
	mux.HandleFunc("GET /api/pools", s.pools)
	mux.HandleFunc("GET /api/pools/{address}/ohlcv", s.ohlcv)
	mux.HandleFunc("GET /api/flow", s.flow)
	mux.HandleFunc("GET /api/flowseries", s.flowSeries)
	mux.HandleFunc("GET /api/volatility", s.volatility)
	mux.HandleFunc("GET /api/signals", s.signals)
	mux.HandleFunc("GET /api/signals/history", s.signalHistory)
	mux.HandleFunc("GET /api/signals/consensus", s.consensusHistory)
	mux.HandleFunc("GET /api/wallets", s.wallets)
	mux.HandleFunc("POST /api/simulate", s.simulate)
	mux.HandleFunc("POST /api/simulate/position", s.simulatePosition)
	mux.HandleFunc("POST /api/predict", s.predictNow)
	mux.HandleFunc("GET /api/microstructure", s.microstructure)
	mux.HandleFunc("POST /api/decision", s.decision)
	// фронтенд (index.html, app.js, styles.css) раздаётся из WEB_DIR
	mux.Handle("/", http.FileServer(http.Dir(env("WEB_DIR", "."))))

	addr := ":" + env("PORT", "8080")
	log.Printf("qMeridian backend listening on %s; tracking %d pools", addr, n)
	log.Fatal(http.ListenAndServe(addr, withCORS(mux)))
}
