# Implementation plan: q-cast

How the [goals](goals.md) and [user stories](user-stories/README.md) get built.

## What we know about the tablet

Measured on a Quaderno A5 Gen 2 (FMVDP51), firmware 2.2.09.11030FP, over USB unless it says Wi-Fi.

| Fact | Effect on the design |
|---|---|
| A new login ends the previous one | One part of the app owns the login, and everything else goes through it |
| A screenshot takes about 293 ms to prepare and 12 ms to transfer | Casting can't get faster. Request one at a time |
| The tablet sends no change events that we know of | Find changes by listing: 255 items take 0.37 s |
| In standby it answers as usual, but the picture is all black | Recognise it and say that the tablet is asleep |
| When unplugged, requests hang instead of failing | Cancel them when the tablet disappears |
| Documents have a revision but no checksum | Compare revisions to find changed documents |
| It starts in serial mode (`04c5:1656`) and is switched to network mode (`04c5:1657`). The file transfer folders work in both | Connect on plug-in ([story 09](user-stories/09-keep-usb-file-mode.md)) |
| Changing mode looks like unplugging and plugging in again | Treat both as one plug-in, so the user gets one notification |
| It doesn't hand out network addresses | Needs a NetworkManager profile, or the link drops after a few minutes |
| It shows a pairing PIN for about 2 minutes (valid after 115 s, refused after 130 s) | Stop waiting after 2 minutes, and offer a new PIN |
| Pairing another program doesn't end earlier pairings | q-cast keeps its own pairing and leaves the `quaderno` tool's alone |
| Wi-Fi: a picture takes 319 to 346 ms, against 314 ms over USB (medians of 40, home network) | Casting works the same way over both |
| Wi-Fi: it announces itself as `_dp_fujitsu._tcp`. Reading its certificate takes about 0.1 s and needs no login | Check that it is the paired tablet before showing it |
| Wi-Fi: asleep it answers for about a minute with black pictures, then leaves the network without saying so. Requests don't prevent that (with its setting to keep Wi-Fi during sleep on "never") | Announcements alone don't show that it is there. Check from time to time |
| Wi-Fi: with auto-sleep at 3 minutes it fell asleep by itself, both idle with a check every 30 seconds and while casting | The checks don't keep it awake. Casting without touching it needs a longer auto-sleep |
| Wi-Fi: address lookups by multicast sometimes fail for 15 seconds or more while the tablet answers directly (home network) | Remember its address |
| TLS 1.2 with a self-signed 2048-bit certificate | Go's standard library connects. Accept only the certificate saved at pairing |

## Design

One Go program, running as the logged-in user. It has no root parts: the package installs
the two system files it needs.

```
 top-bar menu    notifications    local web page (cast, files, PIN)
       \               |                /
        +-------- app state ----------+
                       |
        casting     transfers     backup
                \      |      /
                one tablet session  ---  tablet (HTTPS over USB)
                       |
                plug-in detection (udev)
```

| Package | Job |
|---|---|
| `internal/usb` | Detect plug and unplug, switch the tablet to network mode, find its address |
| `internal/wifi` | Find the paired tablet on the local network |
| `internal/tablet` | Pairing, login and API calls. The only code that talks to the tablet |
| `internal/cast` | Take screenshots while someone is watching |
| `internal/files` | Upload, download and backup |
| `internal/app` | Current state, settings, and what each action does |
| `internal/desktop` | Top-bar icon, notifications, file picker |
| `internal/web` | Pages for casting, browsing files and typing the PIN |
| `internal/tabletmenu` | Entries in the tablet's document menu, and the port they ring |

`usb`, `wifi`, `tablet`, `tabletmenu`, `cast` and `files` must not depend on `desktop`. That keeps
[headless casting](user-stories/13-headless-casting.md) possible.

Keep OS-specific code (`sysfs`, netlink/udev, `termios`, Avahi, D-Bus, `xdg-open`, portals) inside
`usb`, `wifi` and `desktop`, behind OS-neutral interfaces. Keeping `tablet`, `cast`, `files`, `app`,
`web` and `cmd/q-cast` free of Linux-only types lets [macOS support](user-stories/18-use-on-macos.md)
drop in as `*_darwin.go` files after 1.0.

