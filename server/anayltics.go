// analytics.go: микроструктурная аналитика пула и оценка качества исполнения.
//
//	GET  /api/microstructure            - сканер дисбаланса по всем пулам
//	GET  /api/microstructure?pool=ADDR  - подробная картина по одному пулу
//	POST /api/decision                  - стоит ли входить с учётом комиссий и slippage
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
)

const (
	// defaultLatencySec - задержка от котировки до исполнения (подпись, отправка, подтверждение), сек.
	defaultLatencySec = 15.0
	// defaultToleranceBps - дрейф цены против нас (bps), выше которого исполнение считаем неблагоприятным.
	defaultToleranceBps = 20.0
	// depthWarnShare - доля глубины одной стороны пула, выше которой предупреждаем о размере ордера.
	depthWarnShare = 0.01
	// adverseElevated - вероятность неблагоприятного исполнения, выше которой риск считается повышенным.
	adverseElevated = 0.25
)

// flowWindowsSec - окна анализа потока: 5, 15 и 60 минут.
var flowWindowsSec = []int64{300, 900, 3600}

// costSizesUSD - размеры сделок для кривой издержек исполнения.
var costSizesUSD = []float64{100, 1000, 10000, 100000}

// FlowWindow - агрегаты потока сделок за окно.
type FlowWindow struct {
	WindowSec int64   `json:"window_sec"`
	BuyUSD    float64 `json:"buy_usd"`
	SellUSD   float64 `json:"sell_usd"`
	Buys      int     `json:"buys"`
	Sells     int     `json:"sells"`
	TFI       float64 `json:"tfi"`     // trade flow imbalance, -1..+1
	Z         float64 `json:"z"`       // сила дисбаланса в «сигмах» случайного потока
	Partial   bool    `json:"partial"` // источник отдаёт не все сделки: окно покрыто не полностью
}

// flowStats считает поток за последние win секунд.
//   - TFI = (buy - sell) / (buy + sell): доля перекоса объёма
//   - z   = (buy - sell) / sqrt(Σ v_i²): при случайном знаке каждой сделки (±v_i)
//     дисперсия чистого потока равна Σ v_i², поэтому z показывает, насколько перекос
//     отличается от «монетки». |z| < 1 слабый, 1..2 умеренный, >= 2 сильный.
func flowStats(trades []Trade, now, win int64) FlowWindow {
	w := FlowWindow{WindowSec: win}
	var sumSq float64
	oldest := now
	for _, t := range trades {
		if t.Time < oldest {
			oldest = t.Time
		}
		if t.Time < now-win {
			continue
		}
		switch t.Kind {
		case "buy":
			w.BuyUSD += t.USD
			w.Buys++
		case "sell":
			w.SellUSD += t.USD
			w.Sells++
		default:
			continue
		}
		sumSq += t.USD * t.USD
	}
	if tot := w.BuyUSD + w.SellUSD; tot > 0 {
		w.TFI = (w.BuyUSD - w.SellUSD) / tot
	}
	if sumSq > 0 {
		w.Z = (w.BuyUSD - w.SellUSD) / math.Sqrt(sumSq)
	}
	w.Partial = oldest > now-win // самая старая сделка новее начала окна
	return w
}

// imbalance переводит z в сторону и силу дисбаланса.
func imbalance(z float64) (side, strength string) {
	a := math.Abs(z)
	switch {
	case a < 1:
		return "balanced", "weak"
	case a < 2:
		strength = "moderate"
	default:
		strength = "strong"
	}
	if z > 0 {
		return "buy", strength
	}
	return "sell", strength
}

// displacementPct - смещение цены (в %), которое даёт один лишь чистый поток net (USD)
// в пуле x*y=k с резервом одной стороны R.
//   - p = net / R
//   - net >= 0 (покупка базового токена): цена умножается на (1+p)²
//   - net <  0 (продажа):                 цена умножается на 1/(1+|p|)²
func displacementPct(net, R float64) float64 {
	if R <= 0 {
		return 0
	}
	p := math.Abs(net) / R
	if net >= 0 {
		return ((1+p)*(1+p) - 1) * 100
	}
	return (1/((1+p)*(1+p)) - 1) * 100
}

