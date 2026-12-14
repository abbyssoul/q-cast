#!/usr/bin/env python3
"""Helpers for testing q-cast on a real desktop and tablet. For developers only.

  hwtest.py start         build and start q-cast; page addresses go to a file, not a browser
  hwtest.py start new     the same as a new user: existing pairings and settings aren't seen,
                          and what q-cast saves goes to a temporary folder
  hwtest.py start browser the same as "start", but pages open in the browser
  hwtest.py start new browser
  hwtest.py menu          print the top-bar menu
  hwtest.py click LABEL   click a menu item
  hwtest.py url           print the newest page address (its code works once)
  hwtest.py watch [SEC]   print a timeline of USB mode, status and notifications
  hwtest.py log           print q-cast's log
  hwtest.py stop          quit q-cast
"""

import os
import pathlib
import re
import shutil
import subprocess
import sys
import threading
import time

ROOT = pathlib.Path(__file__).resolve().parent.parent
WORK = pathlib.Path(os.environ.get("XDG_RUNTIME_DIR", "/tmp")) / "q-cast-hwtest"
MENU = "/StatusNotifierItem/menu"


def output(*cmd):
    return subprocess.run(cmd, capture_output=True, text=True).stdout


def pid():
    found = output("pgrep", "-x", "q-cast").split()
    return found[0] if found else None


def menu_call(method, *args):
    p = pid()
    if not p:
        sys.exit("q-cast isn't running")
    return output("gdbus", "call", "--session", "--dest", f"org.kde.StatusNotifierItem-{p}-1",
                  "--object-path", MENU, "--method", f"com.canonical.dbusmenu.{method}", *args)


def items():
    """(id, label, notes) of each entry. The first entry is the status."""
    layout = menu_call("GetLayout", "0", "--", "-1", "[]")  # "--": -1 isn't an option
    out = []
    for m in re.finditer(r"\((\d+), (\{[^}]*\}), @av", layout):
        label = re.search(r"'label': <(['\"])(.*?)\1>", m[2])
        if label:
            notes = [n for mark, n in (("'visible': <false>", "hidden"), ("'enabled': <false>", "grey"),
                                       ("'toggle-state': <1>", "checked")) if mark in m[2]]
            out.append((m[1], label[2], notes))
    return out


def start(*options):
    if pid():
        sys.exit("q-cast is already running")
    WORK.mkdir(mode=0o700, exist_ok=True)
    subprocess.run(["go", "build", "-o", WORK / "q-cast", "./cmd/q-cast"], cwd=ROOT, check=True,
                   env=os.environ | {"CGO_ENABLED": "0"})
    opener = WORK / "bin" / "xdg-open"
    opener.parent.mkdir(exist_ok=True)
    opener.write_text(f'#!/bin/sh\necho "$1" > "{WORK}/url"\n')
    opener.chmod(0o755)
    (WORK / "url").unlink(missing_ok=True)
    env = dict(os.environ)
    if "browser" not in options:
        env["PATH"] = f"{opener.parent}:{env['PATH']}"
    if "new" in options:
        # Only for q-cast: a browser started by it would otherwise lose its profile.
        config = WORK / "config"
        shutil.rmtree(config, ignore_errors=True)
        config.mkdir(mode=0o700)
        real = shutil.which("xdg-open", path=env["PATH"])
        wrapper = WORK / "new" / "xdg-open"
        wrapper.parent.mkdir(exist_ok=True)
        wrapper.write_text(f'#!/bin/sh\nunset XDG_CONFIG_HOME\nexec "{real}" "$1"\n')
        wrapper.chmod(0o755)
        env |= {"XDG_CONFIG_HOME": str(config), "PATH": f"{wrapper.parent}:{env['PATH']}"}
        env.pop("QUADERNO_CONFIG", None)
    with open(WORK / "log", "w") as log:
        subprocess.Popen([WORK / "q-cast", "-debug"], stdout=log, stderr=log, start_new_session=True,
                         env=env)
    time.sleep(3)
    menu()


def menu():
    for _, label, notes in items():
        print(label, f"({', '.join(notes)})" if notes else "")


def click(label):
    ids = [i for i, text, _ in items() if text == label]
    if not ids:
        sys.exit(f"no menu item {label!r}")
    menu_call("Event", ids[0], "clicked", "<0>", "0")


def say(text):
    print(time.strftime("%H:%M:%S"), text, flush=True)


def notifications():
    p = subprocess.Popen(["dbus-monitor", "--session",
                          "interface='org.freedesktop.Notifications',member='Notify',arg0='q-cast'",
                          "interface='org.freedesktop.Notifications',member='ActionInvoked'"],
                         stdout=subprocess.PIPE, text=True)
    last = {}
    for line in p.stdout:
        for mark, text in (("member=Notify", "notification shown"), ("member=ActionInvoked", "button clicked")):
            # GNOME passes every message on internally, so each one appears twice.
            if mark in line and time.time() - last.get(mark, 0) > 0.5:
                last[mark] = time.time()
                say(text)


def watch(seconds):
    threading.Thread(target=notifications, daemon=True).start()
    end, last = time.time() + seconds, None
    while time.time() < end and pid():
        usb = re.search(r"04c5:\w+", output("lsusb", "-d", "04c5:"))
        now = (usb[0] if usb else "absent", items()[0][1])
        if now != last:
            say(f"usb {now[0]:10} status: {now[1]}")
            last = now
        time.sleep(0.2)
    subprocess.run(["pkill", "-P", str(os.getpid()), "dbus-monitor"])


def main():
    cmd, args = (sys.argv[1:2] or [""])[0], sys.argv[2:]
    if cmd == "click" and len(args) == 1:
        click(args[0])
    elif cmd == "watch" and len(args) <= 1:
        watch(float(args[0]) if args else 300)
    elif cmd in ("url", "log") and not args:
        print((WORK / cmd).read_text(), end="")
    elif cmd == "start" and set(args) <= {"new", "browser"}:
        start(*args)
    elif cmd == "menu" and not args:
        menu()
    elif cmd == "stop" and not args:
        click("Quit")
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main()
