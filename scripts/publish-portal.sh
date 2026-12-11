#!/bin/sh
# Upload ttypal release archives to the invite portal.
#
# The portal keeps the archives in its `downloads` bucket and one row per
# product/os/arch in the `releases` table; the download page and the install
# scripts read the newest row per target. This script writes the same contract
# as the portal's manual publish-release.sh, so a new version shows up without
# changing or redeploying the portal.
#
# The download page presents the desktop bundle, but the CLI archives must keep
# flowing: the portal's one-line installer (install.sh / install.ps1) reads the
# `cli` rows from the same releases table. Only the page decides what to show.
#
#   PORTAL_API_BASE=https://ttypal.infra.cvte.cn \
#   PORTAL_API_KEY=ik_... \
#     scripts/publish-portal.sh --version 0.10.0
#
# Options:
#   --version VERSION        release version without the leading v (required)
#   --base URL               portal data plane (default $PORTAL_API_BASE)
#   --key KEY                project API key (default $PORTAL_API_KEY)
#   --cli-dist DIR           goreleaser output (default dist)
#   --desktop-dist DIR       build-desktop.sh output (default build/desktop)
#   --product cli|desktop|all  which products to publish (default all)
#   --targets os/arch,...    targets to publish (default all six)
#   --require-all            fail when an expected archive is missing
#   --dry-run                print what would be uploaded
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)

usage() {
	cat <<'EOF'
usage: scripts/publish-portal.sh --version VERSION [options]

  --version VERSION        release version without the leading v
  --base URL               portal data plane (default $PORTAL_API_BASE)
  --key KEY                project API key (default $PORTAL_API_KEY)
  --cli-dist DIR           goreleaser output (default dist)
  --desktop-dist DIR       build-desktop.sh output (default build/desktop)
  --product cli|desktop|all  which products to publish (default all)
  --targets os/arch,...    targets to publish (default all six)
  --require-all            fail when an expected archive is missing
  --dry-run                print what would be uploaded
  -h, --help               show this help
EOF
}

version=
base=${PORTAL_API_BASE:-}
key=${PORTAL_API_KEY:-}
cli_dist=$root/dist
desktop_dist=$root/build/desktop
product=all
targets=
require_all=0
dry_run=0

while [ $# -gt 0 ]; do
	case $1 in
	--version)
		version=$2
		shift 2
		;;
	--base)
		base=$2
		shift 2
		;;
	--key)
		key=$2
		shift 2
		;;
	--cli-dist)
		cli_dist=$2
		shift 2
		;;
	--desktop-dist)
		desktop_dist=$2
		shift 2
		;;
	--product)
		product=$2
		shift 2
		;;
	--targets)
		targets=$2
		shift 2
		;;
	--require-all)
		require_all=1
		shift
		;;
	--dry-run)
		dry_run=1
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

case $product in
cli | desktop | all) ;;
*)
	echo "--product must be cli, desktop or all" >&2
	exit 2
	;;
esac

if [ -z "$version" ]; then
	echo "--version is required" >&2
	exit 2
fi
version=${version#v}
base=${base%/}

if [ "$dry_run" -eq 0 ]; then
	[ -n "$base" ] || {
		echo "PORTAL_API_BASE is not set" >&2
		exit 2
	}
	[ -n "$key" ] || {
		echo "PORTAL_API_KEY is not set" >&2
		exit 2
	}
fi

all_targets="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"
if [ -z "$targets" ]; then
	targets=$all_targets
else
	targets=$(printf '%s' "$targets" | tr ',' ' ')
fi

sha256_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	else
		shasum -a 256 "$1" | awk '{print $1}'
	fi
}

encode_object() { # encode every path segment, keep the slashes
	python3 - "$1" <<'PY'
import sys
import urllib.parse

print("/".join(urllib.parse.quote(part, safe="") for part in sys.argv[1].split("/")))
PY
}

