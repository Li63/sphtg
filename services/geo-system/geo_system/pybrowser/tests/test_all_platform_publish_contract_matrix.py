"""Offline contract matrix for every self-media publishing mode.

This file deliberately tests only properties that can be proven without a
platform session: registry/capability ownership, use of the shared body-repair
protocol, and the control-flow boundary that keeps dry-runs before the final
submit checkpoint.  Platform DOM behaviour remains covered by each publisher's
focused tests and by separately authorised dry-runs.
"""

from __future__ import annotations

import ast
from dataclasses import dataclass
from pathlib import Path

import pytest

from app.publishers import browserkit as bk
from app.publishers import registry


_PUBLISHERS = Path(__file__).resolve().parents[1] / "app" / "publishers"


@dataclass(frozen=True)
class PlatformContract:
    code: str
    module: str
    capability: bk.FormatCapability
    body_function: str
    flow_function: str
    # None means that the checkpoint is emitted directly in flow_function.
    final_helper: str | None


PLATFORM_CONTRACTS = (
    PlatformContract("baijiahao", "baijiahao", "rich", "_fill_body", "_run", "_click_publish_and_extract"),
    PlatformContract("toutiao", "toutiao", "rich", "_fill_body", "_run", "_click_publish_and_extract"),
    PlatformContract("zhihu", "zhihu", "rich", "_fill_body", "publish", "_click_publish_and_extract"),
    PlatformContract("csdn", "csdn", "rich", "_fill_body", "publish", "_click_publish_and_extract"),
    PlatformContract("weixin_mp", "weixin_mp", "rich", "_fill_body", "do_publish", "_real_publish"),
    PlatformContract("xiaohongshu", "xiaohongshu", "plain", "_fill_body", "do_publish", None),
    PlatformContract("smzdm", "smzdm", "rich", "_fill_body", "do_publish", None),
    PlatformContract("qiehao", "qiehao", "rich", "_fill_body", "do_publish", None),
    PlatformContract("douyin", "douyin", "plain", "_fill_imagetext_text", "_publish_imagetext", "_click_publish_and_extract"),
    PlatformContract("douyin_article", "douyin", "rich", "_fill_body", "_publish_article", "_click_publish_and_extract"),
    PlatformContract("jianshu", "jianshu", "rich_degraded", "_fill_body", "publish", "_click_publish_and_extract"),
    PlatformContract("sohu", "sohu", "rich_degraded", "_fill_body", "publish", "_click_publish_and_extract"),
    PlatformContract("netease", "netease", "rich_degraded", "_fill_draft_body", "publish", "_click_publish_and_extract"),
    PlatformContract("bilibili", "bilibili", "rich", "_fill_body", "publish", "_click_publish_and_extract"),
    PlatformContract("taojianghu", "taojianghu", "rich", "_repair_tinymce_body", "do_publish", None),
    PlatformContract("eastmoney", "eastmoney", "rich", "_fill_body", "do_publish", None),
    PlatformContract("topnews", "topnews", "rich", "_fill_body", "do_publish", None),
    PlatformContract("lieju", "lieju", "plain", "_repair_plain_body", "_fill_and_validate", None),
    PlatformContract("yidian", "yidian", "rich", "_fill_body", "do_publish", "_submit_article_once"),
    PlatformContract("tonghuashun", "tonghuashun", "rich", "_fill_body", "do_publish", "_submit_article_once"),
)


def _tree(contract: PlatformContract) -> ast.Module:
    return ast.parse(
        (_PUBLISHERS / f"{contract.module}.py").read_text(encoding="utf-8")
    )


def _async_function(tree: ast.AST, name: str) -> ast.AsyncFunctionDef:
    matches = [
        node
        for node in ast.walk(tree)
        if isinstance(node, ast.AsyncFunctionDef) and node.name == name
    ]
    assert len(matches) == 1, f"expected exactly one async function {name!r}"
    return matches[0]


def _is_shared_repair_call(node: ast.AST) -> bool:
    return (
        isinstance(node, ast.Call)
        and isinstance(node.func, ast.Attribute)
        and isinstance(node.func.value, ast.Name)
        and node.func.value.id == "bk"
        and node.func.attr == "execute_body_write_repair"
    )


