# 09. Keep the tablet's own file transfer usable

**Release:** 1.0 | **Milestone:** M1 | **Origin:** Suggested, to be confirmed

As a user, I want the tablet's Import and Export folders to keep working in my file manager
while the app runs, so that the app doesn't take anything away.

## Done when

- [x] The app connects by itself on plug-in, so casting starts quickly.
- [ ] The folders are available again within a few seconds of plugging in.
- [x] A setting turns automatic connection off. The app then connects on first use.
- [ ] The app never switches the USB mode while files are being copied to or from the folders.

## Notes

- Checked in M0: the folders and the network link work at the same time. The folders only
  disappear for a moment while the tablet changes mode, about 2 seconds after plug-in.
- Copying into Import while q-cast was connected over USB worked (2026-12-15): the document showed up
  in the tablet's top folder.