### Choices

- **Top-bar icon:** `fyne.io/systray`. Needs no C dependencies. Checked in M0.
- **Windows:** a top-bar menu can't show a picture, a file list or a PIN box. Those open as a
  local page in the browser, as the Python viewer does. This avoids a large UI toolkit.
- **File and folder pickers, notifications, start at login:** the desktop's own services, over D-Bus.
- **Plug-in detection:** udev events, which an ordinary user can receive. The app also looks
  once at start and after the computer wakes.

- **Finding the tablet on Wi-Fi:** Avahi, which Ubuntu's desktop has, over D-Bus. q-cast also
  tries the address at which the tablet answered last, if the computer is on a network with such addresses.
- **When to connect:** on plug-in over USB, but over Wi-Fi only while casting. Otherwise one short check
  every 30 seconds, or every 10 while the tablet is away. A tablet that appears on Wi-Fi gives no
  notification, since that happens each time it wakes.
- **USB or Wi-Fi:** USB when the cable is in. Plugging in doesn't interrupt casting over Wi-Fi, and
  unplugging carries on over Wi-Fi.

### Protecting the user

- Only the device with the certificate from pairing gets a login, or anything else. Another tablet on the
  network is contacted at most every 10 minutes, unless announcements change, and never shown.
- Pairing works over USB only: the tablet does it over plain HTTP, which a shared network shouldn't see.
- The local pages listen on this computer only, and need a random key that changes at every
  start. The Python viewer lacks this key, so other users of the same computer can open it.
- The key never appears in an address, because other users can see addresses on the browser's
  command line. The address has a code that works once, which the page trades for the key.
- The page sends the key in a header, which other websites can't do.
- Pairing keys are readable only by the user, and never written to logs. Neither are
  document names or the tablet's serial number.
- Downloads go to a temporary file first and are moved into place when complete.
- File names from the tablet are checked, so they can't point outside the chosen folder.

## Milestones

Each ends with something that works on the real tablet.

### M0. Check the risky parts (done 2026-12-14)

Small throwaway programs, since deleted: see `spikes/m0` in commit `6bcde2b`. Run on Ubuntu 25.10 with GNOME 49
on Wayland, with the tablet over USB.

- [x] Icon with a menu that changes while running, on Ubuntu's GNOME
- [x] Notification with buttons that report clicks
- [x] Desktop file picker opened from Go
- [x] Log in with the existing pairing and fetch screenshots: login 62 ms, then 250-300 ms each
- [x] Plug-in and unplug events, including the USB mode change, without special permissions
- [x] Can the tablet return to file transfer mode without replugging? It doesn't need to: the
      folders work in network mode. A software USB reset doesn't change the mode.

Plugging in to the tenth screenshot took 7.8 s, so the first comes after about 5 s. Connecting on
plug-in hides most of that wait. These checks need repeating on Ubuntu 26.10.

### M1. Cast from the top bar (done 2026-12-14)

Stories [01](user-stories/01-see-tablet-status.md),
[02](user-stories/02-plug-in-notification.md),
[04](user-stories/04-cast-screen.md),
[09](user-stories/09-keep-usb-file-mode.md)

- [x] `usb` and `tablet` (login, screenshot, battery), using the existing pairing
- [x] A fake tablet for automated tests, covering expired logins and lost connections
- [x] `cast`, with the existing viewer page
- [x] Icon, menu and notification

Tried on the tablet: casting, drawing, sleep and wake, unplugging and replugging. Measured: ready
6.6 s after plugging in, of which about 4.6 s pass before the tablet first answers; 18 MB of memory
when idle, 23 MB while casting.

Left for later:

- ~~Try copying into the Import folder while connected~~: works (2026-12-15, in M3).
- The app can't tell whether files are being copied when it changes the USB mode. It does so right
  after plug-in, before a copy is likely. Starting the app during a copy would interrupt it.

### M2. Installable: release 0.1

Stories [03](user-stories/03-pair-tablet.md), [08](user-stories/08-install-package.md)

- [x] Pairing with the PIN (2026-12-14). An existing pairing of the `quaderno` tool is used too.
      Still to try on the tablet: pairing while it is asleep, and unplugging it while it shows a PIN
