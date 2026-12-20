// SimResult: результат симуляции позиции и проверка «edge» (ожидаемое движение против издержек).
import { OUTCOMES } from '@/lib/constants';
import { bp, fix1, hhmm, ok, price, signed, tone, usd, usdFull } from '@/lib/format';
import type { Dict } from '@/lib/types';

// Мини-график накопленного результата позиции (bp по минутам) с пунктирной нулевой линией.
function Sparkline({ path }: { path: Dict[] }) {
  // vals — накопленные bp; lo/hi всегда включают 0, чтобы нулевая линия была видна; span — размах значений.
  const W = 300, H = 54, vals: number[] = path.map((p) => p.bps), lo = Math.min(0, ...vals), hi = Math.max(0, ...vals), span = hi - lo || 1;
  // X: индекс -> пиксель по всей ширине. Y: значение -> пиксель с отступом 4px (большие значения выше).
  const X = (i: number) => i / Math.max(1, vals.length - 1) * W, Y = (v: number) => 4 + (hi - v) / span * (H - 8);
  return (
    <svg viewBox={`0 0 ${W} ${H}`} className="spark" preserveAspectRatio="none" role="img" aria-label="Position profit and loss path">
      <line x1={0} x2={W} y1={Y(0)} y2={Y(0)} stroke="rgba(255,255,255,.2)" strokeDasharray="3 3" />
      <polyline points={vals.map((v, i) => `${X(i)},${Y(v)}`).join(' ')} fill="none" stroke={vals[vals.length - 1] >= 0 ? '#3ddc97' : '#ff6b6b'} strokeWidth={2} />
    </svg>
  );
}

// Результат: исход, PnL в USD и bp, цены, издержки, MFE/MAE и шансы TP/SL при нулевом дрейфе.
export function SimResult({ s }: { s: Dict }) {
  const key: string = s.status === 'open' ? 'open' : s.reason;
  const kv: [string, string][] = [
    ['Entry', `${price(s.entry.price)} · ${hhmm(s.entry.t)}`],
    [s.status === 'open' ? 'Last price' : 'Exit', `${price(s.exit.price)} · ${hhmm(s.exit.t)}`],
    ['Gross move', bp(s.pnl.gross_bps)], ['Costs (in + out)', `${s.pnl.cost_bps.toFixed(1)} bp`],
    ['Best excursion', bp(s.mfe_bps)], ['Worst excursion', bp(s.mae_bps)], ['Held', `${s.bars} min`], ['Direction', s.direction > 0 ? 'Long' : 'Short'],
    ['Model horizon', `${s.model_horizon_min}m${s.models_applied ? ' · used' : ' · reference'}`], ['Timeout', `${s.timeout_min}m max`],
  ];
  const m: Dict | undefined = s.model_signal;
  const f: Dict = s.forward; // вероятности «вперёд» из модели случайного блуждания без дрейфа
  let modelLine = '';
  if (m) {
    const parts = [`consensus horizon ${m.horizon_min || s.model_horizon_min}m · simulation timeout ${s.timeout_min}m`];
    if (m.direction_score != null) parts.push(`direction ${signed(m.direction_score, 2)}`);
    if (m.return_score != null) parts.push(`return ${signed(m.return_score, 2)}`);
    parts.push(`MFE ${fix1(m.mfe_bps)} bp`, `MAE ${fix1(m.mae_bps)} bp`, `σ range ${fix1(m.sigma_move_bps)} bp`);
    if (m.simulation_tp_bps != null) parts.push(`model TP/SL ${Number(m.simulation_tp_bps).toFixed(1)} / ${Number(m.simulation_sl_bps).toFixed(1)} bp`);
    modelLine = `Model consensus · ${String(m.side || 'neutral').toUpperCase()} · score ${signed(m.score, 2)} · ${parts.join(' · ')}`;
  }
  return (
    <>
      <span className={`outcome ${key}`}>{OUTCOMES[key] || key}</span>
      <div className={`pnl ${tone(s.pnl.net_bps)}`}>{usdFull(s.pnl.usd)}</div>
      <small>{`${signed(s.pnl.net_bps)} bp net of costs · notional ${usd(s.notional_usd)}`}</small>
      <div className="kv">{kv.map(([k, v]) => <div key={k}><span>{k}</span><b>{v}</b></div>)}</div>
      {m && <div className="model-contribution">{modelLine}</div>}
      {s.path.length > 1 && <Sparkline path={s.path} />}
      {ok(f?.p_tp_first) && (
        <div className="odds">
          <small>{`Driftless odds: TP first ${(f.p_tp_first * 100).toFixed(0)}% · SL first ${((1 - f.p_tp_first) * 100).toFixed(0)}%`}</small>
          {/* Раздвоенная полоса: ширина первого сегмента = вероятность достичь TP раньше SL, % */}
          <div className="split"><i style={{ width: `${f.p_tp_first * 100}%` }} /><i style={{ flex: 1 }} /></div>
          <small>{`Chance to touch within ${s.timeout_min}m: TP ${ok(f.p_touch_tp) ? (f.p_touch_tp * 100).toFixed(0) : '—'}% · SL ${ok(f.p_touch_sl) ? (f.p_touch_sl * 100).toFixed(0) : '—'}% (σ ${Number(f.sigma_1m_bps).toFixed(1)} bp/min)`}</small>
        </div>
      )}
      {s.ambiguous && <small className="sell">TP and SL were both reached inside one candle; the stop is assumed to hit first.</small>}
      {s.bars === 0 && s.status === 'open' && <small>No candles after the entry yet: pick an earlier candle to replay, or read the odds above.</small>}
      <small>{s.note}</small>
    </>
  );
}

// Проверка edge: ожидаемое движение моделей минус круговые издержки (edge = ожидание − издержки, bp).
export function EdgeBox({ d, h }: { d: Dict; h: number }) {
  return (
    <>
      <div className={`verdict ${d.verdict.code}`}>Models · {h}m: {d.verdict.label}</div>
      {d.forecast.available && <small>{`Expected ${bp(d.forecast.expected_move_bps)} − costs ${d.costs.round_trip_bps.toFixed(1)} bp = edge ${bp(d.edge_bps)}`}</small>}
      <ul className="reasons">{(d.reasons as string[]).slice(0, 5).map((r, i) => <li key={i}>{r}</li>)}</ul>
    </>
  );
}
