"""Inventory and remove legacy self-media debug bundles without reading payloads.

Schema ``@1`` bundles may contain page HTML, console text, or request metadata.
They are deliberately unsupported by :mod:`app.debug_replay`.  This module gives
operations a fail-closed cleanup path after the affected platform credentials
have been rotated.  Reports contain only aggregate counts and opaque ids.
"""

from __future__ import annotations

import argparse
from collections import Counter
import hashlib
import json
import os
import re
import shutil
from dataclasses import dataclass
from pathlib import Path


LEGACY_SCHEMA = "geo-pybrowser/selfmedia-debug-bundle@1"
CURRENT_SCHEMA = "geo-pybrowser/selfmedia-debug-bundle@2"
DELETE_CONFIRMATION = "DELETE_LEGACY_SELF_MEDIA_DEBUG_BUNDLES"
_MAX_MANIFEST_BYTES = 256 * 1024


class RetentionError(RuntimeError):
    """The retention root or bundle cannot be handled safely."""


@dataclass(frozen=True, slots=True)
class RetentionReport:
    manifests: int
    legacy: int
    current: int
    unsupported: int
    legacy_bundle_ids: tuple[str, ...]
    legacy_by_platform: tuple[tuple[str, int], ...]
    deleted: int = 0

    def public_dict(self) -> dict[str, object]:
        return {
            "manifests": self.manifests,
            "legacy": self.legacy,
            "current": self.current,
            "unsupported": self.unsupported,
            "legacy_bundle_ids": list(self.legacy_bundle_ids),
            "legacy_by_platform": dict(self.legacy_by_platform),
            "deleted": self.deleted,
        }


@dataclass(frozen=True, slots=True)
class StorageRetentionReport:
    """Metadata-only inventory of legacy or orphaned diagnostic artifacts."""

    selfmedia_legacy: int
    selfmedia_current: int
    selfmedia_unsupported: int
    selfmedia_invalid_manifests: int
    selfmedia_orphans: int
    metric_archives: int
    temporary_failure_artifacts: int
    additional_root_artifacts: int
    artifact_ids: tuple[str, ...]

    def public_dict(self) -> dict[str, object]:
        return {
            "selfmedia_legacy": self.selfmedia_legacy,
            "selfmedia_current": self.selfmedia_current,
            "selfmedia_unsupported": self.selfmedia_unsupported,
            "selfmedia_invalid_manifests": self.selfmedia_invalid_manifests,
            "selfmedia_orphans": self.selfmedia_orphans,
            "metric_archives": self.metric_archives,
            "temporary_failure_artifacts": self.temporary_failure_artifacts,
            "additional_root_artifacts": self.additional_root_artifacts,
            "artifact_ids": list(self.artifact_ids),
        }


def _safe_root(value: str | Path) -> Path:
    root = Path(value).expanduser().resolve(strict=True)
    if not root.is_dir() or root.is_symlink():
        raise RetentionError("retention root must be a real directory")
    if root.name not in {"selfmedia_debug", "selfmedia-debug"}:
        raise RetentionError("refusing non self-media debug root")
    if root == Path.home().resolve() or root == Path(root.anchor):
        raise RetentionError("refusing broad retention root")
    return root


def _bundle_id(root: Path, bundle: Path) -> str:
    relative = bundle.relative_to(root).as_posix().encode("utf-8")
    return hashlib.sha256(relative).hexdigest()[:20]


def _manifest_header(manifest: Path) -> tuple[str, str]:
    if manifest.is_symlink() or not manifest.is_file():
        raise RetentionError("manifest must be a regular file")
    size = manifest.stat().st_size
    if size <= 0 or size > _MAX_MANIFEST_BYTES:
        raise RetentionError("manifest size is invalid")
    try:
        payload = json.loads(manifest.read_text(encoding="utf-8"))
    except (OSError, UnicodeError, json.JSONDecodeError) as exc:
        raise RetentionError("manifest is not valid JSON") from exc
    if not isinstance(payload, dict) or not isinstance(payload.get("schema"), str):
        raise RetentionError("manifest schema is missing")
    platform = payload.get("platform_code", "unknown")
    if not isinstance(platform, str) or not re.fullmatch(r"[a-z0-9_]{1,40}", platform):
        platform = "unknown"
    return payload["schema"], platform


