"""Keep persisted diagnostic vocabularies aligned across sidecar, Go and monitor."""

from __future__ import annotations

import importlib.util
from pathlib import Path
import re
from typing import get_args

from app import desktop_agents
from app.publishers import browserkit as bk
from app.schemas import (
    BaijiaPostSubmitDiagnostic,
    PostSubmitDiagnostic,
    PreSubmitDiagnostic,
    SohuNavigationDiagnostic,
)


REPO = Path(__file__).resolve().parents[3]


def _literal_strings(annotation: object) -> set[str]:
    values: set[str] = set()
    for item in get_args(annotation):
        if isinstance(item, str):
            values.add(item)
        else:
            values.update(_literal_strings(item))
    return values


def _go_enum(name: str) -> set[str]:
    source = (REPO / "geo_system/server/internal/domain/selfmedia/publish_evidence.go").read_text()
    match = re.search(rf"var {name} = map\[string\]struct\{{\}}\{{(.*?)\n\}}", source, re.S)
    assert match is not None
    return set(re.findall(r'"([a-z0-9_]+)":\s*\{\}', match.group(1)))


def _monitor_module():
    source = REPO / "scripts/monitor_online_publishing.py"
    spec = importlib.util.spec_from_file_location("monitor_online_publishing", source)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_failure_substage_enum_matches_all_persistence_layers() -> None:
    schema = _literal_strings(PreSubmitDiagnostic.model_fields["failure_substage"].annotation)
    assert schema == bk.FAILURE_SUBSTAGES
    assert _go_enum("failureSubstages") == bk.FAILURE_SUBSTAGES
    assert bk.FAILURE_SUBSTAGES <= _monitor_module().STAGES


def _go_desktop_post_submit_enum(key: str) -> set[str]:
    source = (
        REPO / "geo_system/server/internal/domain/selfmedia/desktop_publish.go"
    ).read_text(encoding="utf-8")
    match = re.search(rf'"{re.escape(key)}":\s*\{{(.*?)\}}', source, re.S)
    assert match is not None
    return set(re.findall(r'"([a-z0-9_]+)":\s*true', match.group(1)))


def test_toutiao_post_submit_enum_matches_desktop_boundary() -> None:
    monitor = _monitor_module()
    fields = {
        "request_state": "postSubmitRequestState",
        "business_state": "postSubmitBusinessState",
        "route": "postSubmitRoute",
        "list_surface": "postSubmitListSurface",
        "submit_phase": "postSubmitPhase",
        "confirmation_state": "postSubmitConfirmationState",
        "receipt_post_id": "postSubmitReceiptPostID",
    }
    for schema_name, desktop_name in fields.items():
        schema = _literal_strings(PostSubmitDiagnostic.model_fields[schema_name].annotation)
        assert schema == desktop_agents._POST_SUBMIT_ENUMS[desktop_name]  # noqa: SLF001
        assert schema == _go_desktop_post_submit_enum(desktop_name)

    for schema_name, bk_values, desktop_name, monitor_name in (
        ("submit_phase", bk.TOUTIAO_POST_SUBMIT_PHASES, "postSubmitPhase", "TOUTIAO_POST_SUBMIT_PHASES"),
        ("confirmation_state", bk.TOUTIAO_POST_SUBMIT_CONFIRMATION_STATES, "postSubmitConfirmationState", "TOUTIAO_POST_SUBMIT_CONFIRMATION_STATES"),
        ("receipt_post_id", bk.TOUTIAO_POST_SUBMIT_RECEIPT_POST_IDS, "postSubmitReceiptPostID", "TOUTIAO_POST_SUBMIT_RECEIPT_POST_IDS"),
    ):
        schema = _literal_strings(PostSubmitDiagnostic.model_fields[schema_name].annotation)
        assert schema == bk_values
        assert schema == _go_desktop_post_submit_enum(desktop_name)
        assert schema == getattr(monitor, monitor_name)

    base = {
        "platform": "toutiao", "status": "unknown", "error": "submit_result_unknown",
        "stage": "publish_control", "created": "2026-11-04 15:03:00",
        "updated": "2026-11-04 15:03:00", "revision": "-",
        "checkpoint": True, "manual": False, "auto": False,
        "verification": "-",
        "toutiao_submit_phase": "confirmation",
        "toutiao_confirmation_state": "clicked",
        "toutiao_receipt_post_id": "present",
    }
    checked = monitor.checked_record(base)
    assert checked["toutiao_submit_phase"] == "confirmation"
    assert checked["toutiao_confirmation_state"] == "clicked"
    assert checked["toutiao_receipt_post_id"] == "present"
    bad = {**base, "toutiao_submit_phase": "raw", "toutiao_receipt_post_id": "7123456789"}
    assert monitor.checked_record(bad)["toutiao_submit_phase"] == "-"
    assert monitor.checked_record(bad)["toutiao_receipt_post_id"] == "-"
    other = {**base, "platform": "sohu"}
    assert monitor.checked_record(other)["toutiao_submit_phase"] == "-"


