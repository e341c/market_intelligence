'use client';
// MarketView: экран Market — полоса показателей, «пульс» рынка, карта потока ордеров и рейтинг дисбаланса.
import type { CSSProperties } from 'react';
import { useRouter } from 'next/navigation';
import { useDashboard } from '@/context/DashboardContext';
import { BlockLoader } from '@/components/BlockLoader';
import { ok, price, signed, tone, usd } from '@/lib/format';
import type { Dict } from '@/lib/types';

// Подпись давления: «balanced» или «сторона · сила» (например «buy · strong»).
const pressureLabel = (r: Dict): string => (r.side === 'balanced' ? 'balanced' : `${r.side} · ${r.strength}`);

// Верхняя полоса: объём 24ч, активные пулы, медианная волатильность 1ч, точность моделей.
function Strip({ o }: { o: Dict | null }) {
  const { loadingOverview } = useDashboard();
  const note = !o ? '' : o.accuracy_source === 'live_predictions'
    ? (o.model_samples ? `${o.model_samples} evaluated predictions` : 'awaiting first evaluated predictions')
    : `baseline backtest · ${o.model_samples ?? 0} samples`;
  return (
    <div className="strip" id="market-overview" aria-label="Market overview" aria-busy={loadingOverview || undefined}>
      <div className="stat"><span>Volume 24h · tracked</span><b>{o ? usd(o.total_volume_usd) : '—'}</b></div>
      <div className="stat"><span>Active pools</span><b>{o ? `${o.active_pools ?? '—'} / ${o.tracked_pools ?? '—'}` : '—'}</b></div>
      <div className="stat"><span>Median volatility 1h</span><b>{o && ok(o.median_volatility_pct) ? `${Number(o.median_volatility_pct).toFixed(2)}%` : '—'}</b></div>
      <div className="stat"><span>Live model accuracy</span><b>{o && ok(o.model_accuracy) ? `${(Number(o.model_accuracy) * 100).toFixed(1)}%` : '—'}</b><small>{note}</small></div>
      {loadingOverview && <BlockLoader label="market overview" empty={!o} />}
    </div>
  );
}

// Одно предложение о состоянии рынка: сколько пулов склоняются к покупкам/продажам и где дисбаланс сильнее всего.
function Pulse({ rows, hasData }: { rows: Dict[]; hasData: boolean }) {
  const { status, loadingOverview } = useDashboard();
  let text: string;
  if (status.text === 'WARMING UP') text = 'Backend is loading its first market snapshot…';
  else if (!hasData) text = 'Loading market…';
  else if (!rows.length) text = 'No pools tracked yet.';
  else {
    const buys = rows.filter((r) => r.side === 'buy'), sells = rows.filter((r) => r.side === 'sell');
    const strong = (a: Dict[]) => a.filter((r) => r.strength === 'strong').length, top = rows[0]; // строки уже отсортированы по |z|
    text = `${buys.length} of ${rows.length} pools lean to buying (${strong(buys)} strong), ${sells.length} to selling (${strong(sells)} strong). `
      + (top.side === 'balanced' ? 'No pool shows a meaningful imbalance right now.' : `Strongest: ${top.name} — ${top.strength} ${top.side} pressure, z ${signed(top.z)}.`);
  }
  return (
    <div className="pulse" id="pulse" aria-live="polite" aria-busy={loadingOverview || undefined}>
      {text}
      {loadingOverview && <BlockLoader label="market summary" />}
    </div>
  );
}

