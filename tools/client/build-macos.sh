#!/bin/sh
# Build the signed Apple Silicon client using the in-process Go core.
set -eu
cd "$(dirname "$0")/../.."
root="$PWD"
version="${APP_VERSION:-0.1.0}"
version="${version#v}"
build_version="${APP_BUILD_VERSION:-${GITHUB_RUN_NUMBER:-3}}"
if [ "$(uname -m)" != arm64 ]; then
  echo "This client build requires Apple Silicon." >&2
  exit 1
fi
# Linked worktrees share the primary checkout's Git directory.
out="$root"
if common=$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null); then
  out=$(dirname "$common")
fi
out="${ENGRAM_PREVIEW_OUT:-$out/engram-preview}"
work="$root/tmp/client-build"
mkdir -p "$work" "$out"
swift tools/client/icon.swift
npm --prefix frontend run build
export TAURI_CONFIG="{\"version\":\"$version\"}"
CGO_ENABLED=1 go build -tags engramclient -buildmode=c-archive -trimpath \
  -ldflags "-s -w -X main.version=$version" -o "$work/libengram.a" ./cmd/engram
(cd src-tauri && ENGRAM_CORE_LIB="$work" CARGO_TARGET_DIR="$work/target" cargo build --locked --release --bin engram-client)
if [ -n "${CODESIGN_IDENTITY:-}" ] && [ "$CODESIGN_IDENTITY" != "-" ]; then
  codesign --force --options runtime --timestamp --sign "$CODESIGN_IDENTITY" "$work/target/release/engram-client"
  codesign --verify --strict "$work/target/release/engram-client"
fi
exec "$root/tools/client/package-macos.sh" "$work/target/release/engram-client" "$out" "$version" "$build_version"
