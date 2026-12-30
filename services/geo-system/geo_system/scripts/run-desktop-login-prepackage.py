#!/usr/bin/env python3
"""Run the offline desktop-login gate used by release and installer builds."""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import uuid
from typing import Any


ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parent
PLATFORM = os.environ.get("DOCKER_PLATFORM", "linux/amd64")
GO_IMAGE = os.environ.get("GOLANG_IMAGE", "golang:1.25-bookworm")
GOPROXY = os.environ.get("GOPROXY", "https://goproxy.cn,direct")
PYTHON_IMAGE = os.environ.get("GEO_PYBROWSER_TEST_IMAGE", "python:3.12-slim-bullseye")
PYTHON_IMAGE_READY = os.environ.get("GEO_PYBROWSER_TEST_IMAGE_READY", "") == "1"
PYTHON_GATE_TIMEOUT = int(os.environ.get("GEO_PYBROWSER_GATE_TIMEOUT_SECONDS", "3600"))
SAFE_ENV_KEYS = (
    "PATH",
    "HOME",
    "USER",
    "LOGNAME",
    "SHELL",
    "TMPDIR",
    "LANG",
    "LC_ALL",
    "DOCKER_HOST",
    "DOCKER_CONTEXT",
)


def safe_env() -> dict[str, str]:
    """Do not expose product credentials, cookies, or platform tokens to tests."""
    return {key: os.environ[key] for key in SAFE_ENV_KEYS if os.environ.get(key)}


def verified_local_docker() -> None:
    completed = subprocess.run(
        ["docker", "context", "inspect", "--format", "{{json .Endpoints.docker.Host}}"],
        env=safe_env(),
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        timeout=20,
        check=False,
    )
    if completed.returncode != 0:
        raise RuntimeError(f"cannot inspect Docker context: {completed.stdout.strip()}")
    lines = [line.strip() for line in completed.stdout.splitlines() if line.strip()]
    try:
        endpoint = str(json.loads(lines[-1]))
    except (IndexError, TypeError, ValueError, json.JSONDecodeError) as exc:
        raise RuntimeError("cannot parse Docker endpoint") from exc
    local = endpoint.startswith(("unix://", "npipe://"))
    if not local:
        match = re.match(r"^(?:tcp|https?)://([^/:]+)", endpoint, re.IGNORECASE)
        local = bool(match and match.group(1).lower() in {"127.0.0.1", "localhost", "::1"})
    if not local:
        raise RuntimeError(f"desktop gate refuses non-local Docker endpoint {endpoint!r}")


