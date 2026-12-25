// Типы данных. Ответы Go-бэкенда большие и местами меняются, поэтому описаны свободно (Dict),
// а строго типизированы только структуры, которыми оперирует график.

// Произвольный объект JSON из API.
export type Dict = Record<string, any>;

// Свеча OHLCV: T — время начала (unix, сек), O/H/L/C — цены, V — объём в USD.
export interface Candle { T: number; O: number; H: number; L: number; C: number; V: number }

// Минутный бар потока ордеров: t — время (unix, сек), buy/sell — объём покупок и продаж в USD.
export interface FlowBar { t: number; buy: number; sell: number }
// Ответ /api/flowseries: бары потока и момент, с которого история сделок полная.
export interface FlowData { bars: FlowBar[]; covered_from?: number }

// Одна точка веера прогноза: горизонт h (мин), средний прогноз bp, цена mid и границы ±σ·√h.
export interface FanPoint { h: number; bp: number; mid: number; lo: number; hi: number }
// Веер прогноза на графике.
export interface Fan { t0: number; p0: number; points: FanPoint[] }

// Метрика одной модели для нижней панели графика: точки (горизонт → значение).
export interface ModelMetric {
  model: string; kind: string; unit: string; asOf: number;
  points: { h: number; value: number }[];
}

// Позиция симулятора на графике (уровни TP/SL, вход, выход и путь цены).
export interface PositionOverlay {
  entryT: number; entryPx: number; dir: number; tp: number; sl: number;
  exitLabel?: string; exitT?: number | null; exitPx?: number | null;
  path?: { t: number; price: number }[];
}

// Все оверлеи графика.
export interface ChartOverlays {
  fan?: Fan | null;
  modelMetrics?: ModelMetric[];
  pickT?: number | null;
  position?: PositionOverlay;
}
