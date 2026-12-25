// Построение оверлеев графика из данных дашборда (порт buildFan / buildModelMetrics / buildOverlays).
import type { Candle, ChartOverlays, Dict, Fan, ModelMetric } from './types';
import { OUTCOMES } from './constants';
import { horizonOf, ok, signed } from './format';

// Веер прогноза: mid = P0 × (1 + bp/1e4), границы = P0 × (1 + (bp ∓ σ1m·√h)/1e4).
// bp — средний прогноз доходности по всем моделям return, P0 — последняя цена закрытия,
// h — горизонт в минутах. Множитель √h — масштабирование волатильности со временем (случайное блуждание).
export function buildFan(detail: Dict | null, candles: Candle[]): Fan | null {
  // опорная свеча — на момент прогноза, чтобы веер не прыгал вслед за живой ценой
  const last = [...candles].reverse().find((c) => c.T <= (detail?.updated_at ?? 0)) || candles[candles.length - 1];
  if (!detail || !last) return null;
  const models: Dict[] = detail.forecast.models?.filter((m: Dict) => m.kind === 'return') || [];
  if (!models.length) return null;
  const sigma: number = detail.volatility.available ? detail.volatility.sigma_1m_bps : 0; // σ одной минуты, bp
  const points: Fan['points'] = [];
  [1, 5, 15, 30, 60].forEach((h) => {
    const vals = models.map((m) => m.values[`target_return_${h}m`]).filter(ok);
    if (!vals.length) return;
    // b — средний прогноз в bp; band — полуширина полосы σ1m·√h; p0 — цена отсчёта.
    const b = vals.reduce((a, c) => a + Number(c), 0) / vals.length, band = sigma * Math.sqrt(h), p0 = last.C;
    points.push({ h, bp: b, mid: p0 * (1 + b / 1e4), lo: p0 * (1 + (b - band) / 1e4), hi: p0 * (1 + (b + band) / 1e4) });
  });
  return points.length ? { t0: detail.updated_at, p0: last.C, points } : null;
}

// Собирает все цели моделей выбранного пула из ответа /api/signals и приводит к единицам отображения (bp, %, score).
export function buildModelMetrics(signals: Dict | null, pool: string): ModelMetric[] {
  const list: Dict[] = signals?.signals || [];
  const out: ModelMetric[] = list
    .filter((m) => m.pool_address === pool && m.kind && ((m.display && Object.keys(m.display).length) || m.targets))
    .map((m) => {
      const displayReady = !!(m.display && Object.keys(m.display).length > 0); // бэкенд уже перевёл единицы
      const source: Dict = displayReady ? m.display : (m.targets || {});
      const unit: string = m.unit || (m.kind === 'direction' || m.kind === 'volatility' ? '%' : 'bp');
      const points = Object.entries(source).map(([key, raw]) => {
        let value = Number(raw);
        if (!displayReady) {
          // Перевод сырых целей: вероятность [0,1] -> %, лог-доходность -> bp (× 10000), доля -> %.
          if (m.kind === 'direction' && value >= 0 && value <= 1) value *= 100;
          else if (unit === 'bp') value *= 10000;
          else if (unit === '%' && Math.abs(value) <= 1) value *= 100;
        }
        return { h: horizonOf(key), value };
      }).filter((p) => p.h > 0 && Number.isFinite(p.value)).sort((a, b) => a.h - b.h);
      return { model: m.model || m.kind, kind: m.kind, unit, asOf: Number(m.as_of || m.generated_at || 0), points };
    }).filter((m) => m.points.length && m.asOf > 0);
  // Добавляем итоговый consensus-score как ещё одну «псевдомодель».
  const combined: Dict[] = (signals?.combined || []).filter((x: Dict) => x.pool_address === pool);
  if (combined.length) {
    const first = combined[0];
    out.push({
      model: 'combined consensus', kind: 'combined', unit: 'score', asOf: Number(first.as_of || 0),
      points: combined.map((x) => ({ h: Number(x.signal?.horizon_min || 0), value: Number(x.signal?.score) }))
        .filter((p) => p.h > 0 && Number.isFinite(p.value)).sort((a, b) => a.h - b.h),
    });
  }
  return out;
}

// Входные данные для построения оверлеев.
export interface OverlayInput {
  detail: Dict | null;     // ответ /api/microstructure?pool=...
  signals: Dict | null;    // ответ /api/signals
  pool: string;            // адрес выбранного пула
  candles: Candle[];       // свечи графика
  side: 'buy' | 'sell';    // выбранное направление (для превью TP/SL)
  sim: Dict | null;        // результат симуляции позиции
  pick: number | null;     // время выбранной свечи входа
  tp: number;              // take profit, bp
  sl: number;              // stop loss, bp
}

// Оверлеи графика: прогнозы, позиция (результат симуляции или превью TP/SL) и маркер входа.
export function buildOverlays(i: OverlayInput): ChartOverlays {
  const dir = i.side === 'buy' ? 1 : -1; // направление: +1 long, −1 short
  const over: ChartOverlays = { fan: buildFan(i.detail, i.candles), modelMetrics: buildModelMetrics(i.signals, i.pool), pickT: i.pick };
  const s = i.sim;
  if (s) {
    const label = `${s.reason ? OUTCOMES[s.reason] || s.reason : OUTCOMES.open} ${signed(s.pnl.net_bps)} bp`;
    // Цена точки пути = вход × (1 + направление × bps / 1e4): переводит накопленный PnL в bp обратно в цену.
    over.position = {
      entryT: s.entry.t, entryPx: s.entry.price, dir: s.direction, tp: s.levels.tp, sl: s.levels.sl, exitLabel: label,
      exitT: s.bars > 0 || s.status === 'closed' ? s.exit.t : null, exitPx: s.exit.price,
      path: s.path.map((p: Dict) => ({ t: p.t, price: s.entry.price * (1 + s.direction * p.bps / 1e4) })),
    };
    if (s.status === 'open') { over.position.exitT = null; over.position.exitPx = null; } // у открытой позиции нет маркера выхода
  } else if (i.candles.length) {
    // Превью до симуляции: цена TP = C × (1 + dir × tp/1e4), цена SL = C × (1 − dir × sl/1e4), tp/sl в bp.
    const last = i.candles[i.candles.length - 1];
    const c = i.pick ? i.candles.find((q) => q.T === i.pick) || last : last;
    over.position = { entryT: c.T, entryPx: c.C, dir, tp: i.tp > 0 ? c.C * (1 + dir * i.tp / 1e4) : 0, sl: i.sl > 0 ? c.C * (1 - dir * i.sl / 1e4) : 0 };
  }
  return over;
}
