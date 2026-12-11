#!/bin/sh
# Build ttypal.app for macOS.
#
# The desktop shell uses Wails' purego backend on macOS, so the Cocoa/WebKit
# libraries are opened at runtime: CGO stays off and the bundle cross-compiles
# from Linux, Windows or macOS. The shell embeds the core and the launcher, so
# Contents/MacOS carries only ttypal-desktop; both tools are extracted to
# ~/Library/Application Support/ttypal/bin on first launch.
#
# Output (default build/macos):
#
#   build/macos/arm64/ttypal.app
#   build/macos/amd64/ttypal.app
#   build/macos/ttypal_<version>_darwin_<arch>.zip
#
# usage: scripts/build-macos-app.sh [--arch arm64|amd64|all] [--version V]
#                                   [--bundle-id ID] [--out DIR] [--no-zip]
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
go=${GO:-go}

usage() {
	cat <<'EOF'
usage: scripts/build-macos-app.sh [options]

  --arch arm64|amd64|all  target architecture (default: all)
  --version VERSION       bundle version (default: git describe)
  --bundle-id ID          CFBundleIdentifier (default: io.ttypal.desktop)
  --out DIR               output directory (default: build/macos)
  --no-zip                skip the release zip
  -h, --help              show this help
EOF
}

arch=all
version=
bundle_id=io.ttypal.desktop
out=$root/build/macos
zip=1

while [ $# -gt 0 ]; do
	case $1 in
	--arch)
		arch=$2
		shift 2
		;;
	--version)
		version=$2
		shift 2
		;;
	--bundle-id)
		bundle_id=$2
		shift 2
		;;
	--out)
		out=$2
		shift 2
		;;
	--no-zip)
		zip=0
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "unknown argument: $1" >&2
		usage >&2
		exit 2
		;;
	esac
done

case $arch in
arm64 | amd64 | all) ;;
*)
	echo "--arch must be arm64, amd64 or all" >&2
	exit 2
	;;
esac

if [ -z "$version" ]; then
	version=$("$root/scripts/version.sh")
fi

# CFBundleShortVersionString wants a dotted marketing version: drop the
# "-<commits>-g<hash>" suffix that git describe adds between tags.
marketing=$(printf '%s' "$version" | sed 's/-[0-9][0-9]*-g[0-9a-f]*$//; s/-dirty$//')
[ -n "$marketing" ] || marketing=$version

module=$(cd "$root" && "$go" list -m)
ldflags_core="-s -w -X $module/internal/version.Version=$version"

build_arch() {
	a=$1
	dest=$out/$a
	bundle=$dest/ttypal.app
	macos=$bundle/Contents/MacOS
	resources=$bundle/Contents/Resources
	assets=$root/desktop/assets

	rm -rf "$dest"
	mkdir -p "$macos" "$resources" "$assets"

	echo "building core darwin/$a"
	(
		cd "$root"
		CGO_ENABLED=0 GOOS=darwin GOARCH=$a \
			"$go" build -trimpath -ldflags "$ldflags_core" \
			-o "$assets/ttypal" ./cmd/ttypal
		CGO_ENABLED=0 GOOS=darwin GOARCH=$a \
			"$go" build -trimpath -ldflags "$ldflags_core" \
			-o "$assets/ttypal-launcher" ./cmd/ttypal-launcher
	)

	echo "building desktop shell darwin/$a"
	(
		cd "$root/desktop"
		CGO_ENABLED=0 GOOS=darwin GOARCH=$a \
			"$go" build -tags "purego embedcore" -trimpath -ldflags "-s -w" \
			-o "$macos/ttypal-desktop" .
	)
	rm -f "$assets/ttypal" "$assets/ttypal-launcher"

	cat >"$bundle/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleDisplayName</key>
	<string>ttypal</string>
	<key>CFBundleExecutable</key>
	<string>ttypal-desktop</string>
	<key>CFBundleIdentifier</key>
	<string>$bundle_id</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>ttypal</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>$marketing</string>
	<key>CFBundleVersion</key>
	<string>$version</string>
	<key>LSApplicationCategoryType</key>
	<string>public.app-category.developer-tools</string>
	<key>LSMinimumSystemVersion</key>
	<string>11.0</string>
	<key>NSHighResolutionCapable</key>
	<true/>
</dict>
</plist>
EOF
	printf 'APPL????' >"$bundle/Contents/PkgInfo"
	cp "$root/LICENSE" "$resources/LICENSE"

	chmod 0755 "$macos/ttypal-desktop"

	if command -v plutil >/dev/null 2>&1; then
		plutil -lint "$bundle/Contents/Info.plist" >/dev/null
	fi

	# The release is unsigned; an ad-hoc signature keeps macOS from refusing the
	# bundle outright on the machine that built it. Cross-built bundles are left
	# untouched for the release host to sign.
	if [ "$(uname -s)" = Darwin ] && command -v codesign >/dev/null 2>&1; then
		codesign --force --sign - "$bundle" >/dev/null 2>&1 ||
			echo "warning: ad-hoc codesign failed for $bundle" >&2
	fi

	if [ "$zip" = 1 ]; then
		archive=$out/ttypal_${version}_darwin_${a}.zip
		rm -f "$archive"
		if command -v ditto >/dev/null 2>&1; then
			ditto -c -k --sequesterRsrc --keepParent "$bundle" "$archive"
		elif command -v zip >/dev/null 2>&1; then
			(cd "$dest" && zip -qry "$archive" ttypal.app)
		elif command -v python3 >/dev/null 2>&1; then
			# Fallback for hosts without zip/ditto (macOS zips keep the
			# executable bits via the external attributes written here).
			python3 - "$bundle" "$archive" <<'PY'
import os
import sys
import time
import zipfile

bundle, archive = sys.argv[1], sys.argv[2]
parent = os.path.dirname(bundle)
with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as z:
    for base, dirs, files in os.walk(bundle):
        for name in dirs + files:
            path = os.path.join(base, name)
            arc = os.path.relpath(path, parent)
            if os.path.isdir(path):
                info = zipfile.ZipInfo(arc + "/")
                info.external_attr = (0o40755 << 16) | 0x10
                z.writestr(info, b"")
                continue
            st = os.stat(path)
            info = zipfile.ZipInfo(arc, time.localtime(st.st_mtime)[:6])
            info.external_attr = (st.st_mode & 0xFFFF) << 16
            info.compress_type = zipfile.ZIP_DEFLATED
            with open(path, "rb") as fh:
                z.writestr(info, fh.read())
PY
		else
			echo "warning: no ditto, zip or python3; skipping $archive" >&2
			archive=
		fi
		[ -z "$archive" ] || echo "archive: $archive"
	fi
	echo "bundle: $bundle"
}

if [ "$arch" = all ]; then
	build_arch arm64
	build_arch amd64
else
	build_arch "$arch"
fi
