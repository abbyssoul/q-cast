# Releasing q-cast

1. Put the new version and what changed at the top of `debian/changelog`.
2. Optionally, try a package before committing (below).
3. Commit and push, and wait for the tests on GitHub.
4. Tag a pre-release, such as `v0.1.0-rc.1`. Install it from
   [Releases](https://github.com/abbyssoul/q-cast/releases), replug the tablet, click the notification's
   button, and cast, over USB and over Wi-Fi.
5. Tag the release, such as `v0.1.0`, on the same commit. Check with `git log -1` that it is the commit
   with the changelog: 0.1.1 first failed because the tag was on the commit before.
6. Upload the same commit to the PPA.
7. Once `apt` offers it, install it from the PPA in clean containers (below).

## Try a package before committing

Built with Go 1.26 as on Launchpad, from the working tree, and named like a pre-release:

```bash
mkdir -p dist/test && podman run --rm -v "$PWD":/src:ro -v "$PWD/dist/test":/out docker.io/library/ubuntu:26.04 sh -c '
  apt-get update -qq && apt-get install -qqy --no-install-recommends build-essential ca-certificates debhelper golang-1.26-go >/dev/null
  cp -r /src /b && cd /b && rm -rf .git .venv dist
  scripts/release-version.sh v0.1.2-rc.1 && dpkg-buildpackage -b -us -uc >/dev/null && cp ../q-cast_*.deb /out/'
```

## Check the PPA

In a clean container for each release (`ubuntu:24.04`, `26.04`, `26.10`):

```bash
apt-get update && apt-get install -y software-properties-common
add-apt-repository -y ppa:abbyssoul/ppa && apt-get install -y q-cast
q-cast -version
stat -c %a /usr/lib/NetworkManager/system-connections/q-cast.nmconnection   # must be 600
```

## Upload to the PPA

The PPA is [ppa:abbyssoul/ppa](https://launchpad.net/~abbyssoul/+archive/ubuntu/ppa), shared with other
projects. It gets one source package per Ubuntu release, and Launchpad compiles them itself.

Needed once: `sudo apt install devscripts dput`.

```bash
git status --short                     # must print nothing: the package holds the files as they are
rm -rf dist
scripts/package.sh 24.04
scripts/package.sh 26.04
scripts/package.sh 26.10
debsign -k KEY dist/*_source.changes   # KEY: all 40 characters; a short ID is refused
dput ppa:abbyssoul/ppa dist/*_source.changes
```

Launchpad answers by email, and lists the builds on the PPA's page. After the builds
succeed, `apt` may not offer the packages for a while: for 0.1.1 it took up to 1 hour 45 minutes.

A version can't be uploaded twice. To upload the same version again with changes
to the packaging, raise the number at its end: `scripts/package.sh 24.04 2`.