- [x] Replace the message about missing USB permission, which still referred to the `quaderno` tool
- [x] Deb package with the udev rule, NetworkManager profile, icon and app entry
- [x] Tested on a clean desktop of each supported Ubuntu release (2026-12-14, virtual machines with the
      tablet passed through): USB permission after plugging in, and casting with the link up for 4 minutes
      or more. On 26.10 also pairing right after installing, with the tablet already plugged in
- [x] Automated tests on GitHub, including the package on each release (`.github/workflows/test.yml`)
- [x] Packages under Releases on GitHub (`.github/workflows/release.yml`). 0.1.0 had a notification whose
      button did nothing once installed. Fixed in 0.1.1
- [x] The first PPA upload: 0.1.1. Installed from the PPA on each release, and updated from 0.1.0 on 26.04
      (2026-12-15, in containers on amd64)

Packaging comes this early because it replaces the manual setup step, which nobody else
should have to do.

### Wi-Fi (done 2026-12-15)

Story [12](user-stories/12-use-over-wifi.md). Moved forward on 2026-12-14, once the Python viewer had cast
over a home network. Pairing, login and casting stay the same.

- [x] Find the paired tablet on the network, and check that it is the right one
- [x] Show a tablet that is available without being plugged in
- [x] Decide when to connect, so that the tablet can sleep and its battery lasts ([choices](#choices))
- [x] Measure speed over Wi-Fi: as fast as USB
- [x] Tried on the tablet: casting resumes by itself after waking, plugging in doesn't interrupt it, and
      after unplugging it carries on over Wi-Fi 2 seconds later
- [x] Try document actions on the tablet: they work ([results](#cast-from-the-tablet-done-2026-12-15))

### Cast from the tablet (done 2026-12-15)

Story [16](user-stories/16-cast-from-tablet.md). Also the groundwork for sending documents from the tablet
([story 15](user-stories/15-send-from-tablet.md)), which follows after M3.

The tablet's API can attach **actions** to a document (`PUT /documents/{id}/attribute`). Each adds an
entry to that document's menu. Tapping it makes the tablet request a web address, and it can show a
message for success and failure. The call is listed in notes on the Quaderno's API
([sarraga/quaderno](https://github.com/sarraga/quaderno/blob/main/docs/API.md)), and its fields in
Sony's [endpoint reference](https://github.com/DPT-RP1/DigitalPaperApp/blob/master/doc/endpoints.json).
Tried on 2026-12-14 with throwaway documents, over a home network:

| Question | Result |
|---|---|
| Where is the entry? | `...`, page 2, **Communication**. Four entries on one document all showed |
| What arrives? | `POST` with JSON: `entry.entry_path`, `entry.current_page` and `device.serial_number`. The address arrives unchanged, with its query. There is no document ID |
| Which addresses work? | Only plain HTTP to the computer's number, over Wi-Fi |
| Which don't? | A `.local` name, the computer's address on the USB link, and HTTPS with our own certificate |
| What does the user see? | Our own message if the computer answers. Otherwise the tablet's: "Unable to connect to the server", error 50B003 |
| Does the entry last? | Yes, through renaming, writing on the document and restarting the tablet. **A copy doesn't have it** |
| Notes? | Work like documents |

Adding or removing entries doesn't change the document's revision, so it won't look like an edit to the
backup.

Tried on 2026-12-15 with 20 throwaway documents and one test note, over the home network (and a phone
hotspot for reading only):

| Question | Result |
|---|---|
| Writing an attribute | Replaces all of it ([Sony's reference](https://github.com/DPT-RP1/DigitalPaperApp/blob/e0aae9e68325caa2dc3f42e4e013d2e39dac4b1c/doc/endpoints.json) says so too). Read, keep the others' entries, write back: both showed |
| Can q-cast see which documents have entries? | No: the list of documents has no attributes. q-cast remembers which it has done |
| Speed | Reading 48 ms, writing 62 ms per document at home; 2 or 4 at once is no faster. Reading on the hotspot: 156 ms. All 234 documents were done in under 75 s by the app |
| Changed while open? | The open document's menu shows the change without reopening it |
| New note | Shows up as a new ID in the list, and as the open document in `/viewer/status/current_viewing` |
| Answer 200 | Our message. 403 or 500: nothing at all, also not our failure message. Slow: the tablet waits with input blocked, and gives up after 30 s with 50B003 |
| Nothing listening | The tablet's own 50B003, "Unable to connect to the server" |
| Tapped right after waking | 50B002, "Unable to connect to the Wi-Fi network". Works again once Wi-Fi is back |
| The request | Comes from the tablet's own address, which answers with the paired certificate (40 to 180 ms to check). Body: the document's path and page, and the serial number |
| Tablet's own address from the API | No: `/system/status/wifi_state` doesn't give it |

Built:

- [x] Add the entries to documents, the open one first, then the most recently read. New ones and copies
      are found when the list is checked: after connecting, and every 10 minutes while the tablet is around
- [x] Remove them when turned off, now or at the next connection. The menu shows "(removing...)" meanwhile
- [x] Rewrite them when the computer's number changes (unit tests only)
- [x] Receive the requests on a port that is open only while the setting is on, on the computer's address on
      the tablet's network. Act only if the paired tablet answers at the sending address
- [x] Start casting, without a second page if one is showing; stop casting
- [x] A setting to turn it on and off: **Add "Start casting" to the tablet**, off by default

Tried with the app on the tablet: adding to all 234 documents, Start casting (page opened, casting within a
second), Start again (no second page), Stop casting, a request with the right secret from another computer
address (refused), and removing all entries again.

The same with the installed package (0.1.2~rc.2, built as in [releasing](releasing.md), started from its app
entry, menu clicked by hand): adding to 234 documents took 25 s including the login, then one browser tab for
two taps of Start casting, Stop casting, and removing all entries in 29 s.

Left, not tested on the tablet: a copy getting its entries at the next check, the computer's number changing
(other network), entries surviving a restart of q-cast midway, and a firewall.

Design rules:

- **The request is only a doorbell.** It names an action and a document, and carries nothing else that
  q-cast trusts. The document is fetched over the paired connection.
- The receiving port is separate from the local pages, is open to the network only while this feature
  is on, and can do nothing but these actions.
- Each address has a secret, so that other devices can't ring. The tablet accepts only plain HTTP, so
  someone listening on the network could copy it. The worst they could do must stay harmless: open
  the casting page on the user's own computer, or save a document again.
- Adding an entry changes a document's attributes on the tablet, so the user is asked first, and
  attributes set by someone else are left alone.

### M3. Files: release 0.2

Stories [05](user-stories/05-upload-files.md), [06](user-stories/06-download-file.md)

- [x] Browse, search and download
- [x] Upload with folder choice and name conflicts. M0 has a working example of the desktop's file
      picker: `git show 6bcde2b:spikes/m0/desktop.go`

Tried on 2026-12-15 over the home network, with throwaway programs and a folder of test files that was
deleted afterwards (234 documents, 22 folders on the tablet):

| Question | Result |
|---|---|
| Listing | `/documents2?entry_type=all` gives documents **and folders**, with names and paths, in one listing: 0.35 s. Walking the folders one by one took 1.3 s |
| Names | None of the 234 had `/`, `\`, a leading dot, control characters or more than 200 bytes. All end in `.pdf`, notes too |
| The tablet's search | Also matches title and author inside the PDF ("the": 22 against 16 by name). Filtering the list by name here is instant |
| Download | 60 MB in 4.1 s (14.6 MB/s), 1.1 MB in 0.23 s. `Range` works (206) |
| Listed size | Can be out of date: a page written on showed 682 bytes in the list and downloaded as 140 kB. Check a download against `Content-Length`, not the list |
| Handwriting | In the downloaded PDF as standard ink annotations. Poppler (Evince's renderer) draws it |
| Casting during a download | Screenshots kept their pace (14 in the 5.1 s of a 60 MB download) |
| Upload | 20 MB in 1.3 s with 8 MB pieces (16 MB/s), 1.8 s with 1 MB pieces |
| Name taken | `POST /documents` answers 400, error 40007, also when only upper and lower case differ. Nothing is replaced |
| Not a PDF | A `.txt` name is refused (40006). A text file named `.pdf` is accepted and completes with 0 pages: q-cast must check the content |
| Interrupted upload | The entry has size 0 and is **left out of every listing**, and of path lookups. It doesn't block its name. It can still be read and deleted by its ID |
| Piece at a gap | Refused with 40011 |
| Save dialog (portal) | `SaveFile` returns the chosen path and writes nothing itself |

Not tested: speed over USB; whether the save dialog asks before replacing a file; whether entries of
interrupted uploads go when their folder is deleted (two of them had no recorded ID; deleting the folder
worked); copying into the `Import` folder while connected.

Design (agreed 2026-12-15):

- **Send files...** opens the desktop's file picker, then the local page **Send**: the chosen files, the
  tablet's folders with the last one used preselected, and per file the problems found. Not a PDF
  (checked by content): refused. Name taken in that folder (without regard to case, as the tablet
  does): **Skip** or **Keep both**, which sends `name (2).pdf`. Progress shows on the page and in the
  menu, and a notification gives the result.
- **Browse files** opens the page **Files**: folders and documents from one listing, a search by name,
  and **Save...** on each document, which opens the desktop's save dialog. A notification follows,
  with **Open folder**.
- A download goes to a hidden part file next to its target, created only if it doesn't exist, and is
  moved into place when complete and checked against `Content-Length`. Names from the tablet are
  reduced to a plain file name. Without the save dialog's say-so (later, sending from the tablet), an
  existing file gets `name (2).pdf` instead.
- Before an upload sends anything, the new document's ID is written to a file. If the upload fails,
  q-cast deletes that entry, at once or at the next connection, and only if it is still empty. That is
  the only delete q-cast makes.
- Over Wi-Fi q-cast also connects while a files page is open or a transfer runs.
- A download fails when no data arrives for 30 s, not after a fixed time.
- The dialogs use the portal, behind an interface in `app`, so `files`, `app` and `web` don't depend on
  `desktop`.

Tried with the app (development build) on 2026-12-15 over the home network, while casting, with test files
in a folder made for the test:

- Browsing: 234 documents and 23 folders (the top one included) in about 1 s; searching by name found
  the same 16 as the spike; moving between folders works.
- Sending 3 PDFs (one of 20 MB) and 2 files that aren't PDFs: both refused on the page, the 3 sent in
  about 2 s while casting, then a notification.
- The same 3 again: all shown as taken. Keep both gave `a-test (2).pdf`, the other two were skipped.
- Saving over an existing file: GNOME's save dialog asked first. No part file was left.
- A note with handwriting, saved: the handwriting shows in Evince and in Firefox.

Found on the tablet: with only a files page open, turning off the tablet's Wi-Fi went unnoticed for
7 minutes. The battery was read, which checks the link, only over USB. Now every session is checked
once a minute. A files page from an earlier start of q-cast now says so, instead of doing nothing.

Over USB, with the tablet's Wi-Fi off:

- Sending 300 MB took about 15 s (21 MB/s).
- Unplugging during a download left no file and no part file.
- Unplugging during an upload: the cut-off document never showed on the tablet, and q-cast's record of
  unfinished uploads was empty again after plugging back in.
- Copying a PDF into the tablet's `Import` folder from the file manager while q-cast was connected
  worked: it showed up in the top folder.

The page asked for news every 2 s, so a transfer seemed to start late. It now asks at once after a
click, and every 0.4 s while something happens.

With the installed package (0.2.0~rc.1, built as in [releasing](releasing.md), started from its app entry):
sending and saving worked over USB and over Wi-Fi, and **Show in folder** showed the saved file
(2026-12-15, tried by the user).

### Send from the tablet (after M3)

Story [15](user-stories/15-send-from-tablet.md). Uses the [groundwork](#cast-from-the-tablet-done-2026-12-15)
from casting and the downloads from M3.

- [ ] A second menu entry, which downloads the document to the chosen folder
- [ ] A notification that opens the file or its folder

### M4. Backup: release 0.3

Story [07](user-stories/07-back-up-tablet.md)

- [ ] Backup with a record of what was copied
- [ ] Tests for moves, renames, deletions, edited files and interruptions

### M5. Release 1.0

Story [10](user-stories/10-run-in-background.md)

- [ ] Start at login, sleep and wake (single-copy lock and missing-tray warning are already implemented; verify in M5)
- [ ] Check the targets in the [goals](goals.md#success-for-10)
- [ ] User documentation

### After 1.0

[Two-way sync](user-stories/11-two-way-sync.md),
[headless casting](user-stories/13-headless-casting.md),
[other tablets](user-stories/14-other-tablets.md),
[calendar on the tablet](user-stories/17-calendar-on-tablet.md),
[macOS](user-stories/18-use-on-macos.md), snap.

#### macOS: what we know

Checked from source on 2026-12-15 (`sarraga/quaderno` at `a1dcc9f` and `fyne.io/systray` v1.12.2):

- The core packages (`tablet`, `cast`, `app`, `web`, and planned `files` and tablet doorbell actions)
  are pure Go with no Linux dependencies. `os.UserConfigDir()` and `os.UserCacheDir()` map to
  `~/Library/Application Support` and `~/Library/Caches`. (`sarraga/quaderno` still stores its CLI
  pairing in `~/.config/quaderno` on macOS, so `tablet.UserStore` will need a fallback path there.)
- **USB (`internal/usb`):** According to `sarraga/quaderno/usb.py`, macOS exposes the tablet natively
  as `/dev/cu.usbmodem*` (CDC-ACM) and `en*` (CDC-ECM with IPv6 link-local) with no udev rule or
  network profile needed. Device lookup uses the I/O Registry (`IOKit` or `ioreg -a -r -c
  IOUSBHostDevice -l`), serial mode-switching uses Darwin termios (`TIOCGETA`/`TIOCSETA`/`TIOCDRAIN`),
  and plug/unplug events can use `IOServiceAddMatchingNotification`.
- **Wi-Fi (`internal/wifi`):** According to `sarraga/quaderno/bonjour.py`, macOS Bonjour
  (`mDNSResponder` via `dns_sd.h` in `libSystem.B.dylib`) caches unsolicited announcements and resolves
  idle tablets reliably. Modern macOS (Sequoia 15+) requires `NSLocalNetworkUsageDescription` and
  `NSBonjourServices` in `Info.plist`.
- **Desktop (`internal/desktop`):** `fyne.io/systray` already supports macOS (`NSStatusBar`), **but
  requires CGo (`-framework Cocoa`) on Darwin** (Linux stays `CGO_ENABLED=0`). Menu bar icons should
  use `SetTemplateIcon` for light/dark adaptation. Browser opening uses `open`, single-instance can use
  `flock` (or `.app` LaunchServices), and interactive notifications with action buttons require
  `UNUserNotificationCenter` inside a `.app` bundle.
- **Design points to keep in mind during M3–M5 and Story 17:**
  - M3 file/folder picker: expose an OS-neutral picker interface in `desktop` (`xdg-desktop-portal` on
    Linux; `NSOpenPanel` on macOS later).
  - M5 start at login & sleep/wake: keep behind `desktop` hooks (autostart/`logind` on Linux;
    `SMAppService` or LaunchAgent + `NSWorkspace` notifications on macOS later).
  - Story 17 calendar: keep calendar fetching behind an interface (Evolution Data Server on Linux;
    EventKit on macOS later).

Not tested (requires a real Mac and tablet):

- USB mode switching, CDC-ECM link stability and plug/unplug notifications on macOS.
- Bonjour discovery, wakeups and Local Network permission prompts on macOS.
- Interactive `UNUserNotificationCenter` notification clicks from an ad-hoc signed `.app` bundle.
- Building and packaging `q-cast.app` on GitHub Actions macOS runners.

#### Calendar: what we know

Checked on 2026-12-14:

- The tablet's Schedule menu lists ordinary PDFs from the folder `Document/Schedule`. Links between pages
  are ordinary PDF links.
- Evolution Data Server answers over D-Bus, so no extra libraries are needed. Calendars are listed by
  `org.gnome.evolution.dataserver.Sources5`; events come from `...Calendar8`.
- Handwriting in a schedule is stored as PDF Ink annotations, so q-cast can tell whether there are notes.
- Those annotations can be moved to another PDF. Three small marks copied to a blank PDF were drawn in
  exactly the same place on the laptop.

Not tested:

- Reading real events, repeating events and time zones. The laptop's calendars were empty.
- Whether the tablet shows moved handwriting, and lets you erase and edit it.
- Whether a PDF made by q-cast appears in the Schedule menu.

Moving notes is left out of the first version. Besides the untested part, notes keep their position on the
page, not their event: if a meeting moves, its note ends up beside something else.

### Looked at, not planned

**Being the tablet's "Control Server".** That setting is for DCSS, Linfiny's software for organisations
with many tablets. The form asks for an address, a port and a registration code. For one user it adds
little to Wi-Fi and document actions.

Tried once on 2026-12-14, with a listener that answered `200 {}` to everything. The tablet sent, over
plain HTTP:

1. `GET /environment/info`
2. `PUT /connections/{serial number}` with `{"ip_address": "..."}`

The registration code wasn't in either. Presumably the server then contacts the tablet
(`/register/dcss1` to `4`), which wasn't tried.

**Don't repeat this with made-up answers.** The tablet asked again every second and, after about 20
rounds, restarted. It had saved the entry and began again after starting, until the listener was
stopped. Nothing was lost. Such an entry has to be deleted in the tablet's settings.

## Testing

- **Automated:** everything except the desktop parts runs against the fake tablet.
- **On the tablet:** a checklist per release. Tests that write use only files they created,
  in a folder of their own.
- **Reference:** the Python tools stay until M4, to compare results. Don't run them while the
  app is connected, since each would log the other out.

## Distribution

**A PPA holds deb packages only.** Snaps are published separately, through the Snap Store.

### Deb through a PPA (first)

- Releases: Ubuntu 24.04, 26.04 and 26.10. All three offer Go 1.26, so the project uses that version.
- Not 25.10: it is out of support, and Launchpad takes uploads only for supported releases.
- Launchpad builds have no internet access, so source uploads include the Go dependencies,
  with their licences listed.
- The package installs the udev rule and NetworkManager profile under `/usr/lib`. On a computer
  where `quaderno linux-setup` was run, remove its two files from `/etc`, as they take priority.
- NetworkManager ignores the profile unless only root can read it, without telling the user.
- GNOME removes top-bar icons while the screen is off or locked, and brings them back afterwards.
- `scripts/package.sh` makes the source package for one release. How to sign and upload it:
  [releasing](releasing.md).

To test in LXD virtual machines, use `images:ubuntu/26.10/desktop` and the like. LXD doesn't notice when
the tablet changes mode: remove and add its USB device again. The 24.04 image also needs
`linux-modules-extra` for the kernel's USB network driver, which a normal 24.04 desktop has.

### Releases on GitHub

Pushing a tag like `v0.1.0` runs the tests, builds the package for amd64 and arm64, and publishes both
with their checksums. `v0.1.0-rc.1` makes a pre-release. The newest entry in `debian/changelog` must have
the same version, or the release stops.

- One package serves all supported Ubuntu releases, since q-cast needs no system libraries.
- It doesn't update itself. That is what the PPA is for.
- arm64 is built and tested automatically, but hasn't been tried with a tablet.

### Homebrew Cask on macOS (after 1.0)

Personal-use distribution route for [macOS](user-stories/18-use-on-macos.md):

- Built on GitHub Actions macOS runners (CGo is required for Cocoa/IOKit/UserNotifications, so macOS
  binaries aren't cross-compiled from Linux).
- Packaged as an ad-hoc signed `q-cast.app` bundle (`LSUIElement=true`, Local Network / Bonjour keys
  in `Info.plist`), installed via a Homebrew Cask with `--no-quarantine` to avoid Apple Developer ID
  signing and notarization costs.

### Snap (after 1.0)

A poor fit for now:

- The tablet's serial port and USB access aren't granted automatically. Users would have to run
  a command, or the store would have to approve an exception.
- A USB permission rule may still have to be installed by hand, which is what the package is
  meant to avoid.
- The looser "classic" mode needs manual approval, and serial port access alone has been turned
  down as a reason.

## Risks

| Risk | Response |
|---|---|
| Firmware update changes the undocumented protocol | Show a clear message, and list tested versions |
| Desktop without top-bar icons, such as GNOME outside Ubuntu | Say which extension is needed; the app also opens from the app list |
| Notes lost through a bug | Nothing in 1.0 replaces or deletes documents on the tablet |
| Only one tablet to test with | Claim support only for tested models |
