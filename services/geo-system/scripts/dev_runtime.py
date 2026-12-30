#!/usr/bin/env python3
"""Serialize geo_system Compose stacks and heavy Docker operations across worktrees."""

from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import fcntl
from datetime import datetime, timedelta, timezone
from pathlib import Path

from codex_guard import context, git


TARGETS = {
    "geo": ("geo", "geo_system", ["geo_system/docker-compose.yml"]),
    "geo-live": ("geo", "geo_system", ["geo_system/docker-compose.yml", "geo_system/docker-compose.live.yml"]),
    "console": ("console", "account-console", ["account-console/compose.yaml"]),
    "platform": ("platform", "geo-account-platform", ["deploy/account-platform/compose.yaml"]),
}
PROJECTS = sorted({project for _, project, _ in TARGETS.values()})


def fail(message: str) -> int:
    print(f"dev-runtime: {message}", file=sys.stderr)
    return 1


def docker_ids(*args: str, all_containers: bool = True) -> set[str]:
    command = ["docker", "ps"]
    if all_containers:
        command.append("-a")
    result = subprocess.run([*command, *args, "--format", "{{.ID}}"], text=True, capture_output=True, check=True)
    return set(result.stdout.split())


def managed_containers(*, running_only: bool = False) -> set[str]:
    ids: set[str] = set()
    for project in PROJECTS:
        ids |= docker_ids("--filter", f"label=com.docker.compose.project={project}", all_containers=not running_only)
    return ids


def background_containers(owner: dict) -> set[str]:
    return set(owner.get("background_ids", [])) & docker_ids()


def read_owner(lock: Path) -> dict | None:
    try:
        return json.loads((lock / "owner.json").read_text())
    except FileNotFoundError:
        return None
    except (OSError, ValueError):
        raise RuntimeError(f"Damaged lock: {lock}; inspect and repair manually")


def write_owner(lock: Path, owner: dict) -> None:
    temp = lock / f"owner.{os.getpid()}.tmp"
    temp.write_text(json.dumps(owner, ensure_ascii=False, indent=2) + "\n")
    temp.replace(lock / "owner.json")


def remove_lock(lock: Path) -> None:
    (lock / "owner.json").unlink(missing_ok=True)
    lock.rmdir()


def acquire(lock: Path, owner: dict) -> tuple[bool, dict]:
    try:
        lock.mkdir()
        write_owner(lock, owner)
        return True, owner
    except FileExistsError:
        existing = read_owner(lock)
        if existing is None:
            raise RuntimeError(f"Incomplete lock: {lock}; inspect and run release-stale if safe")
        return False, existing


def parse_verb(args: list[str]) -> str:
    verbs = {"up", "down", "start", "stop", "restart", "build", "run", "pull", "rm", "create", "kill", "pause", "unpause"}
    for arg in args:
        if arg in verbs:
            return arg
    raise ValueError("Compose arguments require a supported state-changing command")


def owner_label(owner: dict) -> str:
    return f"{owner.get('kind')} {owner.get('target')} at {owner.get('worktree')} since {owner.get('started_at')}"


def execute_compose(root: Path, lock: Path, target: str, args: list[str]) -> int:
    family, project, files = TARGETS[target]
    verb = parse_verb(args)
    if any(option in args for option in {"-p", "--project-name", "-f", "--file", "--project-directory"}):
        return fail("project and Compose files are fixed by the selected target")
    if any(option in args for option in {"-v", "--volumes", "--rmi"}):
        return fail("volume/image removal flags are not allowed in the managed runtime")
    wanted = {"kind": "stack", "target": family, "project": project, "worktree": str(root),
              "branch": git(root, "branch", "--show-current") or "DETACHED",
              "started_at": datetime.now(timezone.utc).isoformat()}
    created, owner = acquire(lock, wanted)
    if not created and (owner.get("kind"), owner.get("target"), owner.get("worktree")) != ("stack", family, str(root)):
        return fail(f"runtime is owned by {owner_label(owner)}")
    if created:
        try:
            existing = managed_containers(running_only=True) | docker_ids("--filter", f"label=com.docker.compose.project={project}")
        except subprocess.CalledProcessError:
            remove_lock(lock)
            raise
        if existing:
            remove_lock(lock)
            return fail(f"managed containers already exist ({len(existing)}); inspect them before adopting a runtime")
    command = ["docker", "compose", "-p", project]
    for item in files:
        command += ["-f", str(root / item)]
    command += args
    try:
        rc = subprocess.run(command, cwd=root).returncode
        remaining = docker_ids("--filter", f"label=com.docker.compose.project={project}")
        if not remaining:
            remove_lock(lock)
        return rc
    except OSError as exc:
        if created and not managed_containers(running_only=True):
            remove_lock(lock)
        return fail(str(exc))


