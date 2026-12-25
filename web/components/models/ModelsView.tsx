'use client';
// ModelsView: экран Models — выходы моделей пула, офлайн-качество, live-точность, история consensus и сохранённые сигналы.
import { useState } from 'react';
import { useDashboard } from '@/context/DashboardContext';
import { BlockLoader } from '@/components/BlockLoader';
import { CF_DEFAULT, KIND_TITLES, type ConsensusFilters } from '@/lib/constants';
import { bp, fix1, fmtValue, horizonOf, ok, signed, sideTone, valueTone } from '@/lib/format';
import type { Dict } from '@/lib/types';
import { AccuracyTable } from './AccuracyTable';
import { ConsensusHistory } from './ConsensusHistory';
import { QualityReport } from './QualityReport';
import { SignalHistory } from './SignalHistory';

// Сводная карточка consensus по всем горизонтам выбранного пула.
function CombinedCard({ rows }: { rows: Dict[] }) {
  return (
    <article className="panel model-card combined-model-card">
      <h3>Combined model signal<span className="kindtag">consensus</span></h3>
      <p className="hint">Direction and return determine side and score. Volatility scales expected movement; MFE and MAE set the favorable and adverse price range.</p>
      {rows.map((row) => {
        const c: Dict = row.signal;
        return (
          <div className="hrow combined-row" key={c.horizon_min}>
            <b>{c.horizon_min}m</b>
            <span className={sideTone(c.side)}>{String(c.side).toUpperCase()} · {signed(c.score, 2)}</span>
            <span className="combined-return">Return {bp(c.expected_return_bps)}</span>
            <small>{`dir ${signed(c.direction_score, 2)} · ret ${signed(c.return_score, 2)} · MFE/MAE ${fix1(c.mfe_bps)} / ${fix1(c.mae_bps)} bp · σ ${fix1(c.sigma_move_bps)} bp`}</small>
          </div>
        );
      })}
    </article>
  );
}

// Карточка одной модели: строки по горизонтам со столбиками.
// return — расходящийся столбик от нуля; direction — от 50%; остальные — заливка относительно максимума.
function ModelCard({ m }: { m: Dict }) {
  const entries = Object.entries(m.values as Dict).sort((a, b) => horizonOf(a[0]) - horizonOf(b[0]));
  const vals = entries.map(([, v]) => Math.abs(Number(v)));
  // Масштаб столбиков: direction — 50 (макс. отклонение от 50%); return — max(|v|, 10); остальные — max(|v|).
  const max = m.kind === 'direction' ? 50 : Math.max(...vals, m.kind === 'return' ? 10 : 1e-9);
  return (
    <article className="panel model-card">
      <h3>{m.model}<span className="kindtag">{m.kind}</span></h3>
      <p className="hint">{KIND_TITLES[m.kind]}</p>
      {entries.map(([k, v]) => {
        // dev — отклонение от нейтрали (0 для return, 50% для direction); полуширина столбика = |dev| / max × 50%.
        const dev = m.kind === 'direction' ? Number(v) - 50 : Number(v);
        const diverging = m.kind === 'return' || m.kind === 'direction';
        return (
          <div className="hrow" key={k}>
            <b>{horizonOf(k)}m</b>
            {diverging
              ? <div className="bar"><i className={dev >= 0 ? 'buy' : 'sell'} style={{ width: `${Math.min(50, Math.abs(dev) / max * 50)}%` }} /></div>
              : <div className="fillbar"><i style={{ width: `${Math.min(100, Math.abs(Number(v)) / max * 100)}%` }} /></div>}
            <span className={valueTone(m.kind, v)}>{fmtValue(m.kind, m.unit, v)}</span>
          </div>
        );
      })}
      {(m.kind === 'return' || m.kind === 'direction') && (
        <small>{`Signal on ${horizonOf(m.signal_target)}m: ${m.bias}${ok(m.confidence) ? ` · confidence ${(m.confidence * 100).toFixed(0)}%` : ''}`}</small>
      )}
    </article>
  );
}

// Блок карточек моделей выбранного пула.
function ModelCards() {
  const { detail, signals, pool, loadingDetail } = useDashboard();
  const fc: Dict | undefined = detail?.forecast;
  // Строки consensus этого пула, отсортированные по горизонту.
  const combined: Dict[] = ((signals?.combined || []) as Dict[]).filter((x) => x.pool_address === pool).sort((a, b) => a.signal.horizon_min - b.signal.horizon_min);
  let body;
  if (!fc) body = null;
  else if (fc.source !== 'inference') {
    body = <div className="panel">{fc.source === 'baseline' ? 'ML models are not connected (INFERENCE_URL is not set); only the baseline momentum signal is available.' : 'No model output yet.'}</div>;
  } else {
    body = (
      <>
        {combined.length > 0 && <CombinedCard rows={combined} />}
        {(fc.models as Dict[]).map((m) => <ModelCard key={m.model + m.kind} m={m} />)}
        {((fc.skipped || []) as Dict[]).map((s) => (
          <article className="panel model-card" key={s.model}><h3>{s.model}</h3><p className="skipped">Not available for this pool: {s.reason}</p></article>
        ))}
      </>
    );
  }
  return (
    <>
      <h2 className="section-title">Model outputs <small id="models-pool">{detail ? detail.pool.name : ''}</small></h2>
      <div id="models-body" className="model-grid" aria-busy={loadingDetail || undefined}>
        {body}
        {loadingDetail && <BlockLoader label="model outputs" empty={!fc} />}
      </div>
    </>
  );
}

export function ModelsView() {
  // Фильтры таблицы consensus живут здесь, поэтому выбор сохраняется при автообновлении данных.
  const [filters, setFilters] = useState<ConsensusFilters>({ ...CF_DEFAULT });
  const { pool } = useDashboard();
  return (
    <section id="view-models" className="view">
      <ModelCards />

      <h2 className="section-title">Out-of-sample model quality <small>chronological holdout evaluation of the deployed weights</small></h2>
      <QualityReport />

      <h2 className="section-title">Live accuracy <small>predictions checked against what the price actually did</small></h2>
      <AccuracyTable />

      <h2 className="section-title">Consensus history &amp; hit rate <small>outcomes checked after each forecast horizon completes</small></h2>
      {/* key={pool}: при смене пула пагинация сбрасывается, фильтры остаются */}
      <ConsensusHistory key={pool} filters={filters} setFilters={setFilters} />

      <h2 className="section-title">Saved signal history <small>model snapshots stored in the local database</small></h2>
      <SignalHistory />
    </section>
  );
}