publish_one() { # publish_one <product> <os> <arch> <file> <object>
	p_product=$1
	p_os=$2
	p_arch=$3
	p_file=$4
	p_object=$5
	size=$(wc -c <"$p_file" | tr -d ' ')
	sha=$(sha256_file "$p_file")
	encoded=$(encode_object "$p_object")

	if [ "$dry_run" -eq 1 ]; then
		echo "   would upload $p_object ($((size / 1024)) KiB)"
		return
	fi

	echo "   upload $p_object ($((size / 1024)) KiB)"
	# Storage renames a PUT over an existing key to "... (1)", so drop the old
	# object first. DELETE answers 404 on the first publish.
	curl -s -o /dev/null -X DELETE \
		-H "Authorization: Bearer $key" \
		"$base/api/storage/buckets/downloads/objects/$encoded" || true
	attempt=1
	while :; do
		if curl -fsS -X PUT \
			-H "Authorization: Bearer $key" \
			-F "file=@$p_file" \
			"$base/api/storage/buckets/downloads/objects/$encoded" >/dev/null; then
			break
		fi
		if [ "$attempt" -ge 5 ]; then
			echo "upload of $p_object failed after $attempt attempts" >&2
			exit 1
		fi
		attempt=$((attempt + 1))
		sleep 2
		curl -s -o /dev/null -X DELETE \
			-H "Authorization: Bearer $key" \
			"$base/api/storage/buckets/downloads/objects/$encoded" || true
	done

	payload=$(python3 - "$p_product" "$version" "$p_os" "$p_arch" "$p_object" "$sha" "$size" <<'PY'
import json
import sys

product, version, os_name, arch, object_key, sha, size = sys.argv[1:8]
print(json.dumps({
    "product": product,
    "version": version,
    "os": os_name,
    "arch": arch,
    "object_key": object_key,
    "sha256": sha,
    "size_bytes": int(size),
}))
PY
)
	curl -fsS -X POST \
		-H "Authorization: Bearer $key" \
		-H "Content-Type: application/json" \
		-H "Prefer: resolution=merge-duplicates" \
		--data-binary "$payload" \
		"$base/api/database/records/releases?on_conflict=product,version,os,arch" >/dev/null
}

published=0
missing=0

for target in $targets; do
	os=${target%%/*}
	arch=${target##*/}
	ext=.tar.gz
	[ "$os" = windows ] && ext=.zip

	if [ "$product" = all ] || [ "$product" = cli ]; then
		file=$cli_dist/ttypal_${version}_${os}_${arch}$ext
		if [ -f "$file" ]; then
			echo "== cli $os/$arch"
			publish_one cli "$os" "$arch" "$file" "v$version/$(basename "$file")"
			published=$((published + 1))
		elif [ "$require_all" -eq 1 ]; then
			echo "missing cli archive: $file" >&2
			exit 1
		else
			echo "== cli $os/$arch: missing $file, skipped" >&2
			missing=$((missing + 1))
		fi
	fi

	if [ "$product" = all ] || [ "$product" = desktop ]; then
		file=$desktop_dist/ttypal-desktop_${version}_${os}_${arch}$ext
		if [ -f "$file" ]; then
			echo "== desktop $os/$arch"
			publish_one desktop "$os" "$arch" "$file" "v$version/$(basename "$file")"
			published=$((published + 1))
		elif [ "$require_all" -eq 1 ]; then
			echo "missing desktop archive: $file" >&2
			exit 1
		else
			echo "== desktop $os/$arch: missing $file, skipped" >&2
			missing=$((missing + 1))
		fi
	fi
done

echo
if [ "$dry_run" -eq 1 ]; then
	echo "dry run: $published archive(s) for $version, nothing uploaded"
else
	echo "published $published archive(s) for $version"
	[ "$missing" -eq 0 ] || echo "$missing archive(s) were missing and skipped" >&2
	echo "check the site: $base/download"
fi
