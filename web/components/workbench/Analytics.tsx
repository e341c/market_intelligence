// Analytics: герой пула и три карточки аналитики Workbench (сила дисбаланса, стоимость исполнения, прогноз моделей).
import Link from 'next/link';
import { Fragment } from 'react';
import { VOL_WORDS } from '@/lib/constants';
import { bp, cap, fix1, fmtValue, horizonOf, ok, price, sideTone, signed, tone, usd, valueTone } from '@/lib/format';
import type { Dict } from '@/lib/types';

// Шапка пула: цена, изменение за 24ч, заголовок состояния рынка и ключевые факты.
export function Hero({ d }: { d: Dict | null }) {
  if (!d) {
    return (
      <>
        <div><div className="hero-name">—</div><div className="hero-price"><b>—</b> <span className="flat">—</span></div></div>
        <div className="hero-text"><div className="headline" aria-live="polite">Loading…</div><div className="sub" /></div>
        <div className="facts" />
      </>
    );
  }
  const f15 = d.flow[1], im = d.imbalance, p = d.pool; // flow[1] — окно 15 минут
  const vol = d.volatility.available
    ? `${VOL_WORDS[d.volatility.level - 1]} (${d.volatility.rv_1h_pct.toFixed(2)}% realized over 1h)` : 'not enough minute data';
  const facts: [string, string][] = [
    ['Liquidity', usd(p.reserve_usd)], ['Trades · 15m', String(f15.buys + f15.sells)],
    ['Buy / sell · 15m', `${usd(f15.buy_usd)} / ${usd(f15.sell_usd)}`], ['z-score · 15m', signed(f15.z)],
  ];
  return (
    <>
      <div>
        <div className="hero-name">{`${p.name} · ${p.dex || 'Solana'}`}</div>
        <div className="hero-price"><b>${price(p.price_usd)}</b> <span className={tone(p.price_change_24h)}>{signed(p.price_change_24h, 2)}% 24h</span></div>
      </div>
      <div className="hero-text">
        <div className="headline" aria-live="polite">{im.side === 'balanced' ? 'Order flow is balanced' : `${cap(im.strength)} ${im.side} pressure`}</div>
        <div className="sub">{`Volatility is ${vol}. Net 15m flow ${usd(d.depth.net_flow_usd_15m)} vs ${usd(d.depth.side_reserve_usd)} depth per side implies ${signed(d.depth.displacement_pct, 2)}% displacement.`}</div>
      </div>
      <div className="facts">
        {facts.map(([k, v]) => <div className="fact" key={k}><span>{k}</span><b>{v}</b></div>)}
      </div>
    </>
  );
}

// Сила дисбаланса по окнам 5/15/60 минут. Ширина полосы = |TFI| × 50% (центр — ноль).
export function StrengthBody({ flow }: { flow: Dict[] | undefined }) {
  return (
    <div id="strength-body">
      {(flow || []).map((w) => {
        // Сила по |z|: ≥ 2 — strong, ≥ 1 — moderate, иначе weak.
        const strength = Math.abs(w.z) >= 2 ? 'strong' : Math.abs(w.z) >= 1 ? 'moderate' : 'weak';
        return (
          <div className="win" key={w.window_sec}>
            <b>{w.window_sec / 60}m</b>
            <div className="bar"><i className={Number(w.tfi) >= 0 ? 'buy' : 'sell'} style={{ width: `${Math.min(50, Math.abs(Number(w.tfi)) * 50)}%` }} /></div>
            <div>
              <b className={tone(w.z)}>z {signed(w.z)}</b><span className={`chip ${strength === 'strong' ? 'strong' : ''}`}> {strength}</span>
              <small>Buy {usd(w.buy_usd)} · Sell {usd(w.sell_usd)}{w.partial ? ' · partial window' : ''}</small>
            </div>
          </div>
        );
      })}
    </div>
  );
}

