from __future__ import annotations

import asyncio
import hashlib
from pathlib import Path
from typing import Any

import pytest

from app.desktop_agents import (
    BrowserActionGate,
    PlatformPublisherAgent,
    PreflightAgent,
    _register_supported_publishers,
)
from app.desktop_stdio import DesktopRPC
from app.publishers import baijiahao as baijiahao_module
from app.publishers import registry
from app.publishers import sohu as sohu_module
from app.publishers.baijiahao import BaijiahaoPublisher
from app.publishers.csdn import CsdnPublisher
from app.publishers.jianshu import JianshuPublisher
from app.publishers.sohu import SohuPublisher
from app.publishers.toutiao import ToutiaoPublisher, _DraftAPIWatcher
from app.toutiao_list_preflight import ToutiaoListCheck


PLATFORMS = ("toutiao", "csdn", "baijiahao", "jianshu", "sohu")


@pytest.fixture(autouse=True)
def _mock_reviewed_toutiao_lists_for_downstream_rpc_tests(monkeypatch):
    async def clear(_page, _subject_hash, _title):
        return ToutiaoListCheck("clear")

    monkeypatch.setattr("app.desktop_agents.inspect_toutiao_no_duplicate", clear)


class _PublishButton:
    async def count(self) -> int:
        return 1

    async def is_visible(self) -> bool:
        return True

    async def is_enabled(self) -> bool:
        return True

    async def inner_text(self) -> str:
        return "发布"

    async def click(self, *_args: Any, **_kwargs: Any) -> None:
        raise AssertionError("dry-run reached the final publish click")


class _Page:
    def __init__(self, context: "_Identity") -> None:
        self.context = context
        self.url = "about:blank"
        self.closed = False
        self.listeners: dict[str, list[Any]] = {}

    def locator(self, _selector: str) -> _PublishButton:
        return _PublishButton()

    async def add_init_script(self, _script: str) -> None:
        return None

    async def wait_for_load_state(self, *_args: Any, **_kwargs: Any) -> None:
        return None

    async def close(self) -> None:
        self.closed = True

    def is_closed(self) -> bool:
        return self.closed

    def on(self, event: str, callback: Any) -> None:
        self.listeners.setdefault(event, []).append(callback)

    def remove_listener(self, event: str, callback: Any) -> None:
        callbacks = self.listeners.get(event, [])
        if callback in callbacks:
            callbacks.remove(callback)


class _Identity:
    def __init__(self) -> None:
        self.pages: list[_Page] = []

    async def apply_cookies(self, _cookies: Any) -> None:
        return None

    async def new_page(self) -> _Page:
        page = _Page(self)
        self.pages.append(page)
        return page


class _Slot:
    async def adapt_native_window(self, _page: _Page, *, strict: bool = False) -> None:
        assert strict is True


class _Pool:
    available = True

    def __init__(self) -> None:
        self.identity = _Identity()
        self.slot = _Slot()
        self.lease = type(
            "Lease", (), {"context": self.identity, "slot": self.slot}
        )()
        self.discarded: list[Any] = []

    async def acquire(self, *_args: Any, **kwargs: Any):
        assert len(_args) >= 2 and _args[1] == "", "desktop publishing must not receive a server proxy"
        assert kwargs == {"no_viewport": True}
        return self.lease

    async def discard(self, lease: Any) -> None:
        self.discarded.append(lease)

    async def start(self) -> None:
        return None

    async def stop(self) -> None:
        self.available = False


async def _noop(*_args: Any, **_kwargs: Any) -> None:
    return None


async def _true(*_args: Any, **_kwargs: Any) -> bool:
    return True


async def _object(*_args: Any, **_kwargs: Any) -> object:
    return object()


async def _forbidden_final_click(*_args: Any, **_kwargs: Any) -> None:
    raise AssertionError("dry-run reached a final publish click")


