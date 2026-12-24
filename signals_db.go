package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type signalStore struct{ db *sql.DB }

func openSignalStore() (*signalStore, error) {
	path := env("SIGNALS_DB", "data/signals.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`PRAGMA journal_mode=WAL`,
		`CREATE TABLE IF NOT EXISTS model_predictions (pool_address TEXT NOT NULL, pool TEXT NOT NULL, model TEXT NOT NULL, kind TEXT NOT NULL, as_of INTEGER NOT NULL, generated_at INTEGER NOT NULL, targets_json TEXT NOT NULL, display_json TEXT NOT NULL, PRIMARY KEY(pool_address, model, as_of))`,
		`CREATE TABLE IF NOT EXISTS combined_signals (pool_address TEXT NOT NULL, pool TEXT NOT NULL, as_of INTEGER NOT NULL, horizon_min INTEGER NOT NULL, side TEXT NOT NULL, score REAL NOT NULL, expected_return_bps REAL NOT NULL, details_json TEXT NOT NULL, PRIMARY KEY(pool_address, as_of, horizon_min))`,
		`CREATE INDEX IF NOT EXISTS combined_signals_lookup ON combined_signals(pool_address, horizon_min, as_of DESC)`,
		`CREATE TABLE IF NOT EXISTS consensus_outcomes (pool_address TEXT NOT NULL, as_of INTEGER NOT NULL, horizon_min INTEGER NOT NULL, actual_return_bps REAL NOT NULL, hit INTEGER NOT NULL, checked_at INTEGER NOT NULL, PRIMARY KEY(pool_address, as_of, horizon_min))`,
		`CREATE INDEX IF NOT EXISTS consensus_outcomes_lookup ON consensus_outcomes(pool_address, horizon_min, checked_at DESC)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &signalStore{db: db}, nil
}

// evaluateConsensus settles saved combined forecasts only after their horizon has elapsed.
// Minute candles are used for entry and exit; each forecast is recorded at most once.
func (s *signalStore) evaluateConsensus(pools []PoolData, now int64) error {
	if s == nil || s.db == nil {
		return nil
	}
	byAddr := make(map[string][]Candle, len(pools))
	for _, p := range pools {
		byAddr[p.Pool.Address] = p.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT c.pool_address,c.as_of,c.horizon_min,c.side FROM combined_signals c LEFT JOIN consensus_outcomes o ON o.pool_address=c.pool_address AND o.as_of=c.as_of AND o.horizon_min=c.horizon_min WHERE o.pool_address IS NULL AND c.as_of>=? AND c.as_of+(c.horizon_min+1)*60<=? ORDER BY c.as_of LIMIT 5000`, now-6*60*60, now)
	if err != nil {
		return err
	}
	type candidate struct {
		pool    string
		asOf    int64
		horizon int
		side    string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.pool, &c.asOf, &c.horizon, &c.side); err != nil {
			rows.Close()
			return err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO consensus_outcomes(pool_address,as_of,horizon_min,actual_return_bps,hit,checked_at) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range candidates {
		candles := byAddr[c.pool]
		entry, ok1 := priceAt(candles, c.asOf)
		exit, ok2 := priceAt(candles, c.asOf+int64(c.horizon)*60)
		if !ok1 || !ok2 || entry <= 0 || exit <= 0 {
			continue
		}
		ret := math.Log(exit / entry)
		side := 0.0
		if c.side == "buy" {
			side = 1
		} else if c.side == "sell" {
			side = -1
		}
		hit := 0
		if side != 0 && side*ret > 0 {
			hit = 1
		}
		if _, err := stmt.ExecContext(ctx, c.pool, c.asOf, c.horizon, ret*10000, hit, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type consensusHistoryFilter struct {
	Pool       string
	Limit      int
	Offset     int
	MinScore   float64
	Side       string
	Horizon    int
	Result     string
}

func (s *signalStore) consensusHistory(filter consensusHistoryFilter, limit int) (map[string]any, error) {
	if s == nil || s.db == nil {
		return map[string]any{"history": []any{}, "metrics": []any{}, "total": 0, "limit": filter.Limit, "offset": filter.Offset}, nil
	}
	if filter.Limit < 1 || filter.Limit > 500 {
		filter.Limit = limit
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	metricsRows, err := s.db.Query(`SELECT c.horizon_min,COUNT(*),SUM(o.hit),AVG(CASE c.side WHEN 'buy' THEN o.actual_return_bps WHEN 'sell' THEN -o.actual_return_bps ELSE NULL END) FROM combined_signals c JOIN consensus_outcomes o ON o.pool_address=c.pool_address AND o.as_of=c.as_of AND o.horizon_min=c.horizon_min WHERE (?='' OR c.pool_address=?) AND c.side IN ('buy','sell') GROUP BY c.horizon_min ORDER BY c.horizon_min`, filter.Pool, filter.Pool)
	if err != nil {
		return nil, err
	}
	metrics := []map[string]any{}
	for metricsRows.Next() {
		var h, n, hits int
		var trade sql.NullFloat64
		if err := metricsRows.Scan(&h, &n, &hits, &trade); err != nil {
			metricsRows.Close()
			return nil, err
		}
		acc := 0.0
		if n > 0 {
			acc = float64(hits) / float64(n)
		}
		metrics = append(metrics, map[string]any{"horizon_min": h, "checked": n, "hits": hits, "hit_rate": acc, "avg_signal_return_bps": trade.Float64})
	}
	if err := metricsRows.Err(); err != nil {
		metricsRows.Close()
		return nil, err
	}
	metricsRows.Close()
	where := ` WHERE (?='' OR c.pool_address=?) AND ABS(c.score)>=?`
	args := []any{filter.Pool, filter.Pool, filter.MinScore}
	if filter.Side != "" {
		where += ` AND c.side=?`
		args = append(args, filter.Side)
	}
	if filter.Horizon > 0 {
		where += ` AND c.horizon_min=?`
		args = append(args, filter.Horizon)
	}
	switch filter.Result {
	case "pending":
		where += ` AND o.pool_address IS NULL AND c.side!='neutral'`
	case "hit":
		where += ` AND o.pool_address IS NOT NULL AND o.hit=1 AND c.side IN ('buy','sell')`
	case "miss":
		where += ` AND o.pool_address IS NOT NULL AND o.hit=0 AND c.side IN ('buy','sell')`
	case "neutral":
		where += ` AND c.side='neutral'`
	}
	base := ` FROM combined_signals c LEFT JOIN consensus_outcomes o ON o.pool_address=c.pool_address AND o.as_of=c.as_of AND o.horizon_min=c.horizon_min` + where
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*)`+base, args...).Scan(&total); err != nil {
		return nil, err
	}
	queryArgs := append(append([]any{}, args...), filter.Limit, filter.Offset)
	historyRows, err := s.db.Query(`SELECT c.pool_address,c.pool,c.as_of,c.horizon_min,c.side,c.score,c.expected_return_bps,o.actual_return_bps,o.hit,o.checked_at`+base+` ORDER BY c.as_of DESC,c.horizon_min LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, err
	}
	history := []map[string]any{}
	for historyRows.Next() {
		var addr, name, side string
		var asOf, checkedAt sql.NullInt64
		var horizon int
		var score, expected float64
		var actual sql.NullFloat64
		var hit sql.NullInt64
		if err := historyRows.Scan(&addr, &name, &asOf, &horizon, &side, &score, &expected, &actual, &hit, &checkedAt); err != nil {
			historyRows.Close()
			return nil, err
		}
		confidence := math.Abs(score) // consensus confidence is strength, not a calibrated probability
		row := map[string]any{"pool_address": addr, "pool": name, "as_of": asOf.Int64, "horizon_min": horizon, "side": side, "score": score, "confidence": confidence, "expected_return_bps": expected, "checked": actual.Valid}
		if actual.Valid {
			row["actual_return_bps"] = actual.Float64
			row["hit"] = hit.Int64 == 1
			row["checked_at"] = checkedAt.Int64
		}
		history = append(history, row)
	}
	if err := historyRows.Err(); err != nil {
		historyRows.Close()
		return nil, err
	}
	historyRows.Close()
	return map[string]any{"history": history, "metrics": metrics, "total": total, "limit": filter.Limit, "offset": filter.Offset}, nil
}

func (s *signalStore) save(preds []Prediction) error {
	if s == nil || s.db == nil || len(preds) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	modelStmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO model_predictions(pool_address,pool,model,kind,as_of,generated_at,targets_json,display_json) VALUES(?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer modelStmt.Close()
	seen := map[string]Prediction{}
	for _, p := range preds {
		targets, _ := json.Marshal(p.Targets)
		display, _ := json.Marshal(p.Display)
		if _, err := modelStmt.ExecContext(ctx, p.PoolAddress, p.Pool, p.Model, p.Kind, p.AsOf, p.GeneratedAt, string(targets), string(display)); err != nil {
			return err
		}
		seen[p.PoolAddress] = p
	}
	combinedStmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO combined_signals(pool_address,pool,as_of,horizon_min,side,score,expected_return_bps,details_json) VALUES(?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer combinedStmt.Close()
	for addr, p := range seen {
		sn := &Snapshot{Predictions: preds}
		for _, h := range []int{1, 3, 5, 10, 15, 30, 60} {
			details := combinedModelSignal(sn, addr, h)
			blob, _ := json.Marshal(details)
			side, _ := details["side"].(string)
			score, _ := details["score"].(float64)
			move, _ := details["expected_return_bps"].(float64)
			if _, err := combinedStmt.ExecContext(ctx, addr, p.Pool, p.AsOf, h, side, score, move, string(blob)); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *signalStore) at(pool string, asOf int64, horizon int) (map[string]any, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, nil
	}
	var details string
	var storedAt int64
	err := s.db.QueryRow(`SELECT details_json,as_of FROM combined_signals WHERE pool_address=? AND horizon_min=? AND as_of<=? ORDER BY as_of DESC LIMIT 1`, pool, horizon, asOf).Scan(&details, &storedAt)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(details), &out); err != nil {
		return nil, false, fmt.Errorf("decode stored signal: %w", err)
	}
	out["as_of"] = storedAt
	return out, true, nil
}

func (s *signalStore) history(pool string, limit int) ([]map[string]any, error) {
	if s == nil || s.db == nil {
		return []map[string]any{}, nil
	}
	if limit < 1 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT pool_address,pool,as_of,horizon_min,side,score,expected_return_bps,details_json FROM combined_signals WHERE (?='' OR pool_address=?) ORDER BY as_of DESC LIMIT ?`, pool, pool, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var addr, name, side, details string
		var asOf int64
		var horizon int
		var score, move float64
		if err := rows.Scan(&addr, &name, &asOf, &horizon, &side, &score, &move, &details); err != nil {
			return nil, err
		}
		var components map[string]any
		_ = json.Unmarshal([]byte(details), &components)
		out = append(out, map[string]any{"pool_address": addr, "pool": name, "as_of": asOf, "horizon_min": horizon, "side": side, "score": score, "expected_return_bps": move, "components": components})
	}
	return out, rows.Err()
}
