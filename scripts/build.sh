#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
root=$PWD
app="$root/build/Chapp.app/Contents"
mkdir -p "$app/MacOS"
python3 scripts/build_engine.py "$app/MacOS"
swift build --package-path desktop -c release -Xlinker -rpath -Xlinker '@executable_path/../Frameworks'
swift_bin=$(swift build --package-path desktop -c release --show-bin-path)
install -m 755 "$swift_bin/ChappDesktop" "$app/MacOS/ChappDesktop"
mkdir -p "$app/Frameworks" "$app/Resources"
ditto "$swift_bin/Lottie.framework" "$app/Frameworks/Lottie.framework"
codesign --force --sign - "$app/Frameworks/Lottie.framework"
install -m 644 desktop/.build/checkouts/lottie-spm/LICENSE "$app/Resources/Lottie-LICENSE.txt"
install -m 644 engine/core/internal/emoji/LICENSE.txt "$app/Resources/Unicode-LICENSE.txt"
cp desktop-info.plist "$app/Info.plist"
codesign --force --sign - "$root/build/Chapp.app"
printf 'App pronta in %s\n' "$root/build/Chapp.app"
