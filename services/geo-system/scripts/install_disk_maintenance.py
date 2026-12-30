#!/usr/bin/env python3
"""Install the weekday 11:00 disk maintenance user LaunchAgent."""

from __future__ import annotations

import os
import plistlib
import subprocess
import sys
from datetime import datetime, timedelta
from pathlib import Path

from codex_guard import context


LABEL = "com.geo-system.disk-maintenance"


def main() -> int:
    root = Path(__file__).resolve().parent.parent
    ctx = context(root)
    if ctx is None or root != ctx[2]:
        print("Install from the primary geo_system checkout after integration.", file=sys.stderr)
        return 2
    if os.geteuid() == 0:
        print("Install as the logged-in user, not root.", file=sys.stderr)
        return 2
    if datetime.now().astimezone().utcoffset() != timedelta(hours=8):
        print("The local timezone is not UTC+08:00; set Asia/Shanghai before installing the 11:00 schedule.", file=sys.stderr)
        return 2
    uid = os.getuid()
    domain = f"gui/{uid}"
    plist = Path.home() / "Library/LaunchAgents" / f"{LABEL}.plist"
    logs = Path.home() / "Library/Logs/geo-system-disk-maintenance"
    logs.mkdir(parents=True, exist_ok=True)
    plist.parent.mkdir(parents=True, exist_ok=True)
    payload = {
        "Label": LABEL,
        "ProgramArguments": [sys.executable, str(root / "scripts/disk_maintenance.py"), "--apply", "--scheduled"],
        "WorkingDirectory": str(root),
        "StartCalendarInterval": [{"Weekday": day, "Hour": 11, "Minute": 0} for day in range(1, 6)],
        "RunAtLoad": False,
        "KeepAlive": False,
        "StandardOutPath": str(logs / "launchd-output.log"),
        "StandardErrorPath": str(logs / "launchd-error.log"),
        "EnvironmentVariables": {"PATH": "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"},
    }
    rendered = plistlib.dumps(payload)
    existing = subprocess.run(["launchctl", "print", f"{domain}/{LABEL}"], capture_output=True)
    if plist.exists() and plist.read_bytes() == rendered and existing.returncode == 0:
        print(f"Already installed and loaded: {plist}")
        return 0
    if existing.returncode == 0:
        removed = subprocess.run(["launchctl", "bootout", domain, str(plist)], capture_output=True, text=True)
        if removed.returncode:
            print(removed.stderr.strip(), file=sys.stderr)
            return removed.returncode
    temporary = plist.with_suffix(".plist.tmp")
    temporary.write_bytes(rendered)
    temporary.replace(plist)
    loaded = subprocess.run(["launchctl", "bootstrap", domain, str(plist)], capture_output=True, text=True)
    if loaded.returncode:
        print(loaded.stderr.strip(), file=sys.stderr)
        return loaded.returncode
    print(f"Installed {plist}; Monday-Friday at 11:00 local time")
    return 0


if __name__ == "__main__":
    sys.exit(main())
