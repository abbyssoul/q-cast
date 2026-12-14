# 17. See my calendar on the tablet

**Release:** Later | **Milestone:** After 1.0 | **Origin:** Requested

As a tablet owner, I want my computer's calendar as a schedule on the tablet, so I can look at my week
without another screen.

## Done when

- [ ] I choose which calendars to include, from those the desktop already knows. q-cast asks for no
      calendar login of its own.
- [ ] "Send my schedule" makes a PDF for a week, and it opens from the tablet's Schedule menu.
- [ ] Repeating events, all-day events and events from other time zones are on the right day and time.
- [ ] The page says when it was made, since it doesn't update itself.
- [ ] If that week's schedule is already on the tablet without handwriting, it is replaced only after I
      agree.
- [ ] If it has handwriting, I'm warned and choose:
  - **Overwrite**: "WARNING: your notes will be lost."
  - **Keep both**: the updated schedule gets a new name and starts without notes.
- [ ] Closing the question changes nothing on the tablet.
- [ ] Calendar contents and event names are never logged.

## Notes

- **First version: mostly for looking at.** It is a snapshot, sent when asked. Use it for real, then
  decide from feedback whether it needs automatic updates, other layouts or kept notes.
- It goes one way. Writing on the schedule doesn't change the calendar.
- Source: the desktop calendar service (Evolution Data Server). It covers accounts added under
  Settings → Online Accounts, such as Google, if their calendar is switched on there.
- Connecting to Google or Outlook directly: maybe in the future, if there is demand for it.
- What was tested is in the [plan](../implementation-plan.md#calendar-what-we-know).
