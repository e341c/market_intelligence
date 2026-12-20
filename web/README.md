# qMeridian — фронтенд на Next.js

Перенос vanilla-JS фронта (index.html, app.js, chart.js, styles.css, faq.html) на **Next.js 15 (App Router) + React 19 + TypeScript**.
Внешних UI-зависимостей нет: график по-прежнему рисуется на canvas без библиотек.

## Запуск

```bash
npm install
cp .env.example .env.local   # BACKEND_URL=http://localhost:8080 — адрес Go-бэкенда
npm run dev                  # http://localhost:3000
npm run build && npm start   # продакшен
```

Запросы `/api/*` проксируются на `BACKEND_URL` через `rewrites` в `next.config.mjs`, поэтому CORS не нужен.
Переопределить адрес API можно и в браузере: `?api=https://host` (сохраняется в localStorage, как раньше).

## Маршруты

| Было (hash)  | Стало        | Файл                                  |
|--------------|--------------|---------------------------------------|
| `#market`    | `/`          | `app/(dashboard)/page.tsx`            |
| `#pool`      | `/workbench` | `app/(dashboard)/workbench/page.tsx`  |
| `#models`    | `/models`    | `app/(dashboard)/models/page.tsx`     |
| `faq.html`   | `/faq`       | `app/faq/page.tsx`                    |

## Структура

- `context/DashboardContext.tsx` — общее состояние (пул, обзор, сканер, сигналы, детали) и автообновление раз в 90 с (бывшие `state`, `loadAll`, `loadDetail`, `selectPool`).
- `lib/candleChart.ts` — класс `CandleChart` (бывший chart.js) на TypeScript, с `destroy()` для корректного размонтирования.
- `lib/overlays.ts` — веер прогноза, метрики моделей, позиция (бывшие `buildFan`/`buildModelMetrics`/`buildOverlays`).
- `lib/format.ts`, `lib/api.ts`, `lib/constants.ts`, `lib/types.ts` — форматтеры, клиент API, константы, типы.
- `components/market/*`, `components/workbench/*`, `components/models/*` — экраны.
- `public/model-quality.json` — офлайн-отчёт holdout (грузится со страницы Models).

## Замечания

- `models.css` в исходном `index.html` не подключался (стили старого блока `#predict-button`), поэтому не перенесён.
- Шрифты (Manrope, DM Mono) подключены `<link>` в `app/layout.tsx`, как в оригинале.
