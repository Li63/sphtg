#!/usr/bin/env python3
"""Read-only inspector for stalled metric query leases and long account waiters.

Connects to the target host over SSH (default: ``geo``), queries MySQL using
only ``SELECT`` statements, and reports:
1. ``metric_queries`` holding ``status='running'`` or ``dispatch_owner<>''``
   whose heartbeat/start timestamp is older than ``--stale-minutes``.
2. ``metric_query_waiters`` grouped by ``account_id`` that have waited longer
   than ``--wait-minutes``.

Exit codes:
- 0: healthy (no stalled leases and no long-blocked accounts)
- 2: anomaly detected (stalled leases or long-blocked accounts found)
- 1: probe / runtime error
"""

from __future__ import annotations

import argparse
from dataclasses import asdict, dataclass
import json
import shlex
import subprocess
import sys
from typing import Any


REMOTE_PROBE = r'''
import json, os, re, subprocess, sys, yaml
from pathlib import Path

stale_minutes = int(sys.argv[1])
wait_minutes = int(sys.argv[2])

base = Path('/beifen/geo')
cfg = yaml.safe_load((base / 'configs/config.yaml').read_text())
dsn = cfg['database']['dsn']
m = re.fullmatch(r'([^:]+):(.*)@tcp\(([^:]+):(\d+)\)/([^?]+)(?:\?.*)?', dsn)
if m is None:
    raise RuntimeError('database_config_unavailable')
user, password, host, port, database = m.groups()
env = os.environ.copy()
env['MYSQL_PWD'] = password

def query(sql):
    r = subprocess.run(
        ['mysql', '-h', host, '-P', port, '-u', user, '-N', '-B', database, '-e', sql],
        env=env, capture_output=True, text=True, timeout=20,
    )
    if r.returncode != 0:
        raise RuntimeError(f'mysql_query_failed: {r.stderr.strip()}')
    return [line.split('\t') for line in r.stdout.splitlines() if line]

stalled_rows = query(f"""
SELECT mq.id, mq.task_id, mq.tenant_id, mq.platform_code, mq.account_id,
       mq.proxy_id, mq.status, COALESCE(mq.dispatch_owner, ''),
       COALESCE(mq.dispatch_instance_id, ''), COALESCE(mq.dispatch_engine, ''),
       COALESCE(DATE_FORMAT(mq.started_at, '%Y-%m-%d %H:%i:%s'), ''),
       COALESCE(DATE_FORMAT(mq.heartbeat_at, '%Y-%m-%d %H:%i:%s'), ''),
       TIMESTAMPDIFF(MINUTE, COALESCE(mq.heartbeat_at, mq.started_at), NOW()) AS stale_mins
FROM metric_queries mq
WHERE (mq.status = 'running' OR mq.dispatch_owner <> '')
  AND COALESCE(mq.heartbeat_at, mq.started_at) < NOW() - INTERVAL {stale_minutes} MINUTE
ORDER BY mq.started_at ASC
LIMIT 100
""")

waiter_rows = query(f"""
SELECT w.account_id, COALESCE(pa.platform_code, ''), COALESCE(pa.status, ''),
       COUNT(*) AS waiters,
       COUNT(DISTINCT w.task_id) AS tasks,
       COALESCE(DATE_FORMAT(MIN(w.waiting_since), '%Y-%m-%d %H:%i:%s'), ''),
       TIMESTAMPDIFF(MINUTE, MIN(w.waiting_since), NOW()) AS oldest_wait_mins,
       COALESCE(GROUP_CONCAT(DISTINCT w.wait_reason ORDER BY w.wait_reason), '')
FROM metric_query_waiters w
LEFT JOIN platform_accounts pa ON pa.id = w.account_id
GROUP BY w.account_id, pa.platform_code, pa.status
HAVING oldest_wait_mins >= {wait_minutes}
ORDER BY oldest_wait_mins DESC
LIMIT 100
""")

non_terminal = query("""
SELECT COUNT(*)
FROM metric_tasks
WHERE deleted_at IS NULL
  AND status IN ('queued', 'running', 'waiting_account', 'analyzing')
""")

out = {
    'stalled_leases': [
        {
            'query_id': int(r[0]),
            'task_id': int(r[1]),
            'tenant_id': int(r[2]),
            'platform_code': r[3],
            'account_id': int(r[4]),
            'proxy_id': int(r[5]),
            'status': r[6],
            'dispatch_owner': r[7],
            'dispatch_instance_id': r[8],
            'dispatch_engine': r[9],
            'started_at': r[10],
            'heartbeat_at': r[11],
            'stale_minutes': int(r[12]) if r[12].lstrip('-').isdigit() else 0,
        }
        for r in stalled_rows
    ],
    'long_waiters': [
        {
            'account_id': int(r[0]),
            'platform_code': r[1],
            'account_status': r[2],
            'waiters': int(r[3]),
            'tasks': int(r[4]),
            'oldest_waiting_since': r[5],
            'oldest_wait_minutes': int(r[6]) if r[6].lstrip('-').isdigit() else 0,
            'reasons': [x for x in r[7].split(',') if x],
        }
        for r in waiter_rows
    ],
    'non_terminal_tasks': int(non_terminal[0][0]) if non_terminal else 0,
}
print(json.dumps(out, ensure_ascii=False))
'''


@dataclass(frozen=True)
class StalledLease:
    query_id: int
    task_id: int
    tenant_id: int
    platform_code: str
    account_id: int
    proxy_id: int
    status: str
    dispatch_owner: str
    dispatch_instance_id: str
    dispatch_engine: str
    started_at: str
    heartbeat_at: str
    stale_minutes: int


