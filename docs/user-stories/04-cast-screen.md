# 04. Start and stop casting

**Release:** 1.0 | **Milestone:** M1 | **Origin:** Requested

As a user, I want to start and stop casting from the top bar, so that I can draw on the tablet and show it on my computer or in a call.

## Done when

- [ ] **Start casting** opens a window or browser tab with the tablet's screen within 5 seconds.
- [x] New pen strokes appear in under a second.
- [x] The icon shows that casting is on. **Stop casting** ends it, and the page says it has ended.
- [x] The picture can be rotated, shown full screen and saved as an image.
- [x] If the cable is unplugged, the page says so, and casting resumes when it is back.
- [x] Other users of the computer, other computers and other websites can't see the picture.

## Notes

- Measured with the Python version over USB: a new picture every 0.44 s while drawing.
- With the tablet already connected, the page opens at once. Right after plugging in, the tablet
  needs about 6.6 s before it can send a picture.
- A sleeping tablet sends a black picture. The page then says that it is asleep.
- Closing the page also stops the screenshots, to save the tablet's battery.
- Local access isolation (`127.0.0.1` listener, one-time fragment code traded for a per-run key sent in a header, `Host` check, and CSP) is covered by automated tests in `internal/web`.
