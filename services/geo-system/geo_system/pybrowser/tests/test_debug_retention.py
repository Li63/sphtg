from __future__ import annotations

import json
from pathlib import Path

import pytest

from app.debug_retention import (
    CURRENT_SCHEMA,
    DELETE_CONFIRMATION,
    LEGACY_SCHEMA,
    RetentionError,
    delete_legacy_bundles,
    inventory_legacy_bundles,
    inventory_storage_artifacts,
)


def _bundle(
    root: Path, name: str, schema: str, platform_code: str = "toutiao"
) -> Path:
    target = root / name
    target.mkdir(parents=True)
    (target / "manifest.json").write_text(
        json.dumps({"schema": schema, "platform_code": platform_code})
    )
    (target / "page.html").write_text("sensitive payload must never be read")
    return target


def test_inventory_reports_only_counts_and_opaque_ids(tmp_path: Path) -> None:
    root = tmp_path / "selfmedia_debug"
    legacy = _bundle(root, "legacy-account-title", LEGACY_SCHEMA)
    _bundle(root, "current", CURRENT_SCHEMA)
    _bundle(root, "future", "geo-pybrowser/selfmedia-debug-bundle@9")

    report = inventory_legacy_bundles(root)

    assert report.manifests == 3
    assert report.legacy == report.current == report.unsupported == 1
    assert len(report.legacy_bundle_ids) == 1
    assert report.legacy_by_platform == (("toutiao", 1),)
    rendered = json.dumps(report.public_dict())
    assert legacy.name not in rendered
    assert "sensitive payload" not in rendered


def test_delete_requires_rotation_and_exact_confirmation(tmp_path: Path) -> None:
    root = tmp_path / "selfmedia_debug"
    legacy = _bundle(root, "legacy", LEGACY_SCHEMA)

    with pytest.raises(RetentionError, match="rotate"):
        delete_legacy_bundles(
            root, credentials_rotated=False, confirmation=DELETE_CONFIRMATION
        )
    with pytest.raises(RetentionError, match="confirmation"):
        delete_legacy_bundles(root, credentials_rotated=True, confirmation="yes")
    assert legacy.exists()


def test_delete_removes_only_legacy_bundle_after_revalidation(tmp_path: Path) -> None:
    root = tmp_path / "selfmedia_debug"
    legacy = _bundle(root, "legacy", LEGACY_SCHEMA)
    current = _bundle(root, "current", CURRENT_SCHEMA)

    report = delete_legacy_bundles(
        root,
        credentials_rotated=True,
        confirmation=DELETE_CONFIRMATION,
    )

    assert report.deleted == 1
    assert not legacy.exists()
    assert current.exists()


def test_refuses_broad_or_wrong_root(tmp_path: Path) -> None:
    with pytest.raises(RetentionError, match="non self-media"):
        inventory_legacy_bundles(tmp_path)


def test_refuses_symlinked_bundle_component(tmp_path: Path) -> None:
    root = tmp_path / "selfmedia_debug"
    outside = tmp_path / "outside"
    _bundle(outside, "bundle", LEGACY_SCHEMA)
    root.mkdir()
    try:
        (root / "linked").symlink_to(outside / "bundle", target_is_directory=True)
    except OSError:
        pytest.skip("symlink creation is unavailable")

    with pytest.raises(RetentionError, match="symlink"):
        inventory_legacy_bundles(root)


def test_storage_inventory_finds_metric_temporary_and_orphan_artifacts_without_payloads(
    tmp_path: Path,
) -> None:
    root = tmp_path / "storage"
    legacy = _bundle(root / "selfmedia_debug", "legacy-sensitive-name", LEGACY_SCHEMA)
    orphan = root / "selfmedia_debug" / "orphan-sensitive-name"
    orphan.mkdir()
    (orphan / "page.html").write_text("CANARY_SECRET")
    metric = root / "metric_debug" / "4" / "23-debug.zip"
    metric.parent.mkdir(parents=True)
    metric.write_bytes(b"CANARY_SECRET")
    temporary = root / "tmp" / "failure-debug"
    temporary.mkdir(parents=True)
    (temporary / "page.html").write_text("CANARY_SECRET")

    report = inventory_storage_artifacts(root)

    assert report.selfmedia_legacy == 1
    assert report.selfmedia_current == 0
    assert report.selfmedia_unsupported == 0
    assert report.selfmedia_invalid_manifests == 0
    assert report.selfmedia_orphans == 1
    assert report.metric_archives == 1
    assert report.temporary_failure_artifacts == 1
    assert report.additional_root_artifacts == 0
    rendered = json.dumps(report.public_dict())
    for forbidden in (
        legacy.name,
        orphan.name,
        metric.name,
        temporary.name,
        "CANARY_SECRET",
    ):
        assert forbidden not in rendered


def test_storage_inventory_is_read_only_and_rejects_wrong_root(tmp_path: Path) -> None:
    with pytest.raises(RetentionError, match="explicit storage"):
        inventory_storage_artifacts(tmp_path)


def test_storage_inventory_reports_invalid_unknown_and_additional_roots(
    tmp_path: Path,
) -> None:
    root = tmp_path / "storage"
    selfmedia = root / "selfmedia_debug"
    _bundle(selfmedia, "current", CURRENT_SCHEMA)
    _bundle(selfmedia, "future", "geo-pybrowser/selfmedia-debug-bundle@9")
    broken = selfmedia / "broken"
    broken.mkdir(parents=True)
    (broken / "manifest.json").write_text("{not-json")
    custom = tmp_path / "custom-diagnostics"
    custom.mkdir()
    (custom / "failure-debug.zip").write_bytes(b"CANARY_SECRET")

    report = inventory_storage_artifacts(root, additional_roots=(custom,))

    assert report.selfmedia_current == 1
    assert report.selfmedia_unsupported == 1
    assert report.selfmedia_invalid_manifests == 1
    assert report.additional_root_artifacts == 1
    assert len(report.artifact_ids) == 3
    assert "CANARY_SECRET" not in json.dumps(report.public_dict())
