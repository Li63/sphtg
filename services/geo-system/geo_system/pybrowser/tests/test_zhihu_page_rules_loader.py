"""Zhihu rule data cannot smuggle executable actions or silent baseline edits."""

from __future__ import annotations

import json
from copy import deepcopy
from pathlib import Path

import pytest

from app.publishers.zhihu_page_rules import load_zhihu_page_rules


_RULES = Path(__file__).parents[1] / "app" / "publishers" / "platform_rules" / "zhihu.json"
_LEGACY_COVER_RULES = Path(__file__).parent / "fixtures" / "zhihu_rules_2026-11-26.2.json"


def _read() -> dict:
    return json.loads(_LEGACY_COVER_RULES.read_text(encoding="utf-8"))


def _load(tmp_path: Path, data: dict) -> dict:
    path = tmp_path / "candidate.json"
    path.write_text(json.dumps(data, ensure_ascii=False), encoding="utf-8")
    return load_zhihu_page_rules(path=path)


def test_zhihu_rules_are_candidate_data_only() -> None:
    rules = load_zhihu_page_rules(path=_LEGACY_COVER_RULES)
    assert rules["status"] == "candidate"
    assert rules["rules_version"] == "2026-11-26.2"
    assert rules["routes"] == {
        "editor_path": "/write",
        "saved_editor_path_shape": "/p/<opaque>/edit",
    }
    assert rules["fields"]["cover"]["readback_evidence"] == "pending_write"
    assert rules["fields"]["cover"]["fill_order"] == "before_title"
    assert rules["fields"]["cover"]["route_after_file_before_title"] == (
        "may_autosave_to_saved_editor"
    )
    assert rules["fields"]["cover"]["saved_variant"] == {
        "owner_locator": "label.UploadPicture-wrapper",
        "container_relation": "parent",
        "placeholder_icon_locator": "img.css-1n3bltk",
        "placeholder_image_evidence": "non_zhimg_host",
        "preview_scope": "parent_loaded_zhimg",
    }
    assert rules["fields"]["cover"]["saved_visible_variant"] == {
        "owner_locator": "label.UploadPicture-wrapper:visible",
        "container_relation": "parent",
        "placeholder_icon_count": 0,
        "preview_scope": "parent_loaded_zhimg",
    }
    assert rules["fields"]["body_image_upload"] == {
        "modal_locator": ".Modal-content:visible",
        "input_locator": 'input[type="file"][accept*="image"]',
        "locator_evidence": "current_image_dialog_dom",
        "count": 1,
    }
    assert rules["submit_boundary"]["coordinate_allowed"] is False
    assert rules["submit_boundary"]["kind"] == "potential_final_submit"
    serialized = json.dumps(rules, ensure_ascii=False).lower()
    for forbidden in ("http://", "https://", "cookie", "password", "credential", "javascript:"):
        assert forbidden not in serialized


