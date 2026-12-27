// qMeridian backend: JSON API for Solana analytics (pools, trade flow,
// volatility, model signals, execution simulator, wallets).
// Data source: poolsvc (on-chain swaps); candles are built from trades.
// Tracked pools are selected explicitly by address (POOL_ADDRESSES), not by volume ranking.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// Constants
// ---------------------------------------------------------------------------

const (
	// maxTrackedPools — предел числа адресов в POOL_ADDRESSES.
	maxTrackedPools = 30
	// refreshInterval — pause between data snapshot refresh cycles.
	refreshInterval = 90 * time.Second
	// syncInterval — как часто забираем новые сделки из poolsvc.
	syncInterval = 5 * time.Second
	// defaultFeeBps — pool fee in basis points (25 bps = 0.25%) used by the simulator.
	defaultFeeBps = 25.0
	// momentumBars — how many hourly bars back the price momentum is computed over.
	momentumBars = 6
	// volWindowBars — window (in hourly bars) used to estimate σ of hourly returns.
	volWindowBars = 24
	// momentumShrink — z-score "shrinkage" factor so the probability is not overconfident.
	momentumShrink = 0.5
	// neutralEdge — neutral zone: |P(up) - 0.5| < neutralEdge => signal is neutral.
	neutralEdge = 0.05
	// volBuckets / volBucketSec — 12 bars of 5 minutes = the last hour for the volatility chart.
	volBuckets   = 12
	volBucketSec = 300
)

// ---------------------------------------------------------------------------
// Domain types
// ---------------------------------------------------------------------------

// Candle — a single OHLCV candle (prices and volume in USD); T is the unix time of the candle start.
type Candle struct {
	T int64   `json:"t"`
	O float64 `json:"o"`
	H float64 `json:"h"`
	L float64 `json:"l"`
	C float64 `json:"c"`
	V float64 `json:"v"`
}

// Pool — liquidity pool metadata.
type Pool struct {
	Address        string  `json:"address"`
	Name           string  `json:"name"`
	Dex            string  `json:"dex"`
	PriceUSD       float64 `json:"price_usd"`        // base token price
	ReserveUSD     float64 `json:"reserve_usd"`      // total pool liquidity in USD
	Volume1h       float64 `json:"volume_1h_usd"`    // 1h volume
	Volume24h      float64 `json:"volume_24h_usd"`   // 24h volume
	Buys24h        int     `json:"buys_24h"`         // number of buys in 24h
	Sells24h       int     `json:"sells_24h"`        // number of sells in 24h
	PriceChange24h float64 `json:"price_change_24h"` // 24h price change, %
}

// Trade — a single trade in a pool.
type Trade struct {
	Time   int64   `json:"time"`
	Kind   string  `json:"kind"` // "buy" or "sell" (relative to the base token)
	USD    float64 `json:"usd"`
	Wallet string  `json:"wallet"`
	Hash   string  `json:"hash"`
}

// PoolData — everything we keep in memory for one pool.
type PoolData struct {
	Pool              Pool
	Hourly            []Candle // hourly candles (for signals and model accuracy)
	Minute            []Candle // minute candles (for realized volatility over the last hour)
	Trades            []Trade  // accumulated recent trades (for flow and wallets)
	TradeCoverageFrom int64    // first minute from which the trade stream is known to be continuous
	TradeUpdatedAt    int64    // time of the last successful trades update
}

// Snapshot — a consistent market snapshot read by the HTTP handlers.
type Snapshot struct {
	UpdatedAt      time.Time
	SolPriceUSD    float64
	Pools          []PoolData
	Predictions    []Prediction      // ML model predictions (empty if the inference service is not connected)
	InferenceError string            // error from the last inference service call
	ModelErrors    map[string]string // reasons a prediction was skipped: "model|pool" -> text
}

// ---------------------------------------------------------------------------
// Request rate limiter (token bucket)
// ---------------------------------------------------------------------------

// limiter hands out "tokens": one token = one permitted request to an external API.
// ---------------------------------------------------------------------------
// Analytics: returns, volatility, model signal, backtest
// ---------------------------------------------------------------------------

// closes extracts closing prices from candles.
func closes(c []Candle) []float64 {
	out := make([]float64, len(c))
	for i := range c {
		out[i] = c[i].C
	}
	return out
}

