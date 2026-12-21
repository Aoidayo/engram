#!/bin/sh
# Build a standalone Apple Silicon preview using the existing Go web assembly.
set -eu
cd "$(dirname "$0")/../.."
root="$PWD"
if [ "$(uname -m)" != arm64 ]; then
  echo "This preview build requires Apple Silicon." >&2
  exit 1
fi
# Linked worktrees share the primary checkout's Git directory.
out="$root"
if common=$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null); then
  out=$(dirname "$common")
fi
out="${ENGRAM_PREVIEW_OUT:-$out}"
work="$root/tmp/client-build"
mkdir -p "$work" "$out"
swift tools/client/icon.swift
npm --prefix frontend run build
CGO_ENABLED=1 go build -tags engramclient -buildmode=c-archive -trimpath \
  -ldflags '-s -w -X main.version=mac-preview' -o "$work/libengram.a" ./cmd/engram
(cd src-tauri && ENGRAM_CORE_LIB="$work" CARGO_TARGET_DIR="$work/target" cargo build --locked --release --bin engram-client)
exec "$root/tools/client/package-macos.sh" "$work/target/release/engram-client" "$out"
