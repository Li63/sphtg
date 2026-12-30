"""A reviewed Toutiao page-label revision must be maintainable in JSON."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from app.publishers.page_rules import load_toutiao_page_rules


_RULE_FILE = (
    Path(__file__).parents[1] / "app" / "publishers" / "platform_rules"
    / "toutiao-2026-11-27.2.json"
)


def _write_revision(tmp_path: Path, *, version: str) -> Path:
    rules = json.loads(_RULE_FILE.read_text(encoding="utf-8"))
    rules["rules_version"] = version
    rules["fields"]["cover"]["visible_labels"] = [
        "单张封面", "三张封面", "不展示封面",
    ]
    rules["fields"]["declarations"]["personal_opinion_label"] = "个人观点声明"
    rules["fields"]["declarations"]["ai_label"] = "AI 内容声明"
    path = tmp_path / "revised.json"
    path.write_text(json.dumps(rules, ensure_ascii=False), encoding="utf-8")
    return path


def test_bounded_label_rename_requires_higher_rule_version(tmp_path: Path) -> None:
    with pytest.raises(ValueError):
        load_toutiao_page_rules(path=_write_revision(tmp_path, version="2026-11-27.2"))
    revised = load_toutiao_page_rules(
        path=_write_revision(tmp_path, version="2026-11-27.3")
    )
    assert revised["fields"]["cover"]["visible_labels"][2] == "不展示封面"
    assert revised["fields"]["declarations"]["ai_label"] == "AI 内容声明"


def test_known_cover_labels_cannot_be_reordered(tmp_path: Path) -> None:
    rules = json.loads(_RULE_FILE.read_text(encoding="utf-8"))
    rules["rules_version"] = "2026-11-27.3"
    rules["fields"]["cover"]["visible_labels"] = ["无封面", "三图", "单图"]
    path = tmp_path / "reordered.json"
    path.write_text(json.dumps(rules, ensure_ascii=False), encoding="utf-8")
    with pytest.raises(ValueError):
        load_toutiao_page_rules(path=path)
