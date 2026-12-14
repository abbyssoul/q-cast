# 01. See whether the tablet is connected

**Release:** 1.0 | **Milestone:** M1 | **Origin:** Requested

As a user, I want the top bar to show whether my tablet is plugged in, so that I know what I can do with it.

## Done when

- [x] The icon looks different for: no tablet, plugged in, connected, busy (casting or copying), and problem.
- [x] The states differ by shape, not only by colour.
- [x] The menu's first line says the same in words, with battery level once connected.
- [x] Actions that can't be used in the current state are greyed out.
- [x] Unplugging is shown within 3 seconds, including in the middle of casting or copying.

## Notes

- Battery level can only be read once the app has logged in to the tablet, not from the cable alone.
