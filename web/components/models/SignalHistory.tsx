'use client';
// SignalHistory: таблица сохранённых снимков сигналов моделей из локальной БД (/api/signals/history).
import { useEffect, useState } from 'react';
import { useDashboard } from '@/context/DashboardContext';
import { BlockLoader } from '@/components/BlockLoader';
import { api, enc } from '@/lib/api';
import { bp, fix1, hhmm, signed } from '@/lib/format';
import type { Dict } from '@/lib/types';

export function SignalHistory() {
  const { pool, tick } = useDashboard();
  const [rows, setRows] = useState<Dict[] | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  // Перезагружаем при смене пула и после каждого автообновления (tick).
  useEffect(() => {
    if (!pool) return;
    let alive = true;
    setLoading(true);
    api(`/api/signals/history?pool=${enc(pool)}`)
      .then((d) => { if (alive) { setRows(d.signals || []); setError(''); } })
      .catch((e: Error) => { if (alive) setError(e.message); })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
  }, [pool, tick]);

  let body;
  if (error) body = <p className="hint">Saved signal history unavailable: {error}</p>;
  else if (rows && !rows.length) body = <p className="hint">No saved model snapshots yet. They appear after the first successful inference refresh.</p>;
  else if (rows) {
    body = (
      <table className="history-table">
        <thead><tr>{['Time', 'Horizon', 'Signal', 'Score', 'Expected return', 'MFE / MAE', 'σ range'].map((x) => <th key={x}>{x}</th>)}</tr></thead>
        <tbody>
          {rows.map((r, i) => {
            const d: Dict = r.components || {}; // components — сохранённые детали consensus
            const cells = [hhmm(r.as_of), `${r.horizon_min}m`, r.side, signed(r.score, 2), bp(r.expected_return_bps), `${fix1(d.mfe_bps)} / ${fix1(d.mae_bps)} bp`, `${fix1(d.sigma_move_bps)} bp`];
            return <tr key={`${r.as_of}-${r.horizon_min}-${i}`}>{cells.map((x, j) => <td key={j}>{String(x)}</td>)}</tr>;
          })}
        </tbody>
      </table>
    );
  }
  return (
    <div className="panel" id="history-card">
      <div id="signal-history" className="history-list" aria-busy={loading || undefined}>
        {body}
        {loading && <BlockLoader label="saved signal history" empty={!rows} />}
      </div>
    </div>
  );
}
