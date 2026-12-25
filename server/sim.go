// sim.go: симулятор позиции на истории и ряд потока ордеров для графика.
//
//	POST /api/simulate/position  - «проиграть» позицию на минутных свечах: вход, TP/SL, таймаут, издержки
//	GET  /api/flowseries?pool=   - покупки/продажи по минутам (подграфик под свечами)
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"strings"
	"time"
)

const (
	// defaultTimeoutMin - максимальное время удержания позиции по умолчанию, минут.
	defaultTimeoutMin = 15
	// maxTimeoutMin - верхняя граница таймаута.
	maxTimeoutMin = 240
)

// minuteCandles возвращает минутные свечи пула из кэша (тот же ключ, что у /api/pools/{a}/ohlcv?timeframe=minute&limit=1000),
// поэтому график и симулятор всегда видят одни и те же свечи.
func (s *server) minuteCandles(ctx context.Context, addr string) ([]Candle, error) {
	key := fmt.Sprintf("%s|minute|1|%d", addr, maxCandlesToSend)
	if c, ok := s.h.cacheGet(key); ok {
		return c, nil
	}
	c, err := s.h.g.fetchOHLCV(ctx, addr, "minute", 1, maxCandlesToSend)
	if err != nil {
		return nil, err
	}
	s.h.cacheSet(key, c)
	return c, nil
}

// flowSeries - минутные покупки/продажи пула и граница полноты данных.
func (s *server) flowSeries(w http.ResponseWriter, r *http.Request) {
	sn := s.snap(w)
	if sn == nil {
		return
	}
	pd := findPool(sn, r.URL.Query().Get("pool"))
	if pd == nil {
		httpError(w, http.StatusNotFound, "pool not tracked")
		return
	}
	asOf := sn.UpdatedAt.Unix()/60*60 - 60
	bars, from := flowBars(pd.Trades, asOf, pd.TradeCoverageFrom)
	writeJSON(w, http.StatusOK, map[string]any{"bars": bars, "covered_from": from, "as_of": asOf, "trades": len(pd.Trades)})
}

