"""Schema-version 2 platform rules stay editable inside a strict safety shell."""

from __future__ import annotations

import json
from copy import deepcopy
from pathlib import Path

import pytest

from app.api import publish as publish_api
from app.publishers.platform_rules_v2 import (
    SUPPORTED_V2_PLATFORMS,
    V2_VERSION_RE,
    is_v2_rules_version,
    load_platform_rules_v2,
)


_RULES_DIRECTORY = (
    Path(__file__).parents[1] / "app" / "publishers" / "platform_rules"
)
_VERSION = "v2.20261209.1"
_TOP_LEVEL_KEYS = {
    "schema_version",
    "platform",
    "rules_version",
    "status",
    "routes",
    "timeouts",
    "steps",
    "selectors",
    "labels",
    "policies",
    "platform_specific",
}


def _raw(platform: str) -> dict:
    return json.loads(
        (_RULES_DIRECTORY / f"{platform}.v2.json").read_text(encoding="utf-8")
    )


def _write_rules(tmp_path: Path, platform: str, rules: dict) -> Path:
    path = tmp_path / f"{platform}.v2.json"
    path.write_text(json.dumps(rules, ensure_ascii=False), encoding="utf-8")
    return path


@pytest.mark.parametrize("platform", sorted(SUPPORTED_V2_PLATFORMS))
def test_each_platform_v2_rule_loads_with_complete_sections(platform: str) -> None:
    rules = load_platform_rules_v2(platform)
    assert set(rules) == _TOP_LEVEL_KEYS
    assert (rules["schema_version"], rules["platform"]) == (2, platform)
    assert (rules["rules_version"], rules["status"]) == (_VERSION, "active")
    for section in (
        "routes",
        "timeouts",
        "steps",
        "selectors",
        "labels",
        "policies",
        "platform_specific",
    ):
        assert isinstance(rules[section], dict)
        assert rules[section]
    assert rules["timeouts"]["post_submit_observation_s"] in {60, 90, 120}


def test_v2_version_contract_is_open_to_future_dated_releases() -> None:
    assert V2_VERSION_RE.pattern == r"^v2\.\d{8}\.[1-9]\d*$"
    assert is_v2_rules_version(_VERSION)
    assert is_v2_rules_version("v2.20261215.2")
    for invalid in ("2.20261209.1", "v2.20261209.0", "v2.20261209", ""):
        assert not is_v2_rules_version(invalid)


def test_safe_selector_label_and_timeout_changes_need_no_code_change(
    tmp_path: Path,
) -> None:
    changed = deepcopy(_raw("sohu"))
    changed["selectors"]["title"].insert(
        0, "input.editor-title[placeholder*=\"标题\"]:visible"
    )
    changed["labels"]["management_entry"].append("发表文章")
    changed["timeouts"]["field_s"] = 35.5

    loaded = load_platform_rules_v2(
        "sohu", path=_write_rules(tmp_path, "sohu", changed)
    )
    assert loaded["selectors"]["title"][0].startswith("input.editor-title")
    assert loaded["labels"]["management_entry"][-1] == "发表文章"
    assert loaded["timeouts"]["field_s"] == 35.5


@pytest.mark.parametrize(
    "mutate",
    [
        lambda rules: rules["selectors"]["title"].insert(
            0, "javascript:document.body"
        ),
        lambda rules: rules["routes"].update(
            editor_path="https://example.invalid/editor"
        ),
        lambda rules: rules["platform_specific"].update(cookie="value"),
        lambda rules: rules["platform_specific"].update(x=100),
        lambda rules: rules["timeouts"].update(field_s=999),
        lambda rules: rules.update(platform="zhihu"),
    ],
)
def test_unsafe_or_cross_platform_mutations_are_rejected(
    tmp_path: Path, mutate,
) -> None:
    changed = deepcopy(_raw("sohu"))
    mutate(changed)
    with pytest.raises(ValueError):
        load_platform_rules_v2(
            "sohu", path=_write_rules(tmp_path, "sohu", changed)
        )


def test_duplicate_keys_and_nonfinite_numbers_are_rejected(tmp_path: Path) -> None:
    source = (_RULES_DIRECTORY / "sohu.v2.json").read_text(encoding="utf-8")
    duplicate = tmp_path / "duplicate.json"
    duplicate.write_text(
        source.replace(
            '"platform": "sohu",',
            '"platform": "sohu", "platform": "sohu",',
            1,
        ),
        encoding="utf-8",
    )
    with pytest.raises(ValueError):
        load_platform_rules_v2("sohu", path=duplicate)

    nonfinite = tmp_path / "nonfinite.json"
    nonfinite.write_text(
        source.replace('"field_s": 20', '"field_s": NaN', 1),
        encoding="utf-8",
    )
    with pytest.raises(ValueError):
        load_platform_rules_v2("sohu", path=nonfinite)


def test_one_platform_copy_is_isolated_from_the_other_rules(tmp_path: Path) -> None:
    baselines = {
        platform: load_platform_rules_v2(platform)
        for platform in SUPPORTED_V2_PLATFORMS
    }
    changed = deepcopy(baselines["sohu"])
    changed["timeouts"]["post_submit_observation_s"] = 45
    loaded = load_platform_rules_v2(
        "sohu", path=_write_rules(tmp_path, "sohu", changed)
    )
    assert loaded["timeouts"]["post_submit_observation_s"] == 45
    assert load_platform_rules_v2("sohu") == baselines["sohu"]
    for platform in SUPPORTED_V2_PLATFORMS - {"sohu"}:
        assert load_platform_rules_v2(platform) == baselines[platform]