// cpmmQuote - котировка в пуле x*y=k: цена исполнения и ценовой импакт (доля).
//   - eff    = notional * (1 - fee)            сумма, реально входящая в пул
//   - buy:   tokens = (R/P) * eff / (R + eff);  exec = notional / tokens
//   - sell:  tIn = notional / P; dy = tIn*(1-fee); out = R*dy / (R/P + dy); exec = out / tIn
//   - impact = eff / (R + eff) для покупки, dy / (R/P + dy) для продажи
func cpmmQuote(P, R, notional float64, side string, fee float64) (exec, impact float64) {
	if side == "buy" {
		eff := notional * (1 - fee)
		impact = eff / (R + eff)
		tokens := (R / P) * eff / (R + eff)
		return notional / tokens, impact
	}
	tIn := notional / P
	dy := tIn * (1 - fee)
	Y := R / P
	return (R * dy / (Y + dy)) / tIn, dy / (Y + dy)
}

// costBps - полная стоимость исполнения относительно спот-цены в bps: |exec/P - 1| * 10000.
func costBps(P, exec float64) float64 { return math.Abs(exec/P-1) * 1e4 }

// adverseProb - вероятность неблагоприятного исполнения (только дрейф цены).
//   - σ_1m = RV_1h / sqrt(60)          дисперсия за минуту из часовой реализованной волатильности
//   - σ_L  = σ_1m * sqrt(latency / 60) разброс цены за время до исполнения
//   - P    = 1 - Φ(tolerance / σ_L)    шанс, что цена уйдёт против нас дальше допуска
//
// Модель гауссова и не учитывает скачки; проскальзывание из-за глубины считается отдельно.
func adverseProb(sigma1m, latencySec, tolBps float64) (float64, bool) {
	sL := sigma1m * math.Sqrt(latencySec/60)
	if sL <= 0 {
		return 0, false
	}
	return 1 - normCDF(tolBps/1e4/sL), true
}

// flowWindows считает все окна потока для пула.
func flowWindows(pd *PoolData, now int64) []FlowWindow {
	out := make([]FlowWindow, 0, len(flowWindowsSec))
	for _, w := range flowWindowsSec {
		out = append(out, flowStats(pd.Trades, now, w))
	}
	return out
}

// findPool ищет отслеживаемый пул по адресу.
func findPool(sn *Snapshot, addr string) *PoolData {
	for i := range sn.Pools {
		if sn.Pools[i].Pool.Address == addr {
			return &sn.Pools[i]
		}
	}
	return nil
}

func predictionUnit(kind, unit string) string {
	if unit != "" {
		return unit
	}
	switch kind {
	case "direction", "volatility":
		return "%"
	default:
		return "bp"
	}
}

// forecastValues отдаёт display-единицы; если сервис инференса не прислал display,
// переводит сырые model targets в bp или проценты для фронтенда.
func forecastValues(p Prediction) map[string]float64 {
	if len(p.Display) > 0 {
		return p.Display
	}
	unit := predictionUnit(p.Kind, p.Unit)
	out := make(map[string]float64, len(p.Targets))
	for key, value := range p.Targets {
		switch {
		case p.Kind == "direction":
			if value >= 0 && value <= 1 {
				value *= 100
			}
		case unit == "bp":
			value *= 10000
		case unit == "%" && math.Abs(value) <= 1:
			value *= 100
		}
		out[key] = value
	}
	return out
}

