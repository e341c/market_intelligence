# Solstice frontend

Responsive dashboard wired to the Solstice Go JSON API. Frontend files live in `web/`, matching the backend's default `WEB_DIR=./web`.

## Run with the backend

Start the Go backend from the directory containing its Go source. It serves the frontend on port `8080` by default. Set `PORT` or `WEB_DIR` if needed.

Open <http://localhost:8080>.

## API integration

The browser calls `/api/health`, `/api/overview`, `/api/pools`, `/api/pools/{address}/ohlcv`, `/api/flow`, `/api/volatility`, `/api/signals`, `/api/wallets`, and `POST /api/simulate`. The simulator sends `{ "pool": "...", "side": "buy|sell", "size_sol": 0 }`. By default requests use the current site origin; the API dialog can store a different base URL in local storage.

The OHLCV chart defaults to hourly candles. Selecting a pool filters flow and wallet requests; selecting “All pools” uses the backend's aggregate index and all-pool analytics.

# Backend and inference local run

The Go API serves the frontend from `web/` on port `8080`. Python/PyTorch inference runs as a separate service on port `8001`; set `INFERENCE_URL` to connect them. Go requires the version in `go.mod` and stores signal history in SQLite under `data/` by default.

Run from the repository root in two terminals:

```sh
PYTHONPATH=. MODELS_CONFIG=./inference/models.json \
  uvicorn inference.server:app --host 127.0.0.1 --port 8001
```

```sh
INFERENCE_URL=http://127.0.0.1:8001 PORT=8080 WEB_DIR=./web go run .
```

Open <http://localhost:8080>. Set `COINGECKO_PRO_API_KEY` in the environment or a local `.env` file to enable the time-ranged trade history used by inference. The key must not be committed.

The Go service refreshes market data on a schedule and exposes `GET /api/health`, `GET /api/signals`, `GET /api/signals/history`, model decision endpoints, and the position simulator. The inference service returns each configured target for the return, direction, volatility, MFE, and MAE models.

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

The dashboard displays the model target values and combines direction/return evidence with volatility and MFE/MAE risk context. The simulator uses saved model signals for historical entries when available. Execution cost estimates use current pool depth and are approximate for concentrated-liquidity pools.

# Inference

```
PYTHONPATH=./src \
MODELS_CONFIG=./inference/models.json \
uvicorn inference.server:app --port 8001
```

# AWS EC2 CI/CD

The GitHub Actions workflow at `.github/workflows/deploy.yml` builds and deploys the whole app to an **existing Ubuntu 24.04 x86_64 EC2 instance**:

- `Dockerfile.backend` packages the Go API and `web/` frontend.
- `Dockerfile.inference` packages the CPU PyTorch service and all configured model weights.
- `compose.yaml` runs both services, keeps inference private to the Docker network, exposes the app on HTTP port 80, and persists SQLite in a named volume.
- Pushes to `main` publish immutable commit-SHA images to ECR and update EC2 through AWS Systems Manager. Pull requests run the Go build and Python syntax check only.

## One-time AWS setup

1. Create a SecureString Parameter Store value for the CoinGecko key:

   ```sh
   aws ssm put-parameter --region YOUR_REGION \
     --name /solstice/COINGECKO_PRO_API_KEY --type SecureString \
     --value "$COINGECKO_PRO_API_KEY" --overwrite
   ```

   The EC2 instance role can read parameters under `/solstice/`; the deploy script retrieves this key on the instance and writes it to a mode-600 environment file. SecureString decryption is performed by Parameter Store using the account's default `aws/ssm` key.
2. Confirm the existing instance is running Ubuntu 24.04 amd64, is registered as an online Systems Manager managed instance, and its security group allows inbound TCP port 80 from the clients that should reach the dashboard. Attach `AmazonSSMManagedInstanceCore` to the IAM role currently attached to that EC2. The stack adds ECR pull and Parameter Store access to that existing role; it does not replace the instance role.
3. Create a CloudFormation stack from `deploy/ec2-stack.yaml`. It does **not** create or replace an EC2 instance. Supply `ExistingInstanceId` and the role name currently attached to that instance. `ExistingAppUrl` is optional. Leave `GitHubRepository` as `e341c/market_intelligence` unless using a different repo. The template creates ECR repositories and adds runtime permissions to the existing EC2 role. It does not change the instance security group or open SSH. The stack also contains a GitHub OIDC role, which the access-key workflow below does not use.
4. In IAM, create a customer-managed policy using `deploy/github-actions-access-key-policy.json`, then create an IAM user for GitHub Actions without console access and attach only this policy. The policy is scoped to this account's two ECR repositories and the existing EC2 instance. For a different account, region, instance ID, or repository names, update the ARNs in the policy before creating it. Create one access key for this user and copy both values immediately; AWS will not show the secret key again.
5. In GitHub, create a `production` environment restricted to deployments from `main`, then set:

   **Environment secrets**

   - `AWS_ACCESS_KEY_ID` — access key ID from the IAM user
   - `AWS_SECRET_ACCESS_KEY` — secret access key from the IAM user

   **Environment variables**

   - `AWS_REGION` — stack region
   - `EC2_INSTANCE_ID` — stack output `AppInstanceId`
   - `COINGECKO_SSM_PARAMETER` — `/solstice/COINGECKO_PRO_API_KEY` (optional; this is the default)

6. Set `AWS_REGION` to the same region as the EC2 and stack, and `EC2_INSTANCE_ID` to the existing instance ID. Push or merge to `main`. The workflow publishes both images, sends a deployment command through Systems Manager, waits for the app health endpoint, and leaves the SQLite Docker volume in place across container updates. Open the existing instance URL on port 80. Rotate the IAM access key periodically; if exposed, deactivate it immediately and replace the GitHub secrets.

The app endpoint is HTTP. Put a TLS-terminating load balancer or reverse proxy in front of it before using a custom production domain. SQLite is stored in a named Docker volume on the existing instance's disk; back up that volume before replacing the instance.
