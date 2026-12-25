// WebSocket server that fans CoinGecko trades out to browsers (GET /api/ws/trades[?pool=addr]).
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// liveMaxClients — cap on simultaneous browser connections.
	liveMaxClients = 200
	// liveSendBuffer — queued messages per client; a client that fills it is dropped.
	liveSendBuffer = 256
	// liveHistory — recent trades replayed to a new client (must be < liveSendBuffer).
	liveHistory = 100
	// liveWriteTimeout — maximum time for one write to a browser.
	liveWriteTimeout = 10 * time.Second
	// livePongTimeout — a browser silent for this long is considered gone.
	livePongTimeout = 60 * time.Second
	// livePingPeriod — ping interval, shorter than livePongTimeout.
	livePingPeriod = 25 * time.Second
)

// liveTrade — one trade as sent to browsers.
type liveTrade struct {
	Pool        string  `json:"pool"`
	Kind        string  `json:"kind"` // "buy", "sell" or "" if unknown
	USD         float64 `json:"usd"`
	PriceUSD    float64 `json:"price_usd"`
	BaseAmount  float64 `json:"base_amount"`
	QuoteAmount float64 `json:"quote_amount"`
	Wallet      string  `json:"wallet"`
	Hash        string  `json:"hash"`
	Block       int64   `json:"block"`
	TimeMs      int64   `json:"time_ms"`
}

// liveEnvelope — wrapper for every server message; Type selects which field is set.
type liveEnvelope struct {
	Type     string     `json:"type"`               // "trade" or "status"
	Trade    *liveTrade `json:"trade,omitempty"`    // set when Type == "trade"
	Upstream *bool      `json:"upstream,omitempty"` // set when Type == "status"
}

// liveMsg — an encoded message plus its pool, used for filtering.
type liveMsg struct {
	pool string // empty = goes to everyone
	data []byte
}

// liveClient — one connected browser.
type liveClient struct {
	pool string      // pool filter, empty = all pools
	send chan []byte // outgoing queue, closed when the client is removed
}

// wants reports whether the client's filter accepts a message for pool.
func (c *liveClient) wants(pool string) bool {
	return c.pool == "" || pool == "" || c.pool == pool
}

// liveHub — registry of clients, recent history and upstream state.
type liveHub struct {
	mu       sync.Mutex
	clients  map[*liveClient]bool
	history  []liveMsg // last liveHistory trades, oldest first
	upstream bool      // true while the CoinGecko feed is subscribed
	upgrader websocket.Upgrader
}

// newLiveHub builds a hub; origins is a comma-separated list of allowed frontend origins.
func newLiveHub(origins string) *liveHub {
	allowed := map[string]bool{}
	for _, o := range strings.Split(origins, ",") {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			allowed[o] = true
		}
	}
	h := &liveHub{clients: map[*liveClient]bool{}}
	h.upgrader.CheckOrigin = func(r *http.Request) bool {
		o := r.Header.Get("Origin")
		return o == "" || allowed[o] // empty Origin = non-browser client such as wscat
	}
	return h
}

// statusBytes encodes a status message.
func statusBytes(up bool) []byte {
	b, _ := json.Marshal(liveEnvelope{Type: "status", Upstream: &up}) // cannot fail for these types
	return b
}

// setUpstream records the feed state and notifies clients when it changes.
func (h *liveHub) setUpstream(up bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.upstream == up {
		return
	}
	h.upstream = up
	h.broadcastLocked(liveMsg{data: statusBytes(up)})
}

// publish stores a trade in history and sends it to matching clients.
func (h *liveHub) publish(t liveTrade) {
	data, err := json.Marshal(liveEnvelope{Type: "trade", Trade: &t})
	if err != nil {
		log.Printf("live: encode: %v", err)
		return
	}
	msg := liveMsg{pool: t.Pool, data: data}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.history = append(h.history, msg)
	if len(h.history) > liveHistory {
		h.history = h.history[len(h.history)-liveHistory:] // keep only the newest entries
	}
	h.broadcastLocked(msg)
}

// broadcastLocked queues msg without blocking; slow clients are removed. h.mu must be held.
func (h *liveHub) broadcastLocked(msg liveMsg) {
	for c := range h.clients {
		if !c.wants(msg.pool) {
			continue
		}
		select {
		case c.send <- msg.data:
		default: // queue full: one slow browser must not stall the others
			h.removeLocked(c)
		}
	}
}

// removeLocked unregisters a client exactly once. h.mu must be held.
func (h *liveHub) removeLocked(c *liveClient) {
	if h.clients[c] {
		delete(h.clients, c)
		close(c.send)
	}
}

// remove is the locking wrapper around removeLocked.
func (h *liveHub) remove(c *liveClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removeLocked(c)
}

// serveWS upgrades the request, registers the client and runs its read loop.
func (h *liveHub) serveWS(w http.ResponseWriter, r *http.Request) {
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade has already written the HTTP error
	}
	pool := r.URL.Query().Get("pool")
	if pool == "all" {
		pool = ""
	}
	c := &liveClient{pool: pool, send: make(chan []byte, liveSendBuffer)}

	h.mu.Lock()
	if len(h.clients) >= liveMaxClients {
		h.mu.Unlock()
		conn.Close()
		return
	}
	c.send <- statusBytes(h.upstream) // first message: current feed state
	for _, m := range h.history {     // then the recent trades matching the filter
		if c.wants(m.pool) {
			c.send <- m.data
		}
	}
	h.clients[c] = true
	h.mu.Unlock()

	go writeLive(conn, c)

	// read loop: browsers send no data, but reading is needed to process pong and close
	defer h.remove(c)
	conn.SetReadLimit(512) // bytes
	extend := func() error { return conn.SetReadDeadline(time.Now().Add(livePongTimeout)) }
	conn.SetPongHandler(func(string) error { return extend() })
	_ = extend()
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

// writeLive is the only writer of a connection: it sends queued messages and pings.
func writeLive(conn *websocket.Conn, c *liveClient) {
	ticker := time.NewTicker(livePingPeriod)
	defer func() {
		ticker.Stop()
		conn.Close() // also ends the read loop
	}()
	for {
		select {
		case data, ok := <-c.send:
			if !ok {
				return // removed by the hub
			}
			_ = conn.SetWriteDeadline(time.Now().Add(liveWriteTimeout))
			if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
				return
			}
		case <-ticker.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(liveWriteTimeout)); err != nil {
				return
			}
		}
	}
}