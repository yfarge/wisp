#!/usr/bin/env bash
# Builds Wisp, the app wisp sends macOS notifications through (Wisp as
# the icon, a click jumps to the agent's pane), and installs it in
# ~/Applications, or in the folder given. Needs the Xcode command line tools.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
dest=${1:-$HOME/Applications}
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT

app="$build/Wisp.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" "$build/AppIcon.iconset"
swiftc -O "$here/tools/render.swift" -o "$build/render"

# The icon, at every size macOS asks for.
for s in 16 32 128 256 512; do
	"$build/render" "$here/art/wisp.svg" "$build/AppIcon.iconset/icon_${s}x${s}.png" "$s"
	"$build/render" "$here/art/wisp.svg" "$build/AppIcon.iconset/icon_${s}x${s}@2x.png" $((s * 2))
done
iconutil -c icns "$build/AppIcon.iconset" -o "$app/Contents/Resources/AppIcon.icns"
# Wisp's faces, shown in each notification.
for mood in needs-you "done" failed; do
	"$build/render" "$here/art/wisp-$mood.svg" "$app/Contents/Resources/wisp-$mood.png" 256
done

cp "$here/Info.plist" "$app/Contents/Info.plist"
swiftc -O "$here/main.swift" -o "$app/Contents/MacOS/wisp-notifier"
codesign --force --sign - "$app"

mkdir -p "$dest"
rm -rf "$dest/Wisp.app" "$dest/ws Notifier.app" # and the app from before the rename
cp -R "$app" "$dest/"
# Tell Launch Services about it, so macOS finds it when a notification is clicked.
/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$dest/Wisp.app" || true
echo "installed $dest/Wisp.app"
