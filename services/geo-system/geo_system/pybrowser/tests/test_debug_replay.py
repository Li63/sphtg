from __future__ import annotations

import json
from pathlib import Path

import pytest

from app.debug_replay import ReplayResult, public_report, replay_bundle, replay_tree


def _shape(*, editable: int = 0, iframes: int = 0) -> dict[str, object]:
    return {
        "tags": {"html": 1, "body": 1, "div": max(1, editable)},
        "editable_count": editable,
        "iframe_count": iframes,
        "input_count": 1,
        "button_count": 2,
    }


def _network_entry(*, status: int = 503) -> dict[str, object]:
    return {
        "seq": 1,
        "started": "2026-10-11T09:40:00+00:00",
        "method": "POST",
        "url": "https://creator.example.test",
        "resource_type": "xhr",
        "status": status,
        "status_text": "",
        "request_headers": {"content-type": "application/json"},
        "response_headers": {"content-length": "0"},
        "from_cache": False,
        "failure": "",
        "duration_ms": 25,
    }


def _bundle(
    tmp_path: Path,
    *,
    dry_run: bool = True,
    schema: str = "geo-pybrowser/selfmedia-debug-bundle@2",
) -> Path:
    """Write the exact metadata-only shape emitted by FailureRecorder v2."""
    root = tmp_path / "bundle"
    root.mkdir()
    network = [_network_entry()]
    frame = {
        "index": 0,
        "url": "https://editor.example.test",
        "shape": _shape(editable=1),
    }
    manifest = {
        "schema": schema,
        "captured_at": "2026-10-11T09:40:01+00:00",
        "platform_code": "toutiao",
        "error_code": "platform_down",
        "error_detail": "",
        "failure_phase": "body",
        "control_class": "body_editor",
        "exc_type": "TimeoutError",
        "driver": "patchright",
        "headless": True,
        "proxy": "https://proxy.example.test:443",
        "page_url": "https://creator.example.test",
        "account": {"id": 7, "tenant_id": 3, "platform_code": "toutiao"},
        "article": {"id": 11, "inline_image_count": 2, "content_len": 800},
        "opts": {
            "dry_run": dry_run,
            "declare_ai_generated": False,
            "record_id": 19,
        },
        "counts": {"network": 1, "console": 0, "pageerrors": 0, "frames": 1},
        "network_failures": [
            {
                "seq": 1,
                "method": "POST",
                "url": "https://creator.example.test",
                "status": 503,
                "failure": "",
            }
        ],
        "frames": [frame],
        "files": ["dom_shape.json", "network.json", "error.txt"],
    }
    (root / "dom_shape.json").write_text(
        json.dumps(_shape(editable=1, iframes=1)), encoding="utf-8"
    )
    (root / "network.json").write_text(json.dumps(network), encoding="utf-8")
    (root / "error.txt").write_text(
        "error_code: platform_down\n"
        "exc_type: TimeoutError\n"
        "page_url: https://creator.example.test\n",
        encoding="utf-8",
    )
    (root / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
    return root


def _update_manifest(root: Path, **updates: object) -> None:
    path = root / "manifest.json"
    manifest = json.loads(path.read_text(encoding="utf-8"))
    manifest.update(updates)
    path.write_text(json.dumps(manifest), encoding="utf-8")


def test_current_sanitized_bundle_replays_only_shape_metadata(tmp_path: Path) -> None:
    root = _bundle(tmp_path)
    result = replay_bundle(root)
    report = public_report([result])

    assert result.failure_phase == "body"
    assert result.control_class == "body_editor"
    assert result.retry_safety == "safe_before_submit"
    assert result.network_failure_count == 1
    assert result.frame_count == 1
    assert result.body_editor_candidate_count == 2
    assert result.body_editor_evidence == "ambiguous"
    assert result.bundle.startswith("bundle-") and result.bundle != root.name
    for secret in ("creator.example.test", "editor.example.test", "proxy.example.test"):
        assert secret not in report
    assert not (root / "page.html").exists()
    assert not any(root.glob("*.png"))


def test_legacy_sensitive_schema_is_rejected_by_default(tmp_path: Path) -> None:
    root = _bundle(tmp_path, schema="geo-pybrowser/selfmedia-debug-bundle@1")
    with pytest.raises(ValueError, match="legacy.*sensitive"):
        replay_bundle(root)


def test_offline_replay_accepts_real_failure_as_metadata_only_manual_evidence(
    tmp_path: Path,
) -> None:
    result = replay_bundle(_bundle(tmp_path, dry_run=False))
    assert result.dry_run is False
    assert result.retry_safety == "manual_action_required"


def test_offline_replay_does_not_truthify_string_dry_run(tmp_path: Path) -> None:
    root = _bundle(tmp_path)
    manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8"))
    manifest["opts"]["dry_run"] = "true"
    (root / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
    with pytest.raises(ValueError, match="opts"):
        replay_bundle(root)


@pytest.mark.parametrize("error_code", ["unknown", "submit_result_unknown"])
def test_dry_run_unknown_is_never_reported_safe_to_retry(
    tmp_path: Path, error_code: str
) -> None:
    root = _bundle(tmp_path)
    _update_manifest(root, error_code=error_code)
    (root / "error.txt").write_text(
        f"error_code: {error_code}\n"
        "exc_type: TimeoutError\n"
        "page_url: https://creator.example.test\n",
        encoding="utf-8",
    )
    result = replay_bundle(root)
    assert result.retry_safety == "outcome_unknown"


@pytest.mark.parametrize(
    ("field", "value"),
    [
        ("platform_code", "toutiao PRIVATE ARTICLE"),
        ("error_code", "platform_down_PRIVATE ARTICLE"),
        ("failure_phase", "body PRIVATE ARTICLE"),
        ("control_class", "body_editor PRIVATE ARTICLE"),
    ],
)
def test_rejects_arbitrary_metadata_without_echoing_it(
    tmp_path: Path, field: str, value: str
) -> None:
    root = _bundle(tmp_path)
    _update_manifest(root, **{field: value})
    with pytest.raises(ValueError) as raised:
        replay_bundle(root)
    assert "PRIVATE ARTICLE" not in str(raised.value)


@pytest.mark.parametrize(
    "mutate",
    [
        lambda root: (root / "page.html").write_text("PRIVATE ARTICLE", encoding="utf-8"),
        lambda root: (root / "screenshot.png").write_bytes(b"secret"),
        lambda root: _update_manifest(root, cookie="sid=secret"),
    ],
)
def test_rejects_non_allowlisted_files_and_manifest_fields(tmp_path: Path, mutate) -> None:
    root = _bundle(tmp_path)
    mutate(root)
    with pytest.raises(ValueError):
        replay_bundle(root)


def test_rejects_network_headers_outside_safe_allowlist(tmp_path: Path) -> None:
    root = _bundle(tmp_path)
    network = json.loads((root / "network.json").read_text(encoding="utf-8"))
    network[0]["request_headers"]["cookie"] = "sid=secret"
    (root / "network.json").write_text(json.dumps(network), encoding="utf-8")
    with pytest.raises(ValueError) as raised:
        replay_bundle(root)
    assert "secret" not in str(raised.value)


def test_rejects_frame_shape_with_text_or_selector_values(tmp_path: Path) -> None:
    root = _bundle(tmp_path)
    manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8"))
    manifest["frames"][0]["shape"]["text"] = "PRIVATE ARTICLE"
    (root / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
    with pytest.raises(ValueError) as raised:
        replay_bundle(root)
    assert "PRIVATE ARTICLE" not in str(raised.value)


def test_public_report_revalidates_manually_constructed_results() -> None:
    malicious = ReplayResult(
        bundle="bundle-0123456789abcdef",
        platform_code="PRIVATE ARTICLE",
        error_code="platform_down",
        failure_phase="body",
        control_class="body_editor",
        failure_fingerprint="PRIVATE ARTICLE",
        retry_safety="safe_before_submit",
        dry_run=True,
        frame_count=0,
        network_event_count=0,
        network_failure_count=0,
        body_editor_candidate_count=0,
        body_editor_evidence="none",
    )
    with pytest.raises(ValueError) as raised:
        public_report([malicious])
    assert "PRIVATE ARTICLE" not in str(raised.value)


def test_replay_tree_includes_real_failure_without_marking_it_retryable(
    tmp_path: Path,
) -> None:
    _bundle(tmp_path, dry_run=False)
    results = replay_tree(tmp_path)
    assert len(results) == 1
    assert results[0].dry_run is False
    assert results[0].retry_safety == "manual_action_required"


def test_existing_current_debug_bundles_replay_without_network() -> None:
    root = Path(__file__).resolve().parents[2] / "storage" / "selfmedia_debug"
    if not root.is_dir():
        pytest.skip("no local selfmedia debug bundles")
    results = replay_tree(root)
    assert all(result.failure_fingerprint for result in results)


def test_public_report_rejects_arbitrary_editor_evidence() -> None:
    malicious = ReplayResult(
        bundle="bundle-0123456789abcdef",
        platform_code="toutiao",
        error_code="platform_down",
        failure_phase="body",
        control_class="body_editor",
        failure_fingerprint="ignored",
        retry_safety="safe_before_submit",
        dry_run=True,
        frame_count=0,
        network_event_count=0,
        network_failure_count=0,
        body_editor_candidate_count=0,
        body_editor_evidence="PRIVATE ARTICLE",
    )
    with pytest.raises(ValueError) as raised:
        public_report([malicious])
    assert "PRIVATE ARTICLE" not in str(raised.value)
