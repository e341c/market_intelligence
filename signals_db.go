package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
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
	} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &signalStore{db: db}, nil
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
