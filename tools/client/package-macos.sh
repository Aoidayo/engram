#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
bin="$1"
out="$2"
app="$out/Engram Preview.app"
version="${3:-0.1.0}"
build_version="${4:-1}"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp "$bin" "$app/Contents/MacOS/engram-client"
chmod 755 "$app/Contents/MacOS/engram-client"
cp tools/client/Info.plist "$app/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $version" "$app/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleVersion $build_version" "$app/Contents/Info.plist"
iconset=$(mktemp -d)/Engram.iconset
mkdir "$iconset"
for n in 16 32 128 256 512; do
  sips -z "$n" "$n" src-tauri/icons/icon.png --out "$iconset/icon_${n}x${n}.png" >/dev/null
  twice=$((n*2))
  sips -z "$twice" "$twice" src-tauri/icons/icon.png --out "$iconset/icon_${n}x${n}@2x.png" >/dev/null
done
iconutil -c icns "$iconset" -o "$app/Contents/Resources/Engram.icns"
identity="${CODESIGN_IDENTITY:--}"
if [ "$identity" = - ]; then
  codesign --force --sign - "$app"
else
  codesign --force --options runtime --timestamp --sign "$identity" "$app"
fi
codesign --verify --strict "$app"
dmg_root=$(mktemp -d)
trap 'rm -rf "$dmg_root"' EXIT
cp -R "$app" "$dmg_root/"
ln -s /Applications "$dmg_root/Applications"
hdiutil create -ov -volname "Engram $version" -srcfolder "$dmg_root" -format UDZO "$out/Engram-$version-macOS-arm64.dmg"
du -sh "$app" "$out/Engram-$version-macOS-arm64.dmg"
