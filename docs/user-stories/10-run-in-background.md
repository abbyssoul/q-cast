# 10. Have it ready at login

**Release:** 1.0 | **Milestone:** M5 | **Origin:** Suggested, to be confirmed

As a user, I want the app to start when I log in, so that it is there when I plug in the tablet.

## Done when

- [ ] Starting at login is a setting in the menu.
- [ ] Opening the app twice doesn't start a second copy.
- [ ] It keeps working after the computer has been asleep.
- [x] If the desktop can't show top-bar icons, the app says what is missing.

## Notes

- Missing top-bar icon warning is implemented (`WaitTray`) and has been observed on GNOME when the screen is locked.
- Single-copy detection (D-Bus name ownership in `internal/desktop/bus.go`) is implemented, but double-launch behaviour is not yet manually verified.
