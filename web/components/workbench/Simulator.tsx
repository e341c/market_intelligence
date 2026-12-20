// Simulator: панель симулятора позиции (направление, размер, вход, TP / SL / таймаут, результат, edge).
import { BlockLoader } from '@/components/BlockLoader';
import { EdgeBox, SimResult } from './SimResult';
import type { Dict } from '@/lib/types';

// Поля формы и обработчики, которыми управляет WorkbenchView.
export interface SimulatorProps {
  useModels: boolean; setUseModels: (v: boolean) => void;      // режим консенсуса моделей
  side: 'buy' | 'sell'; setSide: (v: 'buy' | 'sell') => void;  // направление (ручной режим)
  size: string; setSize: (v: string) => void;                  // размер ордера, SOL
  tp: string; setTp: (v: string) => void;                      // take profit, bp
  sl: string; setSl: (v: string) => void;                      // stop loss, bp
  timeout: string; setTimeoutMin: (v: string) => void;         // таймаут, мин
  entryLabel: string;                                          // подпись выбранного входа
  onResetEntry: () => void; onRun: () => void; onClear: () => void;
  busy: boolean;                                               // идёт расчёт
  sim: Dict | null; error: string;                             // результат симуляции / текст ошибки
  edge: { d: Dict; h: number } | null;                         // проверка edge
}

export function Simulator(p: SimulatorProps) {
  return (
    <aside className="panel sim" aria-labelledby="sim-title">
      <h2 id="sim-title">Position simulator</h2>
      <label className="model-toggle"><input id="sim-models" type="checkbox" checked={p.useModels} onChange={(e) => p.setUseModels(e.target.checked)} /> Use model consensus for side and risk levels</label>
      {/* В режиме моделей направление и TP/SL выбирают модели, поэтому элементы отключаются (CSS .disabled) */}
      <div className={`seg wide${p.useModels ? ' disabled' : ''}`} id="side-buttons" role="group" aria-label="Direction">
        <button type="button" className={p.side === 'buy' ? 'on buy' : ''} onClick={() => p.setSide('buy')}>Long</button>
        <button type="button" className={p.side === 'sell' ? 'on sell' : ''} onClick={() => p.setSide('sell')}>Short</button>
      </div>
      <label>Order size (SOL)<input id="sim-size" type="number" min="0" step="any" inputMode="decimal" value={p.size} onChange={(e) => p.setSize(e.target.value)} /></label>
      <div className="entry-row"><span>Entry</span><b id="sim-entry">{p.entryLabel}</b><button className="ghost" type="button" onClick={p.onResetEntry}>Latest</button></div>
      <div className="trio">
        <label>Take profit<input type="number" min="0" step="any" value={p.tp} disabled={p.useModels} onChange={(e) => p.setTp(e.target.value)} /><small>bps</small></label>
        <label>Stop loss<input type="number" min="0" step="any" value={p.sl} disabled={p.useModels} onChange={(e) => p.setSl(e.target.value)} /><small>bps</small></label>
        <label>Timeout<input type="number" min="1" max="240" step="1" value={p.timeout} onChange={(e) => p.setTimeoutMin(e.target.value)} /><small>min</small></label>
      </div>
      <p className="note sim-horizon-note">Timeout sets the maximum holding time and the probability window. With model consensus on, side and MFE/MAE use the nearest trained horizon (1, 3, 5, 10, 15, 30, or 60 min; ties choose the shorter horizon). For example, a 12m timeout uses the 10m model horizon.</p>
      <div className="btns">
        <button type="button" onClick={p.onRun} disabled={p.busy}>{p.busy ? 'Simulating…' : 'Simulate position'}</button>
        <button className="ghost" type="button" onClick={p.onClear}>Clear</button>
      </div>
      <div id="sim-result" className="result" aria-live="polite" aria-busy={p.busy || undefined}>
        {p.error ? <p className="sell">{p.error}</p>
          : p.sim ? <SimResult s={p.sim} />
          : <p className="hint">Pick an entry on the chart, set TP/SL and replay the position on real minute history, including pool fee and price impact.</p>}
        {p.busy && <BlockLoader label="position replay" />}
      </div>
      <div id="sim-edge" className="edge" aria-busy={p.busy || undefined}>
        {p.edge && <EdgeBox d={p.edge.d} h={p.edge.h} />}
        {p.busy && <BlockLoader label="model edge estimate" />}
      </div>
    </aside>
  );
}
