// inference.go: вызов ML-моделей (PyTorch) через Python-сервис инференса
// и учёт живой точности прогнозов (сравнение прогноза с тем, что реально произошло).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// inferenceTimeout — максимум ожидания ответа сервиса инференса за один цикл.
	inferenceTimeout = 15 * time.Second
	// maxCandlesToSend — сколько последних минутных свечей отправляем на пул.
	maxCandlesToSend = 1000
	// maxPending — предел очереди прогнозов, ожидающих проверки.
	maxPending = 5000
)

// inferenceClient — HTTP-клиент к Python-сервису (server.py).
type inferenceClient struct {
	base string // например http://localhost:8001
	http *http.Client
}

// infItem — один пул во входном запросе: свечи до момента as_of включительно.
type infItem struct {
	Pool     string    `json:"pool"`
	AsOf     int64     `json:"as_of"` // unix-время начала последней ЗАВЕРШЁННОЙ минутной свечи
	Candles  []Candle  `json:"candles"`
	Flow     []flowBar `json:"flow"`      // покупки/продажи в USD по минутам
	FlowFrom int64     `json:"flow_from"` // с какого момента поток известен полностью
}

// flowBar - поток ордеров за одну минуту.
type flowBar struct {
	T            int64   `json:"t"`              // unix-время начала минуты
	Buy          float64 `json:"buy"`            // сумма покупок, USD
	Sell         float64 `json:"sell"`           // сумма продаж, USD
	TradeCount   int     `json:"trade_count"`    // число сделок buy и sell
	AvgTradeSize float64 `json:"avg_trade_size"` // средний размер сделки, USD
	MaxTradeSize float64 `json:"max_trade_size"` // самая крупная сделка, USD
}

