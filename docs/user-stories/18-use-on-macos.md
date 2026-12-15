# 18. Use it on macOS

**Release:** Later | **Milestone:** After 1.0 | **Origin:** Requested

As a user who also works on a Mac, I want to run q-cast from the macOS menu bar, so that I have the
same casting, file transfer, backup and tablet-action workflow there without switching to the maker's app.

## Done when

- [ ] Installs via Homebrew Cask (`--no-quarantine`, ad-hoc signed `.app` bundle, no Apple Developer
      account needed).
- [ ] Shows the tablet's status in the macOS menu bar with a template icon that adapts to light and
      dark mode, and no Dock icon (`LSUIElement`).
- [ ] Finds and switches the tablet over USB, and finds the paired tablet over Wi-Fi via Bonjour.
- [ ] Casting, pairing, file upload/download, backup and tablet-triggered actions work the same as on
      Linux.
- [ ] Plug-in notifications (with working click actions), browser opening, file/folder picker,
      start at login and sleep/wake handling work natively on macOS.
- [ ] Tested on a real Mac with the tablet over both USB and Wi-Fi.

## Notes

- Intended for personal use first, so Homebrew Cask with `--no-quarantine` avoids the cost and
  overhead of Apple Developer ID signing and notarization.
- Reuses an existing `sarraga/quaderno` pairing from `~/.config/quaderno` if present (macOS stores
  q-cast's own config in `~/Library/Application Support/q-cast`).
- Unlike Linux, macOS needs no udev rule or NetworkManager profile for USB networking, and Finder has
  no native MTP view (so [story 09](09-keep-usb-file-mode.md) does not apply in the same way).
- What was checked from source code and what remains untested is in the
  [plan](../implementation-plan.md#macos-what-we-know).