def execute_exclusive(root: Path, lock: Path, args: list[str]) -> int:
    if not args:
        return fail("exclusive requires a command")
    executable = Path(args[0]).name
    release_script = any(
        name in item
        for item in args[:2]
        for name in (
            "release-mac.sh",
            "docker/pack.sh",
            "run-desktop-login-prepackage.py",
            "desktop-login/scripts/package-mac.sh",
        )
    )
    if executable != "docker" and not release_script:
        return fail("exclusive accepts Docker commands or the repository Docker-backed release scripts")
    owner = {"kind": "exclusive", "target": "docker", "worktree": str(root),
             "branch": git(root, "branch", "--show-current") or "DETACHED",
             "started_at": datetime.now(timezone.utc).isoformat()}
    created, existing = acquire(lock, owner)
    cleanup = False
    if not created:
        cleanup = existing.get("kind") == "background" and existing.get("worktree") == str(root) and args[:2] in (["docker", "stop"], ["docker", "rm"])
        if not cleanup:
            return fail(f"runtime is owned by {owner_label(existing)}")
    if created:
        try:
            existing_containers = managed_containers(running_only=True)
        except subprocess.CalledProcessError:
            remove_lock(lock)
            raise
        if existing_containers:
            remove_lock(lock)
            return fail("managed Compose containers exist without a lock; inspect them before a heavy Docker command")
    before = docker_ids()
    try:
        rc = subprocess.run(args, cwd=root).returncode
    except OSError as exc:
        rc = fail(str(exc))
    after = docker_ids()
    if cleanup:
        if not background_containers(existing):
            remove_lock(lock)
    else:
        new_background = sorted(after - before)
        if new_background:
            owner["kind"] = "background"
            owner["background_ids"] = new_background
            write_owner(lock, owner)
            print(f"Background containers retained runtime lock: {', '.join(new_background)}")
        else:
            remove_lock(lock)
    return rc


def execute_maintenance(root: Path, lock: Path, args: list[str]) -> int:
    """Run the small, audited cleanup allowlist without replacing a stack owner."""
    owner = read_owner(lock)
    if lock.exists() and owner is None:
        return fail("incomplete runtime lock; inspect its owner before maintenance")
    if owner:
        if owner.get("kind") != "stack" or Path(owner.get("worktree", "")).resolve() != root:
            return fail(f"runtime is owned by {owner_label(owner)}")
    elif managed_containers(running_only=True):
        return fail("managed containers are running without a runtime owner")

    if len(args) >= 3 and args[:2] == ["docker", "volume"] and args[2] == "rm":
        names = args[3:]
        if not names or len(names) > 50 or len(set(names)) != len(names):
            return fail("maintenance volume rm requires 1–50 distinct cache volumes")
        cache_name = re.compile(r"^(?:codex_geo_go_(?:build|mod)|go-mod-cache|geo[-_][a-z0-9_-]*(?:go[-_](?:build|mod|cache)|gocache|gomod|pip-cache)[a-z0-9_-]*)$")
        if any(not cache_name.fullmatch(name) for name in names):
            return fail("maintenance volume rm accepts only geo Go/Pip build cache volumes")
        for name in names:
            references = docker_ids("--filter", f"volume={name}")
            if references:
                return fail(f"volume {name} is still referenced by {len(references)} containers")
            inspected = subprocess.run(["docker", "volume", "inspect", name], text=True, capture_output=True)
            if inspected.returncode or len(json.loads(inspected.stdout)) != 1:
                return fail(f"volume {name} cannot be inspected")
    elif len(args) >= 3 and args[:2] == ["docker", "rm"]:
        ids = args[2:]
        if len(ids) > 100 or any(not re.fullmatch(r"[0-9a-f]{12,64}", item) for item in ids):
            return fail("maintenance rm accepts only Docker container IDs")
        inspected = subprocess.run(["docker", "container", "inspect", *ids], text=True, capture_output=True)
        if inspected.returncode:
            return fail(f"container inspection failed: {inspected.stderr.strip()}")
        containers = json.loads(inspected.stdout)
        cutoff = datetime.now(timezone.utc) - timedelta(days=7)
        for item in containers:
            state = item.get("State", {})
            finished = state.get("FinishedAt", "")
            if state.get("Status") != "exited" or not finished or finished.startswith("0001-"):
                return fail("maintenance rm requires every container to still be exited")
            stopped_at = datetime.fromisoformat(finished.replace("Z", "+00:00"))
            if stopped_at > cutoff:
                return fail("maintenance rm requires containers stopped for at least seven days")
        if len(containers) != len(ids):
            return fail("maintenance rm inspection count mismatch")
    elif args == ["docker", "builder", "prune", "-a", "-f"]:
        processes = subprocess.run(["ps", "-axo", "command="], text=True, capture_output=True)
        if processes.returncode:
            return fail("cannot verify active Docker builds before cache maintenance")
        if re.search(r"\bdocker\s+(?:(?:buildx\s+)?build\b|compose\b[^\n]*\bbuild\b)|\bbuildctl\b", processes.stdout):
            return fail("a Docker build is running; cache maintenance deferred")
    elif args not in (
        ["docker", "image", "prune", "-a", "-f", "--filter", "until=168h"],
        ["docker", "builder", "prune", "-a", "-f", "--filter", "until=168h"],
        ["colima", "ssh", "--", "sudo", "fstrim", "-v", "/var/lib/docker"],
    ):
        return fail("maintenance command is not on the cleanup allowlist")
    return subprocess.run(args, cwd=root).returncode


