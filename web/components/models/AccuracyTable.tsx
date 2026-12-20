'use client';
// AccuracyTable: live-точность — каждый прогноз сравнивается с тем, что цена реально сделала к концу горизонта.
import { useDashboard } from '@/context/DashboardContext';
import { BlockLoader } from '@/components/BlockLoader';
import { bp, tone } from '@/lib/format';
import type { Dict } from '@/lib/types';

export function AccuracyTable() {
  const { signals, loadingOverview, loadingDetail } = useDashboard();
  const busy = loadingOverview || loadingDetail;
  let body;
  if (!signals || signals.source !== 'inference') body = <p className="hint">Live accuracy appears when ML inference is connected.</p>;
  else if (!signals.models.length) body = <p className="hint">Waiting for the first predictions to reach their horizon.</p>;
  else {
    body = (
      <>
        <div className="scroll">
          <table>
            <thead><tr>{['MODEL', 'HORIZON', 'CHECKED', 'HIT RATE', 'AVG TRADE (NO FEES)'].map((t) => <th key={t}>{t}</th>)}</tr></thead>
            <tbody>
              {(signals.models as Dict[]).map((m, i) => (
                <tr key={`${m.model}-${m.horizon_min}-${i}`}>
                  <td>{m.model}</td>
                  <td>{m.horizon_min ? `${m.horizon_min}m` : '—'}</td>
                  <td>{String(m.evaluated)}</td>
                  {/* Цвет hit rate — относительно 50% (монетка) */}
                  <td className={tone(m.accuracy - 0.5)}>{(m.accuracy * 100).toFixed(1)}%</td>
                  {/* Средняя сделка = средняя лог-доходность на сделку, переведённая в bp (× 1e4) */}
                  <td className={tone(m.avg_trade_log_return)}>{bp(m.avg_trade_log_return * 1e4)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <p className="note">Each row is one model target at one forecast horizon. A hit rate near 50% means no edge over a coin flip. Average trade excludes fees and slippage, so compare it with the round-trip cost.</p>
      </>
    );
  }
  return (
    <div className="panel" id="accuracy-card" aria-busy={busy || undefined}>
      <div id="accuracy-body">{body}</div>
      {busy && <BlockLoader label="live model accuracy" />}
    </div>
  );
}
