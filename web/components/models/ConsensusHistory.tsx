'use client';
// ConsensusHistory: метрики hit rate по горизонтам и таблица «Recent consensus forecasts» с фильтрами и пагинацией.
// Фильтры соответствуют параметрам запроса /api/signals/consensus.
import { useEffect, useState, type Dispatch, type SetStateAction } from 'react';
import { useDashboard } from '@/context/DashboardContext';
import { BlockLoader } from '@/components/BlockLoader';
import { api } from '@/lib/api';
import { CF_DEFAULT, type ConsensusFilters } from '@/lib/constants';
import { bp, hhmm, ok, signed, tone } from '@/lib/format';
import type { Dict } from '@/lib/types';

// Строит строку запроса к /api/signals/consensus. Пустые/нулевые фильтры не передаются.
function consensusQuery(pool: string, f: ConsensusFilters, offset: number): URLSearchParams {
  const q = new URLSearchParams({ pool, limit: String(f.limit), offset: String(offset) });
  if (f.horizon > 0) q.set('horizon', String(f.horizon));
  if (f.side) q.set('side', f.side);
  if (f.result) q.set('result', f.result);
  if (f.minScore > 0) q.set('minScore', String(f.minScore));
  return q;
}

// Таблица «Scored forecast accuracy by horizon» (из data.metrics). Бэкенд считает её с теми же фильтрами Min |score| и Side.
function Metrics({ data }: { data: Dict }) {
  if (!data.metrics?.length) return <p className="hint">No settled forecasts match the selected score/side filters yet.</p>;
  return (
    <>
      <h3>Scored forecast accuracy by horizon</h3>
      <div className="scroll">
        <table className="history-table">
          <thead><tr>{['Horizon', 'Checked', 'Hits', 'Hit rate', 'Avg signed move'].map((x) => <th key={x}>{x}</th>)}</tr></thead>
          <tbody>
            {(data.metrics as Dict[]).map((m) => (
              <tr key={m.horizon_min}>
                <td>{m.horizon_min}m</td><td>{String(m.checked)}</td><td>{String(m.hits)}</td>
                {/* hit rate = hits / checked (доля с бэкенда, показываем в %); средний signed move в bp (плюс = сигнал в среднем верен) */}
                <td>{(Number(m.hit_rate) * 100).toFixed(1)}%</td><td>{bp(m.avg_signal_return_bps)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="note">Hit rate is calculated separately by horizon for non-neutral consensus calls, using the close-to-close move when that horizon completes. The table follows the Min |score| and Side filters. Forecasts overlap in time; results exclude fees and slippage.</p>
    </>
  );
}

// Таблица прогнозов и пагинатор. data.total приходит с бэкенда.
function ForecastTable({ data, onPage }: { data: Dict; onPage: (delta: number) => void }) {
  const sm: Dict | undefined = data.summary;
  const rows: Dict[] = data.history || [];
  const from = data.offset + 1, to = data.offset + rows.length; // «с–по из total»: from = offset + 1, to = offset + число строк страницы
  return (
    <>
      <h3>Recent consensus forecasts</h3>
      <p className="note">Consensus confidence is |score| on a 0–1 scale (signal strength), not a calibrated probability of a correct forecast.</p>
      {/* Сводка по всему отфильтрованному набору (не только странице): hit rate = hits / checked, считаются только закрытые не-нейтральные прогнозы */}
      {sm && (
        <div className="cf-summary">
          <b>{`${sm.hits} hits of ${sm.checked} checked`}</b>
          {/* Цвет — относительно 50% (монетка); без цвета, если закрытых сигналов ещё нет */}
          <span className={sm.checked > 0 ? tone(sm.hit_rate - 0.5) : 'flat'}>{sm.checked > 0 ? ` · hit rate ${(sm.hit_rate * 100).toFixed(1)}%` : ' · no settled signals yet'}</span>
          <small>{` · ${sm.misses} misses · ${sm.pending} pending · ${sm.neutral} neutral · ${sm.total} total`}</small>
        </div>
      )}
      {!rows.length ? <p className="hint">No forecasts match the selected filters.</p> : (
        <>
          <div className="scroll">
            <table className="history-table">
              <thead><tr>{['Time', 'Horizon', 'Side', 'Score', 'Confidence', 'Forecast', 'Actual move', 'Result'].map((x) => <th key={x}>{x}</th>)}</tr></thead>
              <tbody>
                {rows.map((r, i) => {
                  const result = r.checked ? (r.hit ? 'Hit' : 'Miss') : 'Pending'; // у непроверенных прогнозов исхода ещё нет
                  const cells = [hhmm(r.as_of), `${r.horizon_min}m`, String(r.side).toUpperCase(), signed(r.score, 2), ok(r.confidence) ? Number(r.confidence).toFixed(2) : '—',
                    bp(r.expected_return_bps), r.checked ? bp(r.actual_return_bps) : '—', result];
                  return (
                    <tr key={`${r.as_of}-${r.horizon_min}-${i}`}>
                      {cells.map((x, j) => <td key={j} className={j === 7 && r.checked ? (r.hit ? 'buy' : 'sell') : undefined}>{String(x)}</td>)}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <div className="pager">
            <button type="button" className="ghost" disabled={data.offset <= 0} onClick={() => onPage(-1)}>← Prev</button>
            <span>{`${from}–${to} of ${data.total}`}</span>
            {/* Next недоступна, когда дошли до конца отфильтрованного набора */}
            <button type="button" className="ghost" disabled={to >= data.total} onClick={() => onPage(1)}>Next →</button>
          </div>
        </>
      )}
    </>
  );
}

export function ConsensusHistory({ filters, setFilters }: { filters: ConsensusFilters; setFilters: Dispatch<SetStateAction<ConsensusFilters>> }) {
  const { pool, tick } = useDashboard();
  const [offset, setOffset] = useState(0);                    // смещение страницы (меняется кнопками Prev/Next)
  const [minInput, setMinInput] = useState(String(filters.minScore)); // текст поля Min |score| (применяется с задержкой)
  const [data, setData] = useState<Dict | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  // Изменение любого фильтра возвращает на первую страницу.
  const patch = (p: Partial<ConsensusFilters>) => { setFilters((f) => ({ ...f, ...p })); setOffset(0); };

  // Поле Min |score| применяется с задержкой 300 мс, чтобы не слать запрос на каждое нажатие клавиши.
  useEffect(() => {
    const t = setTimeout(() => {
      const v = Math.max(0, Number(minInput) || 0);
      if (v !== filters.minScore) patch({ minScore: v });
    }, 300);
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [minInput]);

  // Загрузка метрик и таблицы при смене пула, фильтров, страницы и после автообновления.
  useEffect(() => {
    if (!pool) return;
    let alive = true;
    setLoading(true);
    api(`/api/signals/consensus?${consensusQuery(pool, filters, offset)}`)
      .then((d) => {
        if (!alive) return;
        // Если после смены фильтра текущая страница оказалась за пределами набора — возвращаемся на первую.
        if (!d.history?.length && d.total > 0 && offset > 0) { setOffset(0); return; }
        setData(d); setError('');
      })
      .catch((e: Error) => { if (alive) setError(e.message); })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
  }, [pool, filters, offset, tick]);

  // Сброс: возвращаем элементы управления и состояние к значениям по умолчанию.
  const reset = () => { setMinInput(String(CF_DEFAULT.minScore)); setFilters({ ...CF_DEFAULT }); setOffset(0); };

  return (
    <div className="panel" id="consensus-card">
      <div className="filters" id="consensus-filters">
        {/* horizon: горизонт прогноза в минутах (0 = все) */}
        <label>Horizon
          <select id="cf-horizon" value={filters.horizon} onChange={(e) => patch({ horizon: Number(e.target.value) || 0 })}>
            <option value="0">All</option>
            {[1, 3, 5, 10, 15, 30, 60].map((h) => <option key={h} value={h}>{h}m</option>)}
          </select>
        </label>
        {/* side: направление consensus */}
        <label>Side
          <select id="cf-side" value={filters.side} onChange={(e) => patch({ side: e.target.value })}>
            <option value="">All</option><option value="buy">Buy</option><option value="sell">Sell</option><option value="neutral">Neutral</option>
          </select>
        </label>
        {/* result: статус расчёта прогноза */}
        <label>Result
          <select id="cf-result" value={filters.result} onChange={(e) => patch({ result: e.target.value })}>
            <option value="">All</option><option value="pending">Pending</option><option value="hit">Hit</option><option value="miss">Miss</option><option value="neutral">Neutral</option>
          </select>
        </label>
        {/* minScore: минимальный |score| (сила сигнала, 0..1) */}
        <label>Min |score|
          <input id="cf-minscore" type="number" min="0" max="1" step="0.05" value={minInput} onChange={(e) => setMinInput(e.target.value)} />
        </label>
        {/* limit: строк на странице */}
        <label>Rows
          <select id="cf-limit" value={filters.limit} onChange={(e) => patch({ limit: Number(e.target.value) || CF_DEFAULT.limit })}>
            {[25, 50, 100, 200].map((n) => <option key={n} value={n}>{n}</option>)}
          </select>
        </label>
        <button className="ghost" id="cf-reset" type="button" onClick={reset}>Reset</button>
      </div>

      <div id="consensus-history" className="history-list" aria-busy={loading || undefined}>
        {error ? <p className="hint">Consensus history unavailable: {error}</p> : data && (
          <>
            <div id="consensus-metrics"><Metrics data={data} /></div>
            <div id="consensus-table"><ForecastTable data={data} onPage={(dir) => setOffset((o) => Math.max(0, o + dir * filters.limit))} /></div>
          </>
        )}
        {loading && <BlockLoader label="consensus forecasts" empty={!data} />}
      </div>
    </div>
  );
}
