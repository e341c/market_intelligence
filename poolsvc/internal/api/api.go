// Package api раздаёт данные по HTTP и WebSocket.
package api

import (
	"encoding/json" // ответы
	"math"          // верхняя граница времени
	"net/http"      // сервер
	"strconv"       // разбор параметров
	"sync"          // защита списка клиентов
	"time"          // таймауты и tf

	"github.com/gorilla/websocket" // WebSocket

	"poolsvc/internal/collector" // события и история
)

// clientBuffer - сколько сообщений ждёт медленный клиент, прежде чем терять новые.
const clientBuffer = 256

// tradesPage - сколько сделок отдаёт один запрос /trades.
const tradesPage = 20000

// Hub рассылает события всем подключённым клиентам.
type Hub struct {
	mu      sync.Mutex               // защищает clients
	clients map[chan []byte]struct{} // очереди клиентов
}

// NewHub создаёт пустой Hub.
func NewHub() *Hub { return &Hub{clients: map[chan []byte]struct{}{}} }

// Publish кладёт событие в очереди клиентов, не блокируясь.
func (h *Hub) Publish(e collector.Event) {
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.clients {
		select {
		case ch <- b:
		default: // очередь полна, сообщение для этого клиента теряется
		}
	}
}

// ServeWS обслуживает одного WebSocket-клиента.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	// upgrader с настройками по умолчанию не пускает чужие браузерные Origin.
	upgrader := websocket.Upgrader{}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	ch := make(chan []byte, clientBuffer) // очередь этого клиента
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, ch)
		h.mu.Unlock()
	}()
	gone := make(chan struct{}) // закрывается, когда клиент отключился
	go func() {
		defer close(gone)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-gone:
			return
		case b := <-ch:
			conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if conn.WriteMessage(websocket.TextMessage, b) != nil {
				return
			}
		}
	}
}

// intParam читает целый параметр запроса или возвращает def.
func intParam(r *http.Request, name string, def int64) int64 {
	if v, err := strconv.ParseInt(r.URL.Query().Get(name), 10, 64); err == nil {
		return v
	}
	return def
}

// Handler собирает маршруты /ws, /history и /health.
func Handler(h *Hub, c *collector.Collector) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws", h.ServeWS)
	mux.HandleFunc("GET /history", func(w http.ResponseWriter, r *http.Request) {
		tf := time.Minute // таймфрейм по умолчанию
		if s := r.URL.Query().Get("tf"); s != "" {
			d, err := time.ParseDuration(s)
			// Допустимы только целые минуты.
			if err != nil || d < time.Minute || d%time.Minute != 0 {
				http.Error(w, "tf: 1m, 5m, 1h ...", http.StatusBadRequest)
				return
			}
			tf = d
		}
		writeJSON(w, c.History(int64(tf.Seconds()), intParam(r, "from", 0), intParam(r, "to", math.MaxInt64)))
	})
	mux.HandleFunc("GET /trades", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, c.Trades(int(intParam(r, "after", 0)), tradesPage))
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		n, age := c.Health()
		writeJSON(w, map[string]any{"swaps": n, "last_sync_age_sec": age})
	})
	return mux
}

// writeJSON отправляет значение как JSON.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
