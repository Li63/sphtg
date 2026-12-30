from __future__ import annotations

import json
from unittest import mock

import check_metric_stalled_leases as checker


SAMPLE_PAYLOAD = {
    "non_terminal_tasks": 16,
    "stalled_leases": [
        {
            "query_id": 39212,
            "task_id": 1841,
            "tenant_id": 28,
            "platform_code": "wenxin",
            "account_id": 413,
            "proxy_id": 21,
            "status": "running",
            "dispatch_owner": "3207403-owner-39212",
            "dispatch_instance_id": "59fd7a2d062140619825a5fa8467bb4e",
            "dispatch_engine": "python",
            "started_at": "2026-12-05 00:32:50",
            "heartbeat_at": "2026-12-05 00:36:50",
            "stale_minutes": 19360,
        }
    ],
    "long_waiters": [
        {
            "account_id": 413,
            "platform_code": "wenxin",
            "account_status": "healthy",
            "waiters": 5,
            "tasks": 5,
            "oldest_waiting_since": "2026-12-05 18:21:49",
            "oldest_wait_minutes": 18295,
            "reasons": ["account_busy"],
        }
    ],
}


def test_healthy_payload_returns_zero(capsys):
    healthy = {"non_terminal_tasks": 2, "stalled_leases": [], "long_waiters": []}
    with mock.patch.object(checker, "run_remote_probe", return_value=healthy):
        code = checker.main(["--host", "geo"])
    assert code == 0
    out = capsys.readouterr().out
    assert "[OK]" in out
    assert "当前未结束任务数: 2" in out


def test_stalled_payload_returns_two_and_prints_dry_run_command(capsys):
    with mock.patch.object(checker, "run_remote_probe", return_value=SAMPLE_PAYLOAD):
        code = checker.main(["--host", "geo"])
    assert code == 2
    out = capsys.readouterr().out
    assert "[ALERT]" in out
    assert "query #39212" in out
    assert "/beifen/geo/geoctl metric-lease-release" in out
    assert "--expected-owner 3207403-owner-39212" in out
    assert "--expected-instance 59fd7a2d062140619825a5fa8467bb4e" in out
    assert "账号 #413" in out


def test_json_output_includes_dry_run_command(capsys):
    with mock.patch.object(checker, "run_remote_probe", return_value=SAMPLE_PAYLOAD):
        code = checker.main(["--host", "geo", "--json"])
    assert code == 2
    parsed = json.loads(capsys.readouterr().out)
    assert parsed["healthy"] is False
    assert parsed["non_terminal_tasks"] == 16
    assert len(parsed["stalled_leases"]) == 1
    assert "--query 39212" in parsed["stalled_leases"][0]["dry_run_command"]


def test_build_dry_run_command_preserves_empty_instance():
    lease = checker.StalledLease(
        query_id=100,
        task_id=10,
        tenant_id=1,
        platform_code="deepseek",
        account_id=402,
        proxy_id=23,
        status="running",
        dispatch_owner="owner-100",
        dispatch_instance_id="",
        dispatch_engine="go",
        started_at="2026-12-05 00:00:00",
        heartbeat_at="",
        stale_minutes=60,
    )
    cmd = checker.build_dry_run_release_command(lease)
    assert "--expected-instance ''" in cmd