// poolForecast собирает прогнозы по пулу: ML-модели (значения в единицах отображения) или baseline.
// skipped - модели, которые не смогли посчитаться для этого пула, с причиной.
func poolForecast(sn *Snapshot, pd *PoolData) map[string]any {
	models := []map[string]any{}
	for _, p := range sn.Predictions {
		if p.PoolAddress != pd.Pool.Address {
			continue
		}
		models = append(models, map[string]any{"model": p.Model, "kind": p.Kind, "unit": predictionUnit(p.Kind, p.Unit), "bias": p.Bias,
			"confidence": p.Confidence, "signal_target": p.SignalTarget, "values": forecastValues(p)})
	}
	skipped := []map[string]string{}
	for k, msg := range sn.ModelErrors {
		if parts := strings.SplitN(k, "|", 2); len(parts) == 2 && parts[1] == pd.Pool.Address {
			skipped = append(skipped, map[string]string{"model": parts[0], "reason": msg})
		}
	}
	sort.Slice(skipped, func(i, j int) bool { return skipped[i]["model"] < skipped[j]["model"] })
	if len(models) > 0 || len(skipped) > 0 {
		return map[string]any{"source": "inference", "models": models, "skipped": skipped,
			"combined": combinedModelSignal(sn, pd.Pool.Address, 5)}
	}
	px := closes(pd.Hourly)
	if sig, ok := signalAt(px, len(px)-1); ok {
		return map[string]any{"source": "baseline", "models": []map[string]any{{
			"model": "momentum-zscore-v1", "bias": sig.Bias, "prob_up": sig.ProbUp, "horizon": "1h"}}}
	}
	return map[string]any{"source": "none", "models": models}
}

// forecastSigma - прогноз минутной σ из модели волатильности: берём target_future_volatility_{h}m,
// иначе 5m. ПРЕДПОЛОЖЕНИЕ: таргет - std 1-минутных лог-доходностей в будущем окне (в долях).
func forecastSigma(sn *Snapshot, addr string, h int) (float64, bool) {
	for _, key := range []string{fmt.Sprintf("target_future_volatility_%dm", h), "target_future_volatility_5m"} {
		for _, p := range sn.Predictions {
			if v, ok := p.Targets[key]; ok && p.PoolAddress == addr && p.Kind == "volatility" && v > 0 {
				return v, true
			}
		}
	}
	return 0, false
}

// combinedModelSignal joins directional evidence only. MFE/MAE and volatility
// describe risk and are returned as context, never treated as votes for a side.
func combinedModelSignal(sn *Snapshot, addr string, h int) map[string]any {
	if h <= 0 {
		h = 5
	}
	retKey, dirKey := fmt.Sprintf("target_return_%dm", h), fmt.Sprintf("target_direction_%dm", h)
	var returns, directions []map[string]any
	var returnBps, directionScore float64
	for _, p := range sn.Predictions {
		if p.PoolAddress != addr {
			continue
		}
		if v, ok := p.Targets[retKey]; ok && p.Kind == "return" {
			b := v * 1e4
			returns = append(returns, map[string]any{"model": p.Model, "value_bps": b})
			returnBps += b
		}
		if v, ok := p.Targets[dirKey]; ok && p.Kind == "direction" {
			// Training target is a probability in [0,1].
			if v >= 0 && v <= 1 {
				directions = append(directions, map[string]any{"model": p.Model, "p_up": v})
				directionScore += 2*v - 1
			}
		}
	}
	if len(returns) > 0 {
		returnBps /= float64(len(returns))
	}
	if len(directions) > 0 {
		directionScore /= float64(len(directions))
	}
	sigmaBps := 0.0
	if sigma, ok := forecastSigma(sn, addr, h); ok {
		sigmaBps = sigma * 1e4 * math.Sqrt(float64(h))
	}
	returnScore := 0.0
	if len(returns) > 0 && sigmaBps > 0 {
		returnScore = math.Tanh(returnBps / sigmaBps)
	}
	components := 0
	if len(directions) > 0 {
		components++
	}
	if len(returns) > 0 && sigmaBps > 0 {
		components++
	}
	score := 0.0
	if components > 0 {
		score = (directionScore + returnScore) / float64(components)
	}
	side := "neutral"
	if score >= 0.1 {
		side = "buy"
	} else if score <= -0.1 {
		side = "sell"
	}
	var mfe, mae any
	for _, p := range sn.Predictions {
		if p.PoolAddress != addr {
			continue
		}
		if v, ok := p.Targets[fmt.Sprintf("target_mfe_%dm", h)]; ok && p.Kind == "mfe" {
			mfe = math.Abs(v) * 1e4
		}
		if v, ok := p.Targets[fmt.Sprintf("target_mae_%dm", h)]; ok && p.Kind == "mae" {
			mae = math.Abs(v) * 1e4
		}
	}
	return map[string]any{"horizon_min": h, "side": side, "score": score, "confidence": math.Abs(score),
		"expected_return_bps": returnBps, "return_score": returnScore, "direction_score": directionScore,
		"return_models": returns, "direction_models": directions, "sigma_move_bps": sigmaBps,
		"mfe_bps": mfe, "mae_bps": mae, "risk_source": "mfe/mae targets; volatility is a separate range estimate"}
}