def test_word_sync_enum_matches_all_persistence_layers() -> None:
    schema = _literal_strings(PreSubmitDiagnostic.model_fields["word_sync_state"].annotation)
    assert schema == bk.WORD_SYNC_STATES
    assert _go_enum("wordSyncStates") == bk.WORD_SYNC_STATES
    monitor = _monitor_module()
    for value in bk.WORD_SYNC_STATES:
        raw = {
            "platform": "toutiao", "status": "failed", "error": "platform_down",
            "stage": "post_body_fields", "created": "2026-11-04 15:03:00",
            "updated": "2026-11-04 15:03:00", "revision": "-",
            "checkpoint": False, "manual": False, "auto": False,
            "verification": "-", "word_sync": value,
        }
        assert monitor.checked_record(raw)["word_sync"] == value


def test_netease_frame_count_buckets_match_all_persistence_layers() -> None:
    schema = _literal_strings(PreSubmitDiagnostic.model_fields["frame_count_bucket"].annotation)
    assert schema == bk.FRAME_COUNT_BUCKETS
    assert _go_enum("frameCountBuckets") == bk.FRAME_COUNT_BUCKETS
    monitor = _monitor_module()
    for value in bk.FRAME_COUNT_BUCKETS:
        raw = {
            "platform": "netease", "status": "failed", "error": "platform_down",
            "stage": "body_editor", "created": "2026-11-04 15:03:00",
            "updated": "2026-11-04 15:03:00", "revision": "-",
            "checkpoint": False, "manual": False, "auto": False,
            "verification": "-", "frame_bucket": value,
        }
        assert monitor.checked_record(raw)["frame_bucket"] == value


