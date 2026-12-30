"""Focused integration tests for Codex worktree and runtime guards."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import dev_runtime


SCRIPTS = Path(__file__).resolve().parent


def call(command: list[str], *, cwd: Path, env: dict | None = None, data: dict | str | None = None) -> subprocess.CompletedProcess:
    payload = json.dumps(data) if isinstance(data, dict) else data
    return subprocess.run(command, cwd=cwd, env=env, input=payload, text=True, capture_output=True)


class GuardIntegrationTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory(prefix="geo-guard-test-")
        self.addCleanup(self.temp.cleanup)
        self.base = Path(self.temp.name)
        self.primary = self.base / "geo_system"
        self.primary.mkdir()
        subprocess.run(["git", "init", "-q", "-b", "master", str(self.primary)], check=True)
        subprocess.run(["git", "-C", str(self.primary), "config", "user.name", "Guard Test"], check=True)
        subprocess.run(["git", "-C", str(self.primary), "config", "user.email", "guard@example.invalid"], check=True)
        (self.primary / "README.md").write_text("test\n")
        subprocess.run(["git", "-C", str(self.primary), "add", "README.md"], check=True)
        subprocess.run(["git", "-C", str(self.primary), "commit", "-qm", "initial"], check=True)
        self.home = self.base / "codex-home"
        self.home.mkdir()
        (self.home / "geo-system-guard.json").write_text(json.dumps({"primary_checkout": str(self.primary), "common_dir": str(self.primary / ".git")}))
        self.env = {**os.environ, "CODEX_HOME": str(self.home)}

    def event(self, kind: str, cwd: Path, session: str, tool: str = "", command: str = "", workdir: Path | None = None) -> dict:
        args = {"command": command}
        if workdir is not None:
            args["workdir"] = str(workdir)
        return {"hook_event_name": kind, "cwd": str(cwd), "session_id": session, "tool_name": tool, "tool_input": args}

    def guard(self, event: dict) -> dict:
        result = call([sys.executable, str(SCRIPTS / "codex_guard.py"), event["hook_event_name"]], cwd=self.primary, env=self.env, data=event)
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout) if result.stdout.strip() else {}

    def test_session_context_and_automatic_worktree(self) -> None:
        for source in ("startup", "resume", "compact"):
            event = self.event("SessionStart", self.primary, "session-a")
            event["source"] = source
            self.assertIn("主 checkout", self.guard(event)["hookSpecificOutput"]["additionalContext"])
        patch = "*** Begin Patch\n*** Update File: README.md\n*** End Patch"
        response = self.guard(self.event("PreToolUse", self.primary, "session-a", "apply_patch", patch))
        reason = response["hookSpecificOutput"]["permissionDecisionReason"]
        self.assertIn("已创建隔离 worktree", reason)
        records = list((self.primary / ".git/codex-guard-targets").glob("*.json"))
        self.assertEqual(len(records), 1)
        target = Path(json.loads(records[0].read_text())["worktree"])
        self.assertTrue(target.is_dir())
        self.assertTrue(subprocess.check_output(["git", "-C", str(target), "branch", "--show-current"], text=True).startswith("codex/task-"))
        second = self.guard(self.event("PreToolUse", self.primary, "session-a", "apply_patch", patch))
        self.assertIn(str(target), second["hookSpecificOutput"]["permissionDecisionReason"])
        self.assertEqual(len(list((self.primary / ".git/codex-guard-targets").glob("*.json"))), 1)

    def test_one_writer_and_session_end_from_primary(self) -> None:
        target = self.base / "second"
        subprocess.run(["git", "-C", str(self.primary), "worktree", "add", "-qb", "codex/second", str(target), "master"], check=True)
        self.assertEqual(self.guard(self.event("PreToolUse", self.primary, "owner", "Bash", "touch output.txt", target)), {})
        blocked = self.guard(self.event("PreToolUse", self.primary, "other", "Bash", "touch output.txt", target))
        self.assertIn("owner", blocked["hookSpecificOutput"]["permissionDecisionReason"])
        self.guard(self.event("SessionEnd", self.primary, "owner"))
        self.assertEqual(self.guard(self.event("PreToolUse", self.primary, "other", "Bash", "touch output.txt", target)), {})

    def test_owned_monitor_entrypoint_from_primary(self) -> None:
        target = self.base.resolve() / "publish-diagnostics"
        subprocess.run(["git", "-C", str(self.primary), "worktree", "add", "-qb", "codex/monitor", str(target), "master"], check=True)
        script = target / "scripts" / "monitor_online_publishing.py"
        script.parent.mkdir()
        script.write_text("# monitor test entrypoint\n")
        command = f"python3 {script}"

        def rejected(command: str, session: str = "owner") -> None:
            response = self.guard(self.event("PreToolUse", self.primary, session, "Bash", command))
            self.assertEqual(response.get("hookSpecificOutput", {}).get("permissionDecision"), "deny", command)

        rejected(command)
        self.assertEqual(self.guard(self.event("PreToolUse", self.primary, "owner", "Bash", "touch marker", target)), {})
        self.assertEqual(self.guard(self.event("PreToolUse", self.primary, "owner", "Bash", command)), {})
        rejected(command, "other")
        for other_command in (
            f"python3 {script} --state /tmp/other",
            f"python3 {script};",
            f"python3 '{script}'",
            f"python {script}",
            f"python3 {target / 'scripts' / 'other.py'}",
            "python3 scripts/monitor_online_publishing.py",
        ):
            rejected(other_command)
        alias = target / "monitor-alias.py"
        alias.symlink_to(script)
        rejected(f"python3 {alias}")
        lock_path = self.primary / ".git/codex-guard-sessions"
        locks = list(lock_path.glob("*.json"))
        self.assertEqual(len(locks), 1)
        locks[0].write_text(json.dumps({"session_id": "owner", "worktree": str(self.primary)}))
        rejected(command)

    def test_direct_docker_mutation_is_denied_but_inspection_is_allowed(self) -> None:
        target = self.base / "third"
        subprocess.run(["git", "-C", str(self.primary), "worktree", "add", "-qb", "codex/third", str(target), "master"], check=True)
        self.assertEqual(self.guard(self.event("PreToolUse", target, "owner", "Bash", "docker ps")), {})
        for command in ("docker compose up -d", "cd geo_system && docker compose up -d", "bash -lc 'docker compose up -d'", "docker-compose up -d", "docker build .", "docker system prune"):
            blocked = self.guard(self.event("PreToolUse", target, "owner", "Bash", command))
            self.assertEqual(blocked["hookSpecificOutput"]["permissionDecision"], "deny", command)

    def test_bad_hook_input_fails_closed(self) -> None:
        result = call([sys.executable, str(SCRIPTS / "codex_guard.py"), "PreToolUse"], cwd=self.primary, env=self.env, data="not-json")
        self.assertEqual(json.loads(result.stdout)["hookSpecificOutput"]["permissionDecision"], "deny")

    def test_capacity_inspection_does_not_create_worktree(self) -> None:
        for command in ("df -h /", "ps -axo pid,comm,args", "lsof README.md", "go env GOCACHE",
                        "uv cache dir", "colima status", "git count-objects -vH", "git fsck --connectivity-only"):
            self.assertEqual(self.guard(self.event("PreToolUse", self.primary, "audit", "Bash", command)), {}, command)
        for command in ("unknown-tool --maybe", "go env -w GOCACHE=/tmp/x", "git fsck --lost-found"):
            response = self.guard(self.event("PreToolUse", self.primary, "audit", "Bash", command))
            self.assertEqual(response["hookSpecificOutput"]["permissionDecision"], "deny", command)
        self.assertFalse((self.primary / ".git/codex-guard-targets").exists())

    def test_cache_volume_maintenance_checks_name_and_references(self) -> None:
        lock = self.primary / ".git/codex-runtime-lock"
        completed = subprocess.CompletedProcess([], 0, '[{}]', '')
        with patch.object(dev_runtime, "managed_containers", return_value=set()), \
             patch.object(dev_runtime, "docker_ids", return_value=set()) as refs, \
             patch.object(dev_runtime.subprocess, "run", return_value=completed) as run:
            self.assertNotEqual(dev_runtime.execute_maintenance(self.primary, lock, ["docker", "volume", "rm", "geo_system_mysql_data"]), 0)
            run.assert_not_called()
            self.assertEqual(dev_runtime.execute_maintenance(self.primary, lock, ["docker", "volume", "rm", "geo-go-build"]), 0)
            refs.assert_called_with("--filter", "volume=geo-go-build")
            refs.return_value = {"container-1"}
            self.assertNotEqual(dev_runtime.execute_maintenance(self.primary, lock, ["docker", "volume", "rm", "geo-go-build"]), 0)

    def test_recent_builder_cache_requires_no_active_build(self) -> None:
        lock = self.primary / ".git/codex-runtime-lock"
        command = ["docker", "builder", "prune", "-a", "-f"]

        def run(args: list[str], **_kwargs: object) -> subprocess.CompletedProcess:
            output = "docker build .\n" if args[0] == "ps" else ""
            return subprocess.CompletedProcess(args, 0, output, "")

        with patch.object(dev_runtime, "managed_containers", return_value=set()), \
             patch.object(dev_runtime.subprocess, "run", side_effect=run):
            self.assertNotEqual(dev_runtime.execute_maintenance(self.primary, lock, command), 0)

        def idle_run(args: list[str], **_kwargs: object) -> subprocess.CompletedProcess:
            return subprocess.CompletedProcess(args, 0, "", "")

        with patch.object(dev_runtime, "managed_containers", return_value=set()), \
             patch.object(dev_runtime.subprocess, "run", side_effect=idle_run):
            self.assertEqual(dev_runtime.execute_maintenance(self.primary, lock, command), 0)

    def test_runtime_lock_with_fake_docker(self) -> None:
        fake_bin = self.base / "bin"
        fake_bin.mkdir()
        fake_docker = fake_bin / "docker"
        fake_docker.write_text("""#!/usr/bin/env python3