// microstructure - сканер (без pool) или детальная картина (с pool).
func (s *server) microstructure(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	now := sn.UpdatedAt.Unix()
	addr := r.URL.Query().Get("pool")
	if addr == "" {
		rows := []map[string]any{}
		for i := range sn.Pools {
			pd := &sn.Pools[i]
			f := flowWindows(pd, now)[1] // 15 минут - рабочее окно сканера
			side, strength := imbalance(f.Z)
			var rv any
			if v, _, ok := volStats(pd.Minute, now); ok {
				rv = v * 100
			}
			rows = append(rows, map[string]any{
				"address": pd.Pool.Address, "name": pd.Pool.Name, "dex": pd.Pool.Dex,
				"price_usd": pd.Pool.PriceUSD, "reserve_usd": pd.Pool.ReserveUSD,
				"buy_usd": f.BuyUSD, "sell_usd": f.SellUSD, "trades": f.Buys + f.Sells,
				"tfi": f.TFI, "z": f.Z, "side": side, "strength": strength,
				"displacement_pct": displacementPct(f.BuyUSD-f.SellUSD, pd.Pool.ReserveUSD/2),
				"rv_1h_pct":        rv, "price_change_24h": pd.Pool.PriceChange24h,
			})
		}
		sort.SliceStable(rows, func(i, j int) bool {
			return math.Abs(rows[i]["z"].(float64)) > math.Abs(rows[j]["z"].(float64))
		})
		writeJSON(w, http.StatusOK, map[string]any{"pools": rows, "window_sec": 900, "updated_at": now})
		return
	}
	pd := findPool(sn, addr)
	if pd == nil {
		httpError(w, http.StatusNotFound, "pool not tracked")
		return
	}
	flows := flowWindows(pd, now)
	f15 := flows[1]
	side, strength := imbalance(f15.Z)
	R := pd.Pool.ReserveUSD / 2
	fee := defaultFeeBps / 1e4
	vol := map[string]any{"available": false}
	var padv any
	if rv, _, ok := volStats(pd.Minute, now); ok {
		sigma1m := rv / math.Sqrt(60)
		if fs, ok := forecastSigma(sn, addr, 5); ok {
			sigma1m = fs // прогноз модели вместо реализованной волатильности
		}
		vol = map[string]any{"available": true, "rv_1h_pct": rv * 100, "sigma_1m_bps": sigma1m * 1e4, "level": volLevel(rv * 100)}
		if p, ok := adverseProb(sigma1m, defaultLatencySec, defaultToleranceBps); ok {
			padv = p
		}
	}
	curve := []map[string]any{}
	if pd.Pool.PriceUSD > 0 && R > 0 {
		for _, size := range costSizesUSD {
			eb, ib := cpmmQuote(pd.Pool.PriceUSD, R, size, "buy", fee)
			es, _ := cpmmQuote(pd.Pool.PriceUSD, R, size, "sell", fee)
			curve = append(curve, map[string]any{"size_usd": size, "buy_bps": costBps(pd.Pool.PriceUSD, eb),
				"sell_bps": costBps(pd.Pool.PriceUSD, es), "impact_buy_bps": ib * 1e4, "depth_share_pct": size / R * 100})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": pd.Pool, "flow": flows, "imbalance": map[string]any{"side": side, "strength": strength, "z": f15.Z, "tfi": f15.TFI},
		"depth": map[string]any{"side_reserve_usd": R, "net_flow_usd_15m": f15.BuyUSD - f15.SellUSD,
			"displacement_pct": displacementPct(f15.BuyUSD-f15.SellUSD, R)},
		"volatility": vol,
		"execution":  map[string]any{"fee_bps": defaultFeeBps, "curve": curve, "p_adverse": padv, "latency_sec": defaultLatencySec, "tolerance_bps": defaultToleranceBps},
		"forecast":   poolForecast(sn, pd), "updated_at": now,
	})
}

