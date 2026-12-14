# 03. Pair the tablet

**Release:** 1.0 | **Milestone:** M2 | **Origin:** Needed by requested stories

As a new user, I want to pair my tablet by typing the PIN it shows, so that the app can use it.

## Done when

- [x] Pairing starts from the menu or the notification, and needs no terminal.
- [x] A wrong or expired PIN gives a clear message and a way to try again.
- [x] The key is saved so that only this user can read it.
- [x] A pairing made earlier with the `quaderno` command-line tool is reused.
- [x] If the tablet no longer accepts the pairing, the app offers to pair again.

## Notes

- Stated stories depend on this one: nothing but plug-in detection works before pairing.
- Tried on the tablet on 2026-12-14, starting from the notification: wrong PIN, new PIN, pairing, casting.
- The PIN is typed on a local page in the browser. The tablet closes it after about 2 minutes, and
  the page then offers a new one.
- q-cast keeps its own pairing and never changes the tool's. The tablet accepts both, though still
  only one login at a time.
- Not tested on the real tablet: pairing while it is asleep, and unplugging it while it shows a PIN.
  The second is covered by an automated test.
