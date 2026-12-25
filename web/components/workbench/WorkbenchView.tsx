'use client';
// WorkbenchView: экран Workbench — график (canvas), симулятор позиции и карточки аналитики пула.
import { useCallback, useEffect, useRef, useState } from 'react';
import { useDashboard } from '@/context/DashboardContext';
import { BlockLoader } from '@/components/BlockLoader';
import { api, enc } from '@/lib/api';
import { CandleChart } from '@/lib/candleChart';
import { HORIZONS, TF, TF_KEYS } from '@/lib/constants';
import { hhmm } from '@/lib/format';
import { buildOverlays, type OverlayInput } from '@/lib/overlays';
import type { Candle, Dict, FlowData } from '@/lib/types';
import { ExecutionBody, Hero, OutlookBody, OutlookNote, StrengthBody } from './Analytics';
import { Simulator } from './Simulator';
import { LiveTrades } from './LiveTrades';
import { mergeFlow, mergeLive } from '@/lib/liveCandles';
import type { LiveTrade } from '@/hooks/useLiveTrades';

export function WorkbenchView() {
  const { pool, detail, signals, overview, tick, loadingDetail } = useDashboard();

  // Состояние графика
  const [tf, setTf] = useState<string>('1m');            // выбранный таймфрейм
  const [candles, setCandles] = useState<Candle[]>([]);  // свечи
  const [chartNote, setChartNote] = useState('Click a candle to choose the entry. Wheel to zoom, drag to pan.');
  const [chartLoading, setChartLoading] = useState(false);
  const [chartLoaded, setChartLoaded] = useState(false); // свечи уже загружались хотя бы раз

  // Состояние симулятора
  const [useModels, setUseModels] = useState(true);      // режим консенсуса моделей
  const [side, setSide] = useState<'buy' | 'sell'>('buy');
  const [size, setSize] = useState('10');                // размер ордера, SOL
  const [tp, setTp] = useState('60');                    // take profit, bp
  const [sl, setSl] = useState('40');                    // stop loss, bp
  const [timeoutMin, setTimeoutMin] = useState('30');    // таймаут, мин
  const [pick, setPick] = useState<number | null>(null); // время свечи входа (null = последняя)
  const [sim, setSim] = useState<Dict | null>(null);     // результат симуляции
  const [simBusy, setSimBusy] = useState(false);
  const [simError, setSimError] = useState('');
  const [edge, setEdge] = useState<{ d: Dict; h: number } | null>(null);

  const canvasRef = useRef<HTMLCanvasElement>(null);
  const chartRef = useRef<CandleChart | null>(null);
  const reqRef = useRef(0);                              // номер последнего запроса графика (отбрасываем устаревшие)
  const prevKey = useRef('');                            // предыдущие «пул|таймфрейм» — чтобы понять, сохранять ли масштаб

  // Сбрасывает результат симуляции и edge (при смене входа, направления, пула, таймфрейма).
  const clearResult = useCallback(() => { setSim(null); setEdge(null); setSimError(''); }, []);

  // Актуальные входные данные для оверлеев (читаются из обработчиков без пересоздания эффектов).
  const tpN = Number(tp), slN = Number(sl);
  const overlayInput: OverlayInput = { detail, signals, pool, candles, side, sim, pick, tp: tpN, sl: slN };
  const latest = useRef(overlayInput);
  latest.current = overlayInput;

  // История REST для текущих пула и таймфрейма
  const baseRef = useRef<{ pool: string; candles: Candle[]; sec: number; flow: FlowData | null; at: number } | null>(null);
  // Живые сделки пула; ключ Map убирает повторы после переподключения
  const liveRef = useRef({ pool: '', trades: new Map<string, LiveTrade>() });

  // Объединяет историю со сделками и рисует график; keep=true сохраняет масштаб.
  const draw = useCallback((keep: boolean) => {
    const base = baseRef.current, chart = chartRef.current;
    if (!base || !chart) return;
    const trades = liveRef.current.pool === base.pool ? Array.from(liveRef.current.trades.values()) : [];
    const cs = mergeLive(base.candles, trades, base.sec, base.at);
    chart.over = buildOverlays({ ...latest.current, candles: cs }); // до setData
    chart.setData(cs, base.sec, mergeFlow(base.flow, trades, base.at), keep);
    setCandles(cs);
  }, []);

  // Принимает пачку сделок от LiveTrades.
  const onTrades = useCallback((batch: LiveTrade[]) => {
    if (liveRef.current.pool !== pool) liveRef.current = { pool, trades: new Map() };
    const m = liveRef.current.trades;
    let added = false;
    for (const t of batch) {
      if (t.pool !== pool) continue; // остатки предыдущего пула
      const key = `${t.hash}|${t.kind}|${t.usd}`;
      if (m.has(key)) continue;      // повтор после переподключения
      m.set(key, t); added = true;
      if (m.size > 5000) m.delete(m.keys().next().value!); // ограничиваем память
    }
    // хук отдаёт пачки не чаще 4 раз в секунду — рисуем сразу, отдельный таймер не нужен
    if (added) draw(true);
  }, [pool, draw]);

  // Создаём график один раз при монтировании и уничтожаем при размонтировании.
  useEffect(() => {
    const chart = new CandleChart(canvasRef.current!);
    chart.onPick = (t) => { setPick(t); setSim(null); setEdge(null); setSimError(''); }; // клик по свече = выбор входа
    chart.resize();
    chartRef.current = chart;
    return () => { chart.destroy(); chartRef.current = null; };
  }, []);

  // Смена пула сбрасывает вход и результат симуляции.
  useEffect(() => { setPick(null); clearResult(); }, [pool, clearResult]);

  // Загрузка свечей и потока ордеров. keep=true сохраняет масштаб/сдвиг при автообновлении.
  useEffect(() => {
    if (!pool) return;
    const key = `${pool}|${tf}`, keep = prevKey.current === key; // тот же пул и таймфрейм = это автообновление
    prevKey.current = key;
    if (!keep) baseRef.current = null; // не рисуем историю старого пула/таймфрейма
    const c = TF[tf], req = ++reqRef.current;
    const q = new URLSearchParams({ timeframe: c.tf, aggregate: String(c.agg), limit: String(c.limit) });
    if (!keep) setChartLoading(true); // при автообновлении не перекрываем живой график
    (async () => {
      try {
        const [oh, flow] = await Promise.all([
          api(`/api/pools/${enc(pool)}/ohlcv?${q}`),
          api<FlowData>(`/api/flowseries?pool=${enc(pool)}`).catch(() => null),
        ]);
        if (req !== reqRef.current) return; // пришёл устаревший ответ
        const cs: Candle[] = oh.candles.map((x: Dict) => ({ T: x.t, O: x.o, H: x.h, L: x.l, C: x.c, V: x.v }));
        baseRef.current = { pool, candles: cs, sec: c.sec, flow, at: Date.now() };
        setChartLoaded(true);
        draw(keep); // объединяет с живыми сделками, строит оверлеи и вызывает setData
        setChartNote(flow ? 'Click a candle to choose the entry. Wheel to zoom, drag to pan. Net flow is shown where trade history is complete.' : 'Order-flow history unavailable.');
      } catch (e) {
        if (req === reqRef.current) setChartNote(`Chart unavailable: ${(e as Error).message}`);
      } finally { if (req === reqRef.current) setChartLoading(false); }
    })();
  }, [pool, tf, tick, draw]);

  // Любое изменение данных/позиции перерисовывает оверлеи графика.
  useEffect(() => { chartRef.current?.setOverlays(buildOverlays(overlayInput)); });

  // Запуск симуляции: исторический replay позиции + проверка edge. Горизонт модели выбирается отдельно от таймаута.
  async function runSimulation() {
    setSimBusy(true); setSimError('');
    try {
      const timeout = Number(timeoutMin) || 30; // максимальное время удержания по умолчанию — 30 мин
      const sizeSol = Number(size);
      const s = await api('/api/simulate/position', {
        method: 'POST',
        body: JSON.stringify({
          pool, side: useModels ? '' : side, use_models: useModels, size_sol: sizeSol,
          entry_time: pick || 0, tp_bps: useModels ? 0 : tpN, sl_bps: useModels ? 0 : slN, timeout_min: timeout,
        }),
      });
      setSim(s); setEdge(null);
      if (s.entry.t) chartRef.current?.ensureVisible(s.entry.t, s.exit.t);
      // Горизонт h: от бэкенда, иначе ближайший обученный горизонт к таймауту (при равенстве — меньший).
      const h: number = s.model_horizon_min || HORIZONS.reduce((a, b) => (Math.abs(b - timeout) < Math.abs(a - timeout) ? b : a));
      const d = await api('/api/decision', { method: 'POST', body: JSON.stringify({ pool, side: s.side, size_sol: sizeSol, horizon_min: h }) }).catch(() => null);
      if (d) setEdge({ d, h });
    } catch (e) { setSimError((e as Error).message); setSim(null); }
    finally { setSimBusy(false); }
  }

  const busyDetail = loadingDetail;
  return (
    <section id="view-pool" className="view">
      {/* Герой: имя пула, цена, изменение за 24ч, заголовок состояния и ключевые факты */}
      <div className="hero panel" id="pool-hero" aria-busy={busyDetail || undefined}>
        <Hero d={detail} />
        {busyDetail && <BlockLoader label="pool summary" />}
      </div>

      <div className="workbench">
        {/* Свечной график: таймфреймы, легенда, сброс масштаба */}
        <article className="panel chart-card" id="chart-card" aria-busy={chartLoading || undefined}>
          <div className="chart-bar">
            <div className="seg" id="tf-buttons" role="group" aria-label="Timeframe">
              {TF_KEYS.map((k) => (
                <button key={k} type="button" className={tf === k ? 'on' : ''} onClick={() => { setTf(k); clearResult(); }}>{k}</button>
              ))}
            </div>
            <div className="legend">
              <span><i className="dot buy" />buy</span><span><i className="dot sell" />sell</span><span><i className="dot accent" />model fan (±1σ)</span>
            </div>
            <button className="ghost" type="button" onClick={() => chartRef.current?.resetView()}>Reset view</button>
          </div>
          <div className="chart-wrap">
            <canvas id="chart" ref={canvasRef} role="img" aria-label="Price chart with volume, net order flow, forecast fan and simulated position" />
            {chartLoaded && candles.length === 0 && <div className="chart-empty">No candles available for this pool.</div>}
          </div>
          <p className="note" id="chart-note">{chartNote}</p>
          {chartLoading && <BlockLoader label="price chart and order flow" />}
        </article>

        <Simulator
          useModels={useModels} setUseModels={setUseModels}
          side={side} setSide={(v) => { setSide(v); clearResult(); }}
          size={size} setSize={setSize} tp={tp} setTp={setTp} sl={sl} setSl={setSl}
          timeout={timeoutMin} setTimeoutMin={setTimeoutMin}
          entryLabel={pick ? hhmm(pick) : 'Latest candle'}
          onResetEntry={() => { setPick(null); clearResult(); }}
          onClear={() => { setPick(null); clearResult(); }}
          onRun={runSimulation} busy={simBusy} sim={sim} error={simError} edge={edge}
        />
      </div>

      {/* Три карточки аналитики: сила дисбаланса, стоимость исполнения, прогноз моделей */}
      <div className="cards">
        <article className="panel" id="strength-card" aria-busy={busyDetail || undefined}>
          <h2>How strong is the imbalance?</h2>
          <p className="hint">Net buy minus sell volume. Bars grow right for buying, left for selling.</p>
          <StrengthBody flow={detail?.flow} />
          {busyDetail && <BlockLoader label="order-flow strength" />}
        </article>
        <article className="panel" id="execution-card" aria-busy={busyDetail || undefined}>
          <h2>What does execution cost?</h2>
          <ExecutionBody ex={detail?.execution} sizeSol={Number(size)} solPrice={overview?.sol_price_usd || 0} />
          <p className="note">Cost = price impact + pool fee versus spot (constant-product model). The dashed line is your order size.</p>
          {busyDetail && <BlockLoader label="execution costs" />}
        </article>
        <article className="panel" id="outlook-card" aria-busy={busyDetail || undefined}>
          <h2>What do the models expect?</h2>
          <OutlookBody fc={detail?.forecast} />
          <OutlookNote />
          {busyDetail && <BlockLoader label="model outlook" />}
        </article>
      </div>
      {/* Живые сделки выбранного пула; не рендерим, пока пул не выбран */}
      {pool && <LiveTrades pool={pool} onTrades={onTrades} />}
    </section>
  );
}
