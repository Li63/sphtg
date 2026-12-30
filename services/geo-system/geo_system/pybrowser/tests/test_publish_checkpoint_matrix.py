from __future__ import annotations

import ast
from pathlib import Path


_REAL_PUBLISHERS = (
    "baijiahao",
    "toutiao",
    "csdn",
    "jianshu",
    "sohu",
    "weixin_mp",
    "xiaohongshu",
    "smzdm",
    "qiehao",
    "douyin",
    "taojianghu",
    "eastmoney",
    "topnews",
    "lieju",
    "yidian",
    "tonghuashun",
    "netease",
    "bilibili",
    "zhihu",
)

_DESKTOP_PUBLISHERS = ("toutiao", "csdn", "baijiahao", "jianshu", "sohu")


def test_every_online_publisher_pairs_click_and_completion_hooks() -> None:
    publishers = Path(__file__).resolve().parents[1] / "app" / "publishers"
    for module_name in _REAL_PUBLISHERS:
        source = (publishers / f"{module_name}.py").read_text(encoding="utf-8")
        if module_name == "taojianghu":
            assert "before_final_click=bk.note_final_publish_click" in source
            assert "after_final_click=bk.note_final_publish_click_completed" in source
            formkit = (publishers / "formkit.py").read_text(encoding="utf-8")
            assert formkit.count("before_final_click(page)") == formkit.count("after_final_click(page)") > 0
        else:
            clicks = source.count("bk.note_final_publish_click(page)")
            assert clicks == source.count("bk.note_final_publish_click_completed(page)") > 0, module_name


def test_every_routable_publisher_emits_durable_final_submit_checkpoint() -> None:
    publishers = Path(__file__).resolve().parents[1] / "app" / "publishers"
    missing: list[str] = []
    for module_name in _REAL_PUBLISHERS:
        source = (publishers / f"{module_name}.py").read_text(encoding="utf-8")
        tree = ast.parse(source)
        imported_or_defined = "SUBMIT_STATE_FINAL_STARTED" in source or '"final_submit_started"' in source
        emits_checkpoint = any(
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Name)
            and node.func.id == "on_step"
            and len(node.args) >= 2
            and (
                isinstance(node.args[1], ast.Name)
                and node.args[1].id == "SUBMIT_STATE_FINAL_STARTED"
                or isinstance(node.args[1], ast.Constant)
                and node.args[1].value == "final_submit_started"
            )
            for node in ast.walk(tree)
        )
        if not imported_or_defined or not emits_checkpoint:
            missing.append(module_name)
    assert missing == []


def test_every_desktop_publisher_dry_run_returns_before_final_click_path() -> None:
    publishers = Path(__file__).resolve().parents[1] / "app" / "publishers"
    missing: list[str] = []
    for module_name in _DESKTOP_PUBLISHERS:
        tree = ast.parse((publishers / f"{module_name}.py").read_text(encoding="utf-8"))
        publish_flow = None
        dry_run = None
        final_path = None
        for candidate in (
            node for node in ast.walk(tree) if isinstance(node, ast.AsyncFunctionDef)
        ):
            candidate_dry_run = next(
                (
                    node
                    for node in ast.walk(candidate)
                    if isinstance(node, ast.If)
                    and isinstance(node.test, ast.Attribute)
                    and isinstance(node.test.value, ast.Name)
                    and node.test.value.id == "opts"
                    and node.test.attr == "dry_run"
                ),
                None,
            )
            candidate_final_path = next(
                (
                    node
                    for node in ast.walk(candidate)
                    if isinstance(node, ast.Call)
                    and isinstance(node.func, ast.Attribute)
                    and node.func.attr == "_click_publish_and_extract"
                ),
                None,
            )
            if candidate_dry_run is not None and candidate_final_path is not None:
                publish_flow = candidate
                dry_run = candidate_dry_run
                final_path = candidate_final_path
                break
        returns_marker = dry_run is not None and any(
            isinstance(node, ast.keyword)
            and node.arg == "platform_post_id"
            and isinstance(node.value, ast.Constant)
            and node.value.value == "dry-run"
            for node in ast.walk(dry_run)
        )
        if (
            publish_flow is None
            or dry_run is None
            or final_path is None
            or not returns_marker
            or dry_run.lineno >= final_path.lineno
        ):
            missing.append(module_name)
    assert missing == []


def test_every_online_publisher_has_dry_run_branch_before_any_final_checkpoint() -> None:
    publishers = Path(__file__).resolve().parents[1] / "app" / "publishers"
    missing: list[str] = []
    for module_name in _REAL_PUBLISHERS:
        tree = ast.parse((publishers / f"{module_name}.py").read_text(encoding="utf-8"))
        dry_run_lines = [
            node.lineno
            for node in ast.walk(tree)
            if isinstance(node, ast.If)
            and isinstance(node.test, ast.Attribute)
            and isinstance(node.test.value, ast.Name)
            and node.test.value.id == "opts"
            and node.test.attr == "dry_run"
            and any(
                isinstance(child, ast.keyword)
                and child.arg == "platform_post_id"
                and isinstance(child.value, ast.Constant)
                and child.value.value == "dry-run"
                for child in ast.walk(node)
            )
        ]
        checkpoint_lines = [
            node.lineno
            for node in ast.walk(tree)
            if isinstance(node, ast.Call)
            and len(node.args) >= 2
            and (
                isinstance(node.args[1], ast.Name)
                and node.args[1].id == "SUBMIT_STATE_FINAL_STARTED"
                or isinstance(node.args[1], ast.Constant)
                and node.args[1].value == "final_submit_started"
            )
        ]
        if not dry_run_lines or not checkpoint_lines or min(dry_run_lines) >= min(checkpoint_lines):
            missing.append(module_name)
    assert missing == []