def _patch_publisher_dry_run_dependencies(
    monkeypatch: pytest.MonkeyPatch, platform_code: str
) -> type[Any]:
    if platform_code == "toutiao":
        publisher_type = ToutiaoPublisher
        monkeypatch.setattr(_DraftAPIWatcher, "start", lambda _self: None)
        monkeypatch.setattr(_DraftAPIWatcher, "stop", lambda _self: None)
        monkeypatch.setattr(publisher_type, "_install_autosave_toast_guard", _noop)
        monkeypatch.setattr(publisher_type, "_remove_autosave_toast_guard", _noop)
        monkeypatch.setattr(
            publisher_type,
            "_install_editor_optional_config_guard",
            _object,
        )
        monkeypatch.setattr(publisher_type, "_remove_editor_optional_config_guard", _noop)

        async def classify(*_args: Any, **_kwargs: Any):
            return "ok", None

        monkeypatch.setattr(publisher_type, "_classify_page", classify)
        for name in (
            "_warmup_real_input",
            "_wait_for_editor_ready",
            "_dismiss_desktop_notice_and_recover_editor",
            "_dismiss_draft_recovery",
            "_dismiss_toasts",
            "_clear_editor_draft",
            "_check_candidate_editor_controls",
            "_fill_title",
            "_setup_cover",
            "_fill_body",
            "_declare_ai",
            "_select_personal_opinion_declaration",
            "_validate_pre_submit",
        ):
            monkeypatch.setattr(publisher_type, name, _noop)
        monkeypatch.setattr(publisher_type, "_select_cover_radio", _true)
        monkeypatch.setattr(publisher_type, "_has_publish_button", _true)
    elif platform_code == "csdn":
        publisher_type = CsdnPublisher
        for name in (
            "_dismiss_overlays",
            "_guard_login_captcha_ban",
            "_fill_title",
            "_fill_body",
            "_fill_summary",
            "_fill_tags",
        ):
            monkeypatch.setattr(publisher_type, name, _noop)
        monkeypatch.setattr(publisher_type, "_find_publish_button", _object)
    elif platform_code == "baijiahao":
        publisher_type = BaijiahaoPublisher

        async def classify(*_args: Any, **_kwargs: Any):
            return "ok", None

        monkeypatch.setattr(publisher_type, "_classify_page", classify)
        for name in (
            "_dismiss_tour",
            "_ensure_editor_ready",
            "_require_legacy_editor_layout",
            "_fill_title",
            "_upload_cover",
            "_fill_body",
            "_declare_ai",
        ):
            monkeypatch.setattr(publisher_type, name, _noop)
        monkeypatch.setattr(baijiahao_module.bk, "wait_visible", _object)
    elif platform_code == "jianshu":
        publisher_type = JianshuPublisher
        for name in (
            "_dismiss_overlays",
            "_guard_login_captcha_ban",
            "_suppress_file_dialog",
            "_maybe_new_article",
            "_fill_title",
            "_fill_body",
        ):
            monkeypatch.setattr(publisher_type, name, _noop)
        monkeypatch.setattr(publisher_type, "_find_publish_button", _object)
        monkeypatch.setattr(publisher_type, "desktop_validate_saved_body", _noop)
    else:
        publisher_type = SohuPublisher
        for name in (
            "_guard_risk_control",
            "_fill_title",
            "_fill_summary",
            "_upload_cover",
        ):
            monkeypatch.setattr(publisher_type, name, _noop)

        async def fill_body(*_args: Any, **_kwargs: Any):
            return type("BodyWrite", (), {"expected_structure": object()})()

        monkeypatch.setattr(publisher_type, "_fill_body", fill_body)

        async def declaration(*_args: Any, **_kwargs: Any) -> str:
            return "无需声明"

        monkeypatch.setattr(publisher_type, "_select_creation_declaration", declaration)
        monkeypatch.setattr(sohu_module, "_wait_visible_ok", _true)

    monkeypatch.setattr(
        publisher_type, "_click_publish_and_extract", _forbidden_final_click
    )
    return publisher_type


