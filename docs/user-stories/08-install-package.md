# 08. Install it easily

**Release:** 1.0 | **Milestone:** M2 | **Origin:** Requested

As a Linux user, I want to install the app from a PPA, so that it works at once and stays up to date.

## Done when

- [x] Installing the package is enough: no setup script and no replugging instructions to follow.
- [x] The USB permission and network settings come with the package and are removed with it.
- [x] It needs no Python.
- [x] It works on each supported Ubuntu release listed in the plan.
- [x] Removing the package leaves the user's backups in place.

## Notes

- Replaces the `quaderno linux-setup` step that the Python tool needs.
- The [PPA](https://launchpad.net/~abbyssoul/+archive/ubuntu/ppa) has had q-cast since 0.1.1. Installing
  from it works on all three releases, and on 26.04 so did updating from 0.1.0 and removing (2026-12-15,
  in containers on amd64, without a tablet).
- Backups don't exist yet either. Removing the package touches nothing in the user's home folder.
- Tested on 2026-12-14 on 24.04, 26.04 and 26.10; see the
  [plan](../implementation-plan.md#m2-installable-release-01).