@dataclass(frozen=True)
class LongWaiterAccount:
    account_id: int
    platform_code: str
    account_status: str
    waiters: int
    tasks: int
    oldest_waiting_since: str
    oldest_wait_minutes: int
    reasons: list[str]


def build_dry_run_release_command(
    lease: StalledLease,
    config_path: str = "/beifen/geo/configs/config.yaml",
    geoctl_path: str = "/beifen/geo/geoctl",
    manifest_dir: str = "/beifen/geo/backups/metric-lease-manifests",
) -> str:
    manifest_path = f"{manifest_dir.rstrip('/')}/query-{lease.query_id}.json"
    args = [
        geoctl_path,
        "metric-lease-release",
        "--config",
        config_path,
        "--manifest",
        manifest_path,
        "--query",
        str(lease.query_id),
        "--expected-owner",
        lease.dispatch_owner,
        "--expected-instance",
        lease.dispatch_instance_id,
    ]
    return " ".join(shlex.quote(arg) for arg in args)


def parse_probe_payload(payload: dict[str, Any]) -> tuple[list[StalledLease], list[LongWaiterAccount], int]:
    leases = [StalledLease(**item) for item in payload.get("stalled_leases", [])]
    waiters = [LongWaiterAccount(**item) for item in payload.get("long_waiters", [])]
    non_terminal = int(payload.get("non_terminal_tasks", 0))
    return leases, waiters, non_terminal


def format_report(
    leases: list[StalledLease],
    waiters: list[LongWaiterAccount],
    non_terminal_tasks: int,
    stale_minutes: int,
    wait_minutes: int,
) -> str:
    lines: list[str] = []
    if not leases and not waiters:
        lines.append(
            f"[OK] 未发现超过 {stale_minutes} 分钟无心跳的测评占位，"
            f"也未发现等待超过 {wait_minutes} 分钟的账号队列（当前未结束任务数: {non_terminal_tasks}）。"
        )
        return "\n".join(lines)

    lines.append(
        f"[ALERT] 检测到测评队列异常：僵尸占位 {len(leases)} 条，"
        f"长时阻塞账号 {len(waiters)} 个，当前未结束任务数 {non_terminal_tasks}。"
    )
    if leases:
        lines.append("")
        lines.append(f"1. 疑似僵尸占位（无心跳 >= {stale_minutes} 分钟）：")
        for lease in leases:
            lines.append(
                f"   - query #{lease.query_id} | task #{lease.task_id} (tenant #{lease.tenant_id}) | "
                f"{lease.platform_code} 账号 #{lease.account_id} | status={lease.status} | "
                f"无心跳约 {lease.stale_minutes} 分钟 (heartbeat={lease.heartbeat_at or '-'}, started={lease.started_at or '-'})"
            )
            if lease.dispatch_owner:
                lines.append(f"     dry-run 命令: {build_dry_run_release_command(lease)}")
    if waiters:
        lines.append("")
        lines.append(f"2. 长时排队账号（等待 >= {wait_minutes} 分钟）：")
        for w in waiters:
            reasons = ",".join(w.reasons) or "-"
            lines.append(
                f"   - 账号 #{w.account_id} ({w.platform_code}, {w.account_status}) | "
                f"排队 {w.waiters} 条 / 影响 {w.tasks} 个任务 | 最早等待 {w.oldest_waiting_since} "
                f"({w.oldest_wait_minutes} 分钟) | 原因: {reasons}"
            )
    return "\n".join(lines)


def run_remote_probe(host: str, stale_minutes: int, wait_minutes: int) -> dict[str, Any]:
    cmd = [
        "ssh",
        "-o",
        "BatchMode=yes",
        "-o",
        "ConnectTimeout=5",
        host,
        f"python3 - {int(stale_minutes)} {int(wait_minutes)}",
    ]
    result = subprocess.run(cmd, input=REMOTE_PROBE, text=True, capture_output=True, timeout=60)
    if result.returncode != 0:
        err = result.stderr.strip() or f"exit {result.returncode}"
        raise RuntimeError(f"remote probe failed: {err}")
    return json.loads(result.stdout)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="只读巡检线上 AI 测评僵尸占位与长时阻塞账号")
    parser.add_argument("--host", default="geo", help="SSH 主机别名（默认: geo）")
    parser.add_argument("--stale-minutes", type=int, default=30, help="无心跳告警阈值（分钟，默认 30）")
    parser.add_argument("--wait-minutes", type=int, default=120, help="账号排队告警阈值（分钟，默认 120）")
    parser.add_argument("--json", action="store_true", dest="as_json", help="以 JSON 格式输出")
    args = parser.parse_args(argv)

    if args.stale_minutes <= 0 or args.wait_minutes <= 0:
        print("stale-minutes and wait-minutes must be positive integers", file=sys.stderr)
        return 1

    try:
        payload = run_remote_probe(args.host, args.stale_minutes, args.wait_minutes)
        leases, waiters, non_terminal = parse_probe_payload(payload)
    except Exception as exc:
        print(f"[ERROR] 巡检失败: {exc}", file=sys.stderr)
        return 1

    if args.as_json:
        output = {
            "healthy": not leases and not waiters,
            "non_terminal_tasks": non_terminal,
            "stalled_leases": [
                {**asdict(lease), "dry_run_command": build_dry_run_release_command(lease) if lease.dispatch_owner else ""}
                for lease in leases
            ],
            "long_waiters": [asdict(w) for w in waiters],
        }
        print(json.dumps(output, ensure_ascii=False, indent=2))
    else:
        print(format_report(leases, waiters, non_terminal, args.stale_minutes, args.wait_minutes))

    return 2 if (leases or waiters) else 0


if __name__ == "__main__":
    raise SystemExit(main())
