"use client";

import { useEffect, useRef, useState } from "react";

/** One trade as sent by the Go backend (mirrors the liveTrade struct). */
export interface LiveTrade {
  pool: string;
  kind: "buy" | "sell" | "";
  usd: number;
  price_usd: number;
  base_amount: number;
  quote_amount: number;
  wallet: string;
  hash: string;
  block: number;
  time_ms: number;
}

/** Server message (mirrors the liveEnvelope struct). */
type LiveMessage =
  | { type: "trade"; trade: LiveTrade }
  | { type: "status"; upstream: boolean };

/** WebSocket base of the Go backend; Next.js rewrites are not relied on for upgrades. */
const WS_BASE = process.env.NEXT_PUBLIC_WS_URL ?? "ws://localhost:8080";
/** Maximum number of trades kept in state. */
const MAX_TRADES = 100;
/** Longest pause between reconnect attempts, ms. */
const MAX_DELAY_MS = 30_000;
/** How often buffered trades are flushed to React state, ms. */
const FLUSH_MS = 250;

/** Subscribes to live trades of one pool ("all" = every pool), reconnecting automatically. */
export function useLiveTrades(pool: string = "all", onTrades?: (batch: LiveTrade[]) => void) {
  // ref хранит свежий callback, не переоткрывая сокет
  const onTradesRef = useRef(onTrades);
  onTradesRef.current = onTrades;

  const [trades, setTrades] = useState<LiveTrade[]>([]); // newest first
  const [live, setLive] = useState(false); // true while the CoinGecko feed is up

  useEffect(() => {
    let socket: WebSocket | null = null;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let attempt = 0; // consecutive failed connections
    let closed = false; // set on unmount or pool change
    let buffer: LiveTrade[] = []; // trades received since the last flush

    setTrades([]);

    // batching: at most 1000 / FLUSH_MS = 4 re-renders per second
    const flush = setInterval(() => {
      if (buffer.length === 0) return;
      const fresh = buffer.reverse(); // newest first
      buffer = [];
      onTradesRef.current?.(fresh);
      setTrades((prev) => [...fresh, ...prev].slice(0, MAX_TRADES));
    }, FLUSH_MS);

    /** Opens the socket and wires its handlers. */
    const connect = () => {
      socket = new WebSocket(`${WS_BASE}/api/ws/trades?pool=${encodeURIComponent(pool)}`);
      socket.onopen = () => {
        attempt = 0;
        // the server replays its history on connect, so clear to avoid duplicates
        buffer = [];
        setTrades([]);
      };
      socket.onmessage = (event: MessageEvent<string>) => {
        const msg = JSON.parse(event.data) as LiveMessage;
        if (msg.type === "trade") buffer.push(msg.trade);
        else setLive(msg.upstream);
      };
      socket.onclose = () => {
        setLive(false);
        if (closed) return;
        // exponential backoff: delay = min(1000 * 2^attempt, MAX_DELAY_MS)
        retry = setTimeout(connect, Math.min(1000 * 2 ** attempt++, MAX_DELAY_MS));
      };
    };

    connect();

    // cleanup: stop timers and close the socket
    return () => {
      closed = true;
      clearInterval(flush);
      clearTimeout(retry);
      socket?.close();
    };
  }, [pool]);

  return { trades, live };
}