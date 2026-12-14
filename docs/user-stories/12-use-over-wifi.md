# 12. Use it over Wi-Fi

**Release:** 1.0 | **Milestone:** Wi-Fi, after M2 | **Origin:** Requested

As a user, I want to cast and copy files over Wi-Fi, so that I don't need the cable.

## Done when

- [x] A paired tablet on the same network is found without typing an address.
- [x] The app shows whether it is using USB or Wi-Fi.
- [x] The app checks that it is talking to the paired tablet.

## Notes

- Casting tried with the tablet on a home network on 2026-12-15: as fast as over USB, and it carries on
  after waking the tablet, unplugging and plugging in. See the
  [plan](../implementation-plan.md#wi-fi-done-2026-12-15).
- **Copying files** comes with [uploading](05-upload-files.md) and [downloading](06-download-file.md) in M3.
- Pairing still needs the cable.
- The tablet falls asleep by itself while casting, if nobody touches it. Then casting pauses.
- On a public network the Python viewer didn't find the tablet. Not tried with q-cast.
