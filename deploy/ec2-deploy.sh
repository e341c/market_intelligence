#!/bin/bash
set -euo pipefail

region="$1"
registry="$2"
image_tag="$3"
parameter_name="$4"
compose_b64="$5"
app_dir=/opt/market-intelligence

export AWS_DEFAULT_REGION="$region"
if ! command -v apt-get >/dev/null 2>&1; then
  echo 'This deployment script expects an Ubuntu/Debian EC2 host.' >&2
  exit 1
fi
if ! command -v docker >/dev/null 2>&1 || ! docker compose version >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y ca-certificates curl docker.io docker-compose-v2
  systemctl enable --now docker
fi
if ! command -v aws >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y awscli
fi
install -d -m 0755 "$app_dir"
aws ecr get-login-password --region "$region" \
  | docker login --username AWS --password-stdin "$registry"

api_key="$(aws ssm get-parameter --name "$parameter_name" --with-decryption --query Parameter.Value --output text)"
umask 077
printf 'COINGECKO_PRO_API_KEY=%s\nTRACKED_POOLS=1\n' "$api_key" > "$app_dir/.env"
printf 'ECR_REGISTRY=%s\nIMAGE_TAG=%s\n' "$registry" "$image_tag" > "$app_dir/.release"
printf '%s' "$compose_b64" | base64 -d > "$app_dir/compose.yaml"
unset api_key
unset compose_b64

cd "$app_dir"
docker compose --file compose.yaml --env-file .env --env-file .release config --quiet
docker compose --file compose.yaml --env-file .env --env-file .release pull
docker compose --file compose.yaml --env-file .env --env-file .release up -d --remove-orphans
curl --retry 36 --retry-delay 10 --retry-connrefused --fail --silent http://127.0.0.1/api/health >/dev/null
docker image prune --force --filter 'until=168h'
