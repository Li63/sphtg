"""Focused safety tests for the scheduled cleanup."""

from __future__ import annotations

import json
import sys
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from subprocess import CompletedProcess
from unittest.mock import patch


sys.path.insert(0, str(Path(__file__).resolve().parent))
import dev_runtime  # noqa: E402
import disk_maintenance as disk  # noqa: E402


NOW = datetime(2026, 10, 19, 3, 0, tzinfo=timezone.utc)


def container(identifier: str, status: str, finished: datetime) -> dict:
    return {"Id": identifier, "Name": f"/{identifier}", "Image": "sha256:used", "State": {"Status": status, "FinishedAt": finished.isoformat()}}


class DiskMaintenanceTests(unittest.TestCase):
    def test_container_cutoff_uses_finished_time_and_excludes_running(self) -> None:
        exact = container("a" * 64, "exited", NOW - timedelta(days=7))
        newer = container("b" * 64, "exited", NOW - timedelta(days=7) + timedelta(seconds=1))
        running = container("c" * 64, "running", NOW - timedelta(days=20))
        self.assertEqual([item["id"] for item in disk.container_candidates([exact, newer, running], NOW)], [exact["Id"]])

    def test_images_referenced_by_stopped_containers_are_kept(self) -> None:
        images = [
            {"Id": "sha256:used", "Created": (NOW - timedelta(days=20)).isoformat(), "RepoTags": ["used:old"]},
            {"Id": "sha256:unused", "Created": (NOW - timedelta(days=8)).isoformat(), "RepoTags": ["unused:old"]},
            {"Id": "sha256:new", "Created": (NOW - timedelta(days=2)).isoformat(), "RepoTags": ["unused:new"]},
        ]
        result = disk.image_candidates(images, [container("a" * 64, "exited", NOW - timedelta(days=20))], NOW)
        self.assertEqual([item["id"] for item in result], ["sha256:unused"])

    def test_go_cache_cooldown_and_emergency_override(self) -> None:
        self.assertFalse(disk.should_clean_go(30 * disk.GIB, 20 * disk.GIB, NOW - timedelta(days=1), NOW))
        self.assertTrue(disk.should_clean_go(9 * disk.GIB, 20 * disk.GIB, NOW - timedelta(days=1), NOW))
        self.assertTrue(disk.should_clean_go(30 * disk.GIB, 20 * disk.GIB, NOW - timedelta(days=8), NOW))
        self.assertFalse(disk.should_clean_go(45 * disk.GIB, 20 * disk.GIB, None, NOW))

    def test_runtime_maintenance_rejects_other_owner(self) -> None:
        root = Path("/tmp/owner").resolve()
        owner = {"kind": "stack", "target": "geo", "worktree": "/tmp/other"}
        with patch.object(dev_runtime, "read_owner", return_value=owner), patch.object(Path, "exists", return_value=True):
            self.assertNotEqual(dev_runtime.execute_maintenance(root, root / "lock", ["docker", "image", "prune", "-a", "-f", "--filter", "until=168h"]), 0)

    def test_runtime_rechecks_container_before_removal(self) -> None:
        root = Path("/tmp/owner").resolve()
        owner = {"kind": "stack", "target": "geo", "worktree": str(root)}
        running = container("a" * 64, "running", NOW - timedelta(days=8))
        inspected = CompletedProcess(["docker"], 0, json.dumps([running]), "")
        with patch.object(dev_runtime, "read_owner", return_value=owner), patch.object(Path, "exists", return_value=True), patch.object(dev_runtime.subprocess, "run", return_value=inspected) as call:
            self.assertNotEqual(dev_runtime.execute_maintenance(root, root / "lock", ["docker", "rm", running["Id"]]), 0)
            self.assertEqual(call.call_count, 1)

    def test_runtime_rejects_recently_stopped_container(self) -> None:
        root = Path("/tmp/owner").resolve()
        owner = {"kind": "stack", "target": "geo", "worktree": str(root)}
        recent = container("b" * 64, "exited", datetime.now(timezone.utc) - timedelta(days=1))
        inspected = CompletedProcess(["docker"], 0, json.dumps([recent]), "")
        with patch.object(dev_runtime, "read_owner", return_value=owner), patch.object(Path, "exists", return_value=True), patch.object(dev_runtime.subprocess, "run", return_value=inspected) as call:
            self.assertNotEqual(dev_runtime.execute_maintenance(root, root / "lock", ["docker", "rm", recent["Id"]]), 0)
            self.assertEqual(call.call_count, 1)

    def test_runtime_rejects_unapproved_cleanup(self) -> None:
        root = Path("/tmp/owner").resolve()
        owner = {"kind": "stack", "target": "geo", "worktree": str(root)}
        with patch.object(dev_runtime, "read_owner", return_value=owner), patch.object(Path, "exists", return_value=True), patch.object(dev_runtime.subprocess, "run") as call:
            self.assertNotEqual(dev_runtime.execute_maintenance(root, root / "lock", ["docker", "volume", "prune", "-f"]), 0)
            call.assert_not_called()


if __name__ == "__main__":
    unittest.main()
