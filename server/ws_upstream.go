// Deprecated
// CoinGecko WebSocket client: OnchainTrade (G2) channel -> liveHub.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

// cgStreamURL — CoinGecko WebSocket endpoint (a var so tests can point it at a fake server).
var cgStreamURL = "wss://stream.coingecko.com/v1"

const (
	// cgIdentifier — channel identifier; the protocol expects JSON encoded as a string.
	cgIdentifier = `{"channel":"OnchainTrade"}`
	// cgReadTimeout — the server pings every 10 s, so 30 s of silence means a dead link.
	cgReadTimeout = 30 * time.Second
	// cgWriteTimeout — maximum time for one write to CoinGecko.
	cgWriteTimeout = 10 * time.Second
	// cgMinBackoff / cgMaxBackoff — bounds of the reconnect delay.
	cgMinBackoff = time.Second
	cgMaxBackoff = 30 * time.Second
	// cgStableAfter — a connection that lived this long resets the reconnect delay.
	cgStableAfter = time.Minute
)

// cgMessage — union of the control frames and G2 trade frames sent by CoinGecko.
type cgMessage struct {
	Type    string `json:"type"`    // welcome / ping / confirm_subscription / reject_subscription
	Code    int    `json:"code"`    // status code of a control reply (2000 = OK)
	Message any    `json:"message"` // status text (a number in ping frames, hence any)

	Channel  string  `json:"c"`   // "G2" for trades
	Pool     string  `json:"pa"`  // pool address
	Hash     string  `json:"tx"`  // transaction hash
	From     string  `json:"txf"` // sender wallet
	Block    int64   `json:"bn"`  // block number
	Side     string  `json:"ty"`  // "b" = buy, "s" = sell
	Base     float64 `json:"to"`  // base token amount
	Quote    float64 `json:"toq"` // quote token amount
	USD      float64 `json:"vo"`  // trade volume in USD
	PriceUSD float64 `json:"pu"`  // token price in USD
	TimeMs   int64   `json:"t"`   // unix time, milliseconds
}

// runCoinGeckoStream keeps the upstream connection alive until ctx is cancelled,
// reconnecting with exponential backoff.
func runCoinGeckoStream(ctx context.Context, apiKey string, pools []string, out *liveHub) {
	backoff := cgMinBackoff
	for ctx.Err() == nil {
		started := time.Now()
		err := streamOnce(ctx, apiKey, pools, out)
		out.setUpstream(false) // tell browsers the feed is down
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > cgStableAfter {
			backoff = cgMinBackoff
		}
		// jitter: delay = backoff + random[0, backoff/2), so restarts do not synchronize
		delay := backoff + time.Duration(rand.Int63n(int64(backoff)/2+1))
		log.Printf("coingecko ws: %v; reconnecting in %s", err, delay.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		// next delay = min(2 * current, max)
		backoff = min(backoff*2, cgMaxBackoff)
	}
}

// streamOnce handles one connection: dial, subscribe, set pools, read until an error.
func streamOnce(ctx context.Context, apiKey string, pools []string, out *liveHub) error {
	header := http.Header{}
	header.Set("x-cg-pro-api-key", apiKey) // header keeps the key out of URLs and logs

	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, cgStreamURL, header)
	if err != nil {
		if resp != nil {
			return fmt.Errorf("dial: HTTP %d: %w", resp.StatusCode, err)
		}
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()

	// closing the socket on cancel unblocks ReadMessage
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	// extend pushes the read deadline forward after any sign of life
	extend := func() error { return conn.SetReadDeadline(time.Now().Add(cgReadTimeout)) }
	// answer protocol-level pings (required within 20 s) and extend the deadline
	conn.SetPingHandler(func(data string) error {
		if err := extend(); err != nil {
			return err
		}
		return conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(cgWriteTimeout))
	})

	// send writes one command frame with a deadline
	send := func(v any) error {
		if err := conn.SetWriteDeadline(time.Now().Add(cgWriteTimeout)); err != nil {
			return err
		}
		return conn.WriteJSON(v)
	}

	// step 1: subscribe to the channel
	if err := send(map[string]string{"command": "subscribe", "identifier": cgIdentifier}); err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}

	for {
		if err := extend(); err != nil {
			return err
		}
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
		var m cgMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			log.Printf("coingecko ws: bad frame: %v", err)
			continue
		}

		switch {
		case m.Type == "confirm_subscription":
			// step 2: choose the pools, formatted "network:address"
			ids := make([]string, len(pools))
			for i, p := range pools {
				ids[i] = "solana:" + p
			}
			// "data" is itself a JSON string inside the command
			data, err := json.Marshal(map[string]any{"network_id:pool_addresses": ids, "action": "set_pools"})
			if err != nil {
				return err
			}
			if err := send(map[string]string{"command": "message", "identifier": cgIdentifier, "data": string(data)}); err != nil {
				return fmt.Errorf("set_pools: %w", err)
			}
			out.setUpstream(true)
		case m.Type == "reject_subscription":
			return fmt.Errorf("subscription rejected (check API key and plan)")
		case m.Channel == "G2":
			out.publish(toLiveTrade(m))
		case m.Code != 0:
			log.Printf("coingecko ws: code %d: %v", m.Code, m.Message)
		}
	}
}

// toLiveTrade converts a G2 frame into the format sent to browsers.
func toLiveTrade(m cgMessage) liveTrade {
	kind := "" // stays empty if CoinGecko sends null
	switch m.Side {
	case "b":
		kind = "buy"
	case "s":
		kind = "sell"
	}
	return liveTrade{
		Pool: m.Pool, Kind: kind, USD: m.USD, PriceUSD: m.PriceUSD,
		BaseAmount: m.Base, QuoteAmount: m.Quote,
		Wallet: m.From, Hash: m.Hash, Block: m.Block, TimeMs: m.TimeMs,
	}
}