import json, os, sys
from pathlib import Path
state_file = Path(os.environ['FAKE_DOCKER_STATE'])
state = json.loads(state_file.read_text())
args = sys.argv[1:]
if args[0] == 'ps':
    selected = set(state['background'])
    for project, ids in state['projects'].items():
        if f'label=com.docker.compose.project={project}' in args:
            selected = set(ids)
            break
        selected.update(ids)
    print('\\n'.join(sorted(selected)))
elif args[0] == 'compose':
    project = args[args.index('-p') + 1]
    verb = next((x for x in args if x in ('up','down','build','stop','restart')), '')
    if verb == 'up': state['projects'][project] = [project + '-1']
    if verb == 'down': state['projects'][project] = []
elif args[:2] == ['run','-d']:
    state['background'].append('background-1')
state_file.write_text(json.dumps(state))
""")
        fake_docker.chmod(0o755)
        state_file = self.base / "docker-state.json"
        state_file.write_text(json.dumps({"projects": {}, "background": []}))
        env = {**self.env, "PATH": f"{fake_bin}:{os.environ['PATH']}", "FAKE_DOCKER_STATE": str(state_file)}

        def runtime(cwd: Path, *args: str) -> subprocess.CompletedProcess:
            return call([sys.executable, str(SCRIPTS / "dev_runtime.py"), *args], cwd=cwd, env=env)

        other = self.base / "other"
        subprocess.run(["git", "-C", str(self.primary), "worktree", "add", "-qb", "codex/other", str(other), "master"], check=True)
        self.assertEqual(runtime(self.primary, "status").stdout.strip(), "runtime idle")
        self.assertEqual(runtime(self.primary, "compose", "geo", "--", "up", "-d").returncode, 0)
        self.assertIn("geo", runtime(self.primary, "status").stdout)
        self.assertEqual(runtime(self.primary, "compose", "geo-live", "--", "restart").returncode, 0)
        self.assertNotEqual(runtime(other, "compose", "geo", "--", "up", "-d").returncode, 0)
        self.assertNotEqual(runtime(self.primary, "exclusive", "--", "docker", "build", ".").returncode, 0)
        self.assertNotEqual(runtime(self.primary, "release-stale").returncode, 0)
        self.assertEqual(runtime(self.primary, "compose", "geo", "--", "down").returncode, 0)
        self.assertEqual(runtime(self.primary, "exclusive", "--", "docker", "build", ".").returncode, 0)
        self.assertEqual(runtime(self.primary, "status").stdout.strip(), "runtime idle")
        state_file.write_text(json.dumps({"projects": {"geo_system": ["geo_system-1"]}, "background": []}))
        self.assertNotEqual(runtime(self.primary, "compose", "geo", "--", "restart").returncode, 0)
        self.assertEqual(runtime(self.primary, "adopt", "geo").returncode, 0)
        self.assertNotEqual(runtime(other, "compose", "geo-live", "--", "down").returncode, 0)
        self.assertEqual(runtime(self.primary, "compose", "geo", "--", "down").returncode, 0)
        self.assertEqual(runtime(self.primary, "exclusive", "--", "docker", "run", "-d", "example").returncode, 0)
        self.assertIn("background", runtime(self.primary, "status").stdout)
        self.assertNotEqual(runtime(self.primary, "release-stale").returncode, 0)

    def test_installer_is_idempotent_and_preserves_other_hooks(self) -> None:
        (self.home / "AGENTS.md").write_text("Existing instruction.\n")
        (self.home / "hooks.json").write_text(json.dumps({"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "echo other"}]}]}}))
        (self.home / "config.toml").write_text("[features]\njs_repl = false\n")
        installer = [sys.executable, str(SCRIPTS / "install_codex_guards.py")]
        first = call(installer, cwd=self.primary, env=self.env)
        self.assertEqual(first.returncode, 0, first.stderr)
        before = {name: (self.home / name).read_bytes() for name in ("AGENTS.md", "hooks.json", "config.toml")}
        second = call(installer, cwd=self.primary, env=self.env)
        self.assertEqual(second.returncode, 0, second.stderr)
        self.assertEqual(before, {name: (self.home / name).read_bytes() for name in before})
        self.assertEqual((self.home / "AGENTS.md").read_text().count("geo-system-guard:start"), 1)
        hooks = json.loads((self.home / "hooks.json").read_text())["hooks"]
        self.assertEqual(hooks["SessionStart"][0]["hooks"][0]["command"], "echo other")
        self.assertEqual(len(hooks["SessionStart"]), 2)
        self.assertIn("hooks = true", (self.home / "config.toml").read_text())


if __name__ == "__main__":
    unittest.main()
