"""Baijiahao reviewed editor rules fail closed on unverified mutations."""

from __future__ import annotations

import json
from copy import deepcopy
from pathlib import Path

import pytest

from app.publishers.baijiahao_page_rules import (
    load_baijiahao_page_rules,
    require_baijiahao_page_rules_ready,
)


_RULES = (
    Path(__file__).parents[1]
    / "app"
    / "publishers"
    / "platform_rules"
    / "baijiahao.json"
)


def _raw() -> dict:
    return json.loads(_RULES.read_text(encoding="utf-8"))


def _load_changed(tmp_path: Path, changed: dict) -> dict:
    path = tmp_path / "baijiahao.json"
    path.write_text(json.dumps(changed, ensure_ascii=False), encoding="utf-8")
    return load_baijiahao_page_rules(path=path)


def test_ready_rule_file_records_current_dom_anchors() -> None:
    rules = load_baijiahao_page_rules()
    assert (rules["schema_version"], rules["platform"], rules["rules_version"]) == (
        1, "baijiahao", "2026-12-05.4",
    )
    assert rules["status"] == "reviewed_ready"
    assert rules["routes"]["locator_evidence"] == "current_editor_dom"
    for name in ("title", "body", "cover"):
        assert rules["fields"][name]["locator_evidence"] == "current_editor_dom"
    assert rules["submit_boundary"]["locator_evidence"] == "current_editor_dom"
    assert rules["identity"]["account_subject_status"] == "authenticated_setting_response_bound"
    assert rules["identity"]["readback_status"] == "request_response_editor_generation"
    assert rules["identity"]["page_owned_response_uid_wait"] == "same_editor_generation_bounded"
    assert rules["identity"]["profile_probe_status"] == "page_owned_or_same_origin_missing_uid_diagnostic"
    assert rules["identity"]["prewrite_uid_recovery"] == {
        "condition": "uid_missing_before_title",
        "action": "reload_editor_once_then_reverify_subject",
        "submit_checkpoint_allowed": False,
    }
    assert rules["fields"]["title"]["readback_status"] == "source_exact_persisted"
    assert rules["fields"]["body"]["readback_status"] == "source_format_persisted"
    for name in ("title", "body"):
        assert rules["fields"][name]["visual_readback_status"] == "passed"
    assert rules["fields"]["cover"]["readback_status"] == "loaded_preview_observed"
    assert rules["submit_boundary"]["uniqueness_status"] == "passed"


def test_waited_model_rule_is_frozen_and_prior_rule_stays_available() -> None:
    current = load_baijiahao_page_rules(version="2026-12-06.2")
    assert current["fields"]["body"]["write_contract"] == {
        "model_wait": "unique_iframe_bounded_readonly",
        "dispatch": "ueditor_official_only",
        "clipboard_without_model": "stop_before_write",
        "before_submit": "exact_model_structure_and_nonempty_text",
    }
    prior = load_baijiahao_page_rules(version="2026-12-06.1")
    assert "write_contract" not in prior["fields"]["body"]


def test_long_wait_rule_is_frozen_and_keeps_previous_version() -> None:
    current = load_baijiahao_page_rules(version="2026-12-06.3")
    assert current["fields"]["body"]["write_contract"]["model_wait"] == (
        "unique_iframe_15_second_readonly"
    )
    prior = load_baijiahao_page_rules(version="2026-12-06.2")
    assert prior["fields"]["body"]["write_contract"]["model_wait"] == (
        "unique_iframe_bounded_readonly"
    )


def test_all_unready_rule_changes_only_the_wait_contract() -> None:
    prior = load_baijiahao_page_rules(version="2026-12-06.3")
    current = load_baijiahao_page_rules(version="2026-12-06.4")
    expected = deepcopy(prior)
    expected["rules_version"] = "2026-12-06.4"
    expected["fields"]["body"]["write_contract"]["model_wait"] = (
        "unique_iframe_15_second_all_unready_readonly"
    )
    assert current == expected
    require_baijiahao_page_rules_ready(current)


def test_focus_reprobe_rule_changes_only_the_model_wait_contract() -> None:
    prior = load_baijiahao_page_rules(version="2026-12-06.4")
    current = load_baijiahao_page_rules(version="2026-12-06.5")
    expected = deepcopy(prior)
    expected["rules_version"] = "2026-12-06.5"
    expected["fields"]["body"]["write_contract"]["model_wait"] = (
        "unique_iframe_15_second_then_single_body_focus_bounded_readonly_reprobe"
    )
    assert current == expected
    require_baijiahao_page_rules_ready(current)


def test_window_origin_probe_rule_changes_only_model_wait_diagnostic() -> None:
    prior = load_baijiahao_page_rules(version="2026-12-06.5")
    current = load_baijiahao_page_rules(version="2026-12-06.6")
    expected = deepcopy(prior)
    expected["rules_version"] = "2026-12-06.6"
    expected["fields"]["body"]["write_contract"]["model_wait"] = (
        "unique_iframe_15_second_then_focus_and_readonly_window_origin_probe"
    )
    assert current == expected
    require_baijiahao_page_rules_ready(current)


