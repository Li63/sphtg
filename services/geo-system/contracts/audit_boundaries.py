#!/usr/bin/env python3
"""Fail when the three-project split violates its durable-data boundaries."""

from __future__ import annotations

import json
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]


def fail(errors: list[str], message: str) -> None:
    errors.append(message)


def require(errors: list[str], relative: str) -> None:
    if not (ROOT / relative).exists():
        fail(errors, f"missing required path: {relative}")


def forbid_path(errors: list[str], relative: str) -> None:
    if (ROOT / relative).exists():
        fail(errors, f"forbidden legacy path still exists: {relative}")


def forbid_text(errors: list[str], relative: str, needles: tuple[str, ...]) -> None:
    path = ROOT / relative
    if not path.exists():
        return
    text = path.read_text(encoding="utf-8", errors="replace").lower()
    for needle in needles:
        if needle.lower() in text:
            fail(errors, f"forbidden text {needle!r} in {relative}")


def main() -> int:
    errors: list[str] = []

    for schema in ("contracts/tool-event.schema.json", "contracts/adapter-dsl.schema.json"):
        require(errors, schema)
        path = ROOT / schema
        if path.exists():
            try:
                json.loads(path.read_text(encoding="utf-8"))
            except json.JSONDecodeError as exc:
                fail(errors, f"invalid JSON schema {schema}: {exc}")

    for path in (
        "account-console/backend/app/main.py",
        "account-console/backend/app/models.py",
        "account-console/backend/tests",
        "account-console/frontend/package.json",
        "account-console/frontend/src",
        "account-console/backend/Dockerfile",
        "account-console/Dockerfile",
        "selfmedia-service/app/main.py",
        "selfmedia-service/compose.yaml",
        "metric-runner/app/main.py",
        "metric-runner/docker-compose.yml",
    ):
        require(errors, path)

    # These modules embodied the old persistent/GEO-connected architecture and
    # must not remain available for accidental imports.
    for path in (
        "selfmedia-service/app/db.py",
        "selfmedia-service/app/worker.py",
        "selfmedia-service/app/geo_bridge.py",
        "selfmedia-service/app/crypto.py",
        "selfmedia-service/app/web",
        "metric-runner/app/db.py",
        "metric-runner/app/models.py",
        "metric-runner/app/worker.py",
        "metric-runner/app/geo_bridge.py",
        "metric-runner/app/service.py",
        "metric-runner/app/web",
    ):
        forbid_path(errors, path)

    for path in (
        "selfmedia-service/pyproject.toml",
        "selfmedia-service/app/config.py",
        "selfmedia-service/app/main.py",
        "selfmedia-service/compose.yaml",
        "metric-runner/pyproject.toml",
        "metric-runner/app/config.py",
        "metric-runner/app/main.py",
        "metric-runner/docker-compose.yml",
    ):
        forbid_text(
            errors,
            path,
            (
                "sqlite",
                "sqlalchemy",
                "database_url",
                "geo_base_url",
                "geo_bridge",
                "/geo/",
            ),
        )

    # Tool services may upload to caller-provided presigned URLs, but may not
    # own durable object-store credentials or buckets.
    for path in (
        "selfmedia-service/app/config.py",
        "metric-runner/app/config.py",
    ):
        forbid_text(
            errors,
            path,
            ("minio_access_key", "minio_secret_key", "minio_bucket"),
        )

    if errors:
        print("boundary audit failed:")
        for item in errors:
            print(f"- {item}")
        return 1

    print("boundary audit passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
