'use client';
// QualityReport: офлайн-оценка на хронологическом holdout (статичный файл /model-quality.json).
// Отличается от скользящей live-точности: это неизменяемый отчёт по обученным весам.
import { useEffect, useState } from 'react';
import { BlockLoader } from '@/components/BlockLoader';
import { bp, pct } from '@/lib/format';
import type { Dict } from '@/lib/types';

// Форматирует ISO-время как дату в UTC, например «Dec 18, 2026».
const fmtDate = (s: string) => new Date(s).toLocaleDateString('en-US', { timeZone: 'UTC', year: 'numeric', month: 'short', day: 'numeric' });

// Таблица одной модели: классификация (direction) или регрессия — разные наборы колонок.
function ModelSection({ name, rows }: { name: string; rows: Dict[] }) {
  const first = rows[0], classification = first.kind === 'direction';
  const headers = classification
    ? ['HORIZON', 'N SCORED', 'ACCURACY', 'PRECISION ↑', 'RECALL ↑', 'F1 ↑', 'BASELINE ACC.']
    : ['HORIZON', 'N TEST', 'MAE (BP)', 'RMSE (BP)', 'BASE MAE', 'BASE RMSE', 'MAE SKILL'];
  const sorted = [...rows].sort((a, b) => a.horizon_min - b.horizon_min);
  return (
    <details className="quality-model">
      <summary>{`${name} · ${classification ? 'direction classification' : 'regression'} · ${rows.length} horizons`}</summary>
      <div className="scroll quality-table-wrap">
        <table>
          <thead><tr>{headers.map((h) => <th key={h}>{h}</th>)}</tr></thead>
          <tbody>
            {sorted.map((r) => {
              const m: Dict = r.metrics, b: Dict = r.baseline || {};
              const cells = classification
                ? [`${r.horizon_min}m`, `${Number(r.n_test).toLocaleString()}${r.n_test_neutral_excluded ? ` (${r.n_test_neutral_excluded} neutral skipped)` : ''}`,
                  pct(m.accuracy), pct(m.precision_up), pct(m.recall_up), pct(m.f1_up), pct(b.accuracy)]
                : [`${r.horizon_min}m`, Number(r.n_test).toLocaleString(), bp(m.mae_bp), bp(m.rmse_bp), bp(m.baseline_mae_bp), bp(m.baseline_rmse_bp), pct(m.mae_skill_vs_baseline)];
              return <tr key={r.horizon_min}>{cells.map((v, i) => <td key={i}>{v}</td>)}</tr>;
            })}
          </tbody>
        </table>
      </div>
    </details>
  );
}

export function QualityReport() {
  const [report, setReport] = useState<Dict | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);

  // Один раз загружаем статичный отчёт из public/.
  useEffect(() => {
    let alive = true;
    fetch('/model-quality.json', { cache: 'no-cache' })
      .then((r) => { if (!r.ok) throw new Error(`HTTP ${r.status}`); return r.json(); })
      .then((j) => { if (alive) setReport(j); })
      .catch((e: Error) => { if (alive) setError(e.message); })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
  }, []);

  let body;
  if (error) body = <p className="hint">Holdout report unavailable: {error}</p>;
  else if (!report) body = <p className="hint">Loading saved holdout metrics…</p>;
  else if (!report.protocol || !Array.isArray(report.results) || !report.results.length) body = <p className="hint">No saved holdout report is available.</p>;
  else {
    const p: Dict = report.protocol, test: Dict = p.test;
    // Группируем строки результатов по имени модели (одна раскрывающаяся секция на модель).
    const grouped = new Map<string, Dict[]>();
    (report.results as Dict[]).forEach((r) => { if (!grouped.has(r.model)) grouped.set(r.model, []); grouped.get(r.model)!.push(r); });
    body = (
      <>
        <div className="quality-meta">
          <b>Test holdout · {fmtDate(test.start_utc)} – {fmtDate(test.end_utc)} UTC</b>
          <span>{`${Number(test.n).toLocaleString()} rows · ${Number(p.train.n).toLocaleString()} train · ${Number(p.validation.n).toLocaleString()} validation · ${p.purge_gap_rows}-row purge gap`}</span>
        </div>
        <p className="quality-protocol">{`Protocol: ${p.split}. Inputs use no fitted scaler; targets are excluded from model features. Test samples are not used for gradient updates or normalization. Baselines are computed from train only.`}</p>
        {p.test_selection_caveat && <p className="quality-caveat">{p.test_selection_caveat}</p>}
        {[...grouped.entries()].map(([name, rows]) => <ModelSection key={name} name={name} rows={rows} />)}
        <p className="note quality-footnote">Regression skill = 1 − model error / baseline error; above 0 beats the train-mean baseline. Direction scores are binary up/down metrics on non-neutral test labels; precision, recall, and F1 treat “up” as the positive class.</p>
      </>
    );
  }
  return (
    <div className="panel" id="quality-card" aria-busy={loading || undefined}>
      <div id="quality-body">{body}</div>
      {loading && <BlockLoader label="holdout model report" />}
    </div>
  );
}