def _keywords(call: ast.Call) -> dict[str, ast.AST]:
    return {kw.arg: kw.value for kw in call.keywords if kw.arg is not None}


def _is_yidian_preflight_strategy_choice(
    node: ast.AST, body_function: ast.AsyncFunctionDef,
) -> bool:
    """Yidian may omit only its unavailable official-model strategy."""
    if not isinstance(node, ast.IfExp):
        return False
    condition = node.test
    if not (
        isinstance(condition, ast.Compare)
        and isinstance(condition.left, ast.Name)
        and condition.left.id == "model_state"
        and len(condition.ops) == len(condition.comparators) == 1
        and isinstance(condition.ops[0], ast.Eq)
        and isinstance(condition.comparators[0], ast.Constant)
        and condition.comparators[0].value == "unavailable"
    ):
        return False
    selected = node.body
    if not (
        isinstance(selected, ast.Subscript)
        and isinstance(selected.value, ast.Name)
        and selected.value.id == "strategies"
        and isinstance(selected.slice, ast.Slice)
        and isinstance(selected.slice.lower, ast.Constant)
        and selected.slice.lower.value == 1
        and selected.slice.upper is None
        and selected.slice.step is None
        and isinstance(node.orelse, ast.Name)
        and node.orelse.id == "strategies"
    ):
        return False
    assignments = [
        item for item in ast.walk(body_function)
        if isinstance(item, ast.Assign)
        and len(item.targets) == 1
        and isinstance(item.targets[0], ast.Name)
        and item.targets[0].id == "strategies"
    ]
    if len(assignments) != 1 or not isinstance(assignments[0].value, ast.Tuple):
        return False
    strategies = assignments[0].value.elts
    return (
        len(strategies) == 3
        and all(
            isinstance(item, ast.Call)
            and isinstance(item.func, ast.Attribute)
            and isinstance(item.func.value, ast.Name)
            and item.func.value.id == "bk"
            and item.func.attr == "BodyWriteStrategy"
            and item.args
            and isinstance(item.args[0], ast.Constant)
            for item in strategies
        )
        and [item.args[0].value for item in strategies]
        == ["official_model", "insert_html", "dom_range"]
    )


def _is_dry_run_test(node: ast.AST) -> bool:
    return (
        isinstance(node, ast.Attribute)
        and isinstance(node.value, ast.Name)
        and node.value.id == "opts"
        and node.attr == "dry_run"
    )


def _is_checkpoint_call(node: ast.AST) -> bool:
    if not isinstance(node, ast.Call) or len(node.args) < 2:
        return False
    phase = node.args[1]
    return (
        isinstance(phase, ast.Name)
        and phase.id == "SUBMIT_STATE_FINAL_STARTED"
        or isinstance(phase, ast.Constant)
        and phase.value == "final_submit_started"
    )


def _is_self_call(node: ast.AST, method: str) -> bool:
    return (
        isinstance(node, ast.Call)
        and isinstance(node.func, ast.Attribute)
        and isinstance(node.func.value, ast.Name)
        and node.func.value.id == "self"
        and node.func.attr == method
    )


def test_contract_matrix_is_exactly_the_20_documented_platform_modes() -> None:
    expected = {
        "baijiahao": "rich",
        "toutiao": "rich",
        "zhihu": "rich",
        "csdn": "rich",
        "weixin_mp": "rich",
        "xiaohongshu": "plain",
        "smzdm": "rich",
        "qiehao": "rich",
        "douyin": "plain",
        "douyin_article": "rich",
        "jianshu": "rich_degraded",
        "sohu": "rich_degraded",
        "netease": "rich_degraded",
        "bilibili": "rich",
        "taojianghu": "rich",
        "eastmoney": "rich",
        "topnews": "rich",
        "lieju": "plain",
        "yidian": "rich",
        "tonghuashun": "rich",
    }

    assert len(PLATFORM_CONTRACTS) == 20
    assert {item.code: item.capability for item in PLATFORM_CONTRACTS} == expected
    assert dict(bk.PLATFORM_FORMAT_CAPABILITIES) == expected

    registry.autodiscover()
    assert set(registry.known()) == set(expected)
    for item in PLATFORM_CONTRACTS:
        assert registry.get(item.code).code == item.code