// logReturns computes log returns: r_i = ln(P_i / P_{i-1}).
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

// stdDev — sample standard deviation: sqrt( Σ(x-mean)² / (n-1) ).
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

// median — median of a set of numbers (for even n, the mean of the two middle values).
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

// normCDF — N(0,1) cumulative distribution function: Φ(z) = 0.5 * (1 + erf(z / √2)).
func normCDF(z float64) float64 { return 0.5 * (1 + math.Erf(z/math.Sqrt2)) }

// Signal — model output for a single point in time.
type Signal struct {
	ProbUp     float64 // estimated probability that the price rises on the next bar
	Bias       string  // bullish / bearish / neutral
	Confidence float64 // max(P(up), 1-P(up)), range 0.5..1
}

// signalAt builds a signal from prices px[0..i] without looking into the future.
//   - σ      = stdDev(log returns over the last volWindowBars bars)
//   - r_k    = ln(P_i / P_{i-k}), k = momentumBars (momentum)
//   - z      = r_k / (σ * √k)   (momentum in units of expected dispersion over k bars)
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

// backtest — walk-forward check: at each bar i a signal is built only from
// data up to i and its direction is compared with the actual move P_{i+1} vs P_i.
// Neutral signals are not counted. Accuracy = hits / total.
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

// volStats computes realized volatility over the last hour from minute candles.
//   - total RV = sqrt( Σ r² ) over the hour's log returns r
//   - per 5-minute window: RV_b = sqrt( Σ r² in the window )
//
// Results are fractions (0.01 = 1%). ok=false if there is too little data.
func volStats(c []Candle, now int64) (total float64, buckets [volBuckets]float64, ok bool) {
	cutoff := now - volBuckets*volBucketSec // start of the one-hour window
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

// volLevel maps hourly RV (in %) to a level 1..5 for the LOW..HIGH indicator.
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
// Hub: background snapshot refresh + data from poolsvc
// ---------------------------------------------------------------------------

// hub holds the latest snapshot and refreshes it in the background.
type hub struct {
	src     *source  // сделки из poolsvc
	addrs   []string // addresses of the pools we track (order is preserved)
	n       int      // number of tracked pools (len(addrs))
	mu      sync.RWMutex
	snap    *Snapshot
	inf     *inferenceClient // nil if INFERENCE_URL is not set
	trk     *tracker         // live accuracy tracking of predictions
	signals *signalStore     // persistent history of model outputs and the overall signal
}

// snapshot returns the current snapshot (nil until the first cycle completes).
func (h *hub) snapshot() *Snapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.snap
}