def _inventory(root: Path) -> tuple[list[Path], RetentionReport]:
    # pathlib.rglob intentionally does not traverse directory symlinks, which
    # could otherwise make them invisible to the per-manifest check.  Reject
    # every symlink in the retention tree before inventory or deletion.
    for current, directories, files in os.walk(root, followlinks=False):
        base = Path(current)
        for name in (*directories, *files):
            if (base / name).is_symlink():
                raise RetentionError("symlink found in retention tree")
    legacy: list[Path] = []
    legacy_platforms: Counter[str] = Counter()
    current = unsupported = manifests = 0
    for manifest in sorted(root.rglob("manifest.json")):
        try:
            manifest.relative_to(root)
        except ValueError as exc:
            raise RetentionError("manifest escaped retention root") from exc
        # Refuse a symlink in any bundle path component.  Deletion must never
        # traverse or target storage outside the selected retention tree.
        relative = manifest.relative_to(root)
        cursor = root
        for part in relative.parts:
            cursor = cursor / part
            if cursor.is_symlink():
                raise RetentionError("symlink found in retention tree")
        manifests += 1
        schema, platform = _manifest_header(manifest)
        if schema == LEGACY_SCHEMA:
            legacy.append(manifest.parent)
            legacy_platforms[platform] += 1
        elif schema == CURRENT_SCHEMA:
            current += 1
        else:
            unsupported += 1
    report = RetentionReport(
        manifests=manifests,
        legacy=len(legacy),
        current=current,
        unsupported=unsupported,
        legacy_bundle_ids=tuple(_bundle_id(root, path) for path in legacy),
        legacy_by_platform=tuple(sorted(legacy_platforms.items())),
    )
    return legacy, report


def inventory_legacy_bundles(root: str | Path) -> RetentionReport:
    """Return a metadata-only inventory; companion files are never opened."""
    _, report = _inventory(_safe_root(root))
    return report


def _safe_inventory_root(value: str | Path, *, require_storage_name: bool) -> Path:
    root = Path(value).expanduser().resolve(strict=True)
    if (
        not root.is_dir()
        or root.is_symlink()
        or (require_storage_name and root.name != "storage")
        or root == Path.home().resolve()
        or root == Path(root.anchor)
    ):
        label = "storage directory" if require_storage_name else "safe diagnostic directory"
        raise RetentionError(f"retention root must be an explicit {label}")
    return root


def _reject_symlinks(root: Path) -> None:
    for current, directories, files in os.walk(root, followlinks=False):
        base = Path(current)
        for name in (*directories, *files):
            if (base / name).is_symlink():
                raise RetentionError("symlink found in retention tree")


