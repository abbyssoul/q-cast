# 04. Start and stop casting

**Release:** 1.0 | **Milestone:** M1 | **Origin:** Requested

As a user, I want to start and stop casting from the top bar, so that I can draw on the tablet and show it on my computer or in a call.

## Done when

- [ ] **Start casting** opens a window or browser tab with the tablet's screen within 5 seconds.
- [ ] New pen strokes appear in under a second.
- [ ] The icon shows that casting is on. **Stop casting** ends it, and the page says it has ended.
- [ ] The picture can be rotated, shown full screen and saved as an image.
- [ ] If the cable is unplugged, the page says so, and casting resumes when it is back.
- [ ] Other users of the computer, other computers and other websites can't see the picture.

## Notes

- Measured with the Python version over USB: a new picture every 0.44 s while drawing.
- Closing the page also stops the screenshots, to save the tablet's battery.
