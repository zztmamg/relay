#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p data/mvp
chmod 700 data/mvp
if [[ ! -f data/mvp/access.env ]]; then
  python3 - <<'PY'
from pathlib import Path
import secrets,os
p=Path('data/mvp/access.env')
p.write_text('export RELAY_OWNER_TOKEN='+secrets.token_urlsafe(32)+'\n')
os.chmod(p,0o600)
PY
fi
# Generated local secrets stay outside source control and process arguments.
source data/mvp/access.env
export RELAY_DB_DSN="${RELAY_DB_DSN:-postgres://relay@localhost:5432/relay_mvp?sslmode=disable}"
export RELAY_WEB_DIR="${RELAY_WEB_DIR:-web/dist}"
export RELAY_LISTEN="${RELAY_LISTEN:-127.0.0.1:7700}"
exec go run ./cmd/relay
