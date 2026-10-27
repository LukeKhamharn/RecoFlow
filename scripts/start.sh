#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if ! command -v docker >/dev/null; then
  echo 'Install Docker Desktop, open it, then run this command again.' >&2; exit 1
fi
if ! docker info >/dev/null 2>&1; then
  echo 'Open Docker Desktop and wait for the engine to start, then retry.' >&2; exit 1
fi
mkdir -p reports
docker compose up --build -d
python3 scripts/demo.py
