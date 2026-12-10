#!/bin/sh
set -eu

package_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
developer_dir=$(xcode-select -p)
set -- --disable-xctest --package-path "$package_dir" "$@"

# Standalone Command Line Tools ship Swift Testing outside SwiftPM's default framework path.
frameworks="$developer_dir/Library/Developer/Frameworks"
if [ -d "$frameworks/Testing.framework" ]; then
    set -- "$@" \
        -Xswiftc "-F$frameworks" \
        -Xlinker -rpath -Xlinker "$frameworks" \
        -Xlinker -rpath -Xlinker "$developer_dir/Library/Developer/usr/lib"
fi

exec swift test "$@"