// run забирает сделки из poolsvc и обновляет снимок, пока не отменён ctx.
func (h *hub) run(ctx context.Context) {
	ticker := time.NewTicker(syncInterval)
	defer ticker.Stop()
	var inferred time.Time // когда последний раз вызывали модели
	for {
		if err := h.src.sync(ctx); err != nil {
			log.Printf("poolsvc: %v", err)
		} else {
			inferred = h.refresh(ctx, inferred)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// refresh строит новый снимок и возвращает время последнего вызова моделей.
func (h *hub) refresh(ctx context.Context, inferred time.Time) time.Time {
	now := time.Now()
	pd, ok := h.src.poolData(now.Unix())
	if !ok { // истории ещё нет или поток прерван: оставляем прежний снимок
		return inferred
	}
	data := []PoolData{pd}
	next := &Snapshot{UpdatedAt: now, SolPriceUSD: pd.Pool.PriceUSD, Pools: data}
	prev := h.snapshot()
	// Модели вызываем раз в refreshInterval, а без прогнозов повторяем на каждом цикле.
	if prev == nil || len(prev.Predictions) == 0 || now.Sub(inferred) >= refreshInterval {
		next.Predictions, next.ModelErrors, next.InferenceError = h.runInference(ctx, data, now, true)
		inferred = now
	} else {
		next.Predictions, next.ModelErrors, next.InferenceError = prev.Predictions, prev.ModelErrors, prev.InferenceError
	}
	h.mu.Lock()
	h.snap = next
	h.mu.Unlock()
	return inferred
}

// ---------------------------------------------------------------------------
// HTTP handlers
// ---------------------------------------------------------------------------

// server groups the hub and the handlers.
type server struct{ h *hub }

// writeJSON sends v as JSON with status code code.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// httpError sends an error in the form {"error": "..."}.
func httpError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// snap returns the snapshot, or replies 503 if data has not been loaded yet.
func (s *server) snap(w http.ResponseWriter) *Snapshot {
	sn := s.h.snapshot()
	if sn == nil {
		httpError(w, http.StatusServiceUnavailable, "warming_up: data is still loading, retry in a few seconds")
	}
	return sn
}

// health — liveness check; the frontend uses it for the "API CONNECTED" status.
func (s *server) health(w http.ResponseWriter, r *http.Request) {
	sn := s.h.snapshot()
	resp := map[string]any{"status": "ok", "source": "poolsvc", "ready": sn != nil}
	if sn != nil {
		resp["updated_at"] = sn.UpdatedAt.Unix()
	}
	writeJSON(w, http.StatusOK, resp)
}

// overview — the four top cards: volume, active pools, median volatility, model accuracy.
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
		totalVol += pd.Pool.Volume24h // sum of 24h volumes of the tracked pools
		if pd.Pool.Buys24h+pd.Pool.Sells24h > 0 {
			active++ // a pool is active if it had trades in the last 24h
		}
		if rv, _, ok := volStats(pd.Minute, sn.UpdatedAt.Unix()); ok {
			vols = append(vols, rv*100) // fraction -> percent
		}
		h, t := backtest(closes(pd.Hourly))
		hits += h
		total += t
	}
	var acc *float64
	if total > 0 {
		a := float64(hits) / float64(total) // accuracy = correct directions / all non-neutral signals
		acc = &a
	}
	accSource := "baseline_backtest"
	if s.h.trk != nil { // ML is connected: only live prediction accuracy; null until some are verified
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

// pools — list of tracked pools (for the "All pools" dropdown).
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

// ohlcv — candles for the chart. address = "all" gives a combined view across all pools:
// volume is summed, price is an equal-weighted index (start = 100).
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
	// allowed aggregation values per timeframe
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
		httpError(w, http.StatusBadRequest, fmt.Sprintf("aggregate for %s: %v", tf, aggs))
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
	if addr != s.h.src.pool {
		httpError(w, http.StatusNotFound, "пул не отслеживается")
		return
	}
	// Длина свечи в секундах: базовый интервал * aggregate.
	unit := map[string]int64{"minute": 60, "hour": 3600, "day": daySec}
	candles := s.h.src.candles(unit[tf]*int64(agg), limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": addr, "timeframe": tf, "aggregate": agg, "price_unit": "USD", "volume_unit": "USD", "candles": candles,
	})
}

// aggregateIndex builds combined hourly candles across all pools.
// For each pool, prices are normalized: x' = x / C_first * 100 (C_first — first close),
// and missing hours are filled with the last close (flat candle, volume 0).
// Index price at hour t = mean of x' across pools, volume = sum of volumes.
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
	base := make([]float64, len(pools)) // C_first of each pool
	for i, p := range pools {
		byTs[i] = map[int64]Candle{}
		for _, c := range p.Hourly {
			byTs[i][c.T] = c
		}
		if len(p.Hourly) > 0 {
			base[i] = p.Hourly[0].C
		}
	}
	last := make([]float64, len(pools)) // last known close of each pool
	var out []Candle
	for _, t := range ts {
		var o, h, l, c, v float64
		n := 0
		for i := range pools {
			if base[i] <= 0 {
				continue
			}
			k := 100 / base[i] // normalization multiplier
			cd, ok := byTs[i][t]
			switch {
			case ok:
				last[i] = cd.C
			case last[i] > 0:
				cd = Candle{T: t, O: last[i], H: last[i], L: last[i], C: last[i]} // forward-fill
			default:
				continue // the pool has not started trading in this window yet
			}
			o += cd.O * k
			h += cd.H * k
			l += cd.L * k
			c += cd.C * k
			v += cd.V
			n++
		}
		if n > 0 {
			f := float64(n) // equal-weighted mean across pools
			out = append(out, Candle{T: t, O: o / f, H: h / f, L: l / f, C: c / f, V: v})
		}
	}
	return out
}

// selectTrades returns the trades of one pool (?pool=<address>) or of all pools (default).
// The bool is false if the requested pool is not among the tracked ones.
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

