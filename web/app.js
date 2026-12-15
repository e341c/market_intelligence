// qMeridian: analytics and simulation for Solana DEX markets.
// Экраны: Market (карта потока и рейтинг дисбаланса), Workbench (график + симулятор позиции + аналитика), Models (выходы моделей и точность).

// Ключ localStorage с адресом API (можно задать через ?api=https://host).
const API_KEY = 'qmeridian.apiBaseUrl';
const LEGACY_API_KEY = 'solstice.apiBaseUrl';
// Период автообновления, мс (совпадает с циклом бэкенда).
const REFRESH_MS = 90_000;
// Подписи уровня волатильности 1..5.
const VOL_WORDS = ['very calm', 'calm', 'normal', 'active', 'turbulent'];
// Таймфреймы графика: параметры запроса свечей и длина свечи в секундах.
const TF = { '1m': { tf: 'minute', agg: 1, sec: 60, limit: 1000 }, '5m': { tf: 'minute', agg: 5, sec: 300, limit: 300 },
  '15m': { tf: 'minute', agg: 15, sec: 900, limit: 300 }, '1h': { tf: 'hour', agg: 1, sec: 3600, limit: 300 } };
// Горизонты, на которые есть прогнозы моделей, минуты.
const HORIZONS = [1, 3, 5, 10, 15, 30, 60];
// Названия типов моделей и порядок показа.
const KIND_TITLES = { return: 'Expected return', direction: 'Probability of an up move', volatility: 'Forecast volatility (per-minute σ)',
  mfe: 'Max favourable excursion (as trained)', mae: 'Max adverse excursion (as trained)' };
const KIND_ORDER = ['return', 'direction', 'volatility', 'mfe', 'mae'];
// Подписи исходов симуляции.
const OUTCOMES = { take_profit: 'Take profit hit', stop_loss: 'Stopped out', timeout: 'Closed on timeout', open: 'Still open' };

// Короткий доступ к элементу и безопасное создание элементов (textContent, без innerHTML).
const $ = (id) => document.getElementById(id);
const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
const enc = encodeURIComponent;

function showBlockLoading(target, label) {
  const host = typeof target === 'string' ? $(target) : target;
  if (!host) return;
  host.setAttribute('aria-busy', 'true');
  if (host.querySelector(':scope > .block-loader')) return;
  const empty = host.childElementCount === 0;
  const loader = el('span', `block-loader${empty ? ' block-loader-empty' : ''}`);
  loader.setAttribute('role', 'status'); loader.setAttribute('aria-live', 'polite');
  loader.append(el('i', 'loader-spinner'), el('span', null, `Loading ${label}…`));
  host.append(loader);
}
function hideBlockLoading(target) {
  const host = typeof target === 'string' ? $(target) : target;
  if (!host) return;
  host.removeAttribute('aria-busy');
  host.querySelectorAll(':scope > .block-loader').forEach((node) => node.remove());
}

// Состояние: экран, пул, таймфрейм, направление, данные, выбранный вход и результат симуляции.
const state = { view: 'market', pool: '', tf: '1m', side: 'buy', overview: null, scanner: [], detail: null, signals: null, candles: [], pick: null, sim: null, loading: false };

