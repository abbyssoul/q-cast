# 15. Send a document to the computer from the tablet

**Release:** 1.0 | **Milestone:** Send from the tablet, after M3 | **Origin:** Requested

As a user who has just finished writing on the tablet, I want to tap "Send to my computer" there, so
that the document is saved on my computer without my going to it.

## Done when

- [ ] The document's menu on the tablet has **Send to my computer**.
- [ ] Tapping it saves the document, handwriting included, in a folder chosen beforehand.
- [ ] The tablet says whether it worked, including when the computer is off or out of reach.
- [ ] The computer shows a notification that opens the file or its folder.
- [ ] Sending the same document again keeps both versions, or asks. Nothing is replaced silently.
- [ ] Notes created on the tablet get the menu item too, not only documents sent by q-cast.
- [ ] The user turns this on, and turning it off removes the menu items from all documents.

## Notes

- Builds on document actions, described in the
  [implementation plan](../implementation-plan.md#cast-from-the-tablet-after-wi-fi-before-m3). Tried on the tablet, and works
  over Wi-Fi.
- The entry is under `...`, page 2, **Communication**. Where it appears can't be chosen.
- If the computer is out of reach, the tablet shows its own error message, not ours.
- The tap only says "this document". q-cast fetches it over its own paired connection.