@pytest.mark.parametrize("contract", PLATFORM_CONTRACTS, ids=lambda item: item.code)
def test_every_mode_uses_bounded_shared_repair_from_authoritative_source(
    contract: PlatformContract,
) -> None:
    """Prove every mode enters the same fail-closed body-write protocol.

    The test intentionally does not infer that a real third-party editor
    accepts a strategy.  It proves the local integration invariant only; real
    editor behaviour requires the separately authorised online dry-run.
    """

    body_function = _async_function(_tree(contract), contract.body_function)
    calls = [node for node in ast.walk(body_function) if _is_shared_repair_call(node)]
    assert len(calls) == (2 if contract.code == "toutiao" else 1)
    if contract.code == "toutiao":
        fallback = _keywords(calls[1])
        assert "authoritative_source" in fallback
        assert isinstance(fallback.get("capability"), ast.Constant)
        assert fallback["capability"].value == "rich"
        assert isinstance(fallback.get("strategies"), ast.Tuple)
        assert len(fallback["strategies"].elts) == 1
    keywords = _keywords(calls[0])

    capability = keywords.get("capability")
    assert isinstance(capability, ast.Constant)
    assert capability.value == contract.capability
    assert "authoritative_source" in keywords
    assert "save_draft" not in keywords
    assert "reload_draft" not in keywords
    assert "require_draft_reload" not in keywords

    strategies = keywords.get("strategies")
    if contract.code == "yidian":
        assert _is_yidian_preflight_strategy_choice(strategies, body_function)
    elif contract.code == "douyin_article":
        # The article writer conditionally adds its official model strategy,
        # then freezes the bounded list before entering the shared executor.
        assert isinstance(strategies, ast.Call)
        assert isinstance(strategies.func, ast.Name) and strategies.func.id == "tuple"
        assert len(strategies.args) == 1 and isinstance(strategies.args[0], ast.Name)
        assert strategies.args[0].id == "strategies" and not strategies.keywords
    else:
        assert isinstance(strategies, (ast.Tuple, ast.List, ast.Name))
        if isinstance(strategies, (ast.Tuple, ast.List)):
            assert 1 <= len(strategies.elts) <= 3


@pytest.mark.parametrize("contract", PLATFORM_CONTRACTS, ids=lambda item: item.code)
def test_every_mode_dry_run_returns_before_checkpoint_or_final_helper(
    contract: PlatformContract,
) -> None:
    """Statically prove the dry-run branch cannot fall through to submission.

    Final-submit at-most-once and checkpoint-timeout-to-unknown are runtime
    properties tested in ``test_publish_submit_latch.py``.  Here we verify the
    platform-specific side of the boundary for all 20 modes.
    """

    flow = _async_function(_tree(contract), contract.flow_function)
    dry_runs = [
        node
        for node in ast.walk(flow)
        if isinstance(node, ast.If) and _is_dry_run_test(node.test)
    ]
    assert len(dry_runs) == 1
    dry_run = dry_runs[0]

    # The branch must visibly identify its non-submitting result and terminate;
    # it may contain validation calls, but never a checkpoint/final helper.
    assert isinstance(dry_run.body[-1], ast.Return)
    assert any(
        isinstance(node, ast.Constant) and node.value == "dry-run"
        for node in ast.walk(dry_run)
    )
    assert not any(_is_checkpoint_call(node) for node in ast.walk(dry_run))
    if contract.final_helper is not None:
        assert not any(
            _is_self_call(node, contract.final_helper) for node in ast.walk(dry_run)
        )

    boundary_end = dry_run.end_lineno or dry_run.lineno
    if contract.final_helper is None:
        final_actions = [
            node
            for node in ast.walk(flow)
            if _is_checkpoint_call(node) and node.lineno > boundary_end
        ]
    else:
        final_actions = [
            node
            for node in ast.walk(flow)
            if _is_self_call(node, contract.final_helper) and node.lineno > boundary_end
        ]
    assert final_actions, "real-submit path must remain strictly after dry-run return"