def test_versioned_rule_is_preferred_and_default_must_match_requested_version(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    destination = tmp_path / "app" / "publishers" / "platform_rules"
    destination.mkdir(parents=True)
    default = deepcopy(_raw("sohu"))
    versioned = deepcopy(default)
    versioned["rules_version"] = "v2.20261215.2"
    versioned["timeouts"]["post_submit_observation_s"] = 45
    (destination / "sohu.v2.json").write_text(
        json.dumps(default, ensure_ascii=False), encoding="utf-8"
    )
    (destination / "sohu-v2.20261215.2.json").write_text(
        json.dumps(versioned, ensure_ascii=False), encoding="utf-8"
    )
    monkeypatch.setattr(
        "app.publishers.platform_rules_v2.sys._MEIPASS",
        str(tmp_path),
        raising=False,
    )

    assert load_platform_rules_v2(
        "sohu", version="v2.20261215.2"
    )["timeouts"]["post_submit_observation_s"] == 45
    with pytest.raises(ValueError):
        load_platform_rules_v2("sohu", version="v2.20261216.1")
    assert load_platform_rules_v2(
        "sohu",
        version="v2.20261216.1",
        path=destination / "sohu.v2.json",
    )["rules_version"] == _VERSION


@pytest.mark.parametrize(
    "checker,platform,legacy_version",
    [
        (publish_api._requires_toutiao_subject_binding, "toutiao", "2026-12-06.2"),
        (publish_api._requires_baijia_subject_binding, "baijiahao", "2026-12-06.10"),
        (publish_api._requires_sohu_child_binding, "sohu", "2026-12-06.2"),
    ],
)
def test_binding_hooks_accept_current_and_future_v2_without_changing_v1(
    checker, platform: str, legacy_version: str,
) -> None:
    assert checker(platform, legacy_version, False)
    assert not checker(platform, legacy_version, True)
    assert not checker(platform, "2026-01-01.1", False)
    for version in (_VERSION, "v2.20261215.2"):
        assert checker(platform, version, False)
        assert not checker(platform, version, True)
        assert not checker("zhihu", version, False)


def test_reviewed_timeout_reads_v2_rules_and_preserves_legacy_windows(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    assert publish_api._reviewed_observation_timeout("sohu", _VERSION) == 90.0
    assert publish_api._reviewed_observation_timeout("baijiahao", _VERSION) == 60.0
    assert publish_api._reviewed_observation_timeout("zhihu", _VERSION) == 60.0
    assert publish_api._reviewed_observation_timeout("toutiao", _VERSION) == 120.0

    calls: list[tuple[str, str | None]] = []

    def future_rules(platform: str, *, version: str | None = None, path=None) -> dict:
        calls.append((platform, version))
        return {"timeouts": {"post_submit_observation_s": 75}}

    monkeypatch.setattr(publish_api, "load_platform_rules_v2", future_rules)
    assert publish_api._reviewed_observation_timeout(
        "toutiao", "v2.20261215.2"
    ) == 75.0
    assert calls == [("toutiao", "v2.20261215.2")]

    assert publish_api._reviewed_observation_timeout(
        "toutiao", "2026-12-06.1"
    ) == 150.0
    assert publish_api._reviewed_observation_timeout(
        "sohu", "2026-12-06.2"
    ) == 120.0
    assert publish_api._reviewed_observation_timeout(
        "baijiahao", "2026-12-06.10"
    ) == 30.0
    assert publish_api._reviewed_observation_timeout(
        "zhihu", "2026-11-26.3"
    ) == 30.0


@pytest.mark.asyncio
async def test_sohu_v2_missing_navigation_uses_bounded_diagnostic() -> None:
    class Publisher:
        _online_page_rules = {"rules_version": _VERSION}

        async def _record_post_submit_unknown(self, _page) -> dict:
            return {"sohuResult": "review_pending"}

    diagnostic = await publish_api._record_missing_navigation(
        Publisher(), object(), "sohu"
    )
    assert diagnostic is not None
    assert diagnostic.sohu_result == "review_pending"


def test_v2_security_hardening_rejects_cross_platform_routes_coords_xss_and_external_selectors():
    import copy
    from app.publishers.platform_rules_v2 import validate_platform_rules_v2
    base = load_platform_rules_v2("sohu", version="v2.20261209.1")

    cross_route = copy.deepcopy(base)
    cross_route["routes"]["editor_path"] = "/profile_v4/graphic/publish"
    with pytest.raises(ValueError):
        validate_platform_rules_v2(cross_route, expected_platform="sohu")

    coord_key = copy.deepcopy(base)
    coord_key["platform_specific"]["click_x"] = 100
    with pytest.raises(ValueError):
        validate_platform_rules_v2(coord_key, expected_platform="sohu")

    event_xss = copy.deepcopy(base)
    event_xss["labels"]["submit"] = ["发布 onclick=alert(1)"]
    with pytest.raises(ValueError):
        validate_platform_rules_v2(event_xss, expected_platform="sohu")

    ext_sel = copy.deepcopy(base)
    ext_sel["selectors"]["submit"] = ["a[href*='https://evil.example']"]
    with pytest.raises(ValueError):
        validate_platform_rules_v2(ext_sel, expected_platform="sohu")

    bad_steps = copy.deepcopy(base)
    bad_steps["steps"]["on_optional_failure"] = "ignore_everything"
    with pytest.raises(ValueError):
        validate_platform_rules_v2(bad_steps, expected_platform="sohu")
