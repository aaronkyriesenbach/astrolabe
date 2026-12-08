#!/bin/sh
set -eu
here=$(cd "$(dirname "$0")" && pwd)
compose="docker compose -f $here/compose.yml"
port=${BOOKORBIT_PORT:-13000}

$compose down -v >/dev/null 2>&1 || true
$compose up -d >/dev/null

i=0
until curl -sf "http://localhost:$port/api/v1/health" >/dev/null; do
  i=$((i + 1))
  if [ "$i" -gt 90 ]; then
    echo "BookOrbit did not become healthy" >&2
    exit 1
  fi
  sleep 2
done

$compose exec -T app sh -c \
  'mkdir -p /books/ebooks /books/audio /books/comics /books/capture-library && chmod -R 777 /books'
echo "fresh BookOrbit ready on http://localhost:$port"
