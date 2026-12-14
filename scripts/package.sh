#!/bin/sh
# Makes the source package for one Ubuntu release, in dist/. For example:
#
#   scripts/package.sh 26.04
#
# It holds what git tracks, as it is in the working folder, plus the Go
# dependencies, because the builders at Launchpad have no internet access. It
# isn't signed. Build it with "dpkg-buildpackage -b" in the unpacked folder.
set -eu

release=${1:-}
case $release in
24.04) name=noble ;;
26.04) name=resolute ;;
26.10) name=stonking ;;
*)
	echo "usage: $0 24.04|26.04|26.10" >&2
	exit 1
	;;
esac
upload=${2:-1} # raise this to upload the same version again

cd "$(dirname "$0")/.."
version=$(dpkg-parsechangelog -S Version)
full=$version~ubuntu$release.$upload
mkdir -p dist
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
tree=$work/q-cast-$version
mkdir "$tree"
git ls-files -z -- . ':!spikes' ':!quadcast.py' ':!test_quadcast.py' |
	xargs -0 cp --parents -t "$tree"
(
	cd "$tree"
	go mod vendor
	sed -i "1s/.*/q-cast ($full) $name; urgency=medium/" debian/changelog
	dpkg-buildpackage -S -us -uc -d
) >"$work/log" 2>&1 || {
	cat "$work/log" >&2
	exit 1
}
mv "$work"/q-cast_* dist/
echo "dist/q-cast_$full.dsc"
