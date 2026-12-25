# qMeridian

qMeridian is a Solana DEX market-analytics dashboard. It combines live pool and trade-flow data with PyTorch forecasts, model consensus, and a position simulator.

## What it does

- Tracks Solana liquidity pools and displays price, volume, volatility, and buy/sell pressure.
- Runs return, direction, volatility, MFE, and MAE models over recent market features.
- Builds combined signals by forecast horizon and stores model predictions and signals in SQLite.
- Simulates entries and exits with estimated execution costs, take-profit, and stop-loss levels.
- Serves the JSON API from a Go process, with a Next.js dashboard on top of it (the legacy static dashboard can still be served from `WEB_DIR`).

## Data attribution and sources

**[Powered by CoinGecko](https://www.coingecko.com/en/api).** The running dashboard displays this linked attribution in the persistent application header; it is set in a legible 11 px font. The footer and FAQ also identify the specific data sources. qMeridian uses:

- **Pool discovery and market snapshots:** GeckoTerminal's Solana Onchain API, including pool name/address, price, liquidity, volume, transaction counts, and price changes.
- **OHLCV:** GeckoTerminal pool OHLCV endpoints, requested as minute and hourly candles in USD.
- **Timestamped trades:** CoinGecko Pro Onchain API's time-range trade endpoint, with cursor pagination. Set `COINGECKO_PRO_API_KEY` to enable this source.
- **Derived values:** qMeridian computes indicators, features, forecasts, consensus scores, and simulations from those inputs. Those are qMeridian outputs, not data supplied or endorsed by CoinGecko.

See the [CoinGecko API terms](https://www.coingecko.com/en/api_terms) and [API documentation](https://docs.coingecko.com/reference/introduction) for source terms and endpoint details.

## Architecture

```mermaid
flowchart LR
  GT["GeckoTerminal API<br/>Pools + OHLCV"] --> GO[Go collector and JSON API]
  CG["CoinGecko Pro Onchain API<br/>Timestamped trades"] --> GO
  GO --> DB[("SQLite<br/>Model and consensus history")]
  GO --> PY[Python FastAPI inference]
  PY --> FE["src.features.pipeline<br/>Training-aligned features"]
  FE --> W["PyTorch checkpoints<br/>inference/models.json"]
  PY --> GO
  GO --> UI["Next.js dashboard<br/>(proxies /api/* to Go)"]
```

The Go process refreshes the market snapshot every 90 seconds. A separate trade poll runs every 20 seconds, requests the interval since the last successful timestamp with a one-minute overlap, and deduplicates results. At startup it requests a one-hour trade warmup. The in-memory trade history retains 24 hours; hourly and up to 1,000 recent minute candles are kept for inference and charting. The UI consumes the Go JSON API. When `INFERENCE_URL` is configured, Go sends completed minute candles and trade-flow coverage to the Python service; the service loads the checkpoints described in `inference/models.json` and returns predictions. Signal snapshots and settled consensus outcomes are stored in SQLite at `data/signals.db` by default.

## Data and ML pipeline

### Collection and feature engineering

The live collector discovers the top pools by 24-hour volume from GeckoTerminal, fetches their market data and OHLCV, and fetches trades by pool and time range from CoinGecko Pro. Missing trade history is kept distinct from a verified zero-trade interval so incomplete flow data does not silently become a zero signal.

Training and inference share `src.features.pipeline.build_features(ohlcv, trades)`. It aligns timestamps to UTC minute buckets, sorts and deduplicates candles, computes price/volume/time/volatility features, aligns trades to the candle grid, fills verified quiet minutes, and computes flow features. `inference/features.py` adapts live API payloads to that same builder and returns features in the exact order requested by each model in `inference/models.json`.

Feature families include:

- Log returns over 1, 5, 15, 30, and 60 minutes.
- Rolling return volatility, NATR, high/low range, and Parkinson volatility.
- Rolling/log-scaled volume features and volume change.
- Trade-flow imbalance (`tfi`) for the current minute and rolling 5–60 minute windows.
- UTC hour and weekday cyclic encodings, plus a weekend flag.

Each model uses only the feature subset listed in its model configuration. Targets are stored separately and never supplied as model inputs.

### Targets, training, and checkpoints

The training workflow is documented in the notebooks and currently runs as notebook steps rather than a single training CLI:

1. `notebooks/01_data_exploration.ipynb` inspects raw OHLCV/trade coverage and fills candle gaps.
2. `notebooks/02_features_creation.ipynb` builds features through `src.features.pipeline.build_features` and writes `data/features/features.parquet`.
3. `notebooks/03_target_engineering.ipynb` calls `src.labels.targets.add_targets` to create future return, direction, volatility, MFE, and MAE targets; it writes `data/features/training_dataset.parquet`.
4. `notebooks/04_dataset_preparation.ipynb` validates and prepares the model dataset.
5. `notebooks/05_models_training.ipynb` trains the configured return, direction, future-volatility, MFE, and MAE PyTorch models, evaluates them on chronological splits, and saves state dictionaries. `inference/models.json` records the checkpoint path, model class, ordered inputs, and targets used by inference.

The training notebook uses a chronological 70% train / 15% validation / 15% test split and a 60-row purge gap around split boundaries. The inference service does not fit or apply a scaler; it passes configured features directly to the saved model. Raw datasets are not committed to this repository (`data/` is git-ignored), and training is not required to run the app because the configured checkpoints are provided under `artifacts/checkpoints/`. To reproduce training, first obtain the required historical data and generated parquet files, configure the pool/date constants in the data notebooks, then execute the notebooks in order in a Python environment with Jupyter, PyTorch, pandas, NumPy, PyArrow, and the CoinGecko SDK available.

### Evaluation

`inference/evaluate_quality.py` loads the checkpoints configured for deployment and recomputes per-target metrics from `data/features/training_dataset.parquet`. Regression metrics are MAE/RMSE versus a train-mean baseline; direction metrics are accuracy/precision/recall/F1 versus a train-majority baseline. Results are written to `web/model-quality.json`. See [Model quality report](#model-quality-report) for the command and evaluation caveat.

## Model quality report

The **Models** page shows an offline, per-model and per-horizon holdout report alongside the separate live-accuracy tracker. It reports MAE/RMSE against a train-mean baseline for regression targets, and accuracy/precision/recall/F1 against a train-majority baseline for direction targets. The report includes the test period and observation counts.

To regenerate `web/model-quality.json` for the deployed checkpoint files, make sure `data/features/training_dataset.parquet` is available and run from the repository root:

```sh
./.venv/bin/python -m pip install -r requirements-evaluation.txt
PYTHONPATH=. .venv/bin/python inference/evaluate_quality.py
```

The Next.js frontend reads the report from `public/model-quality.json`, so copy the regenerated file there after running the evaluator.

The evaluator mirrors the training notebook's chronological 70/15/15 split and 60-row purge gap. Model features are passed directly; the deployed models do not use a fitted scaler. The report also records an important limitation: the training notebook contains test metrics from configuration/threshold comparisons, so this is a retrospective holdout report, not a fully untouched confirmation. For a strict final claim, freeze the model and evaluate once on a later, previously unseen period.

## Run locally

### Requirements

- Go version `1.25` or newer, as declared in `go.mod`.
- Python `3.10`.
- Node.js and npm (for the Next.js frontend).
- A CoinGecko Pro API key for timestamp-ranged trades and complete trade-flow features. Without it, the API still starts, but trade history and some live model signals are unavailable.
- The model weights under `artifacts/checkpoints/` (included in this repository).

### 1. Configure the API key

```sh
cp .env.example .env
```

Edit `.env` and set `COINGECKO_PRO_API_KEY`. Keep `.env` private; it is git-ignored.

### 2. Install inference dependencies

Create a virtual environment and install the CPU-only PyTorch wheel plus the pinned service dependencies:

```sh
go mod download

python3.10 -m venv .venv
source .venv/bin/activate
python -m pip install --upgrade pip
python -m pip install --no-cache-dir --index-url https://pypi.org/simple \
  --extra-index-url https://download.pytorch.org/whl/cpu 'torch==2.5.1+cpu'
python -m pip install --no-cache-dir -r requirements-inference.txt
```

### 3. Start inference and the backend

In terminal 1, from the repository root:

```sh
source .venv/bin/activate
PYTHONPATH=. MODELS_CONFIG=./inference/models.json \
  uvicorn inference.server:app --host 127.0.0.1 --port 8001
```

In terminal 2, from the repository root:

```sh
INFERENCE_URL=http://127.0.0.1:8001 PORT=8080 WEB_DIR=./web go run .
```

Check <http://localhost:8080/api/health> for backend status and <http://localhost:8001/health> for the loaded models. The backend writes signal history to `data/signals.db` by default. With `WEB_DIR=./web`, the Go process also serves the legacy static dashboard at <http://localhost:8080>.

### 4. Start the frontend

In terminal 3, from the frontend directory:

```sh
npm install
cp .env.example .env.local   # BACKEND_URL=http://localhost:8080 — address of the Go backend
npm run dev                  # http://localhost:3000
npm run build && npm start   # production
```

Open <http://localhost:3000>.

## Frontend (Next.js)

The dashboard frontend is a port of the original vanilla-JS UI (`index.html`, `app.js`, `chart.js`, `styles.css`, `faq.html`) to Next.js 15 (App Router) + React 19 + TypeScript. There are no external UI dependencies: the chart is still drawn on a canvas without any libraries.

### API proxy

Requests to `/api/*` are proxied to `BACKEND_URL` through `rewrites` in `next.config.mjs`, so CORS is not needed. The API address can also be overridden in the browser with `?api=https://host` (it is persisted in `localStorage`, as before).

### Routes

| Before (hash) | Now | File |
| --- | --- | --- |
| `#market` | `/` | `app/(dashboard)/page.tsx` |
| `#pool` | `/workbench` | `app/(dashboard)/workbench/page.tsx` |
| `#models` | `/models` | `app/(dashboard)/models/page.tsx` |
| `faq.html` | `/faq` | `app/faq/page.tsx` |

### Structure

- `context/DashboardContext.tsx` — shared state (pool, overview, scanner, signals, details) and auto-refresh every 90 s (formerly `state`, `loadAll`, `loadDetail`, `selectPool`).
- `lib/candleChart.ts` — the `CandleChart` class (formerly `chart.js`) in TypeScript, with `destroy()` for proper unmounting.
- `lib/overlays.ts` — forecast fan, model metrics, and position overlays (formerly `buildFan` / `buildModelMetrics` / `buildOverlays`).
- `lib/format.ts`, `lib/api.ts`, `lib/constants.ts`, `lib/types.ts` — formatters, API client, constants, and types.
- `components/market/*`, `components/workbench/*`, `components/models/*` — screens.
- `public/model-quality.json` — offline holdout report (loaded by the Models page).

### Notes

- `models.css` was not included in the original `index.html` (it held styles for the old `#predict-button` block), so it was not ported.
- Fonts (Manrope, DM Mono) are loaded via `<link>` in `app/layout.tsx`, as in the original.

## Configuration

### Backend

| Variable | Default | Purpose |
| --- | --- | --- |
| `COINGECKO_PRO_API_KEY` | Read from `.env` if not exported | CoinGecko Pro trade history |
| `INFERENCE_URL` | Disabled | Inference service URL, such as `http://127.0.0.1:8001` |
| `PORT` | `8080` | Go HTTP server port |
| `WEB_DIR` | `.` | Directory containing the legacy static frontend files |
| `TRACKED_POOLS` | `1` | Number of top pools to track (1–20) |
| `SIGNALS_DB` | `data/signals.db` | SQLite database path |
| `MODELS_CONFIG` | `inference/models.json` | Model configuration file |

### Frontend

| Variable | Default | Purpose |
| --- | --- | --- |
| `BACKEND_URL` | `http://localhost:8080` | Go backend address used by the `/api/*` rewrites (set in `.env.local`) |

## API

The frontend uses the same-origin API (proxied to the Go backend by Next.js). Main endpoints:

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/api/health` | Backend health |
| `GET` | `/api/overview` | Market summary |
| `GET` | `/api/pools` | Tracked pools |
| `GET` | `/api/pools/{address}/ohlcv` | OHLCV candles |
| `GET` | `/api/flow?pool={address}` | Trade-flow summary |
| `GET` | `/api/flowseries?pool={address}` | Trade-flow time series |
| `GET` | `/api/volatility` | Volatility summary |
| `GET` | `/api/signals` | Latest model forecasts and combined signals |
| `GET` | `/api/signals/history` | Stored model and consensus signal history |
| `GET` | `/api/signals/consensus` | Consensus history, settled outcomes, and per-horizon hit rate |
| `GET` | `/api/wallets?pool={address}` | Wallet activity |
| `POST` | `/api/simulate` | Swap cost estimate |
| `POST` | `/api/simulate/position` | Historical position simulation |
| `POST` | `/api/predict` | Request fresh model predictions |
| `POST` | `/api/decision` | Request a combined model decision |

Pool-specific endpoints accept the pool address returned by `/api/pools`. The UI's simulator submits `{ "pool": "…", "side": "buy|sell", "size_sol": 0 }` or a USD notional.

## CI/CD to the existing EC2 instance

The workflow in `.github/workflows/deploy.yml` builds the Go/frontend and CPU inference images, publishes them to ECR, then deploys through Systems Manager. It does not create an EC2 instance. Pull requests run build and configuration checks; pushes to `main` deploy.

### AWS prerequisites

1. The EC2 instance must be Ubuntu/Debian amd64, have a public route, and be online in Systems Manager. Attach `AmazonSSMManagedInstanceCore` to the instance's IAM role so SSM Agent uses the instance role. The CloudFormation stack adds ECR pull and `/solstice/*` Parameter Store access to that role.
2. Create the CloudFormation stack from `deploy/ec2-stack.yaml`, supplying the existing instance ID and the IAM role attached to it. The stack creates ECR repositories and permissions; it does not create or replace the instance or change its security group.
3. Store the CoinGecko key as a SecureString at `/solstice/COINGECKO_PRO_API_KEY` (or set the GitHub variable `COINGECKO_SSM_PARAMETER` to another path under `/solstice/`).
4. Create a GitHub Actions IAM user without console access. Attach a customer-managed policy based on `deploy/github-actions-access-key-policy.json`. It is scoped to this repository's ECR repositories and the existing EC2 instance. Adjust its ARNs if those resources differ. Create an access key for the user.
5. In GitHub, create a `production` environment restricted to the `main` branch. Add these environment secrets:
   - `AWS_ACCESS_KEY_ID`
   - `AWS_SECRET_ACCESS_KEY`

   Add these environment variables:
   - `AWS_REGION` — AWS region hosting the EC2 instance and stack.
   - `EC2_INSTANCE_ID` — existing EC2 instance ID.
   - `DOMAIN_NAME` — public DNS name for the dashboard, for example `app.example.com`.
   - `COINGECKO_SSM_PARAMETER` — optional; defaults to `/solstice/COINGECKO_PRO_API_KEY`.

### DNS and HTTPS

Create an `A` record at the DNS provider pointing `DOMAIN_NAME` to the EC2 public IPv4 address. Allow inbound TCP ports 80 and 443 in the instance security group. On deployment, Caddy reverse-proxies to the private backend, obtains and renews the public TLS certificate, and redirects HTTP to HTTPS. No load balancer is required. The DNS provider can be free; domain registration and the existing EC2 instance may still incur charges.

Push or merge to `main` to deploy. The app URL is `https://<DOMAIN_NAME>`. SQLite and Caddy certificate data persist in Docker volumes across deployments. Back up the database volume before replacing the EC2 instance.

### Existing resource names

The deployed AWS resources and SSM parameter retain legacy `solstice` names to preserve the existing CloudFormation stack, EC2 permissions, and data volume. The product and dashboard branding is qMeridian.

## Repository layout

```text
frontend/               Next.js 15 dashboard (App Router, React 19, TypeScript)
web/                    Legacy static dashboard, in-app FAQ, and holdout report
main.go                 Go API, GeckoTerminal collector, and CoinGecko trade client
inference/              FastAPI inference service, feature adapter, and quality evaluator
src/features/           Shared feature engineering pipeline used in training and inference
src/labels/             Future return, direction, volatility, MFE, and MAE targets
src/models/             PyTorch model definitions
notebooks/              Exploration, feature, target, dataset, and training workflow
artifacts/checkpoints/       PyTorch checkpoint weights
signals_db.go           SQLite storage for predictions, consensus, and settled outcomes
compose.yaml            EC2 services and Caddy reverse proxy
deploy/                 CloudFormation and deployment scripts
.github/workflows/      CI/CD workflow
```