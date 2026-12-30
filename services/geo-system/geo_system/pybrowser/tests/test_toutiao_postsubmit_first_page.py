"""The accepted publish ID must be present on a stable loaded first page."""

from __future__ import annotations

import copy
from unittest.mock import AsyncMock

import pytest

from app import toutiao_postsubmit as proof
from app.post_submit_navigation import (
    NavigationEvidence,
    PostSubmitNavigationObserver,
    install_observer,
    note_final_publish_click,
    reset_observer,
)
from app.publishers import toutiao as publisher_module
from app.publishers.toutiao import ToutiaoPublisher
from app.schemas import Article
from app.toutiao_subject import hash_toutiao_subject

SUBJECT = hash_toutiao_subject("12345")
TITLE = "只读结果核验样例"
ROUTE = "https://mp.toutiao.com/profile_v4/graphic/articles"


def observation(*, post_id: str = "987654", title: str = TITLE,
                state: str = "已发布", profile: str = "/c/user/12345/") -> dict:
    return {
        "ready": True, "accounts": 1, "profile_path": profile,
        "roots": 1, "lists": 1, "pagers": 1,
        "active": 1, "active_text": "1", "card_count": 2,
        "rows": [
            {"title_count": 1, "title": title, "time_count": 1, "time": "12-06 10:01",
             "state_count": 1, "state": state, "post_path": f"/item/{post_id}/"},
            {"title_count": 1, "title": "另一篇文章", "time_count": 1, "time": "12-05 09:00",
             "state_count": 1, "state": "已发布", "post_path": "/item/111111/"},
        ],
    }


class SimulatedPage:
    def __init__(self, *snapshots: dict, url: str = ROUTE):
        self.url = url
        self.snapshots = list(snapshots)
        self.reads = 0

    async def evaluate(self, script: str) -> dict:
        assert ".article-card-wrap" in script
        self.reads += 1
        return copy.deepcopy(self.snapshots[min(self.reads - 1, len(self.snapshots) - 1)])


class NavigatingPage(SimulatedPage):
    def __init__(self, *, url: str) -> None:
        super().__init__(observation(), url=url)
        self.goto_calls: list[tuple[str, str, int]] = []
        self.listeners: dict[str, list] = {}

    def on(self, name: str, callback) -> None:
        self.listeners.setdefault(name, []).append(callback)

    def remove_listener(self, name: str, callback) -> None:
        self.listeners[name].remove(callback)

    def is_closed(self) -> bool:
        return False

    async def goto(self, url: str, *, wait_until: str, timeout: int) -> None:
        self.goto_calls.append((url, wait_until, timeout))
        self.url = url


@pytest.mark.asyncio
@pytest.mark.parametrize("state", ["已发布", "审核中"])
async def test_loaded_first_page_exact_submitted_post_is_success(state: str) -> None:
    page = SimulatedPage(observation(state=state))
    assert await proof.classify_first_page(page, subject_hash=SUBJECT, post_id="987654", title=TITLE)
    assert page.reads == 2


@pytest.mark.asyncio
@pytest.mark.parametrize("change", [
    {"profile_path": "/c/user/55555/"},
    {"active_text": "2"},
    {"ready": False},
    {"card_count": 11},
    {"state_count": 2},
])
async def test_wrong_account_second_page_incomplete_or_ambiguous_page_stops(change: dict) -> None:
    value = observation()
    if "state_count" in change:
        value["rows"][0]["state_count"] = change["state_count"]
    else:
        value.update(change)
    assert not await proof.classify_first_page(
        SimulatedPage(value), subject_hash=SUBJECT, post_id="987654", title=TITLE,
    )


@pytest.mark.asyncio
@pytest.mark.parametrize("row_change", [
    {"post_path": "/item/222222/"},
    {"title": "错误标题"},
    {"state": "未通过"},
    {"state": "仅我可见"},
    {"state": "未知状态"},
])
async def test_wrong_id_title_or_unaccepted_state_stops(row_change: dict) -> None:
    value = observation()
    value["rows"][0].update(row_change)
    assert not await proof.classify_first_page(
        SimulatedPage(value), subject_hash=SUBJECT, post_id="987654", title=TITLE,
    )