def test_sohu_navigation_enum_matches_all_persistence_layers() -> None:
    monitor = _monitor_module()
    for field, expected, go_name, monitor_name in (
        ("direct_route", bk.SOHU_NAVIGATION_ROUTES, "sohuNavigationRoutes", "SOHU_NAV_ROUTES"),
        ("direct_status", bk.SOHU_NAVIGATION_STATUSES, "sohuNavigationStatuses", "SOHU_NAV_STATUSES"),
        ("matrix_state", bk.SOHU_MATRIX_STATES, "sohuMatrixStates", "SOHU_MATRIX_STATES"),

        ("after_click_route", bk.SOHU_NAVIGATION_ROUTES, "sohuNavigationRoutes", "SOHU_NAV_ROUTES"),
        ("entry_candidates", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
        ("new_editor_tabs", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
        ("title_candidates", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
        ("body_editors", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
        ("direct_root_state", bk.SOHU_ROOT_STATES, "sohuRootStates", "SOHU_ROOT_STATES"),
        ("direct_frame_count", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
        ("direct_title_candidates", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
        ("direct_entry_candidates", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
        ("management_root_state", bk.SOHU_ROOT_STATES, "sohuRootStates", "SOHU_ROOT_STATES"),
        ("management_frame_count", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
        ("management_title_candidates", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
        ("management_entry_candidates", bk.SOHU_EDITOR_BUCKETS, "sohuEditorBuckets", "SOHU_EDITOR_BUCKETS"),
    ):
        assert _literal_strings(SohuNavigationDiagnostic.model_fields[field].annotation) == expected
        assert _go_enum(go_name) == expected
        assert getattr(monitor, monitor_name) == expected


def test_sohu_editor_probe_monitor_rejects_unbounded_values() -> None:
    monitor = _monitor_module()
    base = {
        "platform": "sohu", "status": "failed", "error": "platform_down",
        "stage": "editor_navigation", "created": "2026-11-04 15:03:00",
        "updated": "2026-11-04 15:03:00", "revision": "-",
        "checkpoint": False, "manual": False, "auto": False,
        "verification": "-", "sohu_entry_candidates": "1",
        "sohu_after_click_route": "creator_management",
        "sohu_new_editor_tabs": "0", "sohu_title_candidates": "2_plus",
        "sohu_body_editors": "1",
    }
    checked = monitor.checked_record(base)
    assert checked["sohu_title_candidates"] == "2_plus"
    assert checked["sohu_after_click_route"] == "creator_management"
    bad = {**base, "sohu_title_candidates": "raw content"}
    assert monitor.checked_record(bad)["sohu_title_candidates"] == "-"
    other = {**base, "platform": "toutiao"}
    assert monitor.checked_record(other)["sohu_entry_candidates"] == "-"


def test_baijia_post_submit_enum_matches_all_persistence_layers() -> None:
    monitor = _monitor_module()
    for field, expected, go_name, monitor_name in (
        ("baijia_route", bk.BAIJIA_POST_SUBMIT_ROUTES, "baijiaPostSubmitRoutes", "BAIJIA_POST_ROUTES"),
        ("baijia_request_state", bk.BAIJIA_POST_SUBMIT_REQUEST_STATES, "baijiaPostSubmitRequestStates", "BAIJIA_POST_REQUEST_STATES"),
        ("baijia_business_state", bk.BAIJIA_POST_SUBMIT_BUSINESS_STATES, "baijiaPostSubmitBusinessStates", "BAIJIA_POST_BUSINESS_STATES"),
        ("baijia_article_link", bk.BAIJIA_POST_SUBMIT_ARTICLE_LINKS, "baijiaPostSubmitArticleLinks", "BAIJIA_POST_ARTICLE_LINKS"),
        ("baijia_status_marker", bk.BAIJIA_POST_SUBMIT_STATUS_MARKERS, "baijiaPostSubmitStatusMarkers", "BAIJIA_POST_STATUS_MARKERS"),
    ):
        assert _literal_strings(BaijiaPostSubmitDiagnostic.model_fields[field].annotation) == expected
        assert _go_enum(go_name) == expected
        assert getattr(monitor, monitor_name) == expected

    base = {
        "platform": "baijiahao", "status": "unknown", "error": "submit_result_unknown",
        "stage": "publish_control", "created": "2026-11-04 15:03:00",
        "updated": "2026-11-04 15:03:00", "revision": "-",
        "checkpoint": True, "manual": False, "auto": False,
        "verification": "-",
        "baijia_route": "clue",
        "baijia_request_state": "response_2xx",
        "baijia_business_state": "accepted",
        "baijia_article_link": "matched",
        "baijia_status_marker": "reviewing",
    }
    checked = monitor.checked_record(base)
    assert checked["baijia_route"] == "clue"
    assert checked["baijia_status_marker"] == "reviewing"
    bad = {**base, "baijia_route": "https://baijiahao.baidu.com/s?id=123", "baijia_status_marker": "raw text"}
    assert monitor.checked_record(bad)["baijia_route"] == "-"
    assert monitor.checked_record(bad)["baijia_status_marker"] == "-"
    other = {**base, "platform": "sohu"}
    assert monitor.checked_record(other)["baijia_route"] == "-"