class Gate:
    def __init__(self, report_dir: Path) -> None:
        self.report_dir = report_dir
        self.report_dir.mkdir(parents=True, exist_ok=False)
        self.results: list[dict[str, Any]] = []

    def run(self, name: str, command: list[str], *, timeout: int = 1800) -> bool:
        started = time.monotonic()
        status = "pass"
        output = ""
        exit_code = 0
        try:
            completed = subprocess.run(
                command,
                cwd=REPO,
                env=safe_env(),
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                timeout=timeout,
                check=False,
            )
            exit_code = completed.returncode
            output = completed.stdout or ""
            if exit_code != 0:
                status = "fail"
        except subprocess.TimeoutExpired as exc:
            status = "timeout"
            exit_code = 124
            output = (exc.stdout or "") if isinstance(exc.stdout, str) else ""
            output += f"\n[gate] timed out after {timeout}s\n"
            # Killing the attached docker CLI does not necessarily stop its
            # container. Every gate container has an exact generated name, so
            # remove only that container and never leave a downloader/test
            # running after the release gate has already failed.
            if "--name" in command:
                index = command.index("--name")
                if index + 1 < len(command):
                    subprocess.run(
                        ["docker", "rm", "-f", command[index + 1]],
                        env=safe_env(),
                        stdout=subprocess.DEVNULL,
                        stderr=subprocess.DEVNULL,
                        timeout=20,
                        check=False,
                    )
        except OSError as exc:
            status = "error"
            exit_code = 2
            output = f"{type(exc).__name__}: {exc}\n"
        log_path = self.report_dir / f"{len(self.results) + 1:02d}-{name}.log"
        log_path.write_text(output, encoding="utf-8")
        result = {
            "name": name,
            "status": status,
            "exit_code": exit_code,
            "duration_seconds": round(time.monotonic() - started, 3),
            "log": str(log_path),
        }
        self.results.append(result)
        print(
            f"[{'PASS' if status == 'pass' else status.upper()}] {name} ({result['duration_seconds']:.1f}s)",
            flush=True,
        )
        if status != "pass" and output:
            print("\n".join(output.splitlines()[-20:]), file=sys.stderr)
        return status == "pass"

    def finish(self) -> int:
        failures = [item for item in self.results if item["status"] != "pass"]
        summary = {
            "schema": "geo/desktop-login-prepackage-report@1",
            "passed": len(self.results) - len(failures),
            "failed": len(failures),
            "results": self.results,
        }
        (self.report_dir / "summary.json").write_text(
            json.dumps(summary, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
        )
        print(f"Desktop login gate: {summary['passed']}/{len(self.results)} checks passed", flush=True)
        print(f"Report: {self.report_dir}", flush=True)
        return 1 if failures else 0


def docker_base(*, network_none: bool, workdir: str, module: str = "") -> list[str]:
    command = [
        "docker",
        "run",
        "--rm",
        "--platform",
        PLATFORM,
        "--name",
        f"geo-desktop-gate-{os.getpid()}-{uuid.uuid4().hex[:10]}",
    ]
    if network_none:
        command.extend(["--network", "none"])
    command.extend(["-v", f"{REPO}:/repo:ro"])
    if module:
        command.extend(
            [
                "-v",
                "geo-desktop-login-go-mod:/go/pkg/mod",
                "-v",
                "geo-desktop-login-go-build:/root/.cache/go-build",
                "-e",
                "GOMODCACHE=/go/pkg/mod",
                "-e",
                "GOCACHE=/root/.cache/go-build",
                "-e",
                f"GOPROXY={GOPROXY}",
            ]
        )
    command.extend(["-w", workdir])
    return command


def go_command(module: str, script: str, *, network_none: bool) -> list[str]:
    return [
        *docker_base(
            network_none=network_none,
            workdir=f"/repo/geo_system/{module}",
            module=module,
        ),
        GO_IMAGE,
        "bash",
        "-c",
        script,
    ]


def python_test_command(manifest_dir: Path) -> list[str]:
    command = docker_base(
        network_none=PYTHON_IMAGE_READY,
        workdir="/repo/geo_system/pybrowser",
    )
    command.extend(
        [
            "-v",
            f"{manifest_dir}:/contract:ro",
            "-v",
            "geo-desktop-login-pip-cache:/root/.cache/pip",
            "-e",
            "PYTHONPATH=/repo/geo_system/pybrowser",
            "-e",
            "GEO_DESKTOP_MANIFESTS_PATH=/contract/manifests.json",
            "-e",
            "GEO_PYBROWSER_DEBUG_CAPTURE=1",
            "-e",
            "GEO_PYBROWSER_CALLBACK_BASE=",
            "-e",
            "GEO_PYBROWSER_MIN_SLOTS=0",
        ]
    )
    if PYTHON_IMAGE_READY:
        command.extend(
            [
                "--entrypoint",
                "python",
                PYTHON_IMAGE,
                "-m",
                "pytest",
                "-q",
                "tests/test_desktop_stdio.py",
                "tests/test_debugdump.py",
                "tests/test_desktop_platform_matrix.py",
                "tests/test_desktop_agents.py",
                "tests/test_desktop_success_evidence.py",
                "tests/test_desktop_platform_dry_runs.py",
                "tests/test_publish_checkpoint_matrix.py",
                "tests/test_publish_submit_latch.py",
                "tests/test_sensitive_account_config.py",
            ]
        )
    else:
        command.extend(
            [
                PYTHON_IMAGE,
                "sh",
                "-c",
                "python -m pip install --disable-pip-version-check -q -r requirements-dev.txt "
                "&& python -m pytest -q tests/test_desktop_stdio.py tests/test_debugdump.py "
                "tests/test_desktop_platform_matrix.py tests/test_desktop_agents.py "
                "tests/test_desktop_success_evidence.py "
                "tests/test_desktop_platform_dry_runs.py tests/test_publish_checkpoint_matrix.py "
                "tests/test_publish_submit_latch.py tests/test_sensitive_account_config.py",
            ]
        )
    return command


def run_gate(report_dir: Path) -> int:
    verified_local_docker()
    gate = Gate(report_dir)
    gate.run("server-dependencies", go_command("server", "go mod download", network_none=False))
    gate.run("desktop-dependencies", go_command("desktop-login", "go mod download", network_none=False))
    with tempfile.TemporaryDirectory(
        prefix="geo-desktop-manifests-", dir=REPO.parent
    ) as raw:
        manifest_dir = Path(raw)
        export_command = docker_base(
            network_none=True,
            workdir="/repo/geo_system/server",
            module="server",
        )
        export_command.extend(
            [
                "-v",
                f"{manifest_dir}:/out",
                "-e",
                "GEO_DESKTOP_MANIFEST_EXPORT=/out/manifests.json",
                GO_IMAGE,
                "go",
                "test",
                "-count=1",
                "./internal/app/handlers",
                "-run",
                "^TestDesktopManifestContractMatrix$",
            ]
        )
        server_ok = gate.run("server-platform-contract", export_command)
        gate.run(
            "desktop-go",
            go_command("desktop-login", "go test -count=1 ./...", network_none=True),
        )
        if server_ok and (manifest_dir / "manifests.json").is_file():
            gate.run(
                "pybrowser-platform-contract",
                python_test_command(manifest_dir),
                timeout=PYTHON_GATE_TIMEOUT,
            )
        else:
            gate.results.append(
                {
                    "name": "pybrowser-platform-contract",
                    "status": "blocked",
                    "exit_code": 2,
                    "duration_seconds": 0,
                    "log": "manifest export unavailable",
                }
            )
            print("[BLOCKED] pybrowser-platform-contract")
    return gate.finish()


def self_test() -> int:
    with tempfile.TemporaryDirectory(prefix="geo-desktop-gate-selftest-") as raw:
        gate = Gate(Path(raw) / "report")
        gate.run("pass", [sys.executable, "-c", "print('ok')"])
        gate.run("fail", [sys.executable, "-c", "raise SystemExit(7)"])
        code = gate.finish()
        return 0 if code == 1 and len(gate.results) == 2 else 2


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--report-dir", type=Path)
    parser.add_argument("--self-test", action="store_true")
    args = parser.parse_args()
    if args.self_test:
        return self_test()
    report_dir = args.report_dir
    if report_dir is None:
        stamp = time.strftime("%Y%m%d-%H%M%S") + f"-{os.getpid()}"
        report_dir = Path(tempfile.gettempdir()) / "geo-desktop-login" / stamp
    try:
        return run_gate(report_dir)
    except Exception as exc:  # noqa: BLE001 aggregate release precondition
        print(f"desktop login gate failed before tests: {type(exc).__name__}: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
