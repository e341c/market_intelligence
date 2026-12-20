// Форматтеры и мелкие помощники (перенесены из app.js).

// ok: настоящее число, не null/NaN (Number(null) = 0 дал бы ложный ноль).
export const ok = (v: unknown): boolean => v != null && Number.isFinite(Number(v));

// Компактный USD, например $1.2M.
export const usd = (v: unknown): string =>
  ok(v)
    ? new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD', notation: 'compact', maximumFractionDigits: 2 }).format(Number(v))
    : '—';

// Полная сумма USD со знаком и настоящим минусом: +$12.34 / −$5.00.
export const usdFull = (v: unknown): string =>
  ok(v) ? `${Number(v) < 0 ? '−' : '+'}$${Math.abs(Number(v)).toFixed(2)}` : '—';

// Число с явным знаком и d знаками после запятой.
export const signed = (v: unknown, d = 1): string =>
  ok(v) ? `${Number(v) >= 0 ? '+' : ''}${Number(v).toFixed(d)}` : '—';

// Базисные пункты со знаком: +3.2 bp.
export const bp = (v: unknown): string => (ok(v) ? `${signed(v)} bp` : '—');

// Доля -> проценты с одним знаком (0.123 -> 12.3%).
export const pct = (v: unknown): string => (ok(v) ? `${(Number(v) * 100).toFixed(1)}%` : '—');

// Класс цвета по знаку: buy (плюс), sell (минус), flat (ноль/неизвестно).
export const tone = (v: unknown): 'buy' | 'sell' | 'flat' =>
  !ok(v) || Number(v) === 0 ? 'flat' : Number(v) > 0 ? 'buy' : 'sell';

// Первая буква заглавная.
export const cap = (s: unknown): string => String(s).charAt(0).toUpperCase() + String(s).slice(1);

// Цена с точностью по величине: >=100 — 2 знака, >=1 — 3, иначе 6.
export const price = (v: unknown): string =>
  ok(v) ? Number(v).toFixed(Number(v) >= 100 ? 2 : Number(v) >= 1 ? 3 : 6) : '—';

// Unix-секунды -> «Dec 18, 15:41» (24-часовой формат).
export const hhmm = (t: number): string =>
  new Date(t * 1000).toLocaleString('en-US', { month: 'short', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false });

// Горизонт в минутах из ключа цели: "target_return_5m" -> 5.
export const horizonOf = (key: string): number => parseInt(String(key).match(/(\d+)m$/)?.[1] ?? '0', 10);

// Сопоставляет сторону/уклон с классом цвета.
export const sideTone = (s: unknown): 'buy' | 'sell' | 'flat' =>
  s === 'buy' || s === 'bullish' ? 'buy' : s === 'sell' || s === 'bearish' ? 'sell' : 'flat';

// Число с одним знаком после запятой или «—» (частый шаблон для bp-значений).
export const fix1 = (v: unknown): string => (ok(v) ? Number(v).toFixed(1) : '—');

// Значение прогноза с единицей измерения, формат зависит от вида модели.
export function fmtValue(kind: string, unit: string, v: unknown): string {
  if (!ok(v)) return '—';
  if (kind === 'direction') return `${Number(v).toFixed(0)}${unit}`;
  if (kind === 'return') return `${signed(v)} ${unit}`;
  return `${Number(v).toFixed(1)} ${unit}`;
}

// Цвет значения прогноза: return — по знаку, direction — относительно 50%, остальное нейтрально.
export function valueTone(kind: string, v: unknown): 'buy' | 'sell' | 'flat' {
  return kind === 'return' ? tone(v) : kind === 'direction' ? tone(Number(v) - 50) : 'flat';
}
