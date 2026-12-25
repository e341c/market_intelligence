// liveCandles: объединяет свечи и поток ордеров из REST с живыми сделками.
import type { LiveTrade } from '@/hooks/useLiveTrades';
import type { Candle, FlowBar, FlowData } from '@/lib/types';

const MIN_PRICE_USD = 1; // сделки меньше $1 не двигают цену (пыль даёт ложные тени)

/** Свечи REST + сделки. sec — длина свечи, сек; asOfMs — когда получен ответ REST. */
export function mergeLive(base: Candle[], trades: LiveTrade[], sec: number, asOfMs: number): Candle[] {
  if (base.length === 0) return base; // ждём историю
  // свеча из сделок; after — объём сделок, пришедших после ответа REST
  const live = new Map<number, Candle & { after: number }>();
  for (const t of [...trades].sort((a, b) => a.time_ms - b.time_ms)) {
    // начало свечи: T = floor(секунды / sec) * sec
    const T = Math.floor(t.time_ms / 1000 / sec) * sec;
    const p = t.usd >= MIN_PRICE_USD && t.price_usd > 0 ? t.price_usd : 0; // 0 = цену не учитываем
    let c = live.get(T);
    if (!c) {
      if (!p) continue; // свечу открывает только сделка с ценой
      c = { T, O: p, H: p, L: p, C: p, V: 0, after: 0 };
      live.set(T, c);
    } else if (p) {
      c.H = Math.max(c.H, p); // максимум
      c.L = Math.min(c.L, p); // минимум
      c.C = p;                // закрытие = последняя цена
    }
    c.V += t.usd;
    if (t.time_ms > asOfMs) c.after += t.usd;
  }
  const last = base[base.length - 1].T; // последняя свеча истории
  const out = base.map((c) => {
    const l = live.get(c.T);
    if (!l) return c;
    return {
      T: c.T, O: c.O, H: Math.max(c.H, l.H), L: Math.min(c.L, l.L),
      C: c.T >= last ? l.C : c.C, // закрытие меняем только у текущей свечи
      V: Math.max(c.V + l.after, l.V), // объём = max(REST + новые сделки, все сделки WS)
    };
  });
  // новые свечи — по возрастанию времени
  [...live.values()].sort((a, b) => a.T - b.T).forEach((c) => { if (c.T > last) out.push(c); });
  return out;
}

/** Поток ордеров REST + сделки по минутам (то же правило, что и для объёма). */
export function mergeFlow(flow: FlowData | null, trades: LiveTrade[], asOfMs: number): FlowData | null {
  if (!flow) return null; // без истории покрытие неизвестно
  const zero = (t: number): FlowBar => ({ t, buy: 0, sell: 0 });
  const all = new Map<number, FlowBar>(), after = new Map<number, FlowBar>(); // все сделки и только новые
  for (const tr of trades) {
    if (!tr.kind) continue;
    const t = Math.floor(tr.time_ms / 60000) * 60; // начало минуты, сек
    const a = all.get(t) || zero(t), n = after.get(t) || zero(t);
    a[tr.kind] += tr.usd;
    if (tr.time_ms > asOfMs) n[tr.kind] += tr.usd;
    all.set(t, a); after.set(t, n);
  }
  const bars = new Map((flow.bars || []).map((b) => [b.t, b]));
  all.forEach((a, t) => {
    const r = bars.get(t) || zero(t), n = after.get(t) || zero(t);
    bars.set(t, { t, buy: Math.max(r.buy + n.buy, a.buy), sell: Math.max(r.sell + n.sell, a.sell) });
  });
  return { ...flow, bars: [...bars.values()] };
}
