#!/bin/sh
# Print the ttypal version.
#
# The first two components are manual: a base tag `vMAJOR.MINOR` marks the
# commit where that minor starts. The third component is the number of commits
# between that tag and HEAD, so the tagged commit is `MAJOR.MINOR.0` and every
# merge after it bumps the patch.
#
# Three-component tags (`v0.10.3`) are release markers created by CI and are
# ignored here; only two-component base tags set the version.
#
#   git tag v0.10            # start 0.10
#   scripts/version.sh       # 0.10.0
#   ... commits ...
#   scripts/version.sh       # 0.10.<commits>
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

base=$(git tag --merged HEAD --list 'v*' | grep -E '^v[0-9]+\.[0-9]+$' | sort -V | tail -n 1)
if [ -z "$base" ]; then
	echo "version: no base tag found; create one first, e.g. git tag v0.10" >&2
	exit 1
fi

commits=$(git rev-list --count "$base"..HEAD)
printf '%s.%s\n' "${base#v}" "$commits"