// simulatePosition проигрывает позицию на истории.
//
// Модель исполнения:
//   - вход по close свечи входа; стоимость входа entry = |exec/P-1|*1e4 (импакт + комиссия, x*y=k по ТЕКУЩИМ резервам:
//     исторические резервы источник не отдаёт)
//   - TP/SL проверяются по high/low каждой следующей минуты; если в одной свече достигнуты оба, считаем, что сработал SL
//   - выход по цене триггера (TP/SL) или по close последней свечи до таймаута; стоимость выхода exit считается так же
//   - gross = dir * (P_exit/P_entry - 1) * 1e4, где dir = +1 для long и -1 для short (синтетический short без займа/фандинга)
//   - net = gross - entry - exit (bps); pnl_usd = notional * net / 1e4
//   - MFE/MAE - максимальные благоприятное/неблагоприятное отклонение за время удержания (bps от цены входа)
func (s *server) simulatePosition(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pool       string  `json:"pool"`
		Side       string  `json:"side"` // buy/long или sell/short
		SizeSol    float64 `json:"size_sol"`
		SizeUSD    float64 `json:"size_usd"`
		EntryTime  int64   `json:"entry_time"` // unix, 0 = последняя свеча
		TpBps      float64 `json:"tp_bps"`
		SlBps      float64 `json:"sl_bps"`
		TimeoutMin int     `json:"timeout_min"`
		UseModels  bool    `json:"use_models"`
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
	if side == "long" {
		side = "buy"
	} else if side == "short" {
		side = "sell"
	}
	if pd == nil || (side != "buy" && side != "sell" && !(req.UseModels && side == "")) {
		httpError(w, http.StatusBadRequest, "pool must be tracked and side must be long/buy or short/sell")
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
	timeout := req.TimeoutMin
	if timeout <= 0 {
		timeout = defaultTimeoutMin
	}
	if timeout > maxTimeoutMin {
		timeout = maxTimeoutMin
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	candles, err := s.minuteCandles(ctx, pd.Pool.Address)
	if err != nil || len(candles) < 2 {
		httpError(w, http.StatusBadGateway, "minute candles unavailable")
		return
	}
	// свеча входа: последняя с T <= entry_time (или самая свежая)
	idx := len(candles) - 1
	if req.EntryTime > 0 {
		idx = -1
		for i, c := range candles {
			if c.T <= req.EntryTime {
				idx = i
			}
		}
		if idx < 0 {
			httpError(w, http.StatusBadRequest, "entry time is before the available history")
			return
		}
	}
	entry := candles[idx]
	var modelSignal map[string]any
	modelsApplied := false
	modelHorizon := nearestModelHorizon(timeout)
	if req.UseModels {
		if stored, ok, err := s.h.signals.at(pd.Pool.Address, entry.T+60, modelHorizon); err != nil {
			log.Printf("load model signal for simulation: %v", err)
		} else if ok {
			// Use only a prediction that was available at the selected historical entry.
			if asOf, yes := stored["as_of"].(int64); yes && entry.T+60-asOf <= 180 {
				modelSignal = stored
			}
		}
		if modelSignal == nil && idx == len(candles)-1 {
			modelSignal = combinedModelSignal(sn, pd.Pool.Address, modelHorizon)
		}
		if modelSignal != nil {
			if picked, ok := modelSignal["side"].(string); ok && (picked == "buy" || picked == "sell") {
				side, modelsApplied = picked, true
			}
		}
		if !modelsApplied {
			httpError(w, http.StatusUnprocessableEntity, "no directional model signal for this entry and horizon; use manual side or select a newer candle")
			return
		}
	}
	dir, opp := 1.0, "sell"
	if side == "sell" {
		dir, opp = -1, "buy"
	}
	fee := defaultFeeBps / 1e4
	execIn, _ := cpmmQuote(P, R, notional, side, fee)
	execOut, _ := cpmmQuote(P, R, notional, opp, fee)
	entryCost, exitCost := costBps(P, execIn), costBps(P, execOut)

	// цены триггеров: long - TP выше, SL ниже; short - наоборот
	var tpPx, slPx float64
	if req.TpBps > 0 {
		tpPx = entry.C * (1 + dir*req.TpBps/1e4)
	}
	if modelsApplied && modelSignal != nil {
		req.TpBps, req.SlBps = 0, 0
		mfe, _ := modelSignal["mfe_bps"].(float64)
		mae, _ := modelSignal["mae_bps"].(float64)
		if dir > 0 {
			req.TpBps, req.SlBps = mfe, mae
		} else {
			// Targets are defined as max future high and min future low from entry;
			// a short's favourable move therefore comes from the MAE/downside target.
			req.TpBps, req.SlBps = mae, mfe
		}
		if req.TpBps <= 0 {
			if v, ok := modelSignal["sigma_move_bps"].(float64); ok {
				req.TpBps = v
			}
		}
		if req.SlBps <= 0 {
			if v, ok := modelSignal["sigma_move_bps"].(float64); ok {
				req.SlBps = v
			}
		}
		modelSignal["simulation_tp_bps"], modelSignal["simulation_sl_bps"] = req.TpBps, req.SlBps
		tpPx = entry.C * (1 + dir*req.TpBps/1e4)
		slPx = entry.C * (1 - dir*req.SlBps/1e4)
	}
	if req.SlBps > 0 {
		slPx = entry.C * (1 - dir*req.SlBps/1e4)
	}
	deadline := entry.T + int64(timeout)*60
	status, reason := "open", ""
	exitPx, exitT := entry.C, entry.T
	var mfe, mae float64
	ambiguous, timedOut := false, false
	path := []map[string]any{{"t": entry.T, "bps": 0.0}}
	for i := idx + 1; i < len(candles); i++ {
		c := candles[i]
		if c.T > deadline {
			timedOut = true
			break
		}
		// благоприятное/неблагоприятное отклонение внутри свечи (доля от цены входа)
		fav, adv := (c.H-entry.C)/entry.C, (c.L-entry.C)/entry.C // long
		if dir < 0 {
			fav, adv = (entry.C-c.L)/entry.C, (entry.C-c.H)/entry.C // short
		}
		mfe, mae = math.Max(mfe, fav*1e4), math.Min(mae, adv*1e4)
		exitPx, exitT = c.C, c.T
		path = append(path, map[string]any{"t": c.T, "bps": dir * (c.C/entry.C - 1) * 1e4})
		hitTP := req.TpBps > 0 && fav*1e4 >= req.TpBps
		hitSL := req.SlBps > 0 && adv*1e4 <= -req.SlBps
		if hitSL || hitTP {
			ambiguous = hitSL && hitTP
			if hitSL {
				status, reason, exitPx = "closed", "stop_loss", slPx
			} else {
				status, reason, exitPx = "closed", "take_profit", tpPx
			}
			break
		}
	}
	if status == "open" && (timedOut || sn.UpdatedAt.Unix() >= deadline+60) {
		status, reason = "closed", "timeout"
	}
	gross := dir * (exitPx/entry.C - 1) * 1e4
	exitPart := exitCost // для открытой позиции это оценка стоимости закрытия «сейчас»
	net := gross - entryCost - exitPart

	// шансы TP/SL при дрейфе 0: P(TP раньше SL) = SL/(TP+SL); P(касание) = 2*(1-Φ(a/(σ√T))) (принцип отражения)
	sigma := 0.0
	if rv, _, ok := volStats(pd.Minute, sn.UpdatedAt.Unix()); ok {
		sigma = rv / math.Sqrt(60)
	}
	if fs, ok := forecastSigma(sn, pd.Pool.Address, modelHorizon); ok {
		sigma = fs
	}
	var pTPfirst, pTouchTP, pTouchSL any
	if sigma > 0 && req.TpBps > 0 && req.SlBps > 0 {
		pTPfirst = req.SlBps / (req.TpBps + req.SlBps)
	}
	if sigma > 0 {
		sT := sigma * math.Sqrt(float64(timeout))
		if req.TpBps > 0 {
			pTouchTP = 2 * (1 - normCDF(req.TpBps/1e4/sT))
		}
		if req.SlBps > 0 {
			pTouchSL = 2 * (1 - normCDF(req.SlBps/1e4/sT))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": pd.Pool.Name, "side": side, "direction": dir, "notional_usd": notional, "timeout_min": timeout, "model_horizon_min": modelHorizon,
		"status": status, "reason": reason, "ambiguous": ambiguous,
		"entry":   map[string]any{"t": entry.T, "price": entry.C, "cost_bps": entryCost},
		"exit":    map[string]any{"t": exitT, "price": exitPx, "cost_bps": exitPart},
		"levels":  map[string]any{"tp": tpPx, "sl": slPx},
		"pnl":     map[string]any{"gross_bps": gross, "cost_bps": entryCost + exitPart, "net_bps": net, "usd": notional * net / 1e4},
		"mfe_bps": mfe, "mae_bps": mae, "bars": len(path) - 1, "path": path,
		"forward":      map[string]any{"p_tp_first": pTPfirst, "p_touch_tp": pTouchTP, "p_touch_sl": pTouchSL, "sigma_1m_bps": sigma * 1e4},
		"model_signal": modelSignal, "models_applied": modelsApplied,
		"note": "Entry/exit costs use current pool depth; historical reserves are not available. A short is synthetic (no borrow or funding).",
	})
}

func nearestModelHorizon(minutes int) int {
	best := 1
	for _, h := range []int{1, 3, 5, 10, 15, 30, 60} {
		if absInt(h-minutes) < absInt(best-minutes) {
			best = h
		}
	}
	return best
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
