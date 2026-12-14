// chart.js: свечной график на canvas без зависимостей.
// Панели сверху вниз: цена, объём, чистый поток ордеров и метрики всех прогнозных моделей.
// Ось X линейна по времени (секунды), поэтому минуты без сделок не «схлопываются».

// Палитра по умолчанию; значения из CSS-переменных :root (--buy, --sell и т.д.) имеют приоритет.
const CHART_COLORS = { buy: '#3ddc97', sell: '#ff6b6b', accent: '#f5b84a', text: '#e7eaf0', muted: '#8b93a3', grid: 'rgba(255,255,255,.06)', bg: '#0d1117' };
// Отступы области графика: слева/справа (справа — подписи цен), сверху/снизу (снизу — время).
const CHART_PAD = { l: 8, r: 70, t: 12, b: 24 };
// Доли высоты панелей: цена, объём, поток (остаток уходит на зазоры).
const PANEL_SHARE = { price: 0.48, vol: 0.10, flow: 0.12, models: 0.30 };
// Варианты шага времени на оси, секунды.
const TIME_STEPS = [60, 300, 900, 1800, 3600, 7200, 14400, 43200, 86400];

// Форматирует цену с числом знаков по её величине.
function fmtPx(p) {
  const a = Math.abs(p);
  return p.toFixed(a >= 100 ? 2 : a >= 1 ? 3 : a >= 0.01 ? 5 : 8);
}
// Форматирует время оси: ЧЧ:ММ (UTC-смещение браузера), для длинных шагов с датой.
function fmtTime(t, withDate) {
  const d = new Date(t * 1000), pad = (n) => String(n).padStart(2, '0');
  return (withDate ? `${pad(d.getMonth() + 1)}/${pad(d.getDate())} ` : '') + `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

class CandleChart {
  // Создаёт график на canvas и подписывается на мышь/тач: наведение, колесо (масштаб), перетаскивание, клик.
  constructor(canvas) {
    this.cv = canvas;
    this.ctx = canvas.getContext('2d');
    this.candles = []; this.flow = []; this.flowFrom = 0; this.tfSec = 60;
    this.over = {};        // оверлеи: fan, position, modelMetrics, pickT
    this.view = null;      // видимый диапазон времени {t0, t1}
    this.hover = null;     // позиция курсора {x, y}
    this.drag = null;      // состояние перетаскивания
    this.onPick = null;    // колбэк клика по свече: (t, candle) => void
    this.w = 0; this.h = 0; this.dpr = 1;
    this.colors = { ...CHART_COLORS };
    canvas.addEventListener('pointermove', (e) => this.move(e));
    canvas.addEventListener('pointerleave', () => { this.hover = null; this.draw(); });
    canvas.addEventListener('pointerdown', (e) => { this.drag = { x: e.clientX, view: { ...this.view }, moved: false }; canvas.setPointerCapture?.(e.pointerId); });
    canvas.addEventListener('pointerup', (e) => this.up(e));
    canvas.addEventListener('wheel', (e) => { e.preventDefault(); this.zoom(e); }, { passive: false });
    if (typeof ResizeObserver !== 'undefined') new ResizeObserver(() => this.resize()).observe(canvas);
  }

  // Подгоняет размер буфера под CSS-размер и плотность пикселей (резкий текст на Retina).
  resize(w, h) {
    const rect = this.cv.getBoundingClientRect?.() || {};
    this.w = w || Math.round(rect.width) || 800;
    this.h = h || Math.round(rect.height) || 480;
    this.dpr = w ? 1 : (window.devicePixelRatio || 1);
    this.cv.width = Math.round(this.w * this.dpr);
    this.cv.height = Math.round(this.h * this.dpr);
    this.ctx.setTransform(this.dpr, 0, 0, this.dpr, 0, 0);
    const css = typeof getComputedStyle === 'function' ? getComputedStyle(document.documentElement) : null;
    if (css) for (const k of ['buy', 'sell', 'accent', 'text', 'muted']) { const v = css.getPropertyValue(`--${k}`).trim(); if (v) this.colors[k] = v; }
    this.draw();
  }

  // Загружает свечи и поток ордеров. flow = {bars: [{t,buy,sell}], covered_from}. keepView=true сохраняет масштаб.
  setData(candles, tfSec, flow, keepView) {
    this.candles = candles; this.tfSec = tfSec;
    this.flowFrom = flow?.covered_from || 0;
    // агрегируем минутный поток в бакеты текущего таймфрейма: net = Σbuy - Σsell
    const buckets = new Map();
    (flow?.bars || []).forEach((b) => {
      const k = Math.floor(b.t / tfSec) * tfSec, cur = buckets.get(k) || { t: k, net: 0, vol: 0 };
      cur.net += b.buy - b.sell; cur.vol += b.buy + b.sell; buckets.set(k, cur);
    });
    this.flow = [...buckets.values()];
    if (!keepView || !this.view) this.resetView();
    this.draw();
  }

  // Задаёт оверлеи: {fan, position, pickT}.
  setOverlays(o) { this.over = o || {}; this.draw(); }

  // Сбрасывает масштаб: последние ~120 свечей и место справа под веер прогноза.
  resetView() {
    if (!this.candles.length) { this.view = { t0: 0, t1: 1 }; return; }
    const last = this.candles[this.candles.length - 1].T;
    const fanSec = this.over.fan ? Math.max(...this.over.fan.points.map((p) => p.h)) * 60 : 0;
    const modelSec = Math.max(0, ...(this.over.modelMetrics || []).flatMap((m) => m.points.map((p) => p.h * 60)));
    const futureSec = Math.max(fanSec, modelSec);
    const t1 = last + this.tfSec + Math.max(futureSec * 1.7, this.tfSec * 8);
    this.view = { t0: last - this.tfSec * 60, t1 };
    this.draw();
  }

  // Геометрия панелей в пикселях.
  layout() {
    const { l, r, t, b } = CHART_PAD, gap = 7;
    const H = this.h - t - b - gap * 3, W = this.w - l - r;
    const ph = H * PANEL_SHARE.price, vh = H * PANEL_SHARE.vol, fh = H * PANEL_SHARE.flow, mh = H * PANEL_SHARE.models;
    const price = [t, t + ph], vol = [price[1] + gap, price[1] + gap + vh];
    const flow = [vol[1] + gap, vol[1] + gap + fh], models = [flow[1] + gap, flow[1] + gap + mh];
    return { L: l, W, price, vol, flow, models, bottom: this.h - b };
  }

  // Время -> координата X.
  x(t, g) { return g.L + (t - this.view.t0) / (this.view.t1 - this.view.t0) * g.W; }

  // Видимые свечи.
  visible() { const { t0, t1 } = this.view; return this.candles.filter((c) => c.T + this.tfSec >= t0 && c.T <= t1); }

  // Диапазон цены: по видимым свечам и ценам оверлеев (TP/SL, веер), +6% запаса.
  priceDomain() {
    const vis = this.visible();
    let lo = Infinity, hi = -Infinity;
    vis.forEach((c) => { lo = Math.min(lo, c.L); hi = Math.max(hi, c.H); });
    const p = this.over.position, fan = this.over.fan;
    [p?.tp, p?.sl, p?.entryPx, p?.exitPx].forEach((v) => { if (v > 0) { lo = Math.min(lo, v); hi = Math.max(hi, v); } });
    fan?.points.forEach((q) => { lo = Math.min(lo, q.lo); hi = Math.max(hi, q.hi); });
    if (!isFinite(lo)) { lo = 0; hi = 1; }
    const pad = (hi - lo || hi * 0.002 || 1) * 0.06;
    return [lo - pad, hi + pad];
  }

  // Главная отрисовка.
  draw() {
    const ctx = this.ctx;
    if (!ctx || !this.view) return;
    const g = this.layout(), col = this.colors;
    ctx.clearRect(0, 0, this.w, this.h);
    ctx.font = '11px "DM Mono", monospace';
    const [pLo, pHi] = this.priceDomain();
    const yp = (p) => g.price[0] + (pHi - p) / (pHi - pLo) * (g.price[1] - g.price[0]);
    this.drawGrid(g, pLo, pHi, yp);
    this.drawVolume(g);
    this.drawFlow(g);
    this.drawModelMetrics(g);
    this.drawLabels(g);
    this.drawCandles(g, yp);
    this.drawFan(g, yp);
    this.drawPosition(g, yp);
    this.drawPick(g);
    this.drawCross(g, yp, pLo, pHi);
  }

  // Сетка цены, подписи цены справа и времени снизу.
  drawGrid(g, pLo, pHi, yp) {
    const ctx = this.ctx, col = this.colors;
    ctx.strokeStyle = col.grid; ctx.fillStyle = col.muted; ctx.lineWidth = 1; ctx.textAlign = 'left';
    for (let i = 0; i <= 5; i++) {
      const p = pLo + (pHi - pLo) * i / 5, y = Math.round(yp(p)) + 0.5;
      ctx.beginPath(); ctx.moveTo(g.L, y); ctx.lineTo(g.L + g.W, y); ctx.stroke();
      ctx.fillText(fmtPx(p), g.L + g.W + 6, y + 4);
    }
    const span = this.view.t1 - this.view.t0;
    const step = TIME_STEPS.find((s) => span / s <= 8) || 86400;  // шаг так, чтобы было не более ~8 подписей
    ctx.textAlign = 'center';
    for (let t = Math.ceil(this.view.t0 / step) * step; t < this.view.t1; t += step) {
      const x = Math.round(this.x(t, g)) + 0.5;
      ctx.beginPath(); ctx.moveTo(x, g.price[0]); ctx.lineTo(x, g.models[1]); ctx.stroke();
      ctx.fillText(fmtTime(t, step >= 43200), x, g.bottom + 15);
    }
    ctx.textAlign = 'left';
  }

  // Подписи панелей объёма и потока (поверх столбцов, на тёмной подложке).
  drawLabels(g) {
    const ctx = this.ctx;
    [['VOL', g.vol[0]], ['NET FLOW (buy − sell)', g.flow[0]]].forEach(([t, y]) => {
      ctx.fillStyle = 'rgba(13,17,23,.75)'; ctx.fillRect(g.L + 2, y + 1, ctx.measureText(t).width + 8, 15);
      ctx.fillStyle = this.colors.muted; ctx.textAlign = 'left'; ctx.fillText(t, g.L + 6, y + 12);
    });
  }

  // Ширина свечи в пикселях: 70% от ширины одного интервала.
  barWidth(g) { return Math.max(1, this.tfSec / (this.view.t1 - this.view.t0) * g.W * 0.7); }

  // Свечи: фитиль high-low и тело open-close, цвет по направлению.
  drawCandles(g, yp) {
    const ctx = this.ctx, bw = this.barWidth(g);
    this.visible().forEach((c) => {
      const up = c.C >= c.O, color = up ? this.colors.buy : this.colors.sell;
      const x = this.x(c.T + this.tfSec / 2, g);
      ctx.strokeStyle = color; ctx.fillStyle = color; ctx.lineWidth = 1;
      ctx.beginPath(); ctx.moveTo(Math.round(x) + 0.5, yp(c.H)); ctx.lineTo(Math.round(x) + 0.5, yp(c.L)); ctx.stroke();
      const top = yp(Math.max(c.O, c.C)), h = Math.max(1, Math.abs(yp(c.O) - yp(c.C)));
      ctx.fillRect(x - bw / 2, top, bw, h);
    });
  }

  // Объём: высота пропорциональна максимуму среди видимых свечей.
  drawVolume(g) {
    const vis = this.visible(), max = Math.max(...vis.map((c) => c.V), 1e-9), bw = this.barWidth(g);
    vis.forEach((c) => {
      const h = (c.V / max) * (g.vol[1] - g.vol[0]);
      this.ctx.fillStyle = (c.C >= c.O ? this.colors.buy : this.colors.sell) + '66';
      this.ctx.fillRect(this.x(c.T + this.tfSec / 2, g) - bw / 2, g.vol[1] - h, bw, h);
    });
  }

  // Чистый поток ордеров: net = buy - sell, вверх (зелёный) при перекосе покупок, вниз (красный) при продажах.
  // Раньше covered_from история потока неизвестна: область затемняется.
  drawFlow(g) {
    const ctx = this.ctx, mid = (g.flow[0] + g.flow[1]) / 2, half = (g.flow[1] - g.flow[0]) / 2 - 2, bw = this.barWidth(g);
    ctx.strokeStyle = this.colors.grid; ctx.beginPath(); ctx.moveTo(g.L, mid + 0.5); ctx.lineTo(g.L + g.W, mid + 0.5); ctx.stroke();
    if (this.flowFrom > this.view.t0) {
      const x1 = Math.min(g.L + g.W, this.x(this.flowFrom, g));
      ctx.fillStyle = 'rgba(255,255,255,.04)'; ctx.fillRect(g.L, g.flow[0], Math.max(0, x1 - g.L), g.flow[1] - g.flow[0]);
    }
    const vis = this.flow.filter((f) => f.t + this.tfSec >= this.view.t0 && f.t <= this.view.t1);
    const max = Math.max(...vis.map((f) => Math.abs(f.net)), 1e-9);
    vis.forEach((f) => {
      const h = Math.abs(f.net) / max * half;
      ctx.fillStyle = f.net >= 0 ? this.colors.buy : this.colors.sell;
      ctx.fillRect(this.x(f.t + this.tfSec / 2, g) - bw / 2, f.net >= 0 ? mid - h : mid, bw, h);
    });
  }

  // Прогнозы каждого типа в отдельной горизонтальной дорожке, без смешения единиц измерения.
  drawModelMetrics(g) {
    const all = this.over.modelMetrics || [];
    if (!all.length) {
      this.ctx.fillStyle = this.colors.muted;
      this.ctx.fillText('No model targets available for this pool', g.L + 8, g.models[0] + 22);
      return;
    }
    const ctx = this.ctx, kinds = ['combined', 'return', 'direction', 'volatility', 'mfe', 'mae'];
    const labels = { combined: 'CONSENSUS SCORE (−1 short · +1 long)', return: 'EXPECTED RETURN (bp)', direction: 'P(UP) (%)', volatility: 'FORECAST σ (%)', mfe: 'MAX FAVOURABLE MOVE (bp)', mae: 'MAX ADVERSE MOVE (bp)' };
    const colors = { combined: '#f5b84a', return: this.colors.accent, direction: this.colors.blue || '#6aa7ff', volatility: '#b88cff', mfe: this.colors.buy, mae: this.colors.sell };
    const laneH = (g.models[1] - g.models[0]) / kinds.length;
    let hovered = null;
    kinds.forEach((kind, ki) => {
      const entries = all.filter((m) => m.kind === kind && m.points.length);
      if (!entries.length) return;
      const y0 = g.models[0] + ki * laneH, y1 = y0 + laneH, mid = (y0 + y1) / 2;
      ctx.strokeStyle = this.colors.grid; ctx.lineWidth = 1;
      ctx.beginPath(); ctx.moveTo(g.L, y1); ctx.lineTo(g.L + g.W, y1); ctx.stroke();
      const values = entries.flatMap((m) => m.points.map((p) => p.value));
      const zero = kind === 'direction' ? 50 : 0;
      const span = Math.max(1e-9, ...values.map((v) => Math.abs(v - zero)));
      const y = (v) => mid - (v - zero) / span * (laneH * .34);
      ctx.strokeStyle = this.colors.grid; ctx.beginPath(); ctx.moveTo(g.L, y(zero)); ctx.lineTo(g.L + g.W, y(zero)); ctx.stroke();
      entries.forEach((m) => {
        const color = colors[kind], pts = [...m.points].sort((a, b) => a.h - b.h);
        ctx.strokeStyle = color; ctx.fillStyle = color; ctx.lineWidth = 1.7;
        ctx.beginPath();
        pts.forEach((p, i) => { const x = this.x(m.asOf + p.h * 60, g), py = y(p.value); i ? ctx.lineTo(x, py) : ctx.moveTo(x, py); });
        ctx.stroke();
        pts.forEach((p) => {
          const x = this.x(m.asOf + p.h * 60, g), py = y(p.value);
          ctx.beginPath(); ctx.arc(x, py, 2.6, 0, Math.PI * 2); ctx.fill();
          if (this.hover && Math.hypot(this.hover.x - x, this.hover.y - py) <= 5) hovered = { x, y: py, model: m.model, kind: labels[kind], point: p, unit: m.unit };
        });
        const latest = pts[pts.length - 1], fmt = `${latest.value >= 0 && kind === 'return' ? '+' : ''}${latest.value.toFixed(2)} ${m.unit || ''}`.trim();
        const name = m.model.length > 22 ? `${m.model.slice(0, 20)}…` : m.model;
        ctx.fillStyle = color; ctx.textAlign = 'left'; ctx.fillText(`${labels[kind]} · ${name}: ${fmt}`, g.L + 7, y0 + Math.min(12, laneH - 2));
      });
    });
    if (hovered) {
      const text = `${hovered.model} · ${hovered.kind} · ${hovered.point.h}m: ${hovered.point.value.toFixed(3)} ${hovered.unit}`.trim();
      const width = ctx.measureText(text).width + 16, height = 24;
      const x = Math.max(g.L + 4, Math.min(hovered.x + 10, g.L + g.W - width - 4));
      const y = Math.max(g.models[0] + height, Math.min(hovered.y - 8, g.models[1] - 3));
      ctx.fillStyle = 'rgba(13,17,23,.96)'; ctx.fillRect(x, y - height + 3, width, height);
      ctx.strokeStyle = 'rgba(255,255,255,.16)'; ctx.strokeRect(x + .5, y - height + 3.5, width - 1, height - 1);
      ctx.fillStyle = this.colors.text; ctx.textAlign = 'left'; ctx.fillText(text, x + 8, y - 5);
    }
  }

  // Веер прогноза справа от последней свечи: линия ожидаемой цены и полоса ±1σ·√h.
  drawFan(g, yp) {
    const fan = this.over.fan;
    if (!fan || !fan.points.length) return;
    const ctx = this.ctx, x0 = this.x(fan.t0, g), pts = fan.points;
    ctx.fillStyle = 'rgba(245,184,74,.14)';
    ctx.beginPath(); ctx.moveTo(x0, yp(fan.p0));
    pts.forEach((p) => ctx.lineTo(this.x(fan.t0 + p.h * 60, g), yp(p.hi)));
    [...pts].reverse().forEach((p) => ctx.lineTo(this.x(fan.t0 + p.h * 60, g), yp(p.lo)));
    ctx.closePath(); ctx.fill();
    ctx.strokeStyle = this.colors.accent; ctx.setLineDash([5, 4]); ctx.lineWidth = 1.5;
    ctx.beginPath(); ctx.moveTo(x0, yp(fan.p0)); pts.forEach((p) => ctx.lineTo(this.x(fan.t0 + p.h * 60, g), yp(p.mid))); ctx.stroke(); ctx.setLineDash([]);
    ctx.fillStyle = this.colors.accent;
    pts.forEach((p) => { ctx.beginPath(); ctx.arc(this.x(fan.t0 + p.h * 60, g), yp(p.mid), 3, 0, 7); ctx.fill(); });
    // значения прогноза одной строкой в правом верхнем углу панели цены (так подписи не слипаются)
    ctx.textAlign = 'right';
    ctx.fillText('Model: ' + pts.map((p) => `${p.h}m ${p.bp >= 0 ? '+' : ''}${p.bp.toFixed(1)}bp`).join('  ·  '), g.L + g.W - 8, g.price[0] + 14);
    ctx.textAlign = 'left';
  }

  // Позиция симулятора: уровни TP/SL, закрашенная область «вход -> выход», путь цены, маркеры входа/выхода.
  drawPosition(g, yp) {
    const p = this.over.position;
    if (!p) return;
    const ctx = this.ctx, col = this.colors, xe = this.x(p.entryT, g), right = g.L + g.W;
    const xx = p.exitT ? this.x(p.exitT, g) : right;
    if (p.exitT && p.exitPx) {   // область между входом и выходом: зелёная при прибыли, красная при убытке
      const win = p.dir * (p.exitPx - p.entryPx) >= 0;
      ctx.fillStyle = (win ? col.buy : col.sell) + '22';
      ctx.fillRect(xe, Math.min(yp(p.entryPx), yp(p.exitPx)), xx - xe, Math.max(1, Math.abs(yp(p.entryPx) - yp(p.exitPx))));
    }
    const line = (price, color, label) => {
      if (!(price > 0)) return;
      const y = Math.round(yp(price)) + 0.5;
      ctx.strokeStyle = color; ctx.fillStyle = color; ctx.setLineDash([6, 4]); ctx.lineWidth = 1.2;
      ctx.beginPath(); ctx.moveTo(xe, y); ctx.lineTo(Math.max(xx, xe + 40), y); ctx.stroke(); ctx.setLineDash([]);
      ctx.textAlign = 'right'; ctx.fillText(`${label} ${fmtPx(price)}`, xe - 12, y + 4);   // слева от входа, не мешает маркерам
    };
    line(p.tp, col.buy, 'TP'); line(p.sl, col.sell, 'SL'); line(p.entryPx, col.muted, 'ENTRY');
    if (p.path?.length > 1) {    // путь цены внутри позиции
      ctx.strokeStyle = col.text; ctx.lineWidth = 1.6; ctx.beginPath();
      p.path.forEach((q, i) => { const px = this.x(q.t + this.tfSec / 2, g), py = yp(q.price); i ? ctx.lineTo(px, py) : ctx.moveTo(px, py); });
      ctx.stroke();
    }
    const marker = (x, y, up, color) => {   // треугольник: вверх = long, вниз = short
      ctx.fillStyle = color; ctx.beginPath();
      ctx.moveTo(x, y + (up ? -9 : 9)); ctx.lineTo(x - 7, y + (up ? 5 : -5)); ctx.lineTo(x + 7, y + (up ? 5 : -5)); ctx.closePath(); ctx.fill();
    };
    marker(xe, yp(p.entryPx), p.dir > 0, col.accent);
    if (p.exitT && p.exitPx) {
      const y = yp(p.exitPx), win = p.dir * (p.exitPx - p.entryPx) >= 0, color = win ? col.buy : col.sell;
      ctx.fillStyle = color; ctx.beginPath(); ctx.arc(xx, y, 5, 0, 7); ctx.fill();
      ctx.fillStyle = col.text; ctx.textAlign = 'left';
      ctx.fillText(p.exitLabel || 'EXIT', Math.min(xx + 9, right - 130), y + (win ? -10 : 17));
    }
  }

  // Вертикальная метка выбранного входа (клик по графику).
  drawPick(g) {
    const t = this.over.pickT;
    if (!t) return;
    const ctx = this.ctx, x = Math.round(this.x(t + this.tfSec / 2, g)) + 0.5;
    ctx.strokeStyle = this.colors.accent; ctx.setLineDash([2, 4]); ctx.beginPath(); ctx.moveTo(x, g.price[0]); ctx.lineTo(x, g.models[1]); ctx.stroke(); ctx.setLineDash([]);
  }

  // Перекрестие и подсказка: время, OHLC, объём, чистый поток под курсором.
  drawCross(g, yp, pLo, pHi) {
    if (!this.hover) return;
    const { x, y } = this.hover, ctx = this.ctx, col = this.colors;
    if (x < g.L || x > g.L + g.W || y < g.price[0] || y > g.models[1]) return;
    ctx.strokeStyle = 'rgba(255,255,255,.25)'; ctx.setLineDash([3, 3]);
    ctx.beginPath(); ctx.moveTo(x + 0.5, g.price[0]); ctx.lineTo(x + 0.5, g.models[1]); ctx.stroke();
    if (y <= g.price[1]) { ctx.beginPath(); ctx.moveTo(g.L, y + 0.5); ctx.lineTo(g.L + g.W, y + 0.5); ctx.stroke(); }
    ctx.setLineDash([]);
    if (y <= g.price[1]) {   // цена под курсором: обратное преобразование Y -> цена
      const p = pHi - (y - g.price[0]) / (g.price[1] - g.price[0]) * (pHi - pLo);
      ctx.fillStyle = col.accent; ctx.fillRect(g.L + g.W + 1, y - 8, CHART_PAD.r - 2, 16);
      ctx.fillStyle = '#1a1304'; ctx.textAlign = 'left'; ctx.fillText(fmtPx(p), g.L + g.W + 5, y + 4);
    }
    const c = this.candleAt(x, g);
    if (!c) return;
    const f = this.flow.find((q) => q.t === Math.floor(c.T / this.tfSec) * this.tfSec);
    const rows = [fmtTime(c.T, true), `O ${fmtPx(c.O)}  H ${fmtPx(c.H)}`, `L ${fmtPx(c.L)}  C ${fmtPx(c.C)}`, `Vol $${Math.round(c.V).toLocaleString('en-US')}`, f ? `Net flow ${f.net >= 0 ? '+' : '−'}$${Math.round(Math.abs(f.net)).toLocaleString('en-US')}` : 'Net flow n/a'];
    const bx = x > g.L + g.W / 2 ? g.L + 8 : g.L + g.W - 178, by = g.price[0] + 6;
    ctx.fillStyle = 'rgba(13,17,23,.92)'; ctx.fillRect(bx, by, 170, rows.length * 15 + 8);
    ctx.strokeStyle = 'rgba(255,255,255,.12)'; ctx.strokeRect(bx + 0.5, by + 0.5, 170, rows.length * 15 + 8);
    ctx.fillStyle = col.text; ctx.textAlign = 'left';
    rows.forEach((r, i) => ctx.fillText(r, bx + 8, by + 17 + i * 15));
  }

  // Свеча под координатой X (ближайшая по времени).
  candleAt(x, g) {
    const t = this.view.t0 + (x - g.L) / g.W * (this.view.t1 - this.view.t0);
    let best = null;
    this.visible().forEach((c) => { if (!best || Math.abs(c.T + this.tfSec / 2 - t) < Math.abs(best.T + this.tfSec / 2 - t)) best = c; });
    return best && Math.abs(best.T + this.tfSec / 2 - t) <= this.tfSec ? best : null;
  }

  // Координаты события относительно canvas.
  pos(e) { const r = this.cv.getBoundingClientRect(); return { x: e.clientX - r.left, y: e.clientY - r.top }; }

  // Движение мыши: либо панорамирование (зажата кнопка), либо перекрестие.
  move(e) {
    const p = this.pos(e);
    if (this.drag) {
      const dx = e.clientX - this.drag.x, g = this.layout();
      if (Math.abs(dx) > 3) this.drag.moved = true;
      const dt = -dx / g.W * (this.drag.view.t1 - this.drag.view.t0);   // сдвиг времени = пиксели / ширина * диапазон
      this.view = { t0: this.drag.view.t0 + dt, t1: this.drag.view.t1 + dt };
    }
    this.hover = p; this.draw();
  }

  // Отпускание кнопки: если сдвига не было — это клик, выбираем свечу входа.
  up(e) {
    const wasClick = this.drag && !this.drag.moved;
    this.drag = null;
    if (wasClick && this.onPick) {
      const c = this.candleAt(this.pos(e).x, this.layout());
      if (c) this.onPick(c.T, c);
    }
  }

  // Масштаб колесом: диапазон времени меняется на 15% вокруг курсора (точка под курсором остаётся на месте).
  zoom(e) {
    const g = this.layout(), p = this.pos(e), k = e.deltaY > 0 ? 1.15 : 1 / 1.15;
    const tc = this.view.t0 + (p.x - g.L) / g.W * (this.view.t1 - this.view.t0);
    const span = Math.min(Math.max((this.view.t1 - this.view.t0) * k, this.tfSec * 15), this.tfSec * 1500);
    const f = (tc - this.view.t0) / (this.view.t1 - this.view.t0);
    this.view = { t0: tc - span * f, t1: tc + span * (1 - f) };
    this.draw();
  }
}
