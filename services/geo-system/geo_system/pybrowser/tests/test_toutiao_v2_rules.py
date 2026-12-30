from __future__ import annotations

import copy
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app import toutiao_postsubmit
from app.publishers import toutiao as mod
from app.publishers.platform_rules_v2 import load_platform_rules_v2
from app.publishers.toutiao import ToutiaoPublisher
from app.publishers import browserkit as bk
from app.schemas import Account, Article, PublishOpts
from app.toutiao_subject import hash_toutiao_subject


VERSION = "v2.20261209.1"
SUBJECT = hash_toutiao_subject("12345")
TITLE = "头条 v2 规则"


@pytest.mark.asyncio
async def test_v2_rules_load_and_activate() -> None:
    publisher = ToutiaoPublisher()
    class StopAfterActivation(Exception):
        pass
    publisher._install_editor_optional_config_guard = AsyncMock(
        side_effect=StopAfterActivation,
    )
    publisher._expected_candidate_account = "作者"
    publisher._expected_candidate_subject_hash = ""
    with pytest.raises(StopAfterActivation):
        await publisher._run(
            object(), Article(title=TITLE, content="正文"),
            PublishOpts(page_rules_version=VERSION),
        )
    assert publisher._v2_rules_enabled and publisher._online_rules_enabled
    assert publisher._candidate_page_rules == load_platform_rules_v2("toutiao")
    assert publisher.articles_url.endswith("/profile_v4/graphic/articles")


