# 02. Get a notification on plug-in

**Release:** 1.0 | **Milestone:** M1 | **Origin:** Requested

As a user with the app running, I want a notification when I plug in my tablet, so that I can start using it straight away.

## Done when

- [ ] A desktop notification appears within 3 seconds of plugging in.
- [ ] It offers **Start casting** and **Open files**, or **Pair** if the tablet isn't paired yet.
- [ ] There is one notification per plug-in, not another when the tablet changes USB mode.
- [ ] A tablet that was already plugged in when the app starts is detected too.
- [ ] Notifications can be turned off.

## Notes

- Plug-in is detected with udev. The message is a standard desktop notification, the kind
  `notify-send` and libnotify show.