def test_lifecycle_rule_changes_only_model_wait_diagnostic() -> None:
    prior = load_baijiahao_page_rules(version="2026-12-06.6")
    current = load_baijiahao_page_rules(version="2026-12-06.7")
    expected = deepcopy(prior)
    expected["rules_version"] = "2026-12-06.7"
    expected["fields"]["body"]["write_contract"]["model_wait"] = (
        "unique_iframe_15_second_then_focus_and_readonly_lifecycle_probe"
    )
    assert current == expected
    require_baijiahao_page_rules_ready(current)


def test_editor_shape_rule_changes_only_model_wait_diagnostic() -> None:
    prior = load_baijiahao_page_rules(version="2026-12-06.7")
    current = load_baijiahao_page_rules(version="2026-12-06.8")
    expected = deepcopy(prior)
    expected["rules_version"] = "2026-12-06.8"
    expected["fields"]["body"]["write_contract"]["model_wait"] = (
        "unique_iframe_15_second_then_focus_and_readonly_editor_shape_probe"
    )
    assert current == expected
    require_baijiahao_page_rules_ready(current)


def test_native_paste_rule_changes_only_body_write_contract() -> None:
    prior = load_baijiahao_page_rules(version="2026-12-06.8")
    current = load_baijiahao_page_rules(version="2026-12-06.9")
    expected = deepcopy(prior)
    expected["rules_version"] = "2026-12-06.9"
    expected["fields"]["body"]["write_contract"].update({
        "model_wait": "unique_iframe_15_second_then_focus_and_trusted_paste_if_model_absent",
        "dispatch": "official_model_or_single_trusted_html_paste",
        "clipboard_without_model": "unique_blank_writable_body_with_trusted_input_and_reload_proof",
        "before_submit": "exact_model_or_trusted_reload_structure_and_same_account_title_cover",
    })
    assert current == expected
    require_baijiahao_page_rules_ready(current)


def test_previous_rule_remains_loadable_for_in_flight_attempts() -> None:
    current_prior = load_baijiahao_page_rules(version="2026-12-05.3")
    assert current_prior["identity"]["profile_probe_status"] == "page_generated_header_and_absence_diagnostic"
    diagnostic = load_baijiahao_page_rules(version="2026-12-05.2")
    assert diagnostic["identity"]["profile_probe_status"] == "page_generated_header_readonly_diagnostic"
    intermediate = load_baijiahao_page_rules(version="2026-12-05.1")
    assert intermediate["rules_version"] == "2026-12-05.1"
    assert "profile_probe_status" not in intermediate["identity"]
    previous = load_baijiahao_page_rules(version="2026-12-02.3")
    assert previous["rules_version"] == "2026-12-02.3"
    assert "prewrite_uid_recovery" not in previous["identity"]


def test_frozen_release_keeps_prior_baijiahao_rule() -> None:
    spec = (Path(__file__).parents[1] / "geo_pybrowser.spec").read_text(encoding="utf-8")
    assert '"baijiahao-2026-12-05.3.json"' in spec



def test_verified_current_dom_evidence_allows_account_scoped_rule() -> None:
    rules = load_baijiahao_page_rules()
    variant = rules["observed_layout_variant"]
    assert variant["name"] == "fe_title_ueditor_body"
    assert variant["evidence"] == "current_editor_dom"
    assert variant["assistant_ax_dom_identifier"] == "inputTextArea"
    assert variant["title_ax_class_prefix_hint"] == "FeEditorApp-"
    assert variant["ueditor_iframe_status"] == "present_in_dom"
    assert variant["title_dom_status"] == "unique_visible_editable"
    assert variant["body_dom_status"] == "unique_visible_editable"
    assert variant["editor_model_status"] == "ue_v2_instance_bound"
    assert variant["cover_dom_status"] == "unique_loaded_preview"
    assert variant["publish_dom_status"] == "unique_enabled"
    require_baijiahao_page_rules_ready(rules)


def test_visual_clues_do_not_claim_selector_or_format_verification() -> None:
    rules = load_baijiahao_page_rules()
    title = rules["fields"]["title"]
    cover = rules["fields"]["cover"]
    assert title["visual_label_prefix"] == "请输入标题"
    assert title["visible_length_hint"] == "2-64字"
    assert title["visual_label_evidence"] == "visual_observed"
    assert cover["source_tabs"].count("正文/本地上传") == 1
    assert cover["visible_format_examples"] == ["JPG", "PNG"]
    assert cover["file_input_locator"] == 'input[type="file"][accept*="image"]'
    assert cover["replace_button_locator"] == 'button[aria-label="更换封面"]'
    assert cover["file_input_scope"] == "one_visible_cover_dialog"
    assert cover["file_input_status"] == "unique_in_cover_dialog"
    assert cover["file_input_evidence"] == "current_cover_modal_dom"
    assert cover["selected_source_tab"] == "正文/本地上传"
    assert cover["readback_status"] == "loaded_preview_observed"
    assert (cover["open_label"], cover["replace_label"], cover["confirm_label"]) == (
        "选择封面", "更换", "确定",
    )
    assert cover["confirm_kind"] == "cover_only"