def main(argv: list[str]) -> int:
    ctx = context(Path.cwd())
    if ctx is None:
        return fail("run from a geo_system Git worktree")
    root, common, _ = ctx
    lock = common / "codex-runtime-lock"
    if not argv or argv[0] not in {"status", "compose", "exclusive", "maintenance", "adopt", "release-stale"}:
        print("Usage: scripts/dev-runtime.sh status | compose <target> -- <args> | exclusive -- <command> | maintenance -- <approved cleanup command> | adopt <target> | release-stale", file=sys.stderr)
        return 2
    if argv[0] == "status":
        owner = read_owner(lock)
        if owner:
            print(owner_label(owner))
        else:
            existing = managed_containers(running_only=True)
            print(f"runtime unclaimed: {len(existing)} managed containers; use adopt <target>" if existing else "runtime idle")
        return 0
    if argv[0] == "release-stale":
        owner = read_owner(lock)
        if owner is None:
            if lock.exists():
                return fail("incomplete runtime lock; inspect its directory before recovery")
            print("runtime lock absent")
            return 0
        owned_project = owner.get("project")
        owned_containers = docker_ids("--filter", f"label=com.docker.compose.project={owned_project}") if owned_project else set()
        if managed_containers(running_only=True) or owned_containers or background_containers(owner):
            return fail("containers still exist; stop/remove them before releasing the lock")
        remove_lock(lock)
        print("released stale runtime lock")
        return 0
    if argv[0] == "adopt":
        if len(argv) != 2 or argv[1] not in TARGETS:
            return fail("usage: adopt <geo|geo-live|console|platform>")
        family, project, _ = TARGETS[argv[1]]
        wanted = {"kind": "stack", "target": family, "project": project, "worktree": str(root),
                  "branch": git(root, "branch", "--show-current") or "DETACHED",
                  "started_at": datetime.now(timezone.utc).isoformat()}
        created, owner = acquire(lock, wanted)
        if not created:
            return fail(f"runtime is already owned by {owner_label(owner)}")
        try:
            project_ids = docker_ids("--filter", f"label=com.docker.compose.project={project}", all_containers=False)
            all_ids = managed_containers(running_only=True)
        except subprocess.CalledProcessError:
            remove_lock(lock)
            raise
        if not project_ids or project_ids != all_ids:
            remove_lock(lock)
            return fail("adoption requires existing containers from exactly the selected Compose project")
        print(f"adopted {project} ({len(project_ids)} containers) for {root}")
        return 0
    if argv[0] == "compose":
        if len(argv) < 4 or argv[1] not in TARGETS or argv[2] != "--":
            return fail("usage: compose <geo|geo-live|console|platform> -- <compose-args>")
        return execute_compose(root, lock, argv[1], argv[3:])
    if argv[0] == "maintenance":
        if len(argv) < 4 or argv[1] != "--":
            return fail("usage: maintenance -- <approved cleanup command>")
        return execute_maintenance(root, lock, argv[2:])
    if len(argv) < 3 or argv[1] != "--":
        return fail("usage: exclusive -- <docker-build-or-release-command>")
    return execute_exclusive(root, lock, argv[2:])


if __name__ == "__main__":
    try:
        ctx = context(Path.cwd())
        if ctx and sys.argv[1:2] != ["status"]:
            mutex_path = ctx[1] / "codex-runtime-operation.lock"
            with mutex_path.open("a+") as mutex:
                try:
                    fcntl.flock(mutex, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    sys.exit(fail("another runtime operation is in progress; use status to inspect its owner"))
                sys.exit(main(sys.argv[1:]))
        sys.exit(main(sys.argv[1:]))
    except (RuntimeError, ValueError, subprocess.CalledProcessError) as exc:
        sys.exit(fail(str(exc)))
