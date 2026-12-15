# Quaderno A5 (Gen 2) on Linux

**q-cast**, a top-bar app for using Quaderno tablets on Linux, is being developed in Go:
[goals](docs/goals.md), [user stories](docs/user-stories/README.md) and
[implementation plan](docs/implementation-plan.md).

## q-cast

Shows whether the tablet is plugged in or on your Wi-Fi, and casts its screen to your browser.

Needs a desktop with top-bar icons, which Ubuntu has. On Ubuntu 24.04, 26.04 and 26.10, install it from
the PPA, which also keeps it up to date:

    sudo add-apt-repository ppa:abbyssoul/ppa
    sudo apt install q-cast

Single packages are under [Releases](https://github.com/abbyssoul/q-cast/releases). Install a downloaded
one with `sudo apt install ./q-cast_*.deb`. It doesn't update itself.

To make the package yourself:

    sudo apt install debhelper golang-1.26-go
    dpkg-buildpackage -b -us -uc          # makes ../q-cast_*.deb
    sudo apt install ../q-cast_*.deb

The package includes the USB permission and network settings. If `quaderno linux-setup` was run on this
computer before, [remove its two files](#full-access-sarragaquaderno).

For development, with the package or that setup in place:

    CGO_ENABLED=0 go build ./cmd/q-cast
    ./q-cast             # -debug logs what it does

`scripts/package.sh 26.04` makes the source package for one release, for the PPA.

The first time, choose **Pair the tablet** in the menu or **Pair** in the notification, and type the
PIN that the tablet shows. A pairing made with the `quaderno` tool below is used if there is one.
q-cast keeps its own in `~/.config/q-cast/pairing.json`, readable only by you.

**Over Wi-Fi:** once paired, the tablet also works without the cable when both are on the same network.
The menu says "Tablet on Wi-Fi" while it is awake. Networks that keep devices apart, as many public ones do,
may not work. Asleep, the tablet leaves the network after about a minute, unless its Wi-Fi settings say
otherwise. Casting carries on once you wake it. Casting doesn't keep the tablet awake, so for a long
presentation set a longer auto-sleep time on it.

**Cast from the tablet:** tick **Add "Start casting" to the tablet** in the menu. q-cast then adds
**Start casting** and **Stop casting** to the menu of every document on the tablet (`...`, page 2,
**Communication**). New documents and copies get them at the next check, every 10 minutes while the tablet
is awake. Casting shows the whole screen, so the entry on any document will do. It needs Wi-Fi, even with
the cable in. Untick it to remove the entries again; that needs the tablet on Wi-Fi or plugged in. Entries other
programs added are left alone. Remove them before uninstalling q-cast, or tapping them shows the tablet's
error 50B003. The tablet sends plain HTTP to a port q-cast opens on your local network only while this is on,
and q-cast acts only if the paired tablet answers at the sending address. A firewall that blocks incoming
connections, such as `ufw` when enabled, stops it: the tablet then shows error 50B003. Right after waking,
the tablet shows 50B002 until its Wi-Fi is back; tap again a few seconds later.

Quit q-cast before using the Python tools below: the tablet accepts one login at a time.

Tests: `go test -race ./...`. To try the app on a real desktop and tablet, see `scripts/hwtest.py`.

The rest of this page covers the tools that came before it, still needed for files.

Device: FMVDP51, firmware 2.2.09.11030FP, USB ID 04c5:1656.

## Files with no extra software (MTP)

The tablet's library is never visible over MTP. Only three exchange folders are,
and each needs a step on the tablet. Don't rename or delete the folders.

**Computer to tablet**

1. Copy PDFs into `Internal shared storage/Import`.
2. With the cable still connected, press Home until it clicks, choose browse by
   folder, and open the destination folder.
3. Tap the add icon at the top right and confirm. The tablet then empties `Import`.

**Tablet to computer**

1. Tap `...` next to a document or folder, then the export command, and confirm.
2. Plug in and copy the files from `Export`.

Source: [Fujitsu's guide](https://www.fmworld.net/digital-paper/support/download/pdf/B6FK5131.pdf), pages 63-64 (Japanese).

## Firmware

Over Wi-Fi, on the tablet: Home, then software update (guide page 77). No computer needed.

## Full access: [sarraga/quaderno](https://github.com/sarraga/quaderno)

Source reviewed at commit `a1dcc9f`. Installed in `.venv`, and paired and
tested over USB on this tablet (2026-12-14): list, upload, download, delete, screenshot.

    uv venv --python 3.13 .venv
    uv pip install --python .venv/bin/python "quaderno @ git+https://github.com/sarraga/quaderno@a1dcc9f"
    .venv/bin/quaderno pair                  # PIN appears on the tablet
    .venv/bin/quaderno ls -R
    .venv/bin/quaderno put paper.pdf -d Received     # an existing folder
    .venv/bin/quaderno sync ~/Quaderno       # one way: tablet to computer

This adds a network link over USB until the cable is replugged. The MTP folders disappear for a
moment during the change, then keep working.
Use `--wifi` before the command to go over Wi-Fi. The tablet must be awake and on the same network.
Networks that keep devices apart, as many public ones do, may not work.

**One-time setup, needed for a stable USB link.** Without it NetworkManager waits for
DHCP, which the tablet doesn't offer, and drops the link after a few minutes. Run
this (it uses sudo), then replug the cable:

    .venv/bin/quaderno linux-setup | sh

It installs `/etc/udev/rules.d/60-quaderno.rules` and
`/etc/NetworkManager/system-connections/quaderno.nmconnection`; delete both to undo.

## Casting: `quadcast.py`

    .venv/bin/python quadcast.py             # or --wifi
    python3 quadcast.py --demo               # test picture, no tablet

Opens the tablet's screen in a browser tab. It polls screenshots: about 0.3 s each over USB,
and about 2 updates a second while drawing. The page is served to this computer only.

Tests: `python3 -m unittest test_quadcast`
