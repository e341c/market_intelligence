// Package config читает настройки сервиса из JSON-файла.
package config

import (
	"encoding/json" // разбор файла настроек
	"errors"        // ошибки проверки
	"os"            // чтение файла
)

// Config - все настройки сервиса.
type Config struct {
	PoolFee       float64 `json:"pool_fee"`       // комиссия пула долей для расчёта цены
	BackfillHours int     `json:"backfill_hours"` // сколько часов истории догрузить (режим logs)
	Source        string  `json:"source"`         // "rpc" (getTransaction) или "logs" (только Orca Whirlpool)
	BaseDecimals  int     `json:"base_decimals"`  // знаки базового токена для logs (SOL = 9)
	QuoteDecimals int     `json:"quote_decimals"` // знаки котируемого токена для logs (USDC = 6)
	RPCHTTP       string  `json:"rpc_http"`       // HTTP endpoint провайдера
	RPCWS         string  `json:"rpc_ws"`         // WebSocket endpoint провайдера
	Pool          string  `json:"pool"`           // адрес пула
	BaseVault     string  `json:"base_vault"`     // токен-аккаунт базового токена пула
	QuoteVault    string  `json:"quote_vault"`    // токен-аккаунт котируемого токена пула
	QuoteUSD      float64 `json:"quote_usd"`      // цена котируемого токена в USD (USDC = 1)
	Listen        string  `json:"listen"`         // адрес HTTP/WS сервера
	DataDir       string  `json:"data_dir"`       // каталог лога и checkpoint
	PollSeconds   int     `json:"poll_seconds"`   // опрос на случай пропущенных уведомлений
	BackfillLimit int     `json:"backfill_limit"` // сколько транзакций взять при первом запуске
	RequestsPerS  float64 `json:"requests_per_s"` // лимит HTTP-запросов в секунду
}

// Load читает файл path, подставляет значения по умолчанию и проверяет поля.
func Load(path string) (Config, error) {
	// c - настройки со значениями по умолчанию.
	c := Config{PoolFee: 0.0004, BackfillHours: 2, Source: "rpc", BaseDecimals: 9, QuoteDecimals: 6, QuoteUSD: 1, Listen: "127.0.0.1:8080", DataDir: "data", PollSeconds: 5, BackfillLimit: 100, RequestsPerS: 5}
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	if c.Source != "rpc" && c.Source != "logs" {
		return c, errors.New(`config: source должен быть "rpc" или "logs"`)
	}
	if c.RPCWS == "" || c.Pool == "" {
		return c, errors.New("config: заполните rpc_ws и pool")
	}
	if c.Source == "rpc" && (c.RPCHTTP == "" || c.BaseVault == "" || c.QuoteVault == "") {
		return c, errors.New("config: для source=rpc заполните rpc_http, base_vault, quote_vault")
	}
	if c.Source == "logs" && c.BackfillHours > 0 && c.RPCHTTP == "" {
		return c, errors.New("config: для догрузки истории нужен rpc_http (или backfill_hours: 0)")
	}
	if c.PoolFee < 0 || c.PoolFee >= 0.5 {
		return c, errors.New("config: pool_fee - это доля, например 0.0004")
	}
	if c.QuoteUSD <= 0 || c.PollSeconds <= 0 || c.RequestsPerS <= 0 || c.BackfillLimit <= 0 {
		return c, errors.New("config: числовые поля должны быть > 0")
	}
	return c, nil
}
