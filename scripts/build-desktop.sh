#!/bin/sh
# Build the desktop shell with the core and launcher embedded, packaged the way
# the invite portal publishes them.
#
#   scripts/build-desktop.sh [--version V] [--out DIR] [--targets os/arch,...]
#
# The shell uses Wails' purego backend, so the toolkits are opened at runtime
# and everything cross-compiles with CGO disabled. The core and the terminal
# launcher are built for the same target, dropped into desktop/assets and
# embedded with the `embedcore` build tag: one download, two tools.
#
# Output (default build/desktop):
#
#   ttypal-desktop_<version>_linux_amd64.tar.gz    ttypal-desktop
#   ttypal-desktop_<version>_linux_arm64.tar.gz
#   ttypal-desktop_<version>_darwin_amd64.tar.gz   ttypal.app/
#   ttypal-desktop_<version>_darwin_arm64.tar.gz
#   ttypal-desktop_<version>_windows_amd64.zip     ttypal-desktop.exe
#   ttypal-desktop_<version>_windows_arm64.zip
#
# scripts/publish-portal.sh uploads these archives and registers them.
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
go=${GO:-go}

usage() {
	cat <<'EOF'
usage: scripts/build-desktop.sh [options]

  --version VERSION       bundle version (default: git describe)
  --out DIR               output directory (default: build/desktop)
  --targets LIST          comma-separated os/arch (default: all six)
  -h, --help              show this help
EOF
}

version=
out=$root/build/desktop
targets=linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64,windows/arm64

while [ $# -gt 0 ]; do
	case $1 in
	--version)
		version=$2
		shift 2
		;;
	--out)
		out=$2
		shift 2
		;;
	--targets)
		targets=$2
		shift 2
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

if [ -z "$version" ]; then
	version=$("$root/scripts/version.sh")
fi

module=$(cd "$root" && "$go" list -m)
core_ldflags="-s -w -X $module/internal/version.Version=$version"
assets=$root/desktop/assets

rm -rf "$out"
mkdir -p "$out" "$assets"
work=$(mktemp -d)
trap 'rm -rf "$work"; rm -f "$assets/ttypal" "$assets/ttypal-launcher"' EXIT

build_core() {
	os=$1
	arch=$2
	echo "== core $os/$arch"
	(
		cd "$root"
		CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
			"$go" build -trimpath -ldflags "$core_ldflags" \
			-o "$assets/ttypal" ./cmd/ttypal
		CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
			"$go" build -trimpath -ldflags "$core_ldflags" \
			-o "$assets/ttypal-launcher" ./cmd/ttypal-launcher
	)
}

for target in $(printf '%s' "$targets" | tr ',' ' '); do
	os=${target%%/*}
	arch=${target##*/}
	name="ttypal-desktop_${version}_${os}_${arch}"

	echo "== desktop $os/$arch"
	case $os in
	darwin)
		# The shell only gets a dock entry and keyboard focus from an .app.
		# build-macos-app.sh embeds the core itself, so there is nothing to
		# pre-build here.
		"$root/scripts/build-macos-app.sh" \
			--arch "$arch" --version "$version" --no-zip \
			--bundle-id io.ttypal.desktop --out "$work/$os-$arch"
		tar -czf "$out/$name.tar.gz" -C "$work/$os-$arch/$arch" ttypal.app
		;;
	linux)
		pkg=$work/$os-$arch
		mkdir -p "$pkg"
		build_core "$os" "$arch"
		(cd "$root/desktop" && CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
			"$go" build -tags "purego,gtk3,embedcore" -trimpath -ldflags "-s -w" \
			-o "$pkg/ttypal-desktop" .)
		tar -czf "$out/$name.tar.gz" -C "$pkg" ttypal-desktop
		;;
	windows)
		pkg=$work/$os-$arch
		mkdir -p "$pkg"
		build_core "$os" "$arch"
		(cd "$root/desktop" && CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
			"$go" build -tags embedcore -trimpath -ldflags "-s -w -H windowsgui" \
			-o "$pkg/ttypal-desktop.exe" .)
		if command -v zip >/dev/null 2>&1; then
			(cd "$pkg" && zip -qry "$out/$name.zip" ttypal-desktop.exe)
		else
			(cd "$pkg" && python3 -m zipfile -c "$out/$name.zip" ttypal-desktop.exe)
		fi
		;;
	*)
		echo "unsupported target: $target" >&2
		exit 2
		;;
	esac
	rm -f "$assets/ttypal" "$assets/ttypal-launcher"
done

echo
echo "desktop archives in $out"
