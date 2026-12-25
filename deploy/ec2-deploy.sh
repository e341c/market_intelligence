#!/bin/bash
set -euo pipefail

region="$1"
registry="$2"
image_tag="$3"
api_key_parameter_name="$4"
domain_name="$5"
caddyfile_b64="$6"
compose_b64="$7"
pool_parameter_name="$8"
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

api_key="$(aws ssm get-parameter --name "$api_key_parameter_name" --with-decryption --query Parameter.Value --output text)"
pool_addresses="$(aws ssm get-parameter --name "$pool_parameter_name" --query Parameter.Value --output text)"
# fail with a clear message instead of starting a backend that exits on missing POOL_ADDRESSES
[ -n "$pool_addresses" ] || { echo "SSM parameter $pool_parameter_name is empty" >&2; exit 1; }
umask 077
printf 'COINGECKO_PRO_API_KEY=%s\nPOOL_ADDRESSES=%s\n' "$api_key" "$pool_addresses" > "$app_dir/.env"
printf 'ECR_REGISTRY=%s\nIMAGE_TAG=%s\nDOMAIN_NAME=%s\n' "$registry" "$image_tag" "$domain_name" > "$app_dir/.release"
printf '%s' "$caddyfile_b64" | base64 -d > "$app_dir/Caddyfile"
printf '%s' "$compose_b64" | base64 -d > "$app_dir/compose.yaml"
unset api_key
unset caddyfile_b64
unset compose_b64

cd "$app_dir"
docker compose --file compose.yaml --env-file .env --env-file .release config --quiet
docker compose --file compose.yaml --env-file .env --env-file .release pull
docker compose --file compose.yaml --env-file .env --env-file .release up -d --remove-orphans
# apply Caddyfile edits: `up -d` does not restart Caddy when only the file content changes
docker compose --file compose.yaml --env-file .env --env-file .release \
  exec -T caddy caddy reload --config /etc/caddy/Caddyfile
# /api/health goes through Caddy -> frontend -> backend, so it checks the whole chain
if ! curl --retry 36 --retry-delay 10 --retry-connrefused --retry-all-errors \
  --fail --silent --show-error --resolve "${domain_name}:443:127.0.0.1" \
  "https://${domain_name}/api/health" >/dev/null; then
  # on failure print the last log lines of all three web services
  docker compose --file compose.yaml --env-file .env --env-file .release \
    logs --no-color --tail=80 caddy frontend backend >&2
  exit 1
fi
docker image prune --force --filter 'until=168h'
