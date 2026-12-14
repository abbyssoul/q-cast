#!/bin/sh
# Sets the package version from a release tag, in debian/changelog. The release
# workflow runs it; there is no need to do so by hand. For example:
#
#   scripts/release-version.sh v0.1.0         version 0.1.0
#   scripts/release-version.sh v0.1.0-rc.1    version 0.1.0~rc.1, older than 0.1.0
#
# The newest entry in debian/changelog must be for the version that is released.
set -eu

tag=${1:-}
if ! printf '%s\n' "$tag" | grep -Eqx 'v[0-9]+\.[0-9]+\.[0-9]+(-[a-z]+\.[0-9]+)?'; then
	echo "\"$tag\" isn't a release tag like v0.1.0 or v0.1.0-rc.1" >&2
	exit 1
fi
cd "$(dirname "$0")/.."
tag=${tag#v}
version=$(dpkg-parsechangelog -S Version)
if [ "${tag%%-*}" != "$version" ]; then
	echo "the tag is for ${tag%%-*}, but debian/changelog is at $version" >&2
	exit 1
fi
version=$(echo "$tag" | tr - '~')
sed -i "1s/.*/q-cast ($version) stable; urgency=medium/" debian/changelog
echo "$version"
