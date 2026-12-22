#!/bin/sh
# Build the signed iOS client. This binary must be built with Xcode's iOS SDK.
set -eu
cd "$(dirname "$0")/../.."
root=$PWD
APP_VERSION=${APP_VERSION:-0.1.0}
APP_VERSION=${APP_VERSION#v}
APP_BUILD_VERSION=${APP_BUILD_VERSION:-3}
case "${1:-simulator}" in
  simulator) sdk=iphonesimulator; triple=arm64-apple-ios15.0-simulator; target=aarch64-sim; set -- --no-sign --archive-only ;;
  device) sdk=iphoneos; triple=arm64-apple-ios15.0; target=aarch64; export APPLE_DEVELOPMENT_TEAM="${APPLE_DEVELOPMENT_TEAM:?Set an Apple development team for device signing}"; set -- ;;
  *) echo 'Usage: build-ios.sh [simulator|device]' >&2; exit 2 ;;
esac
work="$root/tmp/client-ios/$sdk"
project="$root/src-tauri/gen/apple"
mkdir -p "$work"
if [ ! -f "$project/project.yml" ]; then
  (cd src-tauri && cargo tauri ios init --ci --skip-targets-install)
fi
# The final link is performed by Xcode, not Cargo. Go's native DNS uses libresolv.
if ! grep -q 'sdk: libresolv.tbd' "$project/project.yml"; then
  sed -i '' '/sdk: Security.framework/a\
      - sdk: libresolv.tbd
' "$project/project.yml"
fi
(cd "$project" && xcodegen generate)
npm --prefix frontend run build
sysroot=$(xcrun --sdk "$sdk" --show-sdk-path)
GOOS=ios GOARCH=arm64 CGO_ENABLED=1 SDKROOT="$sysroot" \
  CC="$(xcrun --sdk "$sdk" -f clang) -target $triple -isysroot $sysroot" \
  go build -tags engramclient -buildmode=c-archive -trimpath \
  -ldflags "-s -w -X main.version=${APP_VERSION:-0.1.0}" -o "$work/libengram.a" ./cmd/engram
export TAURI_CONFIG="{\"version\":\"${APP_VERSION:-0.1.0}\",\"bundle\":{\"iOS\":{\"bundleVersion\":\"${APP_BUILD_VERSION:-1}\"}}}"
export PATH="${CARGO_HOME:-$HOME/.cargo}/bin:$PATH"
cd src-tauri
if [ "$target" = aarch64 ]; then
  cargo tauri ios build --ci --target "$target" --config "$TAURI_CONFIG" --export-method "${IOS_EXPORT_METHOD:-debugging}" "$@"
else
  cargo tauri ios build --ci --target "$target" --config "$TAURI_CONFIG" "$@"
fi
