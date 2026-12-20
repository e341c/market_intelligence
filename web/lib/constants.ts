// Константы приложения (перенесены из app.js).

// Ключ localStorage, где хранится базовый URL API (можно задать через ?api=https://host).
export const API_KEY = 'qmeridian.apiBaseUrl';
// Старый ключ localStorage — читаем для обратной совместимости со старыми версиями.
export const LEGACY_API_KEY = 'solstice.apiBaseUrl';
// Период автообновления данных, мс (совпадает с циклом обновления бэкенда).
export const REFRESH_MS = 90_000;
// Подписи уровней волатильности 1..5.
export const VOL_WORDS = ['very calm', 'calm', 'normal', 'active', 'turbulent'];

// Описание таймфрейма графика.
export interface TfConfig {
  tf: 'minute' | 'hour'; // единица свечи для запроса
  agg: number;           // сколько единиц агрегировать в одну свечу
  sec: number;           // длина свечи в секундах
  limit: number;         // сколько свечей запрашивать
}
// Таймфреймы графика: параметры запроса свечей и длина свечи в секундах.
export const TF: Record<string, TfConfig> = {
  '1m': { tf: 'minute', agg: 1, sec: 60, limit: 1000 },
  '5m': { tf: 'minute', agg: 5, sec: 300, limit: 300 },
  '15m': { tf: 'minute', agg: 15, sec: 900, limit: 300 },
  '1h': { tf: 'hour', agg: 1, sec: 3600, limit: 300 },
};
// Ключи таймфреймов в порядке отображения кнопок.
export const TF_KEYS = ['1m', '5m', '15m', '1h'] as const;

// Горизонты (минуты), для которых существуют прогнозы моделей.
export const HORIZONS = [1, 3, 5, 10, 15, 30, 60];
// Заголовки видов моделей.
export const KIND_TITLES: Record<string, string> = {
  return: 'Expected return',
  direction: 'Probability of an up move',
  volatility: 'Forecast volatility (per-minute σ)',
  mfe: 'Max favourable excursion (as trained)',
  mae: 'Max adverse excursion (as trained)',
};
// Подписи исходов симуляции позиции.
export const OUTCOMES: Record<string, string> = {
  take_profit: 'Take profit hit',
  stop_loss: 'Stopped out',
  timeout: 'Closed on timeout',
  open: 'Still open',
};

// Значения фильтров таблицы consensus по умолчанию; на бэкенде они означают «без фильтра»
// (0 = любой горизонт / без минимального score, '' = любое значение).
export const CF_DEFAULT = { horizon: 0, side: '', result: '', minScore: 0, limit: 50 };
// Тип набора фильтров consensus.
export type ConsensusFilters = typeof CF_DEFAULT;
