package rpc

import (
	"context"       // остановка
	"encoding/json" // разбор уведомлений
	"log"           // сообщения о соединении
	"time"          // таймауты и паузы

	"github.com/gorilla/websocket" // WebSocket-клиент
)

// LogMsg - одно уведомление logsSubscribe.
type LogMsg struct {
	Slot      uint64          // номер слота
	Signature string          // подпись транзакции
	Err       json.RawMessage // ошибка исполнения или null
	Logs      []string        // строки логов
	Received  int64           // unix-время получения (времени блока в уведомлении нет)
	Up        bool            // служебное: подписка подтверждена
	Down      bool            // служебное: соединение потеряно
}

// Failed сообщает, завершилась ли транзакция ошибкой.
func (m LogMsg) Failed() bool { return len(m.Err) > 0 && string(m.Err) != "null" }

// SubscribeLogs присылает логи транзакций пула в out и переподключается до отмены ctx.
func SubscribeLogs(ctx context.Context, wsURL, pool string, out chan<- LogMsg) {
	for ctx.Err() == nil {
		readLogs(ctx, wsURL, pool, out)
		if ctx.Err() == nil {
			select {
			case out <- LogMsg{Down: true}: // данные после этого момента неполны
			case <-ctx.Done():
			}
		}
		if ctx.Err() == nil {
			log.Println("ws: соединение потеряно, переподключаюсь и догружаю пропуск")
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second): // пауза перед переподключением
		}
	}
}

// readLogs обслуживает одно соединение до первой ошибки.
func readLogs(ctx context.Context, wsURL, pool string, out chan<- LogMsg) {
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		log.Println("ws: не удалось подключиться (проверьте rpc_ws и лимит тарифа)")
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
		conn.SetReadDeadline(time.Now().Add(60 * time.Second)) // 60 с тишины - переподключение
		var m struct {
			ID     int             `json:"id"`    // номер ответа на подписку
			Error  json.RawMessage `json:"error"` // отказ в подписке
			Params struct {
				Result struct {
					Context struct {
						Slot uint64 `json:"slot"` // слот
					} `json:"context"` // контекст уведомления
					Value struct {
						Signature string          `json:"signature"` // подпись
						Err       json.RawMessage `json:"err"`       // ошибка
						Logs      []string        `json:"logs"`      // логи
					} `json:"value"` // данные транзакции
				} `json:"result"` // результат подписки
			} `json:"params"` // параметры уведомления
		}
		if err := conn.ReadJSON(&m); err != nil {
			return
		}
		if len(m.Error) > 0 {
			log.Println("ws: подписка отклонена:", string(m.Error))
			return
		}
		v := m.Params.Result.Value // данные одной транзакции
		if v.Signature == "" {
			if m.ID == 1 { // подтверждение подписки
				select {
				case out <- LogMsg{Up: true}:
				case <-ctx.Done():
					return
				}
			}
			continue
		}
		select {
		case out <- LogMsg{Slot: m.Params.Result.Context.Slot, Signature: v.Signature, Err: v.Err, Logs: v.Logs, Received: time.Now().Unix()}:
		case <-ctx.Done():
			return
		}
	}
}