@pytest.mark.asyncio
@pytest.mark.parametrize("platform_code", PLATFORMS)
@pytest.mark.parametrize(
    "final_detail",
    ("", "final_submit_started", "final_submit_continuation", "final_submit_continuation_end"),
)
async def test_fixed_publishers_dry_run_through_rpc_without_checkpoint_or_final_click(
    monkeypatch: pytest.MonkeyPatch,
    tmp_path: Path,
    platform_code: str,
    final_detail: str,
) -> None:
    """Exercise the real RPC, agent orchestration and fixed registry factory."""

    publisher_type = _patch_publisher_dry_run_dependencies(monkeypatch, platform_code)
    _register_supported_publishers()
    assert isinstance(registry.get(platform_code), publisher_type)

    async def install_guard(_self: BrowserActionGate) -> None:
        return None

    async def bootstrap(
        _self: PlatformPublisherAgent, _page: Any, publisher: Any
    ) -> None:
        # Keep this integration test entirely local while retaining the actual
        # publisher object and publish() implementation selected by the registry.
        assert isinstance(publisher, publisher_type)
        if platform_code == "jianshu":
            pool.identity.pages[-1].url = "https://www.jianshu.com/writer#/notebooks/12/notes/34"

    async def establish_baseline(
        _self: PreflightAgent, gate: BrowserActionGate, *_args: Any, **_kwargs: Any
    ) -> None:
        gate._baseline_ready = True

    monkeypatch.setattr(BrowserActionGate, "install", install_guard)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", bootstrap)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", establish_baseline)
    async def complete_editor(_self: BrowserActionGate) -> tuple[bool, bool]:
        return True, True
    monkeypatch.setattr(BrowserActionGate, "_strict_editor_structure", complete_editor)
    monkeypatch.setattr("app.desktop_agents._validate_final_submit_ready", _noop)
    if final_detail:
        async def attempt_final(
            _self: PlatformPublisherAgent,
            _page: Any,
            _request: Any,
            on_step: Any,
            _publisher: Any,
        ) -> Any:
            await on_step("尝试提交", final_detail)
            raise AssertionError("dry-run final callback was accepted")

        monkeypatch.setattr(PlatformPublisherAgent, "publish", attempt_final)

    domain = {
        "toutiao": "toutiao.com",
        "csdn": "csdn.net",
        "baijiahao": "baidu.com",
        "jianshu": "jianshu.com",
        "sohu": "sohu.com",
    }[platform_code]
    article: dict[str, Any] = {
        "id": 91,
        "title": "桌面发布安全灰度测试文章",
        "content": "这是一段只用于本地模拟编辑器的测试正文。" * 20,
        "summary": "本地 dry-run 测试摘要",
        "keywords": ["桌面发布", "安全测试"],
    }
    assets: list[dict[str, Any]] = []
    if platform_code == "baijiahao":
        cover = tmp_path / "cover.png"
        cover.write_bytes(b"local-dry-run-cover")
        digest = hashlib.sha256(cover.read_bytes()).hexdigest()
        article["cover_local_path"] = str(cover)
        assets.append(
            {
                "id": "cover",
                "path": str(cover),
                "sha256": digest,
                "size": cover.stat().st_size,
            }
        )

    pool = _Pool()
    rpc = DesktopRPC(pool)  # type: ignore[arg-type]
    session_id = f"rpc-dry-run-{platform_code}"
    started = await rpc.handle(
        {
            "jsonrpc": "2.0",
            "id": 1,
            "method": "publishStart",
            "params": {
                "sessionId": session_id,
                "platformCode": platform_code,
                "dryRun": True,
                "account": {
                    "id": 7,
                    "platform_code": platform_code,
                        "account_name": "本地模拟账号",
                        "platform_subject_hash": "a" * 64,
                    "cookies": {
                        "domain": domain,
                        "primaryOrigin": f"https://mp.{domain}",
                        "cookies": [
                            {
                                "name": "sessionid",
                                "value": "local-test-account",
                                "domain": f".{domain}",
                            }
                        ],
                    },
                },
                "article": article,
                "assets": assets,
            },
        }
    )
    assert "error" not in started, started

    status: dict[str, Any] = {}
    toutiao_recheck_acked = False
    for _ in range(100):
        response = await rpc.handle(
            {
                "jsonrpc": "2.0",
                "id": 2,
                "method": "publishStatus",
                "params": {"sessionId": session_id, "afterSequence": 0},
            }
        )
        assert "error" not in response, response
        status = response["result"]
        if platform_code == "toutiao" and not toutiao_recheck_acked and any(
            event["eventType"] == "toutiao_system_recheck_requested"
            for event in status["events"]
        ):
            ack = await rpc.handle({
                "jsonrpc": "2.0",
                "id": 3,
                "method": "toutiaoPreflightAck",
                "params": {"sessionId": session_id},
            })
            assert "error" not in ack, ack
            toutiao_recheck_acked = True
        if status["status"] in {"success", "failed", "cancelled"}:
            break
        await asyncio.sleep(0)

    assert status["status"] == ("failed" if final_detail else "success"), status
    if platform_code == "toutiao":
        assert toutiao_recheck_acked
    if final_detail:
        assert status["result"]["errorCode"] == "desktop_pre_submit_validation_failed"
        assert status["result"]["platformPostId"] == ""
    else:
        assert status["result"]["platformPostId"] == "dry-run"
    event_types = [event["eventType"] for event in status["events"]]
    assert event_types.count("editor_ready") == 1
    assert event_types.index("baseline_established") < event_types.index("editor_ready")
    if not final_detail:
        assert event_types.index("editor_ready") < event_types.index("publish_complete")
    assert not any(
        event["eventType"] == "checkpoint_request" for event in status["events"]
    )
    assert status["checkpointRequested"] is False
    assert rpc.publish_agents.session is not None
    assert rpc.publish_agents.session.final_submit_dispatched is False
    assert rpc.publish_agents.session.final_continuation_dispatched is False
    assert rpc.publish_agents.session.gate is not None
    with pytest.raises(RuntimeError, match="模拟发布禁止放行"):
        rpc.publish_agents.session.gate.arm_final_submit()
    assert pool.discarded == [pool.lease]