def test_final_publish_is_distinct_from_other_visible_actions() -> None:
    rules = load_baijiahao_page_rules()
    boundary = rules["submit_boundary"]
    assert boundary["locator"] == 'button[data-testid="publish-btn"]'
    assert boundary["label"] == "发布"
    assert boundary["count_required"] == 1
    assert boundary["kind"] == "potential_final_submit"
    assert boundary["coordinate_allowed"] is False
    assert boundary["status"] == "dom_observed_not_clicked"
    labels = {name: item["label"] for name, item in rules["actions"].items()}
    assert labels == {
        "draft_save": "存草稿",
        "preview": "预览",
        "schedule_publish": "定时发布",
    }
    assert boundary["label"] not in labels.values()
    assert all(item["locator_status"] == "pending_dom" for item in rules["actions"].values())


@pytest.mark.parametrize(
    "mutate",
    [
        lambda r: r.update(status="approved"),
        lambda r: r["observed_layout_variant"].update(evidence="ax_observed_only"),
        lambda r: r["observed_layout_variant"].update(title_dom_status="verified"),
        lambda r: r["observed_layout_variant"].update(title_ax_class_prefix_hint="Other-"),
        lambda r: r["observed_layout_variant"].update(x=100),
        lambda r: r["fields"]["title"].update(locator_evidence="source_candidate"),
        lambda r: r["fields"]["body"].update(locator_evidence="source_candidate"),
        lambda r: r["fields"]["cover"].update(locator_evidence="source_candidate"),
        lambda r: r["submit_boundary"].update(locator_evidence="source_candidate"),
        lambda r: r["submit_boundary"].update(count_required=2),
        lambda r: r["submit_boundary"].update(coordinate_allowed=True),
        lambda r: r["submit_boundary"].update(label="存草稿"),
        lambda r: r["actions"]["preview"].update(label="发布"),
        lambda r: r["fields"]["cover"].update(source_tabs=["本地上传", "AI封面"]),
        lambda r: r["fields"]["cover"].update(visible_format_examples=["JPG", "PNG", "GIF"]),
        lambda r: r["fields"]["title"].update(visible_length_hint="0-99字"),
        lambda r: r["fields"]["title"].update(unknown="ignored"),
        lambda r: r["fields"]["cover"].update(confirm_button="确定"),
        lambda r: r["fields"]["cover"].update(confirm_kind="final_submit"),
        lambda r: r["fields"]["cover"].update(visual_readback_status="pending"),
        lambda r: r["submit_boundary"].update(x=700, y=900),
        lambda r: r["submit_boundary"].update(script="document.querySelector('button').click()"),
        lambda r: r["identity"].update(cookie="secret"),
        lambda r: r["routes"].update(editor_path="https://example.invalid/editor"),
    ],
)
def test_same_version_mutation_or_unsafe_rule_is_rejected(
    tmp_path: Path, mutate,
) -> None:
    rules = deepcopy(_raw())
    mutate(rules)
    with pytest.raises(ValueError):
        _load_changed(tmp_path, rules)


def test_duplicate_keys_and_nonfinite_json_are_rejected(tmp_path: Path) -> None:
    source = _RULES.read_text(encoding="utf-8")
    duplicate = tmp_path / "duplicate.json"
    duplicate.write_text(
        source.replace('"platform": "baijiahao",',
                       '"platform": "baijiahao", "platform": "baijiahao",', 1),
        encoding="utf-8",
    )
    with pytest.raises(ValueError):
        load_baijiahao_page_rules(path=duplicate)
    nonfinite = tmp_path / "nonfinite.json"
    nonfinite.write_text(source.replace('"schema_version": 1', '"schema_version": NaN', 1),
                         encoding="utf-8")
    with pytest.raises(ValueError):
        load_baijiahao_page_rules(path=nonfinite)


def test_ready_rule_rejects_unreviewed_promotion() -> None:
    rules = load_baijiahao_page_rules()
    require_baijiahao_page_rules_ready(rules)
    promoted = deepcopy(rules)
    promoted["status"] = "approved"
    with pytest.raises(ValueError):
        require_baijiahao_page_rules_ready(promoted)


def test_rule_file_contains_no_address_secret_script_or_coordinate() -> None:
    serialized = json.dumps(_raw(), ensure_ascii=False).lower()
    for forbidden in (
        "http://", "https://", "cookie", "password", "credential", "secret",
        "javascript:", "<script", "onerror=", "onload=", '"x":', '"y":',
        '"left":', '"top":',
    ):
        assert forbidden not in serialized
