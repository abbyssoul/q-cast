# Project goals: q-cast

## Purpose

A user-friendly Linux desktop app for Fujitsu Quaderno tablets, and possibly similar
ones later. The maker's app exists only for Windows and macOS.

Plug in the tablet, and everything you need is in the top bar: whether it is connected,
casting, sending files, fetching files and backing up.

## Who it is for

- **Main user:** has a Quaderno and a Linux desktop, takes notes and reads PDFs on the
  tablet, and doesn't want to use a terminal.
- **Later:** someone casting from a machine without a desktop, such as a meeting-room
  computer.

## Goals

1. **Convenience first.** Everyday tasks take a click or two, with no terminal or manual. They can
   be started from whichever device is in the user's hands.
2. **Always clear what is happening.** The icon shows whether a tablet is plugged in,
   connected, casting or copying. Problems are explained with a next step.
3. **Notes are never lost.** Nothing is overwritten or deleted without the user asking.
4. **Easy to install.** One package, no system Python, no setup commands afterwards.
5. **Light.** It runs all day, so it should go unnoticed when idle.
6. **Private.** It talks only to the tablet. No account, cloud or usage tracking.

## Not goals

- **Smooth video.** The tablet needs about 0.3 s per screenshot. That is good enough.
- **Editing or viewing PDFs.** Other apps do that.
- **Modifying the tablet's software**, or installing firmware. The tablet updates itself over Wi-Fi.
- **Windows.** The maker's app covers it. (macOS is deferred until after 1.0; see [story 18](user-stories/18-use-on-macos.md).)

## Success for 1.0

| Measure | Target |
|---|---|
| Install to first cast, on a fresh supported Ubuntu | Under 5 minutes, no terminal after installing |
| Plug-in to notification | Under 3 seconds |
| Menu click to first cast image | Under 5 seconds |
| Memory when idle | Under 30 MB (the Python viewer alone uses 42 MB) |
| Documents lost or overwritten unintentionally | None |

## Decisions

| Decision | Why |
|---|---|
| Written in Go | One compiled binary: no system Python, few dependencies, simple packaging |
| Top-bar app, not a GNOME Shell extension | Extensions often break with GNOME updates |
| Named q-cast | Not tied to one brand, so other e-readers can be added |
| Licensed under GPL-3.0-or-later | Matches `sarraga/quaderno`, where Gen 2 USB protocol details were learned |
| Published as source on GitHub, and as a deb through a PPA | Snap is considered afterwards; see the [plan](implementation-plan.md#distribution) |

The work is described in the [user stories](user-stories/README.md) and the
[implementation plan](implementation-plan.md).