def inventory_storage_artifacts(
    root: str | Path, *, additional_roots: tuple[str | Path, ...] = ()
) -> StorageRetentionReport:
    """Inventory known diagnostic locations without opening payload files.

    This intentionally does not delete anything. Metric zip files, temporary
    failure captures and self-media directories without a valid manifest need
    separate operational review and credential rotation before removal.
    """
    storage_root = _safe_inventory_root(root, require_storage_name=True)

    candidates: set[Path] = set()
    selfmedia_legacy = selfmedia_current = selfmedia_unsupported = 0
    selfmedia_invalid = selfmedia_orphans = metric_archives = temporary = 0
    additional_count = 0
    _reject_symlinks(storage_root)

    selfmedia_root = storage_root / "selfmedia_debug"
    if selfmedia_root.is_dir():
        manifest_parents: set[Path] = set()
        for manifest in sorted(selfmedia_root.rglob("manifest.json")):
            manifest_parents.add(manifest.parent)
            try:
                schema, _ = _manifest_header(manifest)
            except RetentionError:
                selfmedia_invalid += 1
                candidates.add(manifest.parent)
                continue
            if schema == LEGACY_SCHEMA:
                selfmedia_legacy += 1
                candidates.add(manifest.parent)
            elif schema == CURRENT_SCHEMA:
                selfmedia_current += 1
            else:
                selfmedia_unsupported += 1
                candidates.add(manifest.parent)
        # A leaf directory containing files but no manifest is an orphan. Do
        # not inspect those files: names and directory topology are sufficient.
        for current, directories, files in os.walk(selfmedia_root, followlinks=False):
            path = Path(current)
            belongs_to_manifest_bundle = any(
                bundle == path or bundle in path.parents for bundle in manifest_parents
            )
            if files and not belongs_to_manifest_bundle:
                selfmedia_orphans += 1
                candidates.add(path)
                directories[:] = []

    metric_root = storage_root / "metric_debug"
    if metric_root.is_dir():
        for path in metric_root.rglob("*.zip"):
            if path.is_file():
                metric_archives += 1
                candidates.add(path)

    for path in storage_root.rglob("*"):
        normalized = path.name.lower()
        if "failure-debug" in normalized or "failure_debug" in normalized:
            temporary += 1
            candidates.add(path)

    for raw_root in additional_roots:
        extra_root = _safe_inventory_root(raw_root, require_storage_name=False)
        _reject_symlinks(extra_root)
        extra_candidates: set[Path] = set()
        for manifest in extra_root.rglob("manifest.json"):
            try:
                schema, _ = _manifest_header(manifest)
            except RetentionError:
                extra_candidates.add(manifest.parent)
                continue
            if schema != CURRENT_SCHEMA:
                extra_candidates.add(manifest.parent)
        for path in extra_root.rglob("*"):
            normalized = path.name.lower()
            if (
                "failure-debug" in normalized
                or "failure_debug" in normalized
                or (path.is_file() and path.suffix.lower() == ".zip")
            ):
                extra_candidates.add(path)
        additional_count += len(extra_candidates)
        candidates.update(extra_candidates)

    opaque = tuple(
        sorted(
            hashlib.sha256(str(path.resolve()).encode("utf-8")).hexdigest()[:20]
            for path in candidates
        )
    )
    return StorageRetentionReport(
        selfmedia_legacy=selfmedia_legacy,
        selfmedia_current=selfmedia_current,
        selfmedia_unsupported=selfmedia_unsupported,
        selfmedia_invalid_manifests=selfmedia_invalid,
        selfmedia_orphans=selfmedia_orphans,
        metric_archives=metric_archives,
        temporary_failure_artifacts=temporary,
        additional_root_artifacts=additional_count,
        artifact_ids=opaque,
    )


def delete_legacy_bundles(
    root: str | Path,
    *,
    credentials_rotated: bool,
    confirmation: str,
) -> RetentionReport:
    """Delete only verified ``@1`` bundle directories after explicit rotation proof."""
    safe_root = _safe_root(root)
    if not credentials_rotated:
        raise RetentionError("rotate affected platform credentials before deletion")
    if confirmation != DELETE_CONFIRMATION:
        raise RetentionError("explicit deletion confirmation is required")
    legacy, report = _inventory(safe_root)
    for bundle in legacy:
        # Revalidate immediately before every destructive operation.
        if bundle.parent == bundle or safe_root not in bundle.parents:
            raise RetentionError("unsafe bundle path")
        if _manifest_header(bundle / "manifest.json")[0] != LEGACY_SCHEMA:
            raise RetentionError("bundle schema changed during cleanup")
        shutil.rmtree(bundle)
    return RetentionReport(
        manifests=report.manifests,
        legacy=report.legacy,
        current=report.current,
        unsupported=report.unsupported,
        legacy_bundle_ids=report.legacy_bundle_ids,
        legacy_by_platform=report.legacy_by_platform,
        deleted=len(legacy),
    )


def main() -> int:
    parser = argparse.ArgumentParser(description="Audit legacy self-media debug bundles")
    parser.add_argument("--root", required=True)
    parser.add_argument("--delete", action="store_true")
    parser.add_argument("--credentials-rotated", action="store_true")
    parser.add_argument("--confirm", default="")
    parser.add_argument(
        "--storage-inventory",
        action="store_true",
        help="inventory self-media, metric and temporary diagnostic artifacts",
    )
    parser.add_argument(
        "--additional-root",
        action="append",
        default=[],
        help="explicit custom or temporary diagnostic root to include in read-only inventory",
    )
    args = parser.parse_args()
    if args.storage_inventory:
        if args.delete:
            raise RetentionError("unified storage inventory is read-only")
        report = inventory_storage_artifacts(
            args.root, additional_roots=tuple(args.additional_root)
        )
    elif args.delete:
        report = delete_legacy_bundles(
            args.root,
            credentials_rotated=args.credentials_rotated,
            confirmation=args.confirm,
        )
    else:
        report = inventory_legacy_bundles(args.root)
    print(json.dumps(report.public_dict(), sort_keys=True))
    return 0


if __name__ == "__main__":  # pragma: no cover - exercised through functions
    raise SystemExit(main())