// flowBars агрегирует сделки по минутам и возвращает сохранённую границу непрерывного покрытия.
// Формулы на минуту:
//
//	avg_trade_size = (buy + sell) / trade_count
//	max_trade_size = max(USD каждой сделки)
func flowBars(trades []Trade, asOf, coverageFrom int64) ([]flowBar, int64) {
	m := map[int64]*flowBar{} // ключ: начало минуты
	for _, tr := range trades {
		minute := tr.Time / 60 * 60 // округление вниз до минуты
		if minute > asOf || (tr.Kind != "buy" && tr.Kind != "sell") {
			continue
		}
		b := m[minute]
		if b == nil {
			b = &flowBar{T: minute}
			m[minute] = b
		}
		if tr.Kind == "buy" {
			b.Buy += tr.USD
		} else {
			b.Sell += tr.USD
		}
		b.TradeCount++
		b.MaxTradeSize = max(b.MaxTradeSize, tr.USD)
	}
	out := make([]flowBar, 0, len(m))
	for _, b := range m {
		b.AvgTradeSize = (b.Buy + b.Sell) / float64(b.TradeCount) // TradeCount >= 1
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	if coverageFrom <= 0 {
		coverageFrom = asOf + 60 // без успешной загрузки нельзя считать поток нулевым
	}
	return out, coverageFrom
}

// infResult — ответ сервиса по паре (пул, модель).
type infResult struct {
	Pool         string             `json:"pool"`
	Model        string             `json:"model"`
	Targets      map[string]float64 `json:"targets"`       // все выходы модели: имя таргета -> лог-доходность
	SignalTarget string             `json:"signal_target"` // какой выход считается торговым сигналом
	SignalValue  float64            `json:"signal_value"`  // предсказанная лог-доходность по signal_target
	HorizonMin   int                `json:"horizon_min"`   // горизонт сигнала в минутах
	Confidence   *float64           `json:"confidence"`    // P(знак верен) ~ Φ(|ŷ|/σ_resid), null если σ не задана
	Error        string             `json:"error"`
	Kind         string             `json:"kind"`        // return | direction | volatility | mfe | mae
	Unit         string             `json:"unit"`        // единица display: bp или %
	Display      map[string]float64 `json:"display"`     // значения в единицах отображения
	SignalSign   int                `json:"signal_sign"` // +1 лонг, -1 шорт, 0 нет направленного сигнала
}

// predict отправляет все пулы одним запросом и возвращает результаты по всем моделям.
func (c *inferenceClient) predict(ctx context.Context, items []infItem) ([]infResult, error) {
	body, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/predict", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("inference: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Results []infResult `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// Prediction — прогноз одной модели по одному пулу (то, что видит фронтенд).
type Prediction struct {
	PoolAddress    string             `json:"pool_address"`
	Pool           string             `json:"pool"`
	Model          string             `json:"model"`
	Bias           string             `json:"bias"`       // bullish (ŷ>0) / bearish (ŷ<0) / neutral (ŷ=0)
	Confidence     *float64           `json:"confidence"` // 0.5..1 или null
	Horizon        string             `json:"horizon"`    // например "1m"
	HorizonMin     int                `json:"horizon_min"`
	SignalTarget   string             `json:"signal_target"`
	ExpectedReturn float64            `json:"expected_return"` // лог-доходность по сигналу
	Targets        map[string]float64 `json:"targets"`
	Kind           string             `json:"kind"`
	Unit           string             `json:"unit"`
	Display        map[string]float64 `json:"display"`
	SignalSign     int                `json:"-"` // знак для проверки точности
	GeneratedAt    int64              `json:"generated_at"`
	AsOf           int64              `json:"as_of"`
	EntryPrice     float64            `json:"-"` // цена закрытия бара as_of, нужна для проверки
}

// sgn возвращает знак числа: +1, -1 или 0 (как np.sign).
func sgn(x float64) float64 {
	switch {
	case x > 0:
		return 1
	case x < 0:
		return -1
	}
	return 0
}

// priceAt — цена закрытия последней свечи с T <= ts (цена «переносится» через минуты без сделок).
func priceAt(c []Candle, ts int64) (float64, bool) {
	for i := len(c) - 1; i >= 0; i-- {
		if c[i].T <= ts {
			return c[i].C, c[i].C > 0
		}
	}
	return 0, false
}

// runInference готовит входы, вызывает сервис и превращает ответ в []Prediction.
// Ошибка сервиса не ломает снимок рынка: возвращается текст ошибки для API.
func (h *hub) runInference(ctx context.Context, data []PoolData, now time.Time, track bool) ([]Prediction, map[string]string, string) {
	if h.inf == nil {
		return nil, nil, ""
	}
	// as_of: начало последней завершённой минуты. floor(now/60)*60 - 60.
	asOf := now.Unix()/60*60 - 60
	var items []infItem
	byAddr := map[string]PoolData{}
	for _, pd := range data {
		byAddr[pd.Pool.Address] = pd
		var cs []Candle
		for _, c := range pd.Minute {
			if c.T <= asOf { // незавершённую текущую минуту не отправляем
				cs = append(cs, c)
			}
		}
		if len(cs) > maxCandlesToSend {
			cs = cs[len(cs)-maxCandlesToSend:]
		}
		if len(cs) > 0 {
			fb, from := flowBars(pd.Trades, asOf, pd.TradeCoverageFrom)
			items = append(items, infItem{Pool: pd.Pool.Address, AsOf: asOf, Candles: cs, Flow: fb, FlowFrom: from})
		}
	}
	if len(items) == 0 { // нечего отправлять: nil-список ушёл бы как "items": null и дал бы 422
		return nil, nil, "no minute candles available (check the log for minute-candle download errors)"
	}
	if track {
		if err := h.signals.evaluateConsensus(data, now.Unix()); err != nil {
			log.Printf("evaluate consensus outcomes: %v", err)
		}
	}
	cctx, cancel := context.WithTimeout(ctx, inferenceTimeout)
	defer cancel()
	res, err := h.inf.predict(cctx, items)
	if err != nil {
		log.Printf("inference: %v", err)
		return nil, nil, err.Error()
	}
	// сначала проверяем старые прогнозы, потом добавляем новые
	if track {
		h.trk.evaluate(data, now.Unix())
	}
	var preds []Prediction
	skipped := map[string]string{}
	for _, r := range res {
		if r.Error != "" {
			log.Printf("inference %s/%s: %s", r.Model, r.Pool, r.Error)
			skipped[r.Model+"|"+r.Pool] = r.Error
			continue
		}
		pd := byAddr[r.Pool]
		bias := "n/a" // volatility / mfe / mae не дают направления
		if r.Kind == "return" || r.Kind == "direction" {
			bias = "neutral"
			if r.SignalSign > 0 {
				bias = "bullish"
			} else if r.SignalSign < 0 {
				bias = "bearish"
			}
		}
		entry, _ := priceAt(pd.Minute, asOf)
		preds = append(preds, Prediction{
			PoolAddress: r.Pool, Pool: pd.Pool.Name, Model: r.Model, Bias: bias, Confidence: r.Confidence,
			Horizon: fmt.Sprintf("%dm", r.HorizonMin), HorizonMin: r.HorizonMin, SignalTarget: r.SignalTarget,
			ExpectedReturn: r.SignalValue, Targets: r.Targets, Kind: r.Kind, Unit: r.Unit, Display: r.Display, SignalSign: r.SignalSign, GeneratedAt: now.Unix(), AsOf: asOf, EntryPrice: entry,
		})
	}
	if track {
		h.trk.add(preds)
		if err := h.signals.save(preds); err != nil {
			log.Printf("save model signals: %v", err)
		}
	}
	if len(preds) == 0 { // ничего не получилось: объясняем причину, чтобы она была видна на фронтенде
		for _, r := range res {
			if r.Error != "" {
				return nil, skipped, fmt.Sprintf("models returned no predictions: %s", r.Error)
			}
		}
		return nil, skipped, "inference service returned an empty response (check models.json)"
	}
	return preds, skipped, ""
}

// ---------------------------------------------------------------------------
// Трекер живой точности
// ---------------------------------------------------------------------------

// pending — прогноз, ожидающий проверки.
type pending struct {
	Model, Pool string
	AsOf        int64
	HorizonMin  int
	Sign        float64 // sign(ŷ): +1 лонг, -1 шорт
	Entry       float64 // цена на момент прогноза
}

// modelStat — накопленная статистика одной модели.
type modelStat struct {
	Hits, Total int
	SumLogRet   float64 // Σ signal * ln(P_exit / P_entry): суммарная лог-доходность сделок
}

// tracker хранит очередь прогнозов и статистику по моделям.
type tracker struct {
	mu     sync.Mutex
	pend   []pending
	stats  map[string]*modelStat
	lastAt map[string]int64 // защита от дублей: model|pool|horizon -> последний as_of
}

// newTracker создаёт пустой трекер.
func newTracker() *tracker {
	return &tracker{stats: map[string]*modelStat{}, lastAt: map[string]int64{}}
}

// add ставит новые прогнозы в очередь проверки.
func (t *tracker) add(preds []Prediction) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range preds {
		if p.EntryPrice <= 0 || (p.Kind != "return" && p.Kind != "direction") {
			continue
		}
		prefix := "target_" + p.Kind + "_"
		for target, value := range p.Targets {
			if !strings.HasPrefix(target, prefix) || !strings.HasSuffix(target, "m") {
				continue
			}
			horizon, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(target, prefix), "m"))
			if err != nil || horizon <= 0 {
				continue
			}
			signal := sgn(value)
			if p.Kind == "direction" {
				switch {
				case value > 0.5:
					signal = 1
				case value < 0.5:
					signal = -1
				default:
					signal = 0
				}
			}
			key := p.Model + "|" + p.PoolAddress + "|" + strconv.Itoa(horizon)
			if signal == 0 || t.lastAt[key] == p.AsOf {
				continue
			}
			t.lastAt[key] = p.AsOf
			t.pend = append(t.pend, pending{p.Model, p.PoolAddress, p.AsOf, horizon, signal, p.EntryPrice})
		}
	}
	if len(t.pend) > maxPending {
		t.pend = t.pend[len(t.pend)-maxPending:]
	}
}

// evaluate проверяет прогнозы, чей горизонт уже прошёл.
// Прогноз «созрел», когда now >= as_of + (h+1)*60 (бар as_of+h*60 завершён).
// Результат: ret = ln(P_exit/P_entry); победа, если sign(ret) == sign(ŷ)
// (как is_won в вашем ноутбуке); вклад в доходность = sign(ŷ) * ret.
func (t *tracker) evaluate(pools []PoolData, now int64) {
	byAddr := map[string][]Candle{}
	for _, p := range pools {
		byAddr[p.Pool.Address] = p.Minute
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	keep := t.pend[:0]
	for _, p := range t.pend {
		if now < p.AsOf+int64(p.HorizonMin+1)*60 {
			keep = append(keep, p)
			continue
		}
		px, ok := priceAt(byAddr[p.Pool], p.AsOf+int64(p.HorizonMin)*60)
		if !ok {
			continue
		}
		ret := math.Log(px / p.Entry)
		statKey := trackerStatKey(p.Model, p.HorizonMin)
		st := t.stats[statKey]
		if st == nil {
			st = &modelStat{}
			t.stats[statKey] = st
		}
		st.Total++
		if sgn(ret) == p.Sign {
			st.Hits++
		}
		st.SumLogRet += p.Sign * ret
	}
	t.pend = keep
}

func trackerStatKey(model string, horizon int) string {
	return fmt.Sprintf("%s|%d", model, horizon)
}

// overall — accuracy по всем проверенным model/horizon наблюдениям для обзорной метрики.
func (t *tracker) overall() (float64, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	hits, total := 0, 0
	for _, s := range t.stats {
		hits += s.Hits
		total += s.Total
	}
	if total == 0 {
		return 0, 0
	}
	return float64(hits) / float64(total), total
}

// summary — статистика по каждой модели для API.
func (t *tracker) summary() []map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := []map[string]any{}
	for key, s := range t.stats {
		parts := strings.Split(key, "|")
		name, horizon := key, 0
		if len(parts) == 2 {
			name = parts[0]
			horizon, _ = strconv.Atoi(parts[1])
		}
		acc, avg := 0.0, 0.0
		if s.Total > 0 {
			acc = float64(s.Hits) / float64(s.Total)
			avg = s.SumLogRet / float64(s.Total) // средняя лог-доходность на сделку (без комиссий)
		}
		out = append(out, map[string]any{
			"model": name, "horizon_min": horizon, "evaluated": s.Total, "hits": s.Hits, "accuracy": acc,
			"avg_trade_log_return": avg, "total_log_return": s.SumLogRet,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i]["model"].(string) != out[j]["model"].(string) {
			return out[i]["model"].(string) < out[j]["model"].(string)
		}
		return out[i]["horizon_min"].(int) < out[j]["horizon_min"].(int)
	})
	return out
}

// signalsML — ответ /api/signals, когда подключены ML-модели.
func (s *server) signalsML(w http.ResponseWriter, sn *Snapshot) {
	preds := append([]Prediction{}, sn.Predictions...)
	conf := func(p Prediction) float64 {
		if p.Confidence != nil {
			return *p.Confidence
		}
		return 0
	}
	// сначала самые уверенные; без confidence — по модулю ожидаемой доходности
	sort.Slice(preds, func(i, j int) bool {
		if conf(preds[i]) != conf(preds[j]) {
			return conf(preds[i]) > conf(preds[j])
		}
		return math.Abs(preds[i].ExpectedReturn) > math.Abs(preds[j].ExpectedReturn)
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"source": "inference", "signals": preds, "models": s.h.trk.summary(), "combined": combinedSignalsForSnapshot(sn),
		"inference_error": sn.InferenceError, "skipped": sn.ModelErrors, "updated_at": sn.UpdatedAt.Unix(),
	})
}

func combinedSignalsForSnapshot(sn *Snapshot) []map[string]any {
	rows := []map[string]any{}
	seen := map[string]bool{}
	for _, p := range sn.Predictions {
		if seen[p.PoolAddress] {
			continue
		}
		seen[p.PoolAddress] = true
		for _, h := range []int{1, 3, 5, 10, 15, 30, 60} {
			rows = append(rows, map[string]any{"pool_address": p.PoolAddress, "pool": p.Pool, "as_of": p.AsOf, "signal": combinedModelSignal(sn, p.PoolAddress, h)})
		}
	}
	return rows
}

func (s *server) signalHistory(w http.ResponseWriter, r *http.Request) {
	rows, err := s.h.signals.history(r.URL.Query().Get("pool"), 100)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "signal history unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"signals": rows})
}

// queryInt читает целочисленный query-параметр; при пустом/некорректном значении возвращает def.
func queryInt(q url.Values, key string, def int) int {
	v, err := strconv.Atoi(q.Get(key))
	if err != nil {
		return def
	}
	return v
}

func queryFloat(q url.Values, key string, def float64) float64 {
	v, err := strconv.ParseFloat(q.Get(key), 64)
	if err != nil {
		return def
	}
	return v
}

// consensusHistory — GET /api/signals/consensus.
// Параметры (все необязательные): pool, side (buy|sell|neutral), result (pending|hit|miss|neutral),
// minScore (мин. |score|, 0 = без ограничения), horizon (минуты), limit (1..500), offset.
func (s *server) consensusHistory(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	result, err := s.h.signals.consensusHistory(consensusHistoryFilter{
		Pool:     query.Get("pool"),
		Side:     query.Get("side"),
		Result:   query.Get("result"),
		MinScore: queryFloat(query, "minScore", 0), // 0 => условие ABS(score) >= 0 всегда истинно
		Limit:    queryInt(query, "limit", 100),    // 100 => значение по умолчанию (в store проверяется диапазон)
		Offset:   queryInt(query, "offset", 0),
		Horizon:  queryInt(query, "horizon", 0), // 0 => все горизонты
	}, 100)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "consensus history unavailable")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// predictNow - POST /api/predict {"pool": "<адрес>" | "all"}: запуск моделей по запросу.
// Для одного пула минутные свечи запрашиваются заново, чтобы прогноз был по свежей цене;
// для "all" берутся свечи из последнего снимка (иначе не уложиться в лимит запросов).
// Такие прогнозы не попадают в статистику точности (track=false).
func (s *server) predictNow(w http.ResponseWriter, r *http.Request) {
	if s.h.inf == nil {
		httpError(w, http.StatusServiceUnavailable, "ML-инференс не подключён: задайте INFERENCE_URL")
		return
	}
	sn := s.snap(w)
	if sn == nil {
		return
	}
	var req struct {
		Pool string `json:"pool"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req) // пустое тело = все пулы
	var data []PoolData
	for _, pd := range sn.Pools {
		if req.Pool == "" || req.Pool == "all" || pd.Pool.Address == req.Pool {
			data = append(data, pd)
		}
	}
	if len(data) == 0 {
		httpError(w, http.StatusNotFound, "пул не найден среди отслеживаемых")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if len(data) == 1 && req.Pool != "" && req.Pool != "all" {
		if fresh, err := s.h.g.fetchOHLCV(ctx, req.Pool, "minute", 1, maxCandlesToSend); err == nil && len(fresh) > 0 {
			data[0].Minute = fresh
		}
	}
	now := time.Now()
	preds, _, msg := s.h.runInference(ctx, data, now, false)
	if preds == nil {
		preds = []Prediction{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"predictions": preds, "inference_error": msg, "generated_at": now.Unix()})
}
