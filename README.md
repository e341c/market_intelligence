# qMeridian

qMeridian is a Solana DEX market-analytics dashboard. It combines live pool and trade-flow data with PyTorch forecasts, model consensus, and a position simulator.

## What it does

- Tracks Solana liquidity pools and displays price, volume, volatility, and buy/sell pressure.
- Runs return, direction, volatility, MFE, and MAE models over recent market features.
- Builds combined signals by forecast horizon and stores model predictions and signals in SQLite.
- Simulates entries and exits with estimated execution costs, take-profit, and stop-loss levels.
- Serves the web dashboard and JSON API from one Go process.

## Model quality report

The **Models** page shows an offline, per-model and per-horizon holdout report alongside the separate live-accuracy tracker. It reports MAE/RMSE against a train-mean baseline for regression targets, and accuracy/precision/recall/F1 against a train-majority baseline for direction targets. The report includes the test period and observation counts.

To regenerate `web/model-quality.json` for the deployed checkpoint files, make sure `data/features/training_dataset.parquet` is available and run from the repository root:

```sh
./.venv/bin/python -m pip install -r requirements-evaluation.txt
PYTHONPATH=. .venv/bin/python inference/evaluate_quality.py
```

The evaluator mirrors the training notebook's chronological 70/15/15 split and 60-row purge gap. Model features are passed directly; the deployed models do not use a fitted scaler. The report also records an important limitation: the training notebook contains test metrics from configuration/threshold comparisons, so this is a retrospective holdout report, not a fully untouched confirmation. For a strict final claim, freeze the model and evaluate once on a later, previously unseen period.

## Run locally

### Requirements

- Go version `1.25` or newer, as declared in `go.mod`.
- Python `3.10`.
- A CoinGecko Pro API key for timestamp-ranged trades and complete trade-flow features. Without it, the API still starts, but trade history and some live model signals are unavailable.
- The model weights under `artifacts/models/` (included in this repository).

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

### 3. Start inference and the dashboard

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

Open <http://localhost:8080>. Check <http://localhost:8080/api/health> for backend status and <http://localhost:8001/health> for the loaded models. The backend writes signal history to `data/signals.db` by default.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `COINGECKO_PRO_API_KEY` | Read from `.env` if not exported | CoinGecko Pro trade history |
| `INFERENCE_URL` | Disabled | Inference service URL, such as `http://127.0.0.1:8001` |
| `PORT` | `8080` | Go HTTP server port |
| `WEB_DIR` | `.` | Directory containing the frontend files |
| `TRACKED_POOLS` | `1` | Number of top pools to track (1–20) |
| `SIGNALS_DB` | `data/signals.db` | SQLite database path |
| `MODELS_CONFIG` | `inference/models.json` | Model configuration file |

## API

The frontend uses the same-origin API. Main endpoints:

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
| `GET` | `/api/signals/history` | Stored signal history |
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
web/                    Static dashboard and in-app FAQ guide
main.go                 Go API and market-data collector
inference/              PyTorch inference service and model configuration
src/features/           Training-aligned inference feature builders
artifacts/models/        Model weights
compose.yaml             EC2 services and Caddy reverse proxy
deploy/                  CloudFormation and deployment scripts
.github/workflows/       CI/CD workflow
```