// Стоимость исполнения: вероятность неблагоприятного дрейфа и график «стоимость от размера ордера» (ось X — логарифмическая).
// Пунктирная линия — размер вашего ордера (SOL × цена SOL).
export function ExecutionBody({ ex, sizeSol, solPrice }: { ex: Dict | undefined; sizeSol: number; solPrice: number }) {
  if (!ex) return <><div id="adverse-box" className="adverse" /><div id="cost-chart" /></>;
  const p: number = ex.p_adverse;
  const pts: Dict[] = ex.curve || [];
  // Геометрия графика: viewBox W×H и поля m (слева, справа, сверху, снизу); pts — точки кривой стоимости.
  const W = 360, H = 170, m = { l: 40, r: 10, t: 10, b: 24 };
  let chart = null;
  if (pts.length) {
    // Ось X = log10(размер ордера): x0..x1 — логарифмический диапазон. Ось Y: 0..ymax (максимум стоимости + 10% запаса).
    const xs = pts.map((c) => Math.log10(c.size_usd)), x0 = Math.min(...xs), x1 = Math.max(...xs);
    const ymax = Math.max(...pts.flatMap((c) => [c.buy_bps, c.sell_bps])) * 1.1;
    // X(v): размер в USD -> пиксель = левое поле + (log10(v) − x0)/(x1 − x0) × ширина графика.
    // Y(v): стоимость в bp -> пиксель = низ − v/ymax × высота графика (в SVG Y растёт вниз).
    const X = (v: number) => m.l + (Math.log10(v) - x0) / (x1 - x0) * (W - m.l - m.r);
    const Y = (v: number) => H - m.b - v / ymax * (H - m.t - m.b);
    // mine — размер вашего ордера в USD = количество SOL × цена SOL.
    const mine = sizeSol * (solPrice || 0);
    const showMine = mine >= pts[0].size_usd && mine <= pts[pts.length - 1].size_usd; // рисуем только внутри диапазона кривой
    chart = (
      <svg viewBox={`0 0 ${W} ${H}`} role="img" aria-label="Execution cost versus order size">
        {/* Четыре горизонтальные линии сетки на уровнях ymax × i / 3 с подписями оси Y */}
        {[0, 1, 2, 3].map((i) => {
          const v = ymax * i / 3;
          return (
            <Fragment key={i}>
              <line x1={m.l} x2={W - m.r} y1={Y(v)} y2={Y(v)} stroke="rgba(255,255,255,.08)" />
              <text x={m.l - 6} y={Y(v) + 4} textAnchor="end" fill="#8b93a3" fontSize={10}>{v.toFixed(0)}</text>
            </Fragment>
          );
        })}
        {/* Кривые стоимости покупки и продажи: ломаная + маркеры в каждой точке */}
        {([['buy_bps', '#3ddc97'], ['sell_bps', '#ff6b6b']] as const).map(([k, c]) => (
          <Fragment key={k}>
            <polyline points={pts.map((q) => `${X(q.size_usd)},${Y(q[k])}`).join(' ')} fill="none" stroke={c} strokeWidth={2} />
            {pts.map((q) => <circle key={q.size_usd} cx={X(q.size_usd)} cy={Y(q[k])} r={3} fill={c} />)}
          </Fragment>
        ))}
        {/* Подписи оси X: размеры ордера в USD */}
        {pts.map((q) => <text key={q.size_usd} x={X(q.size_usd)} y={H - 6} textAnchor="middle" fill="#8b93a3" fontSize={10}>{usd(q.size_usd)}</text>)}
        {showMine && (
          <>
            <line x1={X(mine)} x2={X(mine)} y1={m.t} y2={H - m.b} stroke="#f5b84a" strokeDasharray="4 3" />
            <text x={X(mine) + 4} y={m.t + 10} fill="#f5b84a" fontSize={10}>your order {usd(mine)}</text>
          </>
        )}
      </svg>
    );
  }
  return (
    <>
      <div id="adverse-box" className="adverse">
        <b>{!ok(p) ? '—' : p < 0.01 ? '<1%' : `${(p * 100).toFixed(0)}%`}</b>
        <span>chance price drifts &gt; {ex.tolerance_bps} bps against you within {ex.latency_sec}s of quoting</span>
      </div>
      <div id="cost-chart">{chart}</div>
    </>
  );
}

// Краткий прогноз: карточка consensus и по строке на каждую модель return/direction/volatility.
export function OutlookBody({ fc }: { fc: Dict | undefined }) {
  if (!fc) return <div id="outlook-body" />;
  if (fc.source === 'baseline') {
    const m = fc.models[0];
    return <div id="outlook-body"><p>{`${m.model}: ${m.bias} (P(up) ${(m.prob_up * 100).toFixed(0)}%). ML models are not connected.`}</p></div>;
  }
  const c: Dict | undefined = fc.combined;
  const side = c ? (c.side === 'buy' ? 'Long' : c.side === 'sell' ? 'Short' : 'Neutral') : '';
  const rows: Dict[] = (fc.models as Dict[]).filter((m) => m.kind === 'return' || m.kind === 'direction' || m.kind === 'volatility');
  return (
    <div id="outlook-body">
      {c && (
        <div className={`consensus ${sideTone(c.side)}`}>
          <b>5m consensus · {side}</b>
          <span>Score {signed(c.score, 2)} · expected {bp(c.expected_return_bps)}</span>
          <small>{`Direction score ${signed(c.direction_score, 2)} + return score ${signed(c.return_score, 2)}. Risk context: σ ${Number(c.sigma_move_bps || 0).toFixed(1)} bp; MFE ${fix1(c.mfe_bps)} bp; MAE ${fix1(c.mae_bps)} bp.`}</small>
        </div>
      )}
      {!rows.length && <p className="hint">No model output for this pool yet.</p>}
      {rows.map((m) => (
        <div className="out-row" key={m.model + m.kind}>
          <span>{m.model}</span>
          <span>
            {/* Показываем только горизонты 1m, 5m и 15m, отсортированные по горизонту */}
            {Object.entries(m.values as Dict).sort((a, b) => horizonOf(a[0]) - horizonOf(b[0])).filter(([k]) => [1, 5, 15].includes(horizonOf(k))).map(([k, v]) => (
              <Fragment key={k}><span className={`chip ${valueTone(m.kind, v)}`}>{`${horizonOf(k)}m ${fmtValue(m.kind, m.unit, v)}`}</span>{' '}</Fragment>
            ))}
          </span>
        </div>
      ))}
      {((fc.skipped || []) as Dict[]).map((s) => <p className="skipped" key={s.model}>{`${s.model}: unavailable — ${s.reason}`}</p>)}
    </div>
  );
}

// Подпись под карточкой прогноза со ссылкой на экран Models.
export function OutlookNote() {
  return <p className="note">Direction and return vote on side. Volatility, MFE and MAE describe expected range and risk. <Link href="/models">All model outputs →</Link></p>;
}
