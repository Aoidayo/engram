#!/usr/bin/env bash
set -euo pipefail

# Relative database and media paths must resolve from the checkout, not the caller's directory.
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

if [ "$#" -gt 1 ]; then
  printf 'Usage: tools/dev.sh [setup|build|serve]\n' >&2
  exit 2
fi

case "${1-serve}" in
  setup)
    npm --prefix frontend ci
    exec npm --prefix frontend run build
    ;;
  build)
    exec npm --prefix frontend run build
    ;;
  serve)
    if [ ! -r .env.local ]; then
      printf 'Error: .env.local is missing or unreadable. See CONTRIBUTING.md.\n' >&2
      exit 1
    fi
    if [ ! -s frontend/dist/index.html ]; then
      printf 'Error: frontend/dist/index.html is missing or empty. Run tools/dev.sh setup first.\n' >&2
      exit 1
    fi

    # Keep local credentials out of shell traces even when debugging the launcher with bash -x.
    set +x +v
    set -a
    source ./.env.local
    set +a
    export ENGRAM_DEV_GZIP="${ENGRAM_DEV_GZIP:-1}"
    exec go run ./cmd/engram serve
    ;;
  *)
    printf 'Usage: tools/dev.sh [setup|build|serve]\n' >&2
    exit 2
    ;;
esac
