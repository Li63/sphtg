#!/usr/bin/env bash
set -Eeuo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

python3 - "$ROOT" <<'PY'
from pathlib import Path
import sys

root = Path(sys.argv[1])
msix = (root / "desktop-login/scripts/package-msix.ps1").read_text(encoding="utf-8")
exe = (root / "desktop-login/scripts/package-exe.ps1").read_text(encoding="utf-8")
build = (root / "pybrowser/build-desktop-windows.ps1").read_text(encoding="utf-8")
verify = (root / "pybrowser/verify-desktop-sidecar.ps1").read_text(encoding="utf-8")


def require(text: str, needle: str, message: str) -> None:
    if needle not in text:
        raise SystemExit(f"FAIL: {message}")


for command, failure in (
    ("npm ci", "frontend dependency installation failed"),
    ("npm run build", "frontend build failed"),
    ("wails build -platform windows/amd64 -clean", "Wails build failed"),
    ("build-desktop-windows.ps1", "desktop sidecar build failed"),
):
    require(msix, command, f"MSIX script lost native command {command!r}")
    command_at = msix.index(command)
    failure_at = msix.index(failure, command_at)
    if failure_at - command_at > 300:
        raise SystemExit(f"FAIL: MSIX script does not immediately check {command!r}")

for script_name, text, package_marker in (
    ("EXE", exe, "$Template = [System.IO.File]::ReadAllText"),
    ("MSIX", msix, "$ManifestTemplate = [System.IO.File]::ReadAllText"),
):
    require(text, 'verify-desktop-sidecar.ps1', f"{script_name} SkipBuild can bypass sidecar verification")
    verify_at = text.index('verify-desktop-sidecar.ps1')
    marker_at = text.index(package_marker)
    if verify_at > marker_at:
        raise SystemExit(f"FAIL: {script_name} verifies sidecar only after packaging starts")

if exe.index("verify-desktop-sidecar.ps1") < exe.index("Sign-File $SidecarExecutable"):
    raise SystemExit("FAIL: EXE verifies the sidecar before code signing mutates it")
if msix.index("verify-desktop-sidecar.ps1") < msix.index('Sign-File (Join-Path $Stage "geo-pybrowser-stdio.exe")'):
    raise SystemExit("FAIL: MSIX verifies the sidecar before signing its staging copy")

for command, failure in (
    ("-m venv", "virtual environment creation failed"),
    ("-m pip install --upgrade pip", "pip upgrade failed"),
    ("-m pip install -r requirements-desktop.txt", "dependency installation failed"),
    ("-m PyInstaller", "PyInstaller build failed"),
    ("verify-desktop-sidecar.ps1", "frozen desktop sidecar verification failed"),
):
    require(build, command, f"sidecar build lost command {command!r}")
    require(build, failure, f"sidecar build does not fail closed after {command!r}")

for needle in (
    "& $ResolvedSidecar --selfcheck",
    '"method":"ping"',
    '"method":"shutdown"',
    "$Process.WaitForExit(30000)",
    "$Lines.Count -ne 2",
    "$Ping.result.protocolVersion -ne 1",
    "$Ping.result.browserAvailable -ne $true",
    "$Shutdown.result.ok -ne $true",
):
    require(verify, needle, f"frozen sidecar verifier lost assertion {needle!r}")

print("desktop Windows packaging static tests passed")
PY
