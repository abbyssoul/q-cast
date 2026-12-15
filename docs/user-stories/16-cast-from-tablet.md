# 16. Start casting from the tablet

**Release:** 1.0 | **Milestone:** Cast from the tablet, after Wi-Fi | **Origin:** Requested

As a user with the tablet in my hands, I want to tap "Start casting" there, so that my drawing appears
on the computer without my touching it.

## Done when

- [x] The document's menu on the tablet has **Start casting** (`...`, page 2, **Communication**), and **Stop casting**.
- [x] Tapping it opens the casting page on the computer, as the top bar does.
- [x] If casting is on already, no second page opens.
- [x] The tablet says so if the computer can't be reached: its own error 50B003, or 50B002 while its Wi-Fi
  is still coming back after waking.
- [x] Only the paired tablet can start casting: q-cast checks that the paired tablet answers at the address
  the request came from.
- [x] The user turns this on, and can turn it off again: **Add "Start casting" to the tablet** in the menu.

## Notes

- Same basis as [story 15](15-send-from-tablet.md), tried on the tablet. It needs Wi-Fi, even when the
  cable is plugged in.
- The menu belongs to a document, so this works with a document open, not from the home screen.
- Stopping from the tablet is a second entry, **Stop casting**. Changing one entry with the casting state
  would mean rewriting every document each time.
- Done 2026-12-15; what was measured and what is left is in the
  [plan](../implementation-plan.md#cast-from-the-tablet-done-2026-12-15).