// decision отвечает: есть ли смысл входить, если учесть комиссии и slippage.
//   - entry  = |exec_in / P - 1| * 1e4          стоимость входа (импакт + комиссия), bps
//   - exit   = то же для обратной сделки того же размера
//   - cost   = entry + exit                      круговая стоимость = безубыточное движение
//   - move   = sign(side) * mean(прогноз моделей на горизонт h), bps
//   - edge   = move - cost                       ожидаемое преимущество после издержек
func (s *server) decision(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pool         string  `json:"pool"`
		Side         string  `json:"side"`
		SizeSol      float64 `json:"size_sol"`
		SizeUSD      float64 `json:"size_usd"`
		HorizonMin   int     `json:"horizon_min"`
		LatencySec   float64 `json:"latency_sec"`
		ToleranceBps float64 `json:"tolerance_bps"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	sn := s.snap(w)
	if sn == nil {
		return
	}
	pd := findPool(sn, req.Pool)
	side := strings.ToLower(req.Side)
	if pd == nil || (side != "buy" && side != "sell") {
		httpError(w, http.StatusBadRequest, "pool must be tracked and side must be buy or sell")
		return
	}
	notional := req.SizeUSD
	if notional <= 0 && req.SizeSol > 0 {
		notional = req.SizeSol * sn.SolPriceUSD
	}
	P, R := pd.Pool.PriceUSD, pd.Pool.ReserveUSD/2
	if notional <= 0 || P <= 0 || R <= 0 {
		httpError(w, http.StatusUnprocessableEntity, "need a positive order size and pool price/reserves")
		return
	}
	fee := defaultFeeBps / 1e4
	opp := "sell"
	sign := 1.0
	if side == "sell" {
		opp, sign = "buy", -1
	}
	execIn, _ := cpmmQuote(P, R, notional, side, fee)
	execOut, _ := cpmmQuote(P, R, notional, opp, fee)
	entry, exit := costBps(P, execIn), costBps(P, execOut)
	cost := entry + exit

	h := req.HorizonMin
	if h <= 0 {
		h = 5
	}
	key := fmt.Sprintf("target_return_%dm", h)
	var vals []float64
	used := []map[string]any{}
	for _, p := range sn.Predictions {
		if v, ok := p.Targets[key]; ok && p.PoolAddress == pd.Pool.Address && p.Kind == "return" {
			b := sign * v * 1e4
			vals = append(vals, b)
			used = append(used, map[string]any{"model": p.Model, "value_bps": b})
		}
	}
	var move, edge any
	agree := 0
	if len(vals) > 0 {
		var sum float64
		for _, v := range vals {
			sum += v
			if v > 0 {
				agree++
			}
		}
		m := sum / float64(len(vals))
		move, edge = m, m-cost
	}

	lat, tol := req.LatencySec, req.ToleranceBps
	if lat <= 0 {
		lat = defaultLatencySec
	}
	if tol <= 0 {
		tol = defaultToleranceBps
	}
	var padv *float64
	sigma := 0.0
	sigmaSource := "realized_1h"
	if rv, _, ok := volStats(pd.Minute, sn.UpdatedAt.Unix()); ok {
		sigma = rv / math.Sqrt(60)
	}
	if fs, ok := forecastSigma(sn, pd.Pool.Address, h); ok {
		sigma, sigmaSource = fs, "model_forecast"
	}
	if p, ok := adverseProb(sigma, lat, tol); ok {
		padv = &p
	}
	// направленные классификаторы и модели экскурсий (MFE/MAE) на выбранном горизонте
	dirs, exc := []map[string]any{}, []map[string]any{}
	for _, p := range sn.Predictions {
		if p.PoolAddress != pd.Pool.Address {
			continue
		}
		if v, ok := p.Targets[fmt.Sprintf("target_direction_%dm", h)]; ok && p.Kind == "direction" {
			dirs = append(dirs, map[string]any{"model": p.Model, "p_up": v, "supports_side": (v > 0.5) == (side == "buy")})
		}
		if v, ok := p.Targets[fmt.Sprintf("target_mfe_%dm", h)]; ok && p.Kind == "mfe" {
			exc = append(exc, map[string]any{"model": p.Model, "kind": "mfe", "bps": math.Abs(v) * 1e4})
		}
		if v, ok := p.Targets[fmt.Sprintf("target_mae_%dm", h)]; ok && p.Kind == "mae" {
			exc = append(exc, map[string]any{"model": p.Model, "kind": "mae", "bps": math.Abs(v) * 1e4})
		}
	}
	f15 := flowWindows(pd, sn.UpdatedAt.Unix())[1]
	fside, fstr := imbalance(f15.Z)
	aligned := "neutral"
	if fstr != "weak" {
		aligned = "against_flow"
		if fside == side {
			aligned = "with_flow"
		}
	}

	code, label := "costs_only", fmt.Sprintf("Price must move %.1f bps in your favour to break even", cost)
	if e, ok := edge.(float64); ok {
		switch {
		case e > 0 && (padv == nil || *padv < adverseElevated) && aligned != "against_flow":
			code, label = "edge_positive", "Expected move covers costs"
		case e > 0:
			code, label = "edge_marginal", "Expected move covers costs, but execution risk is elevated"
		default:
			code, label = "edge_negative", "Expected move does not cover costs"
		}
	}
	reasons := []string{fmt.Sprintf("Round-trip cost %.1f bps: entry %.1f + exit %.1f (impact plus %.2f%% fee each way).", cost, entry, exit, defaultFeeBps/100)}
	if m, ok := move.(float64); ok {
		reasons = append(reasons, fmt.Sprintf("Models expect %+.1f bps in your direction over %dm (%d of %d agree).", m, h, agree, len(vals)))
	} else {
		reasons = append(reasons, fmt.Sprintf("No model forecast for a %dm horizon, so only the break-even move is shown.", h))
	}
	if aligned != "neutral" {
		word := "with" // направление ордера относительно потока
		if aligned == "against_flow" {
			word = "against"
		}
		reasons = append(reasons, fmt.Sprintf("Your order goes %s the 15m %s pressure (z = %+.1f, %s).", word, fside, f15.Z, fstr))
	}
	for _, d := range dirs {
		verb := "disagrees with"
		if d["supports_side"].(bool) {
			verb = "agrees with"
		}
		reasons = append(reasons, fmt.Sprintf("Direction model %s: P(up) %.0f%% over %dm, which %s your side.", d["model"], d["p_up"].(float64)*100, h, verb))
	}
	var mfe, mae float64
	for _, e := range exc {
		if e["kind"] == "mfe" {
			mfe = e["bps"].(float64)
		} else {
			mae = e["bps"].(float64)
		}
	}
	if mfe > 0 && mae > 0 {
		reasons = append(reasons, fmt.Sprintf("Excursion models (as trained): favourable %.1f bps vs adverse %.1f bps over %dm, ratio %.2f.", mfe, mae, h, mfe/mae))
	}
	if padv != nil {
		reasons = append(reasons, fmt.Sprintf("%.0f%% chance price drifts more than %.0f bps against you within %.0fs.", *padv*100, tol, lat))
	}
	if notional/R > depthWarnShare {
		reasons = append(reasons, fmt.Sprintf("Order is %.1f%% of one-side pool depth; the constant-product estimate gets less reliable.", notional/R*100))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": pd.Pool.Name, "side": side, "notional_usd": notional, "horizon_min": h,
		"costs":    map[string]any{"entry_bps": entry, "exit_bps": exit, "round_trip_bps": cost},
		"forecast": map[string]any{"available": len(vals) > 0, "expected_move_bps": move, "models": used, "agree": agree, "direction": dirs, "excursions": exc},
		"edge_bps": edge, "breakeven_bps": cost,
		"adverse": map[string]any{"probability": padv, "latency_sec": lat, "tolerance_bps": tol, "sigma_1m_bps": sigma * 1e4, "sigma_source": sigmaSource},
		"flow":    map[string]any{"z": f15.Z, "side": fside, "strength": fstr, "aligned": aligned},
		"verdict": map[string]any{"code": code, "label": label}, "reasons": reasons,
		"combined_signal": combinedModelSignal(sn, pd.Pool.Address, h),
	})
}
