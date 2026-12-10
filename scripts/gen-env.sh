#!/usr/bin/env bash
# Generates a local .env from .env.example with random secrets. Refuses to overwrite.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ -e .env ]]; then
  echo ".env already exists; not overwriting" >&2
  exit 1
fi
rand() { head -c "$1" /dev/urandom | base64 | tr -d '\n'; }
jwt=$(rand 48)
key=$(rand 32)
demo=$(head -c 30 /dev/urandom | base64 | tr -dc 'a-zA-Z0-9' | head -c 20)
dbpw=${DB_PASSWORD:-droidfleet-dev}
sed -e "s|^JWT_SECRET=.*|JWT_SECRET=${jwt}|" \
    -e "s|^SECRETS_KEY=.*|SECRETS_KEY=${key}|" \
    -e "s|^DEMO_PASSWORD=.*|DEMO_PASSWORD=${demo}|" \
    -e "s|CHANGE_ME@|${dbpw}@|" \
    -e "s|^POSTGRES_PASSWORD=.*|POSTGRES_PASSWORD=$(rand 24 | tr -dc 'a-zA-Z0-9')|" \
    -e "s|^DF_APP_PASSWORD=.*|DF_APP_PASSWORD=$(rand 24 | tr -dc 'a-zA-Z0-9')|" \
    -e "s|^GRAFANA_ADMIN_PASSWORD=.*|GRAFANA_ADMIN_PASSWORD=$(rand 24 | tr -dc 'a-zA-Z0-9')|" \
    .env.example > .env
chmod 600 .env
echo "wrote .env (demo password: ${demo})"