// flow — buyer vs seller pressure (the Trade flow panel).
// BuyRatio = buy_usd / (buy_usd + sell_usd).
func (s *server) flow(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	pool := r.URL.Query().Get("pool")
	trades, ok := selectTrades(sn, pool)
	if !ok {
		httpError(w, http.StatusNotFound, "pool not found among tracked pools")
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
		"note":       "computed from the recent trades retained in memory (up to the last 24h)",
		"updated_at": sn.UpdatedAt.Unix(),
	})
}

// orAll substitutes "all" when no pool is specified.
func orAll(p string) string {
	if p == "" {
		return "all"
	}
	return p
}

// volatility — the Market volatility panel: 12 bars of 5 minutes and the current value.
// RV is computed for each pool, then the median across pools is taken (separately for each bar).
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
		series[i] = median(perBucket[i]) // median across pools, in %
	}
	cur := median(totals)
	writeJSON(w, http.StatusOK, map[string]any{
		"available": true, "window": "1h", "bucket_seconds": volBucketSec,
		"current_pct": cur, "level": volLevel(cur), "series_pct": series,
		"pools_used": len(totals), "updated_at": sn.UpdatedAt.Unix(),
	})
}

// signals — the "Latest model signals" table + aggregated accuracy.
func (s *server) signals(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	if s.h.inf != nil {
		s.signalsML(w, sn)
		return
	}
	// row — one line of the signals table (baseline momentum model)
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

// wallets — "Wallet activity": top wallets by volume among the recent trades.
// net_usd = buy_usd - sell_usd.
func (s *server) wallets(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	trades, ok := selectTrades(sn, r.URL.Query().Get("pool"))
	if !ok {
		httpError(w, http.StatusNotFound, "pool not found among tracked pools")
		return
	}
	limit := 10
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 100 {
		limit = v
	}
	// agg — per-wallet aggregate of trades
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

// simulate — "Execution simulator": slippage estimate using the x*y=k model.
//
// Assumptions: liquidity is split equally between the sides (R = reserve_usd / 2),
// base token price = P. For concentrated-liquidity pools (CLMM)
// this is a rough estimate.
//
//	fee    = defaultFeeBps / 10000
//	eff    = notional * (1 - fee)                  — amount actually entering the pool
//	BUY:   tokens = (R/P) * eff / (R + eff);  impact = eff / (R + eff)
//	SELL:  tIn = notional/P; dy = tIn*(1-fee); Y = R/P
//	       outUSD = R * dy / (Y + dy);         impact = dy / (Y + dy)
//	exec   = notional / tokens (buy)  |  outUSD / tIn (sell)
//	slippage = |exec / P - 1|                      — full cost including the fee
func (s *server) simulate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pool    string  `json:"pool"`
		Side    string  `json:"side"`
		SizeSol float64 `json:"size_sol"`
		SizeUSD float64 `json:"size_usd"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid JSON")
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
		httpError(w, http.StatusNotFound, "pool not found among tracked pools")
		return
	}
	side := strings.ToLower(req.Side)
	if side != "buy" && side != "sell" {
		httpError(w, http.StatusBadRequest, "side: buy | sell")
		return
	}
	notional := req.SizeUSD // trade size in USD
	if notional <= 0 && req.SizeSol > 0 {
		if sn.SolPriceUSD <= 0 {
			httpError(w, http.StatusServiceUnavailable, "SOL price unavailable, pass size_usd")
			return
		}
		notional = req.SizeSol * sn.SolPriceUSD // SOL -> USD
	}
	if notional <= 0 {
		httpError(w, http.StatusBadRequest, "specify size_sol or size_usd > 0")
		return
	}
	P := pd.Pool.PriceUSD
	R := pd.Pool.ReserveUSD / 2
	if P <= 0 || R <= 0 {
		httpError(w, http.StatusUnprocessableEntity, "no price/reserve data for the pool")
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
		warnings = append(warnings, "trade size is more than 5% of one side's reserve — the estimate is inaccurate")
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

// withCORS allows requests from any origin (the frontend stores the base URL in the browser)
// and answers preflight OPTIONS requests.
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

// env returns an environment variable or the default value.
func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// dotenvValue reads one simple KEY=value entry without logging its contents.
func dotenvValue(path, key string) string {
	data, err := os.ReadFile(path) // содержимое .env
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, found := strings.Cut(line, "=") // ключ и значение вокруг первого "="
		if !found || strings.TrimSpace(k) != key {
			continue
		}
		v = strings.TrimSpace(v)
		// Значение в кавычках берём до закрывающей кавычки.
		if len(v) > 1 && (v[0] == '"' || v[0] == '\'') {
			if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
				return v[1 : 1+end]
			}
		}
		// Комментарий начинается с "#" после пробела или табуляции.
		for i := 1; i < len(v); i++ {
			if v[i] == '#' && (v[i-1] == ' ' || v[i-1] == '\t') {
				return strings.TrimSpace(v[:i])
			}
		}
		return v
	}
	return ""
}

// parsePoolAddresses splits a comma/whitespace-separated list of pool addresses,
// removes empty entries and duplicates (keeping the first occurrence, so the
// configured order is preserved) and caps the list at maxTrackedPools.
// Solana addresses are case-sensitive, so they are not lowercased.
func parsePoolAddresses(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	seen := map[string]bool{}
	var out []string
	for _, f := range fields {
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
		if len(out) == maxTrackedPools {
			log.Printf("POOL_ADDRESSES: only the first %d addresses are used", maxTrackedPools)
			break
		}
	}
	return out
}

// main sets up routes, starts the background refresh and the HTTP server.
// Environment variables: PORT (8080), POOL_ADDRESSES (required, comma-separated
// pool addresses; may also be set in .env), POOLSVC_URL, WEB_DIR (.),
// INFERENCE_URL (optional).
func main() {
	addrs := parsePoolAddresses(env("POOL_ADDRESSES", dotenvValue(".env", "POOL_ADDRESSES")))
	if len(addrs) == 0 {
		log.Fatalf("POOL_ADDRESSES is required: comma-separated Solana pool addresses (set env or .env)")
	}
	// Адрес poolsvc; он собирает один пул - первый из POOL_ADDRESSES.
	poolsvcURL := strings.TrimRight(env("POOLSVC_URL", dotenvValue(".env", "POOLSVC_URL")), "/")
	if poolsvcURL == "" {
		poolsvcURL = "http://127.0.0.1:8090"
	}
	if len(addrs) > 1 {
		log.Printf("poolsvc отдаёт один пул: используется только %s", addrs[0])
		addrs = addrs[:1]
	}
	// POOL_FEE — комиссия пула долей; 0.0004 подходит для пула с комиссией 0.04%.
	poolFee, err := strconv.ParseFloat(env("POOL_FEE", "0.0004"), 64)
	if err != nil || poolFee < 0 || poolFee >= 0.5 {
		log.Fatalf("POOL_FEE: ожидается доля, например 0.0004")
	}
	h := &hub{
		src: &source{fee: poolFee, url: poolsvcURL, pool: addrs[0], name: env("POOL_NAME", "SOL/USDC"),
			http: &http.Client{Timeout: 30 * time.Second}},
		addrs: addrs,
		n:     len(addrs),
	}
	store, err := openSignalStore()
	if err != nil {
		log.Fatalf("signal database: %v", err)
	}
	defer store.db.Close()
	h.signals = store
	if u := os.Getenv("INFERENCE_URL"); u != "" { // e.g. http://localhost:8001
		h.inf = &inferenceClient{base: u, http: &http.Client{Timeout: inferenceTimeout}}
		h.trk = newTracker()
		log.Printf("ML inference: %s", u)
	}
	go h.run(context.Background())

	s := &server{h: h}
	mux := http.NewServeMux()
	// live — relays real-time trades to browsers; only these origins may connect.
	live := newLiveHub(env("WS_ALLOWED_ORIGINS", "http://localhost:3000"))
	// Живая лента: ws-адрес получается из http-адреса заменой префикса http на ws.
	go runPoolsvcStream(context.Background(), "ws"+strings.TrimPrefix(poolsvcURL, "http")+"/ws", addrs[0], live)
	mux.HandleFunc("GET /api/ws/trades", live.serveWS)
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
	// the frontend (index.html, app.js, styles.css) is served from WEB_DIR
	mux.Handle("/", http.FileServer(http.Dir(env("WEB_DIR", "."))))

	addr := ":" + env("PORT", "8080")
	log.Printf("qMeridian backend listening on %s; tracking %d pools", addr, len(addrs))
	log.Fatal(http.ListenAndServe(addr, withCORS(mux)))
}
