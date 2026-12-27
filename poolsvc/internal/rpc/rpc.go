// Package rpc - минимальный клиент Solana JSON-RPC (HTTP и WebSocket).
package rpc

import (
	"bytes"         // тело HTTP-запроса
	"context"       // отмена запросов
	"encoding/json" // JSON-RPC
	"fmt"           // тексты ошибок
	"log"           // сообщения о переподключении
	"net/http"      // HTTP-клиент
	"strconv"       // разбор баланса
	"time"          // таймауты и паузы

	"github.com/gorilla/websocket" // WebSocket-клиент
)

const (
	// Commitment - уровень подтверждения данных.
	Commitment = "confirmed"
	// MaxTxVersion - максимальная версия транзакций, которую мы принимаем (legacy, v0, v1).
	MaxTxVersion = 1
	// PageLimit - размер страницы getSignaturesForAddress (максимум RPC).
	PageLimit = 1000
	// maxAttempts - сколько раз пробовать запрос при HTTP 429.
	maxAttempts = 5
)

// SignatureInfo - элемент ответа getSignaturesForAddress.
type SignatureInfo struct {
	Signature string          `json:"signature"` // подпись транзакции
	Err       json.RawMessage `json:"err"`       // ошибка исполнения или null
	BlockTime int64           `json:"blockTime"` // unix-время блока
}

// Failed сообщает, завершилась ли транзакция ошибкой.
func (s SignatureInfo) Failed() bool { return len(s.Err) > 0 && string(s.Err) != "null" }

// TokenBalance - баланс токен-аккаунта до или после транзакции.
type TokenBalance struct {
	AccountIndex  int `json:"accountIndex"` // номер аккаунта в списке ключей
	UITokenAmount struct {
		Amount   string `json:"amount"`   // сумма в минимальных единицах
		Decimals int    `json:"decimals"` // знаков после запятой
	} `json:"uiTokenAmount"` // значение баланса
}

// Transaction - нужные нам поля ответа getTransaction.
type Transaction struct {
	Slot        uint64 `json:"slot"`      // номер слота
	BlockTime   int64  `json:"blockTime"` // unix-время блока
	Transaction struct {
		Message struct {
			AccountKeys []string `json:"accountKeys"` // статические ключи
		} `json:"message"` // сообщение транзакции
	} `json:"transaction"` // сама транзакция
	Meta *struct {
		LogMessages       []string        `json:"logMessages"`       // логи программ
		Err               json.RawMessage `json:"err"`               // ошибка исполнения
		PreTokenBalances  []TokenBalance  `json:"preTokenBalances"`  // балансы до
		PostTokenBalances []TokenBalance  `json:"postTokenBalances"` // балансы после
		LoadedAddresses   struct {
			Writable []string `json:"writable"` // ключи из lookup-таблиц на запись
			Readonly []string `json:"readonly"` // ключи из lookup-таблиц на чтение
		} `json:"loadedAddresses"` // подгруженные адреса (для v0)
	} `json:"meta"` // результат исполнения
}

// Client - HTTP-клиент с простым ограничением частоты запросов.
type Client struct {
	url  string       // адрес RPC
	http *http.Client // HTTP-клиент с таймаутом
	tick *time.Ticker // выдаёт разрешение на очередной запрос
}

// New создаёт клиента; perSecond - допустимое число запросов в секунду.
func New(url string, perSecond float64) *Client {
	// Интервал между запросами: interval = 1 с / perSecond.
	interval := time.Duration(float64(time.Second) / perSecond)
	return &Client{url: url, http: &http.Client{Timeout: 20 * time.Second}, tick: time.NewTicker(interval)}
}

// send отправляет запрос; на HTTP 429 ждёт и повторяет с растущей паузой.
func (c *Client) send(ctx context.Context, method string, body []byte) (*http.Response, error) {
	delay := time.Second // пауза перед первым повтором
	for attempt := 1; ; attempt++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.tick.C:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("%s: неверный URL", method)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.http.Do(req)
		if err != nil {
			// Текст ошибки не включаем: URL может содержать API-ключ.
			return nil, fmt.Errorf("%s: ошибка сети", method)
		}
		if resp.StatusCode != http.StatusTooManyRequests || attempt == maxAttempts {
			return resp, nil
		}
		resp.Body.Close()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay *= 2 // паузы: 1, 2, 4, 8 секунд
	}
}

// call выполняет один JSON-RPC вызов и разбирает поле result в out.
func (c *Client) call(ctx context.Context, method string, params []any, out any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return err
	}
	resp, err := c.send(ctx, method, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", method, resp.StatusCode)
	}
	var r struct {
		Result json.RawMessage `json:"result"` // полезный ответ
		Error  *struct {
			Code    int    `json:"code"`    // код ошибки
			Message string `json:"message"` // описание
		} `json:"error"` // ошибка RPC
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if r.Error != nil {
		return fmt.Errorf("%s: rpc %d %s", method, r.Error.Code, r.Error.Message)
	}
	return json.Unmarshal(r.Result, out)
}

// Signatures возвращает подписи по адресу от новых к старым.
// before - начать раньше этой подписи, until - остановиться на ней.
func (c *Client) Signatures(ctx context.Context, address, before, until string, limit int) ([]SignatureInfo, error) {
	opt := map[string]any{"limit": limit, "commitment": Commitment}
	if before != "" {
		opt["before"] = before
	}
	if until != "" {
		opt["until"] = until
	}
	var out []SignatureInfo
	err := c.call(ctx, "getSignaturesForAddress", []any{address, opt}, &out)
	return out, err
}

// Transaction загружает транзакцию; nil без ошибки означает "ещё не доступна".
func (c *Client) Transaction(ctx context.Context, signature string) (*Transaction, error) {
	var out *Transaction
	err := c.call(ctx, "getTransaction", []any{signature, map[string]any{
		"encoding": "json", "commitment": Commitment, "maxSupportedTransactionVersion": MaxTxVersion,
	}}, &out)
	return out, err
}

// Watch подписывается на логи пула и шлёт сигнал в notify на каждое уведомление.
// Переподключается сама, пока не отменён ctx.
func Watch(ctx context.Context, wsURL, pool string, notify chan<- struct{}) {
	for ctx.Err() == nil {
		watchOnce(ctx, wsURL, pool, notify)
		if ctx.Err() == nil {
			log.Println("ws: соединение потеряно, переподключаюсь")
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second): // пауза перед переподключением
		}
	}
}

// watchOnce обслуживает одно WebSocket-соединение до первой ошибки.
func watchOnce(ctx context.Context, wsURL, pool string, notify chan<- struct{}) {
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	// stop закрывает соединение при отмене ctx, чтобы прервать чтение.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	err = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "logsSubscribe", "params": []any{
		map[string]any{"mentions": []string{pool}}, map[string]any{"commitment": Commitment},
	}})
	if err != nil {
		return
	}
	for {
		// После 60 секунд тишины переподключаемся: опрос по таймеру всё равно работает.
		conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		select {
		case notify <- struct{}{}:
		default: // сигнал уже стоит в очереди
		}
	}
}

// TokenAmount возвращает баланс токен-аккаунта в целых токенах.
func (c *Client) TokenAmount(ctx context.Context, account string) (float64, error) {
	var out struct {
		Value struct {
			UIAmountString string `json:"uiAmountString"` // баланс с учётом decimals
		} `json:"value"` // значение
	}
	if err := c.call(ctx, "getTokenAccountBalance", []any{account, map[string]any{"commitment": Commitment}}, &out); err != nil {
		return 0, err
	}
	return strconv.ParseFloat(out.Value.UIAmountString, 64)
}
