# Solstice frontend

Responsive dashboard wired to the Solstice Go JSON API. Frontend files live in `web/`, matching the backend's default `WEB_DIR=./web`.

## Run with the backend

Start the Go backend from the directory containing its Go source. It serves the frontend on port `8080` by default. Set `PORT` or `WEB_DIR` if needed.

Open <http://localhost:8080>.

## API integration

The browser calls `/api/health`, `/api/overview`, `/api/pools`, `/api/pools/{address}/ohlcv`, `/api/flow`, `/api/volatility`, `/api/signals`, `/api/wallets`, and `POST /api/simulate`. The simulator sends `{ "pool": "...", "side": "buy|sell", "size_sol": 0 }`. By default requests use the current site origin; the API dialog can store a different base URL in local storage.

The OHLCV chart defaults to hourly candles. Selecting a pool filters flow and wallet requests; selecting “All pools” uses the backend's aggregate index and all-pool analytics.

# Solstice backend api

Backend готов: `main.go` и `go.mod`, на Go 1.22 без внешних зависимостей. Код собирается, `go vet` чист, health, CORS-preflight и ответ 503 при незагруженных данных проверены. С реальным GeckoTerminal я его не гонял: из моей песочницы нет доступа к этому хосту. Так что первый настоящий прогон будет у вас.

**Запуск**
```sh
mkdir web && cp index.html app.js styles.css web/   # фронтенд раздаётся тем же сервером
go run .                                            # PORT=8080, TRACKED_POOLS=6, WEB_DIR=./web
INFERENCE_URL=http://localhost:8001 go run .
```
Откройте http://localhost:8080. Либо запустите фронтенд отдельно и в диалоге «Configure API» укажите `http://localhost:8080`, CORS включён.

**Источник данных** — публичный GeckoTerminal (без ключа). Каждые 90 секунд сервер в фоне обновляет снимок рынка по топ-пулам Solana, а обработчики читают его из памяти. Мок-данных нет. Сразу после старта несколько десятков секунд отвечает 503 `warming_up`, пока собирается первый снимок.

**Эндпоинты**

| Панель фронтенда | Эндпоинт |
|---|---|
| статус «API CONNECTED» | `GET /api/health` |
| 4 карточки сверху | `GET /api/overview` |
| выпадающий список «All pools» | `GET /api/pools` |
| Pool performance (OHLCV и объём) | `GET /api/pools/{address}/ohlcv?timeframe=&aggregate=&limit=` |
| Trade flow | `GET /api/flow?pool=` |
| Market volatility | `GET /api/volatility` |
| Latest model signals | `GET /api/signals` |
| Execution simulator | `POST /api/simulate` с телом `{pool, side, size_sol}` или `{..., size_usd}` |
| Wallet activity | `GET /api/wallets?pool=&limit=` |

Для «All pools» передайте `address=all`: объём суммируется по пулам, цена даётся равновзвешенным индексом со стартом 100.

**Как считаются метрики** (формулы есть в комментариях к коду)
- **Волатильность** — реализованная за час: корень из суммы квадратов лог-доходностей по минутным свечам. Для графика она разбита на 12 окон по 5 минут. Для карточки берётся медиана по пулам.
- **Сигналы** — базовая momentum-модель. Импульс за 6 часов нормируется на σ часовой доходности, вероятность роста = Φ(0.5·z). Это бейзлайн, а не торговая стратегия.
- **Model accuracy** — честный walk-forward бэктест на часовых свечах без заглядывания в будущее. Нейтральные сигналы не считаются, поле `model_samples` показывает размер выборки.
- **Симулятор** — формула x·y=k с комиссией 0.25% и допущением, что половина ликвидности лежит на каждой стороне. Для пулов с концентрированной ликвидностью (CLMM) это грубая оценка. При размере сделки больше 5% резерва в ответе будет предупреждение.

**Ограничения**
- Метрики считаются только по отслеживаемым пулам (по умолчанию топ-6 по объёму), а не по всему рынку Solana. Лимит бесплатного API около 30 запросов в минуту, сервер держится в пределах 25.
- Поток сделок и кошельки строятся по последним примерно 300 сделкам на пул, это указано в поле `note`. Кошельки здесь — адреса, инициировавшие свопы, без разметки «крупный игрок».
- Окно «Last 24 hours» зафиксировано, другие периоды не поддерживаются.
- `index.html` и `app.js` я не менял. Сейчас в них нет отрисовки данных, а README фронтенда прямо говорит, что запросы не выполняются. Могу следующим шагом дописать в `app.js` вызовы этих эндпоинтов и отрисовку карточек, графика, таблицы сигналов, симулятора и кошельков.

# Inference

```
PYTHONPATH=./src \
MODELS_CONFIG=./inference/models.json \
uvicorn inference.server:app --port 8001
```