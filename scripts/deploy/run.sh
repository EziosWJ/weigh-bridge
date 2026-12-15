#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
unset APP_ENV
exec python3 -B scripts/deploy/client.py "$@"