@pytest.mark.asyncio
async def test_duplicate_post_rows_stop() -> None:
    value = observation()
    value["rows"][1] = copy.deepcopy(value["rows"][0])
    assert not await proof.classify_first_page(
        SimulatedPage(value), subject_hash=SUBJECT, post_id="987654", title=TITLE,
    )


@pytest.mark.asyncio
async def test_stale_page_between_reads_stops() -> None:
    first = observation()
    second = observation()
    second["rows"][1]["title"] = "页面已经变化"
    assert not await proof.classify_first_page(
        SimulatedPage(first, second), subject_hash=SUBJECT, post_id="987654", title=TITLE,
    )


@pytest.mark.asyncio
async def test_no_accepted_post_id_or_wrong_route_never_scans() -> None:
    page = SimulatedPage(observation())
    assert not await proof.classify_first_page(page, subject_hash=SUBJECT, post_id="", title=TITLE)
    assert page.reads == 0
    wrong = SimulatedPage(observation(), url="https://mp.toutiao.com/profile_v4/manage/content/all")
    assert not await proof.classify_first_page(wrong, subject_hash=SUBJECT, post_id="987654", title=TITLE)
    assert wrong.reads == 0


@pytest.mark.asyncio
async def test_publisher_requires_current_accepted_receipt_and_bound_subject(monkeypatch) -> None:
    monkeypatch.setattr(publisher_module.bk, "classify_loaded_article_page", AsyncMock(return_value=None))
    publisher = ToutiaoPublisher()
    publisher._online_rules_enabled = True
    publisher._expected_candidate_subject_hash = SUBJECT
    page = SimulatedPage(observation(state="审核中"))
    article = Article(title=TITLE, content="正文")
    assert await publisher.classify_post_submit_navigation(page, article) is None
    assert page.reads == 0
    publisher._submission_receipt = "publish_api_accepted"
    publisher._accepted_post_id = "987654"
    assert await publisher.classify_post_submit_navigation(page, article) == "submitted_list"
    publisher._expected_candidate_subject_hash = hash_toutiao_subject("99999")
    assert await publisher.classify_post_submit_navigation(SimulatedPage(observation()), article) is None


@pytest.mark.asyncio
async def test_accepted_publish_navigates_stuck_editor_for_same_tab_list_proof(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    editor_url = "https://mp.toutiao.com/profile_v4/graphic/publish"
    page = NavigatingPage(url=editor_url)
    publisher = ToutiaoPublisher()
    publisher._online_rules_enabled = True
    publisher._candidate_page_rules = {
        "routes": {"editor_path": "/profile_v4/graphic/publish"},
    }
    publisher._expected_candidate_subject_hash = SUBJECT
    monkeypatch.setattr(
        publisher_module, "_POST_ACCEPT_NATURAL_REDIRECT_WAIT_S", 0.01,
    )
    monkeypatch.setattr(
        publisher_module.bk, "classify_loaded_article_page",
        AsyncMock(return_value=None),
    )
    monkeypatch.setattr(publisher, "_dismiss_draft_recovery", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())
    monkeypatch.setattr(
        publisher, "_visible_publish_feedback_texts", AsyncMock(return_value=[]),
    )
    monkeypatch.setattr(publisher, "_real_click_button", AsyncMock(return_value=True))

    async def accepted(*_args) -> str:
        publisher._submission_receipt = "publish_api_accepted"
        publisher._accepted_post_id = "987654"
        return "https://www.toutiao.com/item/987654/"

    monkeypatch.setattr(publisher, "_detect_result_and_extract", accepted)
    observer = PostSubmitNavigationObserver(
        platform_code="toutiao",
        article=Article(title=TITLE, content="正文"),
        publisher=publisher,
        checkpointed=lambda: True,
    )
    token = install_observer(observer)
    try:
        note_final_publish_click(page)
        assert await publisher._click_publish_and_extract(page, TITLE) == (
            "https://www.toutiao.com/item/987654/"
        )
        assert page.goto_calls == [
            (publisher.articles_url, "domcontentloaded", 20000),
        ]
        assert await observer.wait(1) == NavigationEvidence(
            kind="submitted_list", page_source="same_tab",
        )
    finally:
        reset_observer(token)
        await observer.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("page_url", "online", "receipt", "post_id"),
    [
        (ROUTE, True, "publish_api_accepted", "987654"),
        ("https://mp.toutiao.com/profile_v4/graphic/publish", False,
         "publish_api_accepted", "987654"),
        ("https://mp.toutiao.com/profile_v4/graphic/publish", True,
         "publish_api_pending", "987654"),
        ("https://mp.toutiao.com/profile_v4/graphic/publish", True,
         "publish_api_accepted", ""),
    ],
    ids=["natural-redirect", "offline-rules", "unaccepted-receipt", "missing-id"],
)
async def test_accepted_publish_navigation_guard_never_navigates(
    monkeypatch: pytest.MonkeyPatch,
    page_url: str,
    online: bool,
    receipt: str,
    post_id: str,
) -> None:
    monkeypatch.setattr(
        publisher_module, "_POST_ACCEPT_NATURAL_REDIRECT_WAIT_S", 0.0,
    )
    publisher = ToutiaoPublisher()
    publisher._online_rules_enabled = online
    publisher._submission_receipt = receipt
    publisher._accepted_post_id = post_id
    page = NavigatingPage(url=page_url)

    assert not await publisher._navigate_to_articles_after_accepted_publish(page)
    assert page.goto_calls == []