// Карта потока ордеров: по плитке на пул; цвет и яркость = знак и величина
// TFI = (buy − sell) / (buy + sell) — дисбаланс потока в диапазоне [−1, 1].
function Tiles({ rows, onOpen }: { rows: Dict[]; onOpen: (addr: string) => void }) {
  const { pool, loadingOverview } = useDashboard();
  return (
    <div className="tiles" id="tiles" aria-busy={loadingOverview || undefined}>
      {rows.map((r) => {
        // tot — суммарный объём; tfi — дисбаланс (0, если объёма нет)
        const tot = Number(r.buy_usd) + Number(r.sell_usd), tfi = tot > 0 ? (Number(r.buy_usd) - Number(r.sell_usd)) / tot : 0;
        // --heat = min(1, |TFI| × 1.4): множитель 1.4 усиливает слабые дисбалансы, чтобы они оставались видны.
        const style = { '--heat': Math.min(1, Math.abs(tfi) * 1.4).toFixed(2) } as CSSProperties;
        // Ширина зелёного сегмента = доля покупок в %, 50%, если объёма нет.
        const buyShare = tot > 0 ? Number(r.buy_usd) / tot * 100 : 50;
        return (
          <button key={r.address} type="button" style={style} onClick={() => onOpen(r.address)}
            className={`tile${tfi < 0 ? ' sell' : ''}${r.address === pool ? ' active' : ''}`}>
            <div className="tile-top"><b>{r.name || r.address.slice(0, 6)}</b><span className="flat">${price(r.price_usd)}</span></div>
            <div className="tile-row">
              <span className={`chip ${r.strength === 'strong' ? 'strong' : ''}`}>{pressureLabel(r)}</span>
              <span className={tone(r.price_change_24h)}>{signed(r.price_change_24h, 2)}% 24h</span>
            </div>
            <div className="split"><i style={{ width: `${buyShare}%` }} /><i style={{ flex: 1 }} /></div>
            <div className="tile-row">
              <span>Net {usd(Number(r.buy_usd) - Number(r.sell_usd))}</span>
              <span>{ok(r.rv_1h_pct) ? `σ1h ${Number(r.rv_1h_pct).toFixed(2)}%` : 'σ1h —'}</span>
            </div>
          </button>
        );
      })}
      {loadingOverview && <BlockLoader label="pool map" empty={!rows.length} />}
    </div>
  );
}

// Рейтинг дисбаланса (строки уже отсортированы по |z| на бэкенде).
function Scanner({ rows, onOpen }: { rows: Dict[]; onOpen: (addr: string) => void }) {
  const { pool, loadingOverview } = useDashboard();
  return (
    <div className="panel" id="scanner-block" aria-busy={loadingOverview || undefined}>
      <div className="scroll">
        <table>
          <thead><tr><th>POOL</th><th>PRESSURE</th><th>z</th><th>NET FLOW</th><th>IMPLIED MOVE</th><th>VOL 1H</th></tr></thead>
          <tbody>
            {rows.map((r) => {
              const net = Number(r.buy_usd) - Number(r.sell_usd); // net = buy − sell, USD
              return (
                <tr key={r.address} className={`pick${r.address === pool ? ' active' : ''}`} onClick={() => onOpen(r.address)}>
                  <td>{r.name}</td>
                  <td><span className={`chip ${r.strength === 'strong' ? 'strong' : ''}`}>{pressureLabel(r)}</span></td>
                  <td className={tone(r.z)}>{signed(r.z)}</td>
                  <td className={tone(net)}>{`${net >= 0 ? '+' : '−'}${usd(Math.abs(net))}`}</td>
                  <td className={tone(r.displacement_pct)}>{signed(r.displacement_pct, 2)}%</td>
                  <td>{ok(r.rv_1h_pct) ? `${Number(r.rv_1h_pct).toFixed(2)}%` : '—'}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      <p className="note">z = net flow ÷ √Σ(trade size²): distance from a coin-flip. |z| &lt; 1 weak, 1–2 moderate, ≥ 2 strong. Implied move: what this net flow alone would do to price in a pool of this depth.</p>
      {loadingOverview && <BlockLoader label="imbalance ranking" />}
    </div>
  );
}

export function MarketView() {
  const { overview, scanner, selectPool } = useDashboard();
  const router = useRouter();
  // Клик по плитке/строке: выбираем пул и переходим на Workbench.
  const open = (addr: string) => { selectPool(addr); router.push('/workbench'); };
  return (
    <section id="view-market" className="view">
      <Strip o={overview} />
      <Pulse rows={scanner} hasData={overview !== null} />
      <h2 className="section-title">Order-flow map <small>15 min · colour = buy/sell imbalance, click a pool to analyse it</small></h2>
      <Tiles rows={scanner} onOpen={open} />
      <h2 className="section-title">Imbalance ranking</h2>
      <Scanner rows={scanner} onOpen={open} />
    </section>
  );
}
