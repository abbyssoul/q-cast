# q-cast

A top-bar Linux app, in Go, for Fujitsu Quaderno tablets. The point is **convenience**, not speed:
0.3 s per picture is accepted as good enough, so don't optimise frame rate.

Read before planning work:

- [docs/goals.md](docs/goals.md): goals, non-goals, decisions already made
- [docs/implementation-plan.md](docs/implementation-plan.md): tablet facts, design, milestones, risks
- [docs/user-stories/](docs/user-stories/README.md): acceptance criteria, one file per story

Go, GPL-3.0-or-later, deb through a PPA first: these are settled.

## Commands

```bash
CGO_ENABLED=0 go build ./cmd/q-cast      # must build without C
go vet ./... && go test -race ./...
scripts/hwtest.py                        # drive the real app: menu, clicks, timeline (run it for help)
strace -f -e trace=connect -o FILE CMD   # what the app contacts; needs no root
.venv/bin/quaderno --help                # reference tool in Python, still needed for files
```

The installed `staticcheck` is too old for this Go version and fails with "internal error in importing".
That isn't a fault in the code.

## Rules for the code

- `usb`, `wifi`, `tablet`, `tabletmenu`, `cast`, `web` and `app` must not import `desktop`. Headless casting depends on it.
- Keep Linux-specific code (`sysfs`, netlink/udev, `termios`, Avahi, D-Bus, `xdg-open`, portals) inside `usb`, `wifi` and `desktop` behind OS-neutral interfaces, so post-1.0 macOS support only adds `*_darwin.go` files.
- The tablet accepts **one login at a time**. Everything goes through the one `tablet.Client`.
- In `app.App`, fields marked "owned by Run" are touched only through `post`.
- Errors the user can fix are `app.UserError`, with the next step in the text. Others are retried.
- Never log or show serial numbers, client IDs, keys or document names.
- Nothing may replace or delete documents on the tablet without the user asking.
- Time-dependent tests use `testing/synctest`. Don't use the outer `t.Context()` inside its bubble.
  Don't check at the exact moment a fake delay ends: which goroutine goes first isn't fixed, and CI
  found such a test failing (0.2.0-rc.1). Check halfway instead.

## Working with the real tablet

Passing tests aren't enough. The fake tablet once failed politely where the real one hangs, which hid a
30-second freeze. When the real tablet surprises us, **first make the fake behave the same way**, see the
test fail, then fix the code.

- Test notifications and the menu with the **installed package** too. GNOME treats an app with an app entry
  differently: it sends `ActivationToken` before a click, which once made the buttons do nothing.
- Quit q-cast before using `.venv/bin/quaderno` or `quadcast.py`, and the other way round. They log each
  other out, which looks like random 401 errors. Check what is running first, and leave the user's own
  programs alone.
- Write tests use only files created for the test, and remove them afterwards. Deleting or changing
  anything else needs the user's OK.
- The screen shows the user's private notes. Don't save pictures of it in the repository.
- An all-black picture means the tablet is asleep. Ask the user to press the power button.
- Unplugging, waking, drawing and typing the PIN need the user. Ask like this:
  - Say what to do **before** starting the command that waits, as one numbered list.
  - Listen for everything at once with `scripts/hwtest.py watch`, for 5 minutes or more. Separate short
    timeouts one after another ran out before the user got to them.
  - Say whether anything will be sent to or changed on the tablet.
  - Ask first for the tablet settings the test depends on, such as auto-sleep and keeping Wi-Fi on during
    sleep. For timing, ask the user not to touch the tablet: an unmentioned touch made a 25-minute
    measurement useless. To wait less, ask to shorten a setting (auto-sleep to 3 minutes), and to set it
    back afterwards.
- `hwtest.py start` while the screen is locked warns that the desktop shows no top-bar icons. That's
  expected: GNOME removes them while locked.

### Over Wi-Fi

- Only the home network has been used. The tablet and computer must both be on it: ask, since the user
  isn't always at home.
- Lookups through Avahi fail now and then, sometimes for 15 seconds or more, while the tablet answers
  directly. Repeating a check in a loop keeps Avahi's memory warm and hides that: also test a first try
  after 2 minutes or more of quiet.
- `avahi-browse -rtp _dp_fujitsu._tcp` shows the tablet. Its output has addresses, so don't paste it.

## Checking claims

Mistakes made here came from stating guesses as facts. Two ended up in the docs: that the file transfer
folders don't work alongside the network link (they do), and that GPL-3 was unavoidable (it wasn't).

- Write in the docs only what was measured or read in a source. Mark the rest "not tested".
- If a result is odd, suspect the test first: another client logged in, or a check that matched itself.
- The tablet's protocol isn't documented. Look in `sarraga/quaderno` (`docs/API.md`, tested on the same
  firmware), then `janten/dpt-rp1-py`. For how the tablet is meant to be used, read
  [Fujitsu's guide](https://www.fmworld.net/digital-paper/support/download/pdf/B6FK5131.pdf) (Japanese;
  `pdftotext -layout` works).
- Read third-party code before running it against the tablet, and pin the commit.

## Process

- One milestone at a time, in the order of the plan. Try the risky parts first with small
  throwaway programs. Record the results in the plan and don't keep the programs.
- A milestone is done when it has worked on the real tablet, its story criteria are ticked or explained,
  and the plan says what was measured and what is left.
- The user commits and pushes. Don't commit unless asked. Mention new files, since `git commit -a` skips them.
- Releases follow [docs/releasing.md](docs/releasing.md). The user tags, signs and uploads.
- Waits outside our control run in the background, and aren't polled: the PPA takes up to 2 hours to
  offer a new version, and the 26.10 mirror can take 10 minutes or more for one install.

## Shell

- The shell is zsh: `$VAR` isn't split into words, and an unmatched `*` is an error. Quote globs, and use
  functions or a script file instead of commands stored in variables.
- `pgrep -f NAME` also matches the command that runs it. Use `pgrep -x`.
- Put things that need approval (installing, changing USB mode, removing files) in their own command.
  Mixed with other work, the whole command is refused. That includes `rm` of temporary files: it happened
  twice in one session.
- Ubuntu's container images leave out manuals and docs, so `dpkg -V` reports them missing. That's
  expected. `docker.io/library/ubuntu:26.10` with podman works for install tests.

## Not checked yet

- Wi-Fi on anything but a home network, and with the tablet set to keep Wi-Fi on during sleep.
- Wi-Fi with the installed package (0.1.2 was released without it, by the user's choice).
- Pairing while the tablet is asleep, and unplugging it while it shows the PIN.
- The tablet's menu entries: a copy getting them at the 10-minute check, the computer's address changing,
  and a firewall. Turning the setting on rewrites every document's menu: ask first.