@pytest.mark.asyncio
async def test_rule_tamper_fails_closed(monkeypatch, tmp_path) -> None:
    altered = dict(proof._RULES)
    altered["active_page_css"] = "body"
    path = tmp_path / "postsubmit.json"
    path.write_text(__import__("json").dumps(altered))
    monkeypatch.setattr(proof, "_RULES_PATH", path)
    assert not await proof.classify_first_page(
        SimulatedPage(observation()), subject_hash=SUBJECT, post_id="987654", title=TITLE,
    )


@pytest.mark.asyncio
@pytest.mark.parametrize("target_tags,other_tags,expected", [
    (["原创", "已发布"], ["置顶", "已发布"], True),
    (["首发", "原创", "已发布"], ["审核中", "原创"], True),
    (["原创", "审核中"], ["已发布"], True),
    (["已发布", "未通过"], ["已发布"], False),
    (["已发布"], ["已发布", "审核中"], False),
    (["原创", "首发"], ["已发布"], False),
    (["已发布"], ["原创"], False),
    ([], ["已发布"], False),
])
async def test_probe_script_filters_lifecycle_status_badges_in_chromium(
    target_tags: list[str], other_tags: list[str], expected: bool,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            context = await browser.new_context()
            page = await context.new_page()
            await page.route(ROUTE, lambda route: route.fulfill(
                status=200,
                content_type="text/html; charset=utf-8",
                body=f"""<!doctype html>
                <html><body>
                  <div class="information">
                    <a href="https://www.toutiao.com/c/user/12345/">作者</a>
                  </div>
                  <div class="garr-container">
                    <div class="articles-contents">
                      <div class="article-list">
                        <div class="article-card-wrap">
                          <a class="title" href="https://www.toutiao.com/item/987654/">{TITLE}</a>
                          <span class="label create-time">12-07 22:15</span>
                          <div class="abstruct">
                            {"".join(f'<span class="byte-tag">{t}</span>' for t in target_tags)}
                          </div>
                        </div>
                        <div class="article-card-wrap">
                          <a class="title" href="https://www.toutiao.com/item/111111/">历史文章</a>
                          <span class="label create-time">12-06 10:00</span>
                          <div class="abstruct">
                            {"".join(f'<span class="byte-tag">{t}</span>' for t in other_tags)}
                          </div>
                        </div>
                      </div>
                    </div>
                    <ul class="byte-pagination">
                      <li class="byte-pagination-item byte-pagination-item-active">1</li>
                    </ul>
                  </div>
                </body></html>""",
            ))
            await page.goto(ROUTE, wait_until="load")
            got = await proof.classify_first_page(
                page, subject_hash=SUBJECT, post_id="987654", title=TITLE,
            )
            assert got is expected
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_preview_post_path_accepts_reviewing_and_rejects_duplicates_or_invalid_paths() -> None:
    reviewing = observation(state="审核中")
    reviewing["rows"][0]["post_path"] = "/profile_v4/graphic/preview?pgc_id=987654"
    assert await proof.classify_first_page(
        SimulatedPage(reviewing), subject_hash=SUBJECT, post_id="987654", title=TITLE,
    )

    rejected_state = copy.deepcopy(reviewing)
    rejected_state["rows"][0]["state"] = "未通过"
    assert not await proof.classify_first_page(
        SimulatedPage(rejected_state), subject_hash=SUBJECT, post_id="987654", title=TITLE,
    )

    cross_format_dup = copy.deepcopy(reviewing)
    cross_format_dup["rows"][1]["post_path"] = "/item/987654/"
    assert not await proof.classify_first_page(
        SimulatedPage(cross_format_dup), subject_hash=SUBJECT, post_id="987654", title=TITLE,
    )

    for bad_path in (
        "/profile_v4/graphic/publish?pgc_id=987654",
        "/profile_v4/graphic/preview?pgc_id=987654&extra=1",
        "/profile_v4/graphic/preview?pgc_id=0987654",
        "/profile_v4/graphic/preview",
    ):
        bad = copy.deepcopy(reviewing)
        bad["rows"][0]["post_path"] = bad_path
        assert not await proof.classify_first_page(
            SimulatedPage(bad), subject_hash=SUBJECT, post_id="987654", title=TITLE,
        )


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "href,state,expected",
    [
        ("/profile_v4/graphic/preview?enter_from=mp_group_management&pgc_id=987654", "审核中", True),
        ("https://mp.toutiao.com/profile_v4/graphic/preview?pgc_id=987654", "审核中", True),
        ("/profile_v4/graphic/preview?enter_from=mp_group_management&pgc_id=987654", "已发布", False),
        ("/profile_v4/graphic/preview?enter_from=mp_group_management&pgc_id=987654", "未通过", False),
        ("/profile_v4/graphic/publish?pgc_id=987654", "审核中", False),
        ("/profile_v4/graphic/preview?pgc_id=987654&pgc_id=111111", "审核中", False),
        ("https://evil.example/profile_v4/graphic/preview?pgc_id=987654", "审核中", False),
    ],
)
async def test_probe_js_parses_live_mp_preview_links_in_chromium(
    href: str, state: str, expected: bool
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            context = await browser.new_context()
            page = await context.new_page()
            await page.route(ROUTE, lambda route: route.fulfill(
                status=200,
                content_type="text/html; charset=utf-8",
                body=f"""<!doctype html>
                <html><body>
                  <div class="information">
                    <a href="https://www.toutiao.com/c/user/12345/">作者</a>
                  </div>
                  <div class="garr-container">
                    <div class="articles-contents">
                      <div class="article-list">
                        <div class="article-card-wrap">
                          <a class="title" href="{href}">{TITLE}</a>
                          <span class="label create-time">12-09 14:35</span>
                          <div class="abstruct">
                            <span class="byte-tag">{state}</span>
                          </div>
                        </div>
                        <div class="article-card-wrap">
                          <a class="title" href="https://www.toutiao.com/item/111111/">历史文章</a>
                          <span class="label create-time">12-06 10:00</span>
                          <div class="abstruct">
                            <span class="byte-tag">已发布</span>
                            <span class="byte-tag">西安</span>
                          </div>
                        </div>
                      </div>
                    </div>
                    <ul class="byte-pagination">
                      <li class="byte-pagination-item byte-pagination-item-active">1</li>
                    </ul>
                  </div>
                </body></html>""",
            ))
            await page.goto(ROUTE, wait_until="load")
            got = await proof.classify_first_page(
                page, subject_hash=SUBJECT, post_id="987654", title=TITLE,
            )
            assert got is expected
        finally:
            await browser.close()