@pytest.mark.asyncio
async def test_confirmation_not_required_keeps_preview_signed_success(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._v2_rules_enabled = publisher._online_rules_enabled = True
    publisher._candidate_page_rules = load_platform_rules_v2("toutiao")
    publisher._watcher = SimpleNamespace(
        publish_last={"code": 0, "pgc_id": "987654"}, publish_calls=1,
        final_submit_phase="preview", wait_for_publish_outcome=AsyncMock(),
    )
    publisher._classify_page = AsyncMock(return_value=("ok", None))
    publisher._real_click_publish_confirm = AsyncMock(return_value=False)
    publisher._visible_publish_feedback_texts = AsyncMock(return_value=[])
    monkeypatch.setattr(mod.bk, "mark_final_request_status", lambda *_args: None)
    monkeypatch.setattr(mod.bk, "mark_final_receipt_status", lambda *_args: None)

    assert await publisher._detect_result_and_extract(object(), TITLE) == (
        "https://www.toutiao.com/item/987654/"
    )
    assert publisher._submission_receipt == "publish_api_accepted"


@pytest.mark.asyncio
async def test_v2_cover_upload_failure_falls_back_to_no_cover() -> None:
    publisher = ToutiaoPublisher()
    publisher._v2_rules_enabled = publisher._online_rules_enabled = True
    publisher._candidate_page_rules = load_platform_rules_v2("toutiao")
    publisher._upload_cover = AsyncMock(side_effect=RuntimeError("upload failed"))
    publisher._dismiss_desktop_notice = AsyncMock()
    publisher._dismiss_toasts = AsyncMock()
    publisher._dismiss_ai_assistant_drawer = AsyncMock()
    publisher._dismiss_cover_drawer = AsyncMock(return_value=True)
    publisher._cover_account_state = AsyncMock(return_value=("no_strong_signal", None))
    publisher._select_cover_radio = AsyncMock(return_value=True)

    page = object()
    await publisher._setup_cover(page, "/tmp/cover.png")
    publisher._select_cover_radio.assert_awaited_once_with(page, "无封面", 30.0)


def test_v2_multi_paragraph_quote_uses_text_and_image_readback_not_strict_wrapper() -> None:
    publisher = ToutiaoPublisher()
    publisher._v2_rules_enabled = True
    publisher._candidate_page_rules = load_platform_rules_v2("toutiao")
    expected = bk.StructureSummary(text_length=30, paragraph=3, blockquote=1, image=2)
    actual = bk.StructureSummary(text_length=30, paragraph=5, blockquote=1, image=2)
    assert not publisher._strict_quote_wrapper_enabled()
    assert publisher._relaxed_structure_readback(expected, actual)


def _v2_observation(*, other_time: str) -> dict:
    return {
        "ready": True,
        "profile_paths": ["/c/user/12345/", "/c/user/12345/"],
        "rows": [
            {
                "title_count": 1, "title": "无关文章", "state_count": 1,
                "state": "未通过", "post_id": "111111", "time": other_time,
            },
            {
                "title_count": 1, "title": TITLE, "state_count": 1,
                "state": "审核中", "post_id": "987654", "time": "刚刚",
            },
        ],
    }


class _Page:
    url = "https://mp.toutiao.com/profile_v4/graphic/articles"

    def __init__(self) -> None:
        self.snapshots = [_v2_observation(other_time="刚刚"), _v2_observation(other_time="1分钟前")]

    async def evaluate(self, _script: str) -> dict:
        return copy.deepcopy(self.snapshots.pop(0))


@pytest.mark.asyncio
async def test_v2_postsubmit_accepts_new_account_without_pager_and_ignores_other_rows() -> None:
    assert await toutiao_postsubmit.classify_first_page(
        _Page(), subject_hash=SUBJECT, post_id="987654", title=TITLE,
        v2_rules=load_platform_rules_v2("toutiao"),
    )


@pytest.mark.asyncio
async def test_v1_and_empty_versions_remain_outside_v2_mode() -> None:
    publisher = ToutiaoPublisher()
    publisher._run = AsyncMock(return_value="legacy")
    page = SimpleNamespace(on=lambda *_args: None, remove_listener=lambda *_args: None)
    assert await publisher.publish(
        page, Account(id=1, platform_code="toutiao"),
        Article(title=TITLE, content="正文"), PublishOpts(),
    ) == "legacy"
    assert not publisher._v2_rules_enabled and not publisher._online_rules_enabled


def test_toutiao_v2_postsubmit_rejects_historical_same_title_with_different_post_id():
    from app.toutiao_postsubmit import _matched_v2
    from app.toutiao_subject import hash_toutiao_subject

    subject_hash = hash_toutiao_subject("1234567890")
    obs = {
        "ready": True,
        "profile_paths": ["/c/user/1234567890/"],
        "rows": [
            {
                "title": "相同标题的文章",
                "title_count": 1,
                "state": "已发布",
                "state_count": 1,
                "post_id": "111111",
            }
        ],
    }
    assert _matched_v2(obs, subject_hash, "987654", "相同标题的文章") is False
    obs["rows"][0]["post_id"] = "987654"
    assert _matched_v2(obs, subject_hash, "987654", "相同标题的文章") is True


@pytest.mark.asyncio
async def test_toutiao_v2_consumes_preview_receipt_before_probing_confirm(monkeypatch):
    from unittest.mock import AsyncMock
    from app.publishers.toutiao import ToutiaoPublisher, _DraftAPIWatcher
    from app.publishers.platform_rules_v2 import load_platform_rules_v2

    pub = ToutiaoPublisher()
    pub._v2_rules_enabled = True
    pub._online_rules_enabled = True
    pub._candidate_page_rules = load_platform_rules_v2("toutiao", version="v2.20261209.1")
    watcher = _DraftAPIWatcher(object())
    watcher.arm_final_submit("preview")
    watcher.publish_last = {"code": 0, "pgc_id": "987654"}
    watcher.publish_calls = 1
    pub._watcher = watcher

    pub._classify_page = AsyncMock(return_value=("", None))
    confirm_mock = AsyncMock(return_value=True)
    pub._real_click_publish_confirm = confirm_mock
    pub._visible_publish_feedback_texts = AsyncMock(return_value=[])

    url = await pub._detect_result_and_extract(object(), "测试标题", [], on_step=None)
    assert url == "https://www.toutiao.com/item/987654/"
    assert pub._submission_receipt == "publish_api_accepted"
    assert pub._accepted_post_id == "987654"
    confirm_mock.assert_not_awaited()
    assert watcher.final_submit_phase == "preview"
