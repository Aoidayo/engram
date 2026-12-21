#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
bin="$1"
out="$2"
app="$out/Engram Preview.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp "$bin" "$app/Contents/MacOS/engram-client"
chmod 755 "$app/Contents/MacOS/engram-client"
cp tools/client/Info.plist "$app/Contents/Info.plist"
iconset=$(mktemp -d)/Engram.iconset
mkdir "$iconset"
for n in 16 32 128 256 512; do
  sips -z "$n" "$n" src-tauri/icons/icon.png --out "$iconset/icon_${n}x${n}.png" >/dev/null
  twice=$((n*2))
  sips -z "$twice" "$twice" src-tauri/icons/icon.png --out "$iconset/icon_${n}x${n}@2x.png" >/dev/null
done
iconutil -c icns "$iconset" -o "$app/Contents/Resources/Engram.icns"
codesign --force --sign - "$app"
codesign --verify --strict "$app"
hdiutil create -ov -volname "Engram Preview" -srcfolder "$app" -format UDZO "$out/Engram-Preview-macOS-arm64.dmg"
du -sh "$app" "$out/Engram-Preview-macOS-arm64.dmg"
