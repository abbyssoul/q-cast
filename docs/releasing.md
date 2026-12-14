# Releasing q-cast

1. Put the new version and what changed at the top of `debian/changelog`.
2. Commit and push, and wait for the tests on GitHub.
3. Tag a pre-release, such as `v0.1.0-rc.1`. Install it from
   [Releases](https://github.com/abbyssoul/q-cast/releases), replug the tablet, click the notification's
   button, and cast.
4. Tag the release, such as `v0.1.0`, on the same commit.
5. Upload the same commit to the PPA.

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
debsign -k KEY dist/*_source.changes   # KEY: all 40 characters, from gpg --list-secret-keys
dput ppa:abbyssoul/ppa dist/*_source.changes
```

Launchpad answers by email, and lists the builds on the PPA's page. After the builds
succeed, `apt` may not offer the packages for a while: for 0.1.1 it took up to 1 hour 45 minutes.

A version can't be uploaded twice. To upload the same version again with changes
to the packaging, raise the number at its end: `scripts/package.sh 24.04 2`.
