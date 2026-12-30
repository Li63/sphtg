"""Reviewed Sohu editor rules reject unverified mutations."""

from __future__ import annotations

import json
from copy import deepcopy
from pathlib import Path

import pytest

from app.publishers.sohu_page_rules import (
    load_sohu_page_rules,
    require_sohu_local_prefill_ready,
)


_RULES = (
    Path(__file__).parents[1]
    / "app"
    / "publishers"
    / "platform_rules"
    / "sohu.json"
)


def _raw_rules() -> dict:
    return json.loads(_RULES.read_text(encoding="utf-8"))


def _load_changed(tmp_path: Path, changed: dict) -> dict:
    candidate = tmp_path / "sohu.json"
    candidate.write_text(json.dumps(changed, ensure_ascii=False), encoding="utf-8")
    return load_sohu_page_rules(path=candidate)


def test_sohu_reviewed_rules_are_bounded_and_ready_for_bound_accounts() -> None:
    rules = load_sohu_page_rules()
    assert (rules["schema_version"], rules["platform"], rules["status"]) == (
        1, "sohu", "reviewed_ready",
    )
    assert rules["rules_version"] == "2026-12-06.2"
    assert rules["identity"]["child_binding"]["missing_id"] == "stop_before_first_write"
    assert rules["post_submit_observation"] == {
        "timeout_seconds": 120,
        "evidence": "loaded_destination_after_final_click",
        "error_source": "current_visible_alert_only",
        "management_list_wait_seconds": 25,
        "published_result": "exact_public_article_row_only",
        "review_pending_result": "unknown_until_published",
    }
    assert rules["management_entry"]["exact_visible_labels"] == ["发布内容"]
    assert rules["identity"]["status"] == "verified_parent_target"
    assert rules["fields"]["cover"]["file_input_status"] == "verified_unique_current_editor_dom"
    assert rules["fields"]["cover"]["file_input_locator"].endswith("input#new-file[type='file']")
    assert rules["fields"]["cover"]["preview_status"] == "verified_one_sample"
    assert rules["fields"]["creation_declaration"]["required"] is False
    assert rules["fields"]["body"]["image_upload"]["file_input_visibility"] == "attached_inside_visible_parent"
    assert rules["submit_boundary"]["kind"] == "potential_final_submit"
    assert rules["submit_boundary"]["coordinate_allowed"] is False
    require_sohu_local_prefill_ready(rules)


def test_sohu_previous_attempt_keeps_its_original_rule_version() -> None:
    previous_current = load_sohu_page_rules(version="2026-12-06.1")
    assert previous_current["rules_version"] == "2026-12-06.1"
    assert "management_list_wait_seconds" not in previous_current["post_submit_observation"]
    last = load_sohu_page_rules(version="2026-12-05.3")
    assert last["rules_version"] == "2026-12-05.3"
    assert "error_source" not in last["post_submit_observation"]
    intermediate = load_sohu_page_rules(version="2026-12-05.2")
    assert intermediate["rules_version"] == "2026-12-05.2"
    assert "child_binding" not in intermediate["identity"]
    prior = load_sohu_page_rules(version="2026-12-05.1")
    assert prior["rules_version"] == "2026-12-05.1"
    assert "post_submit_observation" not in prior
    rules = load_sohu_page_rules(version="2026-12-02.2")
    assert rules["rules_version"] == "2026-12-02.2"
    assert "management_entry" not in rules


@pytest.mark.parametrize(
    "change",
    [
        lambda rules: rules.update(platform="zhihu"),
        lambda rules: rules.update(schema_version=2),
        lambda rules: rules.update(rules_version="2026-11-26.2"),
        lambda rules: rules.update(status="approved"),
        lambda rules: rules.update(cookie="secret"),
        lambda rules: rules.update(script="document.querySelector('button').click()"),
        lambda rules: rules["identity"].update(password="secret"),
        lambda rules: rules["fields"]["title"].update(
            locator="input[placeholder*='other']:visible"
        ),
        lambda rules: rules["fields"]["body"].update(
            locator=".ql-editor[contenteditable='true']:visible, button:has-text('发布')"
        ),
        lambda rules: rules["fields"]["title"].update(count=2),
        lambda rules: rules["fields"]["body"].update(count=0),
        lambda rules: rules["fields"]["body"]["image_upload"].update(file_input_locator="input[type=file]"),
        lambda rules: rules["fields"]["summary"].update(count=2),
        lambda rules: rules["fields"]["cover"].update(count=2),
        lambda rules: rules["fields"]["cover"].update(file_input_locator="input[type=file]"),
        lambda rules: rules["fields"]["creation_declaration"].update(
            radio_count_per_label=2
        ),
        lambda rules: rules["submit_boundary"].update(count=2),
        lambda rules: rules["submit_boundary"].update(coordinate_allowed=True),
        lambda rules: rules["submit_boundary"].update(x=700, y=900),
        lambda rules: rules["management_entry"].update(exact_visible_labels=["发布"]),
    ],
)
def test_sohu_rules_reject_unreviewed_or_ambiguous_data(
    tmp_path: Path, change,
) -> None:
    rules = deepcopy(_raw_rules())
    change(rules)
    with pytest.raises(ValueError):
        _load_changed(tmp_path, rules)


@pytest.mark.parametrize(
    "field",
    ("title", "body", "summary", "cover", "creation_declaration"),
)
def test_sohu_rules_require_every_declared_editor_field(
    tmp_path: Path, field: str,
) -> None:
    rules = deepcopy(_raw_rules())
    del rules["fields"][field]
    with pytest.raises(ValueError):
        _load_changed(tmp_path, rules)


def test_sohu_rule_file_cannot_embed_network_or_secret_actions() -> None:
    serialized = json.dumps(_raw_rules(), ensure_ascii=False).lower()
    for token in (
        "http://", "https://", "cookie", "password", "credential",
        "javascript:", "<script", "article_content", "content_html",
    ):
        assert token not in serialized


def test_sohu_missing_or_malformed_rule_file_stops_before_write(
    tmp_path: Path,
) -> None:
    with pytest.raises(ValueError):
        load_sohu_page_rules(path=tmp_path / "missing.json")
    bad = tmp_path / "malformed.json"
    bad.write_text("{", encoding="utf-8")
    with pytest.raises(ValueError):
        load_sohu_page_rules(path=bad)


@pytest.mark.parametrize(
    "path,value",
    [
        (("identity", "status"), "verified"),
        (("fields", "cover", "file_input_status"), "pending"),
        (("fields", "cover", "preview_status"), "verified"),
    ],
)
def test_sohu_in_memory_pending_evidence_cannot_be_promoted_without_review(
    path: tuple[str, ...], value: str,
) -> None:
    rules = load_sohu_page_rules()
    target = rules
    for key in path[:-1]:
        target = target[key]
    target[path[-1]] = value
    with pytest.raises(ValueError):
        require_sohu_local_prefill_ready(rules)