// Базовый URL API: ?api=, затем localStorage, иначе текущий origin.
function apiBase() {
  const q = new URLSearchParams(location.search).get('api');
  if (q) localStorage.setItem(API_KEY, q.replace(/\/$/, ''));
  const saved = localStorage.getItem(API_KEY) || localStorage.getItem(LEGACY_API_KEY);
  if (saved && !localStorage.getItem(API_KEY)) localStorage.setItem(API_KEY, saved);
  return (saved || location.origin).replace(/\/$/, '');
}
// Запрос к API; при ошибке бросает Error с текстом из поля error.
async function api(path, options = {}) {
  const res = await fetch(`${apiBase()}${path}`, { ...options, headers: { Accept: 'application/json', ...(options.body ? { 'Content-Type': 'application/json' } : {}) } });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

// Форматтеры. ok: число, а не null/NaN (Number(null) = 0 дал бы ложный ноль).
const ok = (v) => v != null && Number.isFinite(Number(v));
const usd = (v) => (ok(v) ? new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD', notation: 'compact', maximumFractionDigits: 2 }).format(v) : '—');
const usdFull = (v) => (ok(v) ? `${Number(v) < 0 ? '−' : '+'}$${Math.abs(Number(v)).toFixed(2)}` : '—');
const signed = (v, d = 1) => (ok(v) ? `${Number(v) >= 0 ? '+' : ''}${Number(v).toFixed(d)}` : '—');
const bp = (v) => (ok(v) ? `${signed(v)} bp` : '—');
const pct = (v) => (ok(v) ? `${(Number(v) * 100).toFixed(1)}%` : '—');
const tone = (v) => (!ok(v) || Number(v) === 0 ? 'flat' : Number(v) > 0 ? 'buy' : 'sell');
const cap = (s) => String(s).charAt(0).toUpperCase() + String(s).slice(1);
const price = (v) => (ok(v) ? Number(v).toFixed(Number(v) >= 100 ? 2 : Number(v) >= 1 ? 3 : 6) : '—');
const hhmm = (t) => new Date(t * 1000).toLocaleString('en-US', { month: 'short', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false });
const horizonOf = (key) => parseInt(String(key).match(/(\d+)m$/)?.[1] ?? '0', 10);
const sideTone = (s) => (s === 'buy' || s === 'bullish' ? 'buy' : s === 'sell' || s === 'bearish' ? 'sell' : 'flat');

// Создаёт SVG-элемент с атрибутами.
function svg(tag, attrs = {}) { const e = document.createElementNS('http://www.w3.org/2000/svg', tag); Object.entries(attrs).forEach(([k, v]) => e.setAttribute(k, v)); return e; }

// График (классы из chart.js); onPick выбирает свечу входа.
const chart = new CandleChart($('chart'));
chart.onPick = (t) => { state.pick = t; state.sim = null; clearResult(); refreshOverlays(); };

// Статус подключения в шапке.
function setStatus(on, text) { const b = $('api-status'); b.textContent = text; b.className = `badge ${on ? 'on' : 'off'}`; }

// ---------- Маршрутизация по хэшу ----------

// Показывает экран из location.hash и подсвечивает вкладку.
function route() {
  const v = ['market', 'pool', 'models'].includes(location.hash.slice(1)) ? location.hash.slice(1) : 'market';
  state.view = v;
  document.querySelectorAll('.view').forEach((s) => { s.hidden = s.dataset.view !== v; });
  document.querySelectorAll('.tabs a').forEach((a) => a.classList.toggle('on', a.dataset.view === v));
  if (v === 'pool') { chart.resize(); loadChart(false); }
}

// ---------- Экран Market ----------

// Верхняя полоса: объём, активные пулы, медианная волатильность, живая точность моделей.
function renderStrip(o) {
  $('s-volume').textContent = usd(o.total_volume_usd);
  $('s-pools').textContent = `${o.active_pools ?? '—'} / ${o.tracked_pools ?? '—'}`;
  $('s-vol').textContent = ok(o.median_volatility_pct) ? `${Number(o.median_volatility_pct).toFixed(2)}%` : '—';
  $('s-acc').textContent = ok(o.model_accuracy) ? `${(Number(o.model_accuracy) * 100).toFixed(1)}%` : '—';
  $('s-acc-note').textContent = o.accuracy_source === 'live_predictions'
    ? (o.model_samples ? `${o.model_samples} evaluated predictions` : 'awaiting first evaluated predictions') : `baseline backtest · ${o.model_samples ?? 0} samples`;
}

// Фраза-вывод по рынку: сколько пулов с перекосом покупок/продаж и где он сильнее всего.
function renderPulse(rows) {
  if (!rows.length) { $('pulse').textContent = 'No pools tracked yet.'; return; }
  const buys = rows.filter((r) => r.side === 'buy'), sells = rows.filter((r) => r.side === 'sell');
  const strong = (a) => a.filter((r) => r.strength === 'strong').length, top = rows[0];
  $('pulse').textContent = `${buys.length} of ${rows.length} pools lean to buying (${strong(buys)} strong), ${sells.length} to selling (${strong(sells)} strong). `
    + (top.side === 'balanced' ? 'No pool shows a meaningful imbalance right now.' : `Strongest: ${top.name} — ${top.strength} ${top.side} pressure, z ${signed(top.z)}.`);
}

// Карта потока: плитка на пул; цвет и яркость = знак и величина TFI = (buy - sell) / (buy + sell).
function renderTiles(rows) {
  const box = $('tiles'); box.replaceChildren();
  rows.forEach((r) => {
    const tot = Number(r.buy_usd) + Number(r.sell_usd), tfi = tot > 0 ? (Number(r.buy_usd) - Number(r.sell_usd)) / tot : 0;
    const t = el('button', `tile${tfi < 0 ? ' sell' : ''}${r.address === state.pool ? ' active' : ''}`);
    t.type = 'button'; t.style.setProperty('--heat', Math.min(1, Math.abs(tfi) * 1.4).toFixed(2));
    t.addEventListener('click', () => { selectPool(r.address); location.hash = '#pool'; });
    const top = el('div', 'tile-top'); top.append(el('b', null, r.name || r.address.slice(0, 6)), el('span', 'flat', `$${price(r.price_usd)}`));
    const mid = el('div', 'tile-row'); mid.append(el('span', `chip ${r.strength === 'strong' ? 'strong' : ''}`, r.side === 'balanced' ? 'balanced' : `${r.side} · ${r.strength}`), el('span', tone(r.price_change_24h), `${signed(r.price_change_24h, 2)}% 24h`));
    const split = el('div', 'split'); const b = el('i'), s = el('i'); b.style.width = `${tot > 0 ? Number(r.buy_usd) / tot * 100 : 50}%`; s.style.flex = '1'; split.append(b, s);
    const low = el('div', 'tile-row'); low.append(el('span', null, `Net ${usd(Number(r.buy_usd) - Number(r.sell_usd))}`), el('span', null, ok(r.rv_1h_pct) ? `σ1h ${Number(r.rv_1h_pct).toFixed(2)}%` : 'σ1h —'));
    t.append(top, mid, split, low); box.append(t);
  });
}

// Рейтинг дисбаланса (строки уже отсортированы бэкендом по |z|).
function renderScanner(rows) {
  const body = $('scanner-body'); body.replaceChildren();
  rows.forEach((r) => {
    const tr = el('tr', `pick${r.address === state.pool ? ' active' : ''}`), net = Number(r.buy_usd) - Number(r.sell_usd);
    tr.addEventListener('click', () => { selectPool(r.address); location.hash = '#pool'; });
    const pressure = el('td'); pressure.append(el('span', `chip ${r.strength === 'strong' ? 'strong' : ''}`, r.side === 'balanced' ? 'balanced' : `${r.side} · ${r.strength}`));
    tr.append(el('td', null, r.name), pressure, el('td', tone(r.z), signed(r.z)), el('td', tone(net), `${net >= 0 ? '+' : '−'}${usd(Math.abs(net))}`),
      el('td', tone(r.displacement_pct), `${signed(r.displacement_pct, 2)}%`), el('td', null, ok(r.rv_1h_pct) ? `${Number(r.rv_1h_pct).toFixed(2)}%` : '—'));
    body.append(tr);
  });
}

// ---------- Экран Workbench: герой и карточки ----------

// Шапка пула: цена, изменение за 24ч, вывод о состоянии рынка и ключевые факты.
function renderHero(d) {
  const f15 = d.flow[1], im = d.imbalance, p = d.pool;
  $('hero-name').textContent = `${p.name} · ${p.dex || 'Solana'}`;
  $('hero-price').textContent = `$${price(p.price_usd)}`;
  $('hero-change').textContent = `${signed(p.price_change_24h, 2)}% 24h`; $('hero-change').className = tone(p.price_change_24h);
  $('state-headline').textContent = im.side === 'balanced' ? 'Order flow is balanced' : `${cap(im.strength)} ${im.side} pressure`;
  const vol = d.volatility.available ? `${VOL_WORDS[d.volatility.level - 1]} (${d.volatility.rv_1h_pct.toFixed(2)}% realized over 1h)` : 'not enough minute data';
  $('state-sub').textContent = `Volatility is ${vol}. Net 15m flow ${usd(d.depth.net_flow_usd_15m)} vs ${usd(d.depth.side_reserve_usd)} depth per side implies ${signed(d.depth.displacement_pct, 2)}% displacement.`;
  const facts = $('state-facts'); facts.replaceChildren();
  [['Liquidity', usd(p.reserve_usd)], ['Trades · 15m', String(f15.buys + f15.sells)], ['Buy / sell · 15m', `${usd(f15.buy_usd)} / ${usd(f15.sell_usd)}`], ['z-score · 15m', signed(f15.z)]].forEach(([k, v]) => {
    const b = el('div', 'fact'); b.append(el('span', null, k), el('b', null, v)); facts.append(b);
  });
}

// Сила дисбаланса по окнам 5/15/60 минут. Ширина полосы = |TFI| * 50% (центр — ноль).
function renderStrength(flow) {
  const box = $('strength-body'); box.replaceChildren();
  flow.forEach((w) => {
    const row = el('div', 'win'), bar = el('div', 'bar'), fill = el('i', Number(w.tfi) >= 0 ? 'buy' : 'sell');
    fill.style.width = `${Math.min(50, Math.abs(Number(w.tfi)) * 50)}%`; bar.append(fill);
    const strength = Math.abs(w.z) >= 2 ? 'strong' : Math.abs(w.z) >= 1 ? 'moderate' : 'weak', info = el('div');
    info.append(el('b', tone(w.z), `z ${signed(w.z)}`), el('span', `chip ${strength === 'strong' ? 'strong' : ''}`, ` ${strength}`),
      el('small', null, `Buy ${usd(w.buy_usd)} · Sell ${usd(w.sell_usd)}${w.partial ? ' · partial window' : ''}`));
    row.append(el('b', null, `${w.window_sec / 60}m`), bar, info); box.append(row);
  });
}

// Исполнение: вероятность неблагоприятного дрейфа и график издержек от размера ордера (лог-шкала по X).
// Пунктир — размер вашего ордера (SOL * цена SOL).
function renderExecution(ex) {
  const box = $('adverse-box'); box.replaceChildren();
  const p = ex.p_adverse;
  box.append(el('b', null, !ok(p) ? '—' : p < 0.01 ? '<1%' : `${(p * 100).toFixed(0)}%`), el('span', null, `chance price drifts > ${ex.tolerance_bps} bps against you within ${ex.latency_sec}s of quoting`));
  const W = 360, H = 170, m = { l: 40, r: 10, t: 10, b: 24 }, pts = ex.curve;
  const host = $('cost-chart'); host.replaceChildren();
  if (!pts.length) return;
  const xs = pts.map((c) => Math.log10(c.size_usd)), x0 = Math.min(...xs), x1 = Math.max(...xs);
  const ymax = Math.max(...pts.flatMap((c) => [c.buy_bps, c.sell_bps])) * 1.1;
  const X = (v) => m.l + (Math.log10(v) - x0) / (x1 - x0) * (W - m.l - m.r), Y = (v) => H - m.b - v / ymax * (H - m.t - m.b);
  const s = svg('svg', { viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': 'Execution cost versus order size' });
  for (let i = 0; i <= 3; i++) { const v = ymax * i / 3; s.append(svg('line', { x1: m.l, x2: W - m.r, y1: Y(v), y2: Y(v), stroke: 'rgba(255,255,255,.08)' })); const t = svg('text', { x: m.l - 6, y: Y(v) + 4, 'text-anchor': 'end', fill: '#8b93a3', 'font-size': 10 }); t.textContent = `${v.toFixed(0)}`; s.append(t); }
  [['buy_bps', '#3ddc97'], ['sell_bps', '#ff6b6b']].forEach(([k, c]) => {
    s.append(svg('polyline', { points: pts.map((q) => `${X(q.size_usd)},${Y(q[k])}`).join(' '), fill: 'none', stroke: c, 'stroke-width': 2 }));
    pts.forEach((q) => s.append(svg('circle', { cx: X(q.size_usd), cy: Y(q[k]), r: 3, fill: c })));
  });
  pts.forEach((q) => { const t = svg('text', { x: X(q.size_usd), y: H - 6, 'text-anchor': 'middle', fill: '#8b93a3', 'font-size': 10 }); t.textContent = usd(q.size_usd); s.append(t); });
  const mine = Number($('sim-size').value) * (state.overview?.sol_price_usd || 0);
  if (mine >= pts[0].size_usd && mine <= pts[pts.length - 1].size_usd) {
    s.append(svg('line', { x1: X(mine), x2: X(mine), y1: m.t, y2: H - m.b, stroke: '#f5b84a', 'stroke-dasharray': '4 3' }));
    const t = svg('text', { x: X(mine) + 4, y: m.t + 10, fill: '#f5b84a', 'font-size': 10 }); t.textContent = `your order ${usd(mine)}`; s.append(t);
  }
  host.append(s);
}

// Короткая сводка прогнозов под графиком: по строке на модель направления/доходности и σ-прогноз.
function renderOutlook(fc) {
  const box = $('outlook-body'); box.replaceChildren();
  if (fc.source === 'baseline') { box.append(el('p', null, `${fc.models[0].model}: ${fc.models[0].bias} (P(up) ${(fc.models[0].prob_up * 100).toFixed(0)}%). ML models are not connected.`)); return; }
  if (fc.combined) {
    const c = fc.combined, side = c.side === 'buy' ? 'Long' : c.side === 'sell' ? 'Short' : 'Neutral';
    const card = el('div', `consensus ${sideTone(c.side)}`);
    card.append(el('b', null, `5m consensus · ${side}`), el('span', null, `Score ${signed(c.score, 2)} · expected ${bp(c.expected_return_bps)}`));
    card.append(el('small', null, `Direction score ${signed(c.direction_score, 2)} + return score ${signed(c.return_score, 2)}. Risk context: σ ${Number(c.sigma_move_bps || 0).toFixed(1)} bp; MFE ${ok(c.mfe_bps) ? Number(c.mfe_bps).toFixed(1) : '—'} bp; MAE ${ok(c.mae_bps) ? Number(c.mae_bps).toFixed(1) : '—'} bp.`));
    box.append(card);
  }
  const rows = fc.models.filter((m) => m.kind === 'return' || m.kind === 'direction' || m.kind === 'volatility');
  if (!rows.length) { box.append(el('p', 'hint', 'No model output for this pool yet.')); }
  rows.forEach((m) => {
    const r = el('div', 'out-row'); r.append(el('span', null, m.model));
    const right = el('span');
    Object.entries(m.values).sort((a, b) => horizonOf(a[0]) - horizonOf(b[0])).filter(([k]) => [1, 5, 15].includes(horizonOf(k))).forEach(([k, v]) => {
      right.append(el('span', `chip ${valueTone(m.kind, v)}`, `${horizonOf(k)}m ${fmtValue(m.kind, m.unit, v)}`), document.createTextNode(' '));
    });
    r.append(right); box.append(r);
  });
  (fc.skipped || []).forEach((s) => box.append(el('p', 'skipped', `${s.model}: unavailable — ${s.reason}`)));
}

// ---------- График и симулятор ----------

// Значение прогноза с единицей и цветом по типу модели.
function fmtValue(kind, unit, v) { return !ok(v) ? '—' : kind === 'direction' ? `${Number(v).toFixed(0)}${unit}` : kind === 'return' ? `${signed(v)} ${unit}` : `${Number(v).toFixed(1)} ${unit}`; }
function valueTone(kind, v) { return kind === 'return' ? tone(v) : kind === 'direction' ? tone(Number(v) - 50) : 'flat'; }

// Веер прогноза для графика: mid = P0 * (1 + bp/1e4), полоса = ±σ1m * √h (σ в bp). bp усредняется по моделям доходности.
function buildFan() {
  const d = state.detail, last = state.candles[state.candles.length - 1];
  if (!d || !last) return null;
  const models = d.forecast.models?.filter((m) => m.kind === 'return') || [];
  if (!models.length) return null;
  const sigma = d.volatility.available ? d.volatility.sigma_1m_bps : 0, points = [];
  [1, 5, 15, 30, 60].forEach((h) => {
    const vals = models.map((m) => m.values[`target_return_${h}m`]).filter(ok);
    if (!vals.length) return;
    const b = vals.reduce((a, c) => a + Number(c), 0) / vals.length, band = sigma * Math.sqrt(h), p0 = last.C;
    points.push({ h, bp: b, mid: p0 * (1 + b / 1e4), lo: p0 * (1 + (b - band) / 1e4), hi: p0 * (1 + (b + band) / 1e4) });
  });
  return points.length ? { t0: d.updated_at, p0: last.C, points } : null;
}

// Берёт значения всех targets для выбранного пула из живого ответа /api/signals.
function buildModelMetrics() {
  const signals = state.signals?.signals || [];
  const out = signals.filter((m) => m.pool_address === state.pool && m.kind && ((m.display && Object.keys(m.display).length) || m.targets))
    .map((m) => {
      const displayReady = m.display && Object.keys(m.display).length > 0;
      const source = displayReady ? m.display : (m.targets || {});
      const unit = m.unit || (m.kind === 'direction' || m.kind === 'volatility' ? '%' : 'bp');
      const points = Object.entries(source).map(([key, raw]) => {
        let value = Number(raw);
        if (!displayReady) {
          if (m.kind === 'direction' && value >= 0 && value <= 1) value *= 100;
          else if (unit === 'bp') value *= 10000;
          else if (unit === '%' && Math.abs(value) <= 1) value *= 100;
        }
        return { h: horizonOf(key), value };
      }).filter((p) => p.h > 0 && Number.isFinite(p.value)).sort((a, b) => a.h - b.h);
      return { model: m.model || m.kind, kind: m.kind, unit, asOf: Number(m.as_of || m.generated_at || 0), points };
    }).filter((m) => m.points.length && m.asOf > 0);
  const combined = (state.signals?.combined || []).filter((x) => x.pool_address === state.pool);
  if (combined.length) {
    const first = combined[0];
    out.push({ model: 'combined consensus', kind: 'combined', unit: 'score', asOf: Number(first.as_of || 0),
      points: combined.map((x) => ({ h: Number(x.signal?.horizon_min || 0), value: Number(x.signal?.score) })).filter((p) => p.h > 0 && Number.isFinite(p.value)).sort((a, b) => a.h - b.h) });
  }
  return out;
}

// Оверлеи графика: прогнозы, позиция (результат симуляции или предпросмотр TP/SL) и метка входа.
function buildOverlays() {
  const dir = state.side === 'buy' ? 1 : -1, over = { fan: buildFan(), modelMetrics: buildModelMetrics(), pickT: state.pick };
  const s = state.sim;
  if (s) {
    const label = `${s.reason ? OUTCOMES[s.reason] || s.reason : OUTCOMES.open} ${signed(s.pnl.net_bps)} bp`;
    over.position = { entryT: s.entry.t, entryPx: s.entry.price, dir: s.direction, tp: s.levels.tp, sl: s.levels.sl, exitLabel: label,
      exitT: s.bars > 0 || s.status === 'closed' ? s.exit.t : null, exitPx: s.exit.price, path: s.path.map((p) => ({ t: p.t, price: s.entry.price * (1 + s.direction * p.bps / 1e4) })) };
    if (s.status === 'open') { over.position.exitT = null; over.position.exitPx = null; }
  } else if (state.candles.length) {
    const c = state.pick ? state.candles.find((q) => q.T === state.pick) || state.candles[state.candles.length - 1] : state.candles[state.candles.length - 1];
    const tp = Number($('sim-tp').value), sl = Number($('sim-sl').value);
    over.position = { entryT: c.T, entryPx: c.C, dir, tp: tp > 0 ? c.C * (1 + dir * tp / 1e4) : 0, sl: sl > 0 ? c.C * (1 - dir * sl / 1e4) : 0 };
  }
  return over;
}
// Применяет оверлеи и обновляет подпись входа.
function refreshOverlays() {
  chart.setOverlays(buildOverlays());
  $('sim-entry').textContent = state.pick ? hhmm(state.pick) : 'Latest candle';
}

// Загружает свечи и поток ордеров для графика. keep=true сохраняет масштаб при автообновлении.
async function loadChart(keep) {
  if (!state.pool) return;
  const c = TF[state.tf], q = new URLSearchParams({ timeframe: c.tf, aggregate: String(c.agg), limit: String(c.limit) });
  showBlockLoading('chart-card', 'price chart and order flow');
  try {
    const [oh, flow] = await Promise.all([api(`/api/pools/${enc(state.pool)}/ohlcv?${q}`), api(`/api/flowseries?pool=${enc(state.pool)}`).catch(() => null)]);
    state.candles = oh.candles.map((x) => ({ T: x.t, O: x.o, H: x.h, L: x.l, C: x.c, V: x.v }));
    $('chart-empty').hidden = state.candles.length > 0;
    chart.over = buildOverlays();   // оверлеи нужны до setData: от веера зависит запас места справа
    chart.setData(state.candles, c.sec, flow, keep);
    $('chart-note').textContent = flow ? 'Click a candle to choose the entry. Wheel to zoom, drag to pan. Net flow is shown where trade history is complete.' : 'Order-flow history unavailable.';
  } catch (e) { $('chart-note').textContent = `Chart unavailable: ${e.message}`; }
  finally { hideBlockLoading('chart-card'); }
}

// Очищает панель результата симулятора.
function clearResult() {
  $('sim-result').replaceChildren(el('p', 'hint', 'Pick an entry on the chart, set TP/SL and replay the position on real minute history, including pool fee and price impact.'));
  $('sim-edge').replaceChildren();
}

// Мини-график накопленного результата позиции (bps по минутам) с нулевой линией.
function sparkline(path) {
  const W = 300, H = 54, vals = path.map((p) => p.bps), lo = Math.min(0, ...vals), hi = Math.max(0, ...vals), span = hi - lo || 1;
  const X = (i) => i / Math.max(1, vals.length - 1) * W, Y = (v) => 4 + (hi - v) / span * (H - 8);
  const s = svg('svg', { viewBox: `0 0 ${W} ${H}`, class: 'spark', preserveAspectRatio: 'none', role: 'img', 'aria-label': 'Position profit and loss path' });
  s.append(svg('line', { x1: 0, x2: W, y1: Y(0), y2: Y(0), stroke: 'rgba(255,255,255,.2)', 'stroke-dasharray': '3 3' }));
  s.append(svg('polyline', { points: vals.map((v, i) => `${X(i)},${Y(v)}`).join(' '), fill: 'none', stroke: vals[vals.length - 1] >= 0 ? '#3ddc97' : '#ff6b6b', 'stroke-width': 2 }));
  return s;
}

// Результат симуляции: исход, PnL в USD и bps, цены, издержки, MFE/MAE и шансы TP/SL при нулевом дрейфе.
function renderResult(s) {
  const box = $('sim-result'); box.replaceChildren();
  const key = s.status === 'open' ? 'open' : s.reason;
  box.append(el('span', `outcome ${key}`, OUTCOMES[key] || key));
  box.append(el('div', `pnl ${tone(s.pnl.net_bps)}`, usdFull(s.pnl.usd)), el('small', null, `${signed(s.pnl.net_bps)} bp net of costs · notional ${usd(s.notional_usd)}`));
  const kv = el('div', 'kv');
  [['Entry', `${price(s.entry.price)} · ${hhmm(s.entry.t)}`], [s.status === 'open' ? 'Last price' : 'Exit', `${price(s.exit.price)} · ${hhmm(s.exit.t)}`],
    ['Gross move', bp(s.pnl.gross_bps)], ['Costs (in + out)', `${s.pnl.cost_bps.toFixed(1)} bp`], ['Best excursion', bp(s.mfe_bps)], ['Worst excursion', bp(s.mae_bps)], ['Held', `${s.bars} min`], ['Direction', s.direction > 0 ? 'Long' : 'Short'],
    ['Model horizon', `${s.model_horizon_min}m${s.models_applied ? ' · used' : ' · reference'}`], ['Timeout', `${s.timeout_min}m max`]]
    .forEach(([k, v]) => { const d = el('div'); d.append(el('span', null, k), el('b', null, v)); kv.append(d); });
  box.append(kv);
  if (s.model_signal) {
    const m = s.model_signal, parts = [];
    parts.push(`consensus horizon ${m.horizon_min || s.model_horizon_min}m · simulation timeout ${s.timeout_min}m`);
    if (m.direction_score != null) parts.push(`direction ${signed(m.direction_score, 2)}`);
    if (m.return_score != null) parts.push(`return ${signed(m.return_score, 2)}`);
    parts.push(`MFE ${ok(m.mfe_bps) ? Number(m.mfe_bps).toFixed(1) : '—'} bp`, `MAE ${ok(m.mae_bps) ? Number(m.mae_bps).toFixed(1) : '—'} bp`, `σ range ${ok(m.sigma_move_bps) ? Number(m.sigma_move_bps).toFixed(1) : '—'} bp`);
    if (m.simulation_tp_bps != null) parts.push(`model TP/SL ${Number(m.simulation_tp_bps).toFixed(1)} / ${Number(m.simulation_sl_bps).toFixed(1)} bp`);
    box.append(el('div', 'model-contribution', `Model consensus · ${String(m.side || 'neutral').toUpperCase()} · score ${signed(m.score, 2)} · ${parts.join(' · ')}`));
  }
  if (s.path.length > 1) box.append(sparkline(s.path));
  const f = s.forward;
  if (ok(f.p_tp_first)) {
    const odds = el('div', 'odds'), split = el('div', 'split'), a = el('i'), b = el('i'); a.style.width = `${f.p_tp_first * 100}%`; b.style.flex = '1'; split.append(a, b);
    odds.append(el('small', null, `Driftless odds: TP first ${(f.p_tp_first * 100).toFixed(0)}% · SL first ${((1 - f.p_tp_first) * 100).toFixed(0)}%`), split,
      el('small', null, `Chance to touch within ${s.timeout_min}m: TP ${ok(f.p_touch_tp) ? (f.p_touch_tp * 100).toFixed(0) : '—'}% · SL ${ok(f.p_touch_sl) ? (f.p_touch_sl * 100).toFixed(0) : '—'}% (σ ${Number(f.sigma_1m_bps).toFixed(1)} bp/min)`));
    box.append(odds);
  }
  if (s.ambiguous) box.append(el('small', 'sell', 'TP and SL were both reached inside one candle; the stop is assumed to hit first.'));
  if (s.bars === 0 && s.status === 'open') box.append(el('small', null, 'No candles after the entry yet: pick an earlier candle to replay, or read the odds above.'));
  box.append(el('small', null, s.note));
}

// Запуск исторической симуляции; модельный горизонт выбирается отдельно от максимального timeout.
async function runSimulation() {
  const run = $('sim-run'); run.disabled = true; run.textContent = 'Simulating…';
  showBlockLoading('sim-result', 'position replay'); showBlockLoading('sim-edge', 'model edge estimate');
  try {
    const timeout = Number($('sim-timeout').value) || 30;
    const modelMode = $('sim-models').checked;
    const s = await api('/api/simulate/position', { method: 'POST', body: JSON.stringify({ pool: state.pool, side: modelMode ? '' : state.side, use_models: modelMode, size_sol: Number($('sim-size').value),
      entry_time: state.pick || 0, tp_bps: modelMode ? 0 : Number($('sim-tp').value), sl_bps: modelMode ? 0 : Number($('sim-sl').value), timeout_min: timeout }) });
    state.sim = s; renderResult(s); refreshOverlays();
    if (s.entry.t) chart.view && ensureVisible(s.entry.t, s.exit.t);
    const h = s.model_horizon_min || HORIZONS.reduce((a, b) => (Math.abs(b - timeout) < Math.abs(a - timeout) ? b : a));
    const d = await api('/api/decision', { method: 'POST', body: JSON.stringify({ pool: state.pool, side: s.side, size_sol: Number($('sim-size').value), horizon_min: h }) }).catch(() => null);
    if (d) renderEdge(d, h);
  } catch (e) { $('sim-result').replaceChildren(el('p', 'sell', e.message)); }
  finally { hideBlockLoading('sim-result'); hideBlockLoading('sim-edge'); run.disabled = false; run.textContent = 'Simulate position'; }
}

// Если позиция вне видимого диапазона графика — сдвигает окно, чтобы её было видно.
function ensureVisible(t0, t1) {
  const v = chart.view, pad = TF[state.tf].sec * 10;
  if (t0 < v.t0 || (t1 || t0) > v.t1) { const w = v.t1 - v.t0; chart.view = { t0: t0 - pad, t1: t0 - pad + Math.max(w, (t1 || t0) - t0 + pad * 3) }; chart.draw(); }
}

// Проверка преимущества: ожидаемое движение моделей против круговой стоимости.
function renderEdge(d, h) {
  const box = $('sim-edge'); box.replaceChildren();
  box.append(el('div', `verdict ${d.verdict.code}`, `Models · ${h}m: ${d.verdict.label}`));
  if (d.forecast.available) box.append(el('small', null, `Expected ${bp(d.forecast.expected_move_bps)} − costs ${d.costs.round_trip_bps.toFixed(1)} bp = edge ${bp(d.edge_bps)}`));
  const ul = el('ul', 'reasons'); d.reasons.slice(0, 5).forEach((r) => ul.append(el('li', null, r))); box.append(ul);
}

// ---------- Экран Models ----------

// Карточки моделей выбранного пула: группа на тип выхода, горизонты полосами.
// return: расходящаяся полоса от нуля; direction: от 50%; остальные: заполнение относительно максимума.
function renderModels() {
  const d = state.detail, box = $('models-body'); box.replaceChildren();
  $('models-pool').textContent = d ? d.pool.name : '';
  if (!d) return;
  const fc = d.forecast;
  if (fc.source !== 'inference') { box.append(el('div', 'panel', fc.source === 'baseline' ? 'ML models are not connected (INFERENCE_URL is not set); only the baseline momentum signal is available.' : 'No model output yet.')); return; }
  const combinedRows = (state.signals?.combined || []).filter((x) => x.pool_address === state.pool).sort((a, b) => a.signal.horizon_min - b.signal.horizon_min);
  if (combinedRows.length) {
    const card = el('article', 'panel model-card combined-model-card'), title = el('h3', null, 'Combined model signal'); title.append(el('span', 'kindtag', 'consensus')); card.append(title,
      el('p', 'hint', 'Direction and return determine side and score. Volatility scales expected movement; MFE and MAE set the favorable and adverse price range.'));
    combinedRows.forEach((row) => {
      const c = row.signal, line = el('div', 'hrow combined-row');
      line.append(el('b', null, `${c.horizon_min}m`), el('span', sideTone(c.side), `${String(c.side).toUpperCase()} · ${signed(c.score, 2)}`),
        el('span', 'combined-return', `Return ${bp(c.expected_return_bps)}`),
        el('small', null, `dir ${signed(c.direction_score, 2)} · ret ${signed(c.return_score, 2)} · MFE/MAE ${ok(c.mfe_bps) ? Number(c.mfe_bps).toFixed(1) : '—'} / ${ok(c.mae_bps) ? Number(c.mae_bps).toFixed(1) : '—'} bp · σ ${ok(c.sigma_move_bps) ? Number(c.sigma_move_bps).toFixed(1) : '—'} bp`));
      card.append(line);
    });
    box.append(card);
  }
  fc.models.forEach((m) => {
    const card = el('article', 'panel model-card'), h = el('h3', null, m.model); h.append(el('span', 'kindtag', m.kind)); card.append(h, el('p', 'hint', KIND_TITLES[m.kind]));
    const entries = Object.entries(m.values).sort((a, b) => horizonOf(a[0]) - horizonOf(b[0])), vals = entries.map(([, v]) => Math.abs(Number(v)));
    const max = m.kind === 'direction' ? 50 : Math.max(...vals, m.kind === 'return' ? 10 : 1e-9);
    entries.forEach(([k, v]) => {
      const row = el('div', 'hrow'); row.append(el('b', null, `${horizonOf(k)}m`));
      if (m.kind === 'return' || m.kind === 'direction') {
        const dev = m.kind === 'direction' ? Number(v) - 50 : Number(v), bar = el('div', 'bar'), fill = el('i', dev >= 0 ? 'buy' : 'sell');
        fill.style.width = `${Math.min(50, Math.abs(dev) / max * 50)}%`; bar.append(fill); row.append(bar);
      } else { const fb = el('div', 'fillbar'), i = el('i'); i.style.width = `${Math.min(100, Math.abs(Number(v)) / max * 100)}%`; fb.append(i); row.append(fb); }
      row.append(el('span', valueTone(m.kind, v), fmtValue(m.kind, m.unit, v))); card.append(row);
    });
    if (m.kind === 'return' || m.kind === 'direction') card.append(el('small', null, `Signal on ${horizonOf(m.signal_target)}m: ${m.bias}${ok(m.confidence) ? ` · confidence ${(m.confidence * 100).toFixed(0)}%` : ''}`));
    box.append(card);
  });
  (fc.skipped || []).forEach((s) => { const c = el('article', 'panel model-card'); c.append(el('h3', null, s.model), el('p', 'skipped', `Not available for this pool: ${s.reason}`)); box.append(c); });
  loadSignalHistory();
  loadConsensusHistory();
}

async function loadSignalHistory() {
  const host = $('signal-history');
  if (!host || !state.pool) return;
  showBlockLoading(host, 'saved signal history');
  try {
    const data = await api(`/api/signals/history?pool=${enc(state.pool)}`);
    host.replaceChildren();
    if (!data.signals?.length) { host.append(el('p', 'hint', 'No saved model snapshots yet. They appear after the first successful inference refresh.')); return; }
    const table = el('table', 'history-table'), head = document.createElement('thead'), hr = document.createElement('tr');
    ['Time','Horizon','Signal','Score','Expected return','MFE / MAE','σ range'].forEach((x) => hr.append(el('th', null, x)));
    head.append(hr); table.append(head); const body = document.createElement('tbody');
    data.signals.forEach((r) => {
      const d = r.components || {}, tr = document.createElement('tr');
      [hhmm(r.as_of), `${r.horizon_min}m`, r.side, signed(r.score, 2), bp(r.expected_return_bps), `${ok(d.mfe_bps) ? Number(d.mfe_bps).toFixed(1) : '—'} / ${ok(d.mae_bps) ? Number(d.mae_bps).toFixed(1) : '—'} bp`, `${ok(d.sigma_move_bps) ? Number(d.sigma_move_bps).toFixed(1) : '—'} bp`].forEach((x) => tr.append(el('td', null, String(x))));
      body.append(tr);
    });
    table.append(body); host.append(table);
  } catch (e) { host.replaceChildren(el('p', 'hint', `Saved signal history unavailable: ${e.message}`)); }
  finally { hideBlockLoading(host); }
}

async function loadConsensusHistory() {
  const host = $('consensus-history');
  if (!host || !state.pool) return;
  showBlockLoading(host, 'consensus history and hit rate');
  try {
    const data = await api(`/api/signals/consensus?pool=${enc(state.pool)}`);
    host.replaceChildren();
    if (data.metrics?.length) {
      const title = el('h3', null, 'Scored forecast accuracy by horizon');
      const summary = el('table', 'history-table'), sh = document.createElement('thead'), sr = document.createElement('tr');
      ['Horizon','Checked','Hits','Hit rate','Avg signed move'].forEach((x) => sr.append(el('th', null, x)));
      sh.append(sr); summary.append(sh); const sb = document.createElement('tbody');
      data.metrics.forEach((m) => {
        const tr = document.createElement('tr');
        [ `${m.horizon_min}m`, String(m.checked), String(m.hits), `${(Number(m.hit_rate)*100).toFixed(1)}%`, bp(m.avg_signal_return_bps) ].forEach((x) => tr.append(el('td', null, x)));
        sb.append(tr);
      });
      summary.append(sb); const wrap = el('div', 'scroll'); wrap.append(summary); host.append(title, wrap);
    } else host.append(el('p', 'hint', 'Consensus hit rate will appear after forecasts reach their horizons.'));
    if (data.metrics?.length) host.append(el('p', 'note', 'Hit rate is calculated separately by horizon for non-neutral consensus calls, using the close-to-close move when that horizon completes. Forecasts overlap in time; results exclude fees and slippage.'));
    if (!data.history?.length) return;
    host.append(el('h3', null, 'Recent consensus forecasts'));
    host.append(el('p', 'note', 'Consensus confidence is |score| on a 0–1 scale (signal strength), not a calibrated probability of a correct forecast.'));
    const table = el('table', 'history-table'), head = document.createElement('thead'), hr = document.createElement('tr');
    ['Time','Horizon','Side','Score','Confidence','Forecast','Actual move','Result'].forEach((x) => hr.append(el('th', null, x)));
    head.append(hr); table.append(head); const body = document.createElement('tbody');
    data.history.forEach((r) => {
      const result = r.checked ? (r.hit ? 'Hit' : 'Miss') : 'Pending';
      const tr = document.createElement('tr');
      [hhmm(r.as_of), `${r.horizon_min}m`, String(r.side).toUpperCase(), signed(r.score,2), ok(r.confidence) ? Number(r.confidence).toFixed(2) : '—', bp(r.expected_return_bps), r.checked ? bp(r.actual_return_bps) : '—', result].forEach((x) => tr.append(el('td', null, String(x))));
      if (r.checked) tr.lastChild.className = r.hit ? 'buy' : 'sell';
      body.append(tr);
    });
    table.append(body); const wrap = el('div', 'scroll'); wrap.append(table); host.append(wrap);
  } catch (e) { host.replaceChildren(el('p', 'hint', `Consensus history unavailable: ${e.message}`)); }
  finally { hideBlockLoading(host); }
}

// Таблица живой точности: прогноз сравнивается с тем, что цена реально сделала к концу горизонта.
function renderAccuracy() {
  const box = $('accuracy-body'); box.replaceChildren();
  const s = state.signals;
  if (!s || s.source !== 'inference') { box.append(el('p', 'hint', 'Live accuracy appears when ML inference is connected.')); return; }
  if (!s.models.length) { box.append(el('p', 'hint', 'Waiting for the first predictions to reach their horizon.')); return; }
  const table = el('table'), head = el('tr'); ['MODEL', 'HORIZON', 'CHECKED', 'HIT RATE', 'AVG TRADE (NO FEES)'].forEach((t) => head.append(el('th', null, t)));
  const th = el('thead'); th.append(head); table.append(th);
  const tb = el('tbody');
  s.models.forEach((m) => { const tr = el('tr'); tr.append(el('td', null, m.model), el('td', null, m.horizon_min ? `${m.horizon_min}m` : '—'), el('td', null, String(m.evaluated)), el('td', tone(m.accuracy - 0.5), `${(m.accuracy * 100).toFixed(1)}%`), el('td', tone(m.avg_trade_log_return), bp(m.avg_trade_log_return * 1e4))); tb.append(tr); });
  table.append(tb); const w = el('div', 'scroll'); w.append(table); box.append(w);
  box.append(el('p', 'note', 'Each row is one model target at one forecast horizon. A hit rate near 50% means no edge over a coin flip. Average trade excludes fees and slippage, so compare it with the round-trip cost.'));
}

// Immutable offline holdout report: different from rolling live prediction accuracy.
function renderQuality(report) {
  const host = $('quality-body'); host.replaceChildren();
  if (!report?.protocol || !Array.isArray(report.results) || !report.results.length) {
    host.append(el('p', 'hint', 'No saved holdout report is available.')); return;
  }
  const p = report.protocol, test = p.test;
  const date = (s) => new Date(s).toLocaleDateString('en-US', { timeZone: 'UTC', year: 'numeric', month: 'short', day: 'numeric' });
  const meta = el('div', 'quality-meta');
  meta.append(el('b', null, `Test holdout · ${date(test.start_utc)} – ${date(test.end_utc)} UTC`),
    el('span', null, `${Number(test.n).toLocaleString()} rows · ${Number(p.train.n).toLocaleString()} train · ${Number(p.validation.n).toLocaleString()} validation · ${p.purge_gap_rows}-row purge gap`));
  host.append(meta);
  host.append(el('p', 'quality-protocol', `Protocol: ${p.split}. Inputs use no fitted scaler; targets are excluded from model features. Test samples are not used for gradient updates or normalization. Baselines are computed from train only.`));
  if (p.test_selection_caveat) host.append(el('p', 'quality-caveat', p.test_selection_caveat));

  const grouped = new Map();
  report.results.forEach((r) => { if (!grouped.has(r.model)) grouped.set(r.model, []); grouped.get(r.model).push(r); });
  grouped.forEach((rows, name) => {
    const section = el('details', 'quality-model');
    const first = rows[0];
    section.append(el('summary', null, `${name} · ${first.kind === 'direction' ? 'direction classification' : 'regression'} · ${rows.length} horizons`));
    const wrap = el('div', 'scroll quality-table-wrap'), table = el('table'), head = el('tr');
    const classification = first.kind === 'direction';
    const headers = classification
      ? ['HORIZON', 'N SCORED', 'ACCURACY', 'PRECISION ↑', 'RECALL ↑', 'F1 ↑', 'BASELINE ACC.']
      : ['HORIZON', 'N TEST', 'MAE (BP)', 'RMSE (BP)', 'BASE MAE', 'BASE RMSE', 'MAE SKILL'];
    headers.forEach((label) => head.append(el('th', null, label)));
    const thead = el('thead'); thead.append(head); table.append(thead);
    const tbody = el('tbody');
    rows.sort((a, b) => a.horizon_min - b.horizon_min).forEach((r) => {
      const tr = el('tr'), m = r.metrics, b = r.baseline || {};
      const cells = classification
        ? [`${r.horizon_min}m`, `${Number(r.n_test).toLocaleString()}${r.n_test_neutral_excluded ? ` (${r.n_test_neutral_excluded} neutral skipped)` : ''}`,
          pct(m.accuracy), pct(m.precision_up), pct(m.recall_up), pct(m.f1_up), pct(b.accuracy)]
        : [`${r.horizon_min}m`, Number(r.n_test).toLocaleString(), bp(m.mae_bp), bp(m.rmse_bp), bp(m.baseline_mae_bp), bp(m.baseline_rmse_bp), pct(m.mae_skill_vs_baseline)];
      cells.forEach((value) => tr.append(el('td', null, String(value))));
      tbody.append(tr);
    });
    table.append(tbody); wrap.append(table); section.append(wrap); host.append(section);
  });
  host.append(el('p', 'note quality-footnote', 'Regression skill = 1 − model error / baseline error; above 0 beats the train-mean baseline. Direction scores are binary up/down metrics on non-neutral test labels; precision, recall, and F1 treat “up” as the positive class.'));
}

async function loadQuality() {
  showBlockLoading('quality-card', 'holdout model report');
  try {
    const response = await fetch('./model-quality.json', { cache: 'no-cache' });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    renderQuality(await response.json());
  } catch (error) {
    $('quality-body').replaceChildren(el('p', 'hint', `Holdout report unavailable: ${error.message}`));
  }
  finally { hideBlockLoading('quality-card'); }
}

// ---------- Загрузка и события ----------

// Загружает подробности выбранного пула и обновляет все блоки, которые от них зависят.
async function loadDetail() {
  if (!state.pool) return;
  const targets = [['pool-hero','pool summary'],['strength-card','order-flow strength'],['execution-card','execution costs'],['outlook-card','model outlook'],['models-body','model outputs'],['accuracy-card','live model accuracy']];
  targets.forEach(([id,label]) => showBlockLoading(id,label));
  try {
    const d = await api(`/api/microstructure?pool=${enc(state.pool)}`);
    state.detail = d; renderHero(d); renderStrength(d.flow); renderExecution(d.execution); renderOutlook(d.forecast); renderModels(); refreshOverlays();
  } catch (e) {
    $('models-body').replaceChildren(el('p','hint',`Pool and model data unavailable: ${e.message}`));
    throw e;
  } finally { targets.forEach(([id]) => hideBlockLoading(id)); }
}

// Выбор пула: сбрасывает вход и симуляцию, перезагружает данные.
async function selectPool(addr) {
  state.pool = addr; state.pick = null; state.sim = null; $('pool-select').value = addr; clearResult();
  renderTiles(state.scanner); renderScanner(state.scanner);
  try { await loadDetail(); if (state.view === 'pool') await loadChart(false); } catch (e) { $('foot-msg').textContent = e.message; }
}

// Полная загрузка: статус, обзор, сканер, детали пула, точность моделей.
async function loadAll() {
  if (state.loading) return;
  state.loading = true;
  const overviewTargets = [['market-overview','market overview'],['pulse','market summary'],['tiles','pool map'],['scanner-block','imbalance ranking'],['accuracy-card','live model accuracy']];
  overviewTargets.forEach(([id,label]) => showBlockLoading(id,label));
  try {
    const health = await api('/api/health');
    if (!health.ready) { setStatus(false, 'WARMING UP'); $('pulse').textContent = 'Backend is loading its first market snapshot…'; return; }
    setStatus(true, 'LIVE');
    const [overview, scan, signals] = await Promise.all([api('/api/overview'), api('/api/microstructure'), api('/api/signals').catch(() => null)]);
    state.overview = overview; state.scanner = scan.pools; state.signals = signals;
    renderStrip(overview); renderPulse(scan.pools);
    const sel = $('pool-select'); sel.replaceChildren(...scan.pools.map((p) => new Option(p.name || p.address, p.address)));
    if (!state.pool || !scan.pools.some((p) => p.address === state.pool)) state.pool = scan.pools[0]?.address || '';
    sel.value = state.pool; renderTiles(scan.pools); renderScanner(scan.pools); renderAccuracy();
    await loadDetail();
    if (state.view === 'pool') await loadChart(true);
    $('foot-msg').textContent = '';
  } catch (e) { setStatus(false, 'API UNAVAILABLE'); $('foot-msg').textContent = e.message; }
  finally { overviewTargets.forEach(([id]) => hideBlockLoading(id)); state.loading = false; }
}

$('pool-select').addEventListener('change', (e) => selectPool(e.target.value));
$('tf-buttons').addEventListener('click', (e) => {
  const b = e.target.closest('button'); if (!b) return;
  state.tf = b.dataset.tf; state.sim = null; clearResult();
  document.querySelectorAll('#tf-buttons button').forEach((x) => x.classList.toggle('on', x === b)); loadChart(false);
});
$('side-buttons').addEventListener('click', (e) => {
  const b = e.target.closest('button'); if (!b) return;
  state.side = b.dataset.side; state.sim = null; clearResult();
  document.querySelectorAll('#side-buttons button').forEach((x) => x.classList.toggle('on', x === b)); refreshOverlays();
});
function syncSimulationMode() {
  const modelMode = $('sim-models').checked;
  $('side-buttons').classList.toggle('disabled', modelMode);
  $('sim-tp').disabled = modelMode; $('sim-sl').disabled = modelMode;
  refreshOverlays();
}
$('sim-models').addEventListener('change', syncSimulationMode);
syncSimulationMode();
['sim-tp', 'sim-sl'].forEach((id) => $(id).addEventListener('input', () => { if (!state.sim) refreshOverlays(); }));
$('sim-size').addEventListener('input', () => { if (state.detail) renderExecution(state.detail.execution); });
$('sim-entry-reset').addEventListener('click', () => { state.pick = null; state.sim = null; clearResult(); refreshOverlays(); });
$('sim-clear').addEventListener('click', () => { state.sim = null; state.pick = null; clearResult(); refreshOverlays(); });
$('sim-run').addEventListener('click', runSimulation);
$('chart-reset').addEventListener('click', () => chart.resetView());
window.addEventListener('hashchange', route);

route();
loadAll();
loadQuality();
setInterval(loadAll, REFRESH_MS);