@pytest.mark.parametrize("change", [
    lambda d: d.update({"actions": ["click_publish"]}),
    lambda d: d["submit_boundary"].update({"coordinate_allowed": True}),
    lambda d: d["fields"]["image_toolbar"].update({"locator": "button[aria-label='发布']:visible"}),
])
def test_zhihu_rules_reject_actions_and_wrong_controls(tmp_path: Path, change) -> None:
    rules = deepcopy(_read())
    change(rules)
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_rules_reject_unknown_version_and_selector_change(tmp_path: Path) -> None:
    rules = json.loads(_RULES.read_text(encoding="utf-8"))
    rules["fields"]["title"]["locator"] = "textarea.Input[placeholder*='标题'].new:visible"
    with pytest.raises(ValueError):
        _load(tmp_path, rules)
    rules["rules_version"] = "2026-11-26.4"
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_previous_cover_autosave_version_remains_loadable(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    rules["rules_version"] = "2026-11-26.1"
    del rules["fields"]["body_image_upload"]
    assert _load(tmp_path, rules)["rules_version"] == "2026-11-26.1"


@pytest.mark.parametrize("field,value", [
    ("modal_locator", ".PostEditor:visible"),
    ("input_locator", 'input[type="file"]'),
    ("locator_evidence", "current_editor_dom"),
    ("count", 2),
])
def test_zhihu_body_image_modal_contract_rejects_unreviewed_scope(
    tmp_path: Path, field: str, value: object,
) -> None:
    rules = deepcopy(_read())
    rules["fields"]["body_image_upload"][field] = value
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_body_image_modal_contract_is_required(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    del rules["fields"]["body_image_upload"]
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


@pytest.mark.parametrize("fill_order", ["after_title", "", None])
def test_zhihu_current_rules_reject_wrong_cover_fill_order(
    tmp_path: Path, fill_order: object,
) -> None:
    rules = deepcopy(_read())
    rules["fields"]["cover"]["fill_order"] = fill_order
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_current_rules_require_cover_order_and_frozen_fingerprint(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    del rules["fields"]["cover"]["fill_order"]
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


@pytest.mark.parametrize("value", ["stay_on_write", "", None])
def test_zhihu_current_rules_reject_wrong_cover_autosave_policy(
    tmp_path: Path, value: object,
) -> None:
    rules = deepcopy(_read())
    rules["fields"]["cover"]["route_after_file_before_title"] = value
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_current_rules_require_placeholder_host_evidence(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    del rules["fields"]["cover"]["saved_variant"]["placeholder_image_evidence"]
    with pytest.raises(ValueError):
        _load(tmp_path, rules)

    rules = deepcopy(_read())
    rules["fields"]["cover"]["readback_evidence"] = "current_editor_write"
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


@pytest.mark.parametrize("shape", [
    "/p/*/edit", "/write/<opaque>", "/p/<opaque>/publish",
    "https://zhuanlan.zhihu.com/p/<opaque>/edit",
])
def test_zhihu_saved_editor_route_shape_is_fixed(tmp_path: Path, shape: str) -> None:
    rules = deepcopy(_read())
    rules["routes"]["saved_editor_path_shape"] = shape
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_saved_editor_route_is_required_from_new_version(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    del rules["routes"]["saved_editor_path_shape"]
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_original_baseline_remains_loadable(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    rules["rules_version"] = "2026-11-25.1"
    del rules["fields"]["body_image_upload"]
    del rules["fields"]["cover"]["fill_order"]
    del rules["fields"]["cover"]["route_after_file_before_title"]
    del rules["routes"]["saved_editor_path_shape"]
    del rules["fields"]["cover"]["saved_variant"]
    del rules["fields"]["cover"]["saved_visible_variant"]
    assert _load(tmp_path, rules)["routes"] == {"editor_path": "/write"}


def test_zhihu_previous_saved_route_version_remains_loadable(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    rules["rules_version"] = "2026-11-25.2"
    del rules["fields"]["body_image_upload"]
    del rules["fields"]["cover"]["fill_order"]
    del rules["fields"]["cover"]["route_after_file_before_title"]
    del rules["fields"]["cover"]["saved_variant"]
    del rules["fields"]["cover"]["saved_visible_variant"]
    assert _load(tmp_path, rules)["rules_version"] == "2026-11-25.2"


@pytest.mark.parametrize("key,value", [
    ("owner_locator", "label.UploadPicture-wrapper:visible"),
    ("owner_locator", "input.UploadPicture-input"),
    ("container_relation", "ancestor"),
    ("placeholder_icon_locator", "img.other"),
    ("placeholder_icon_locator", "img.css-1n3bltk:visible"),
    ("preview_scope", "whole_page_zhimg"),
])
def test_zhihu_saved_cover_variant_rejects_wrong_scope(
    tmp_path: Path, key: str, value: str,
) -> None:
    rules = deepcopy(_read())
    rules["fields"]["cover"]["saved_variant"][key] = value
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_saved_cover_variant_required_after_v3(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    del rules["fields"]["cover"]["saved_variant"]
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_v4_cover_variant_cannot_change_without_version_bump(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    rules["fields"]["title"]["locator"] = "textarea.Input[placeholder*='标题'].new:visible"
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_hidden_cover_version_remains_loadable(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    rules["rules_version"] = "2026-11-25.3"
    del rules["fields"]["body_image_upload"]
    del rules["fields"]["cover"]["fill_order"]
    del rules["fields"]["cover"]["route_after_file_before_title"]
    del rules["fields"]["cover"]["saved_variant"]["placeholder_image_evidence"]
    del rules["fields"]["cover"]["saved_visible_variant"]
    assert _load(tmp_path, rules)["rules_version"] == "2026-11-25.3"


@pytest.mark.parametrize("key,value", [
    ("owner_locator", "label.UploadPicture-wrapper"),
    ("owner_locator", "input.UploadPicture-input:visible"),
    ("container_relation", "ancestor"),
    ("placeholder_icon_count", 1),
    ("placeholder_icon_count", False),
    ("preview_scope", "whole_page_zhimg"),
])
def test_zhihu_saved_visible_cover_variant_rejects_wrong_scope(
    tmp_path: Path, key: str, value: object,
) -> None:
    rules = deepcopy(_read())
    rules["fields"]["cover"]["saved_visible_variant"][key] = value
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_zhihu_saved_visible_cover_variant_is_required(tmp_path: Path) -> None:
    rules = deepcopy(_read())
    del rules["fields"]["cover"]["saved_visible_variant"]
    with pytest.raises(ValueError):
        _load(tmp_path, rules)


def test_current_plain_text_rules_are_frozen_and_media_free(tmp_path: Path) -> None:
    rules = load_zhihu_page_rules()
    assert rules["rules_version"] == "2026-11-26.3"
    assert set(rules["fields"]) == {"title", "body"}
    assert rules["fields"]["body"]["readback"] == "exact_normalized_visible_text"
    for forbidden in ("cover", "body_image_upload", "image_toolbar", "quote_toolbar"):
        assert forbidden not in rules["fields"]

    changed = deepcopy(rules)
    changed["fields"]["body"]["readback"] = "length_only"
    with pytest.raises(ValueError):
        _load(tmp_path, changed)
