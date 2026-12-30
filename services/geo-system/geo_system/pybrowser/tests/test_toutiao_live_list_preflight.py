"""Simulated current Toutiao lists; no real browser or editor write."""

from __future__ import annotations

import hashlib
from urllib.parse import urlsplit
from datetime import datetime, timezone

from app import unknown_toutiao as verifier
from app.schemas import Account, UnknownVerifyRequest

import pytest

from app import toutiao_list_preflight as probe

SUBJECT_ID = "123456"
SUBJECT_HASH = hashlib.sha256(b"toutiao\x00" + SUBJECT_ID.encode()).hexdigest()
SAMPLE = "头条预填-84097828fc31a8c8d29210df"
LEGACY_SAMPLE = "桌面发布安全联调（不会正式发布）"
PRIOR_SAMPLE = "头条预填-000000000000000000000000"


@pytest.mark.parametrize("row,detail", [
    ({"kind": "unverified"}, "row_kind_unverified"),
    ({"kind": "unverified", "reason": "missing"}, "row_kind_missing"),
    ({"kind": "unverified", "reason": "missing_empty"}, "row_kind_missing_empty"),
    ({"kind": "unverified", "reason": "missing_loading"}, "row_kind_missing_loading"),
    ({"kind": "unverified", "reason": "missing_item_link"}, "row_kind_missing_item_link"),
    ({"kind": "unverified", "reason": "missing_video"}, "row_kind_missing_video"),
    ({"kind": "unverified", "reason": "missing_other"}, "row_kind_missing_other"),
    ({"kind": "unverified", "reason": "multiple"}, "row_kind_multiple"),
    ({"kind": "unverified", "reason": "micro_props"}, "micro_props_unverified"),
    ({"kind": "unverified", "reason": "micro_props_missing"}, "micro_props_missing"),
    ({"kind": "unverified", "reason": "micro_props_id_format"}, "micro_props_id_format"),
    ({"kind": "unverified", "reason": "micro_props_id_mismatch"}, "micro_props_id_mismatch"),
    ({"kind": "unverified", "reason": "micro_props_title_empty"}, "micro_props_title_empty"),
    ({"kind": "unverified", "reason": "micro_props_title_long"}, "micro_props_title_long"),
    ({"kind": "unverified", "reason": "micro_props_time_invalid"}, "micro_props_time_invalid"),
    ({"kind": "unverified", "reason": "micro_props_status_invalid"}, "micro_props_status_invalid"),
    ({"kind": "article", "title": "x", "time": "12-05 01:00", "state": "已发布",
      "title_count": 0, "time_count": 1, "state_count": 1, "path": "/item/101/"},
     "article_title_unverified"),
    ({"kind": "weitoutiao", "title": "x", "time": "1796405220", "state": "2",
      "micro_id": "bad"}, "micro_row_unverified"),
])
def test_row_diagnosis_has_fixed_kind_without_content(row: dict, detail: str) -> None:
    with pytest.raises(probe._Reject) as raised:
        probe._row_evidence(row)
    assert raised.value.code == "row_unverified"
    assert raised.value.detail == detail


@pytest.mark.parametrize("change,detail", [
    ({"title": ""}, "article_title_unverified"),
    ({"title_count": 2}, "article_title_unverified"),
    ({"time": ""}, "article_time_unverified"),
    ({"time_count": 0}, "article_time_unverified"),
    ({"state": "未知"}, "article_state_unknown"),
    ({"state_count": 0}, "article_state_missing"),
    ({"state_count": 2}, "article_state_multiple"),
    ({"state_count": -1}, "article_state_unverified"),
    ({"path": "/profile_v4/manage/content/all"}, "article_link_unverified"),
])
def test_article_row_diagnosis_identifies_bounded_field(change: dict, detail: str) -> None:
    row = {"kind": "article", "title": "sample", "time": "12-05 01:00",
           "state": "已发布", "title_count": 1, "time_count": 1,
           "state_count": 1, "path": "/item/101/"}
    with pytest.raises(probe._Reject) as raised:
        probe._row_evidence({**row, **change})
    assert raised.value.code == "row_unverified"
    assert raised.value.detail == detail


@pytest.mark.asyncio
@pytest.mark.parametrize("props_js,expected_reason", [
    ("null", "micro_props_missing"),
    ("{itemId:'1234567890123456789',gid:'1234567890123456789',threadId:'1234567890123456789',title:'ok',createTime:1796434020,status:2}", "micro_props_id_format"),
    ("{itemId:'1234567890123456',gid:'9999999999999999',threadId:'1234567890123456',title:'ok',createTime:1796434020,status:2}", "micro_props_id_mismatch"),
    ("{itemId:'1234567890123456',gid:'1234567890123456',threadId:'1234567890123456',title:'   ',createTime:1796434020,status:2}", "micro_props_title_empty"),
    ("{itemId:'1234567890123456',gid:'1234567890123456',threadId:'1234567890123456',title:'x'.repeat(301),createTime:1796434020,status:2}", "micro_props_title_long"),
    ("{itemId:'1234567890123456',gid:'1234567890123456',threadId:'1234567890123456',title:'ok',createTime:'1796434020',status:2}", "micro_props_time_invalid"),
    ("{itemId:'1234567890123456',gid:'1234567890123456',threadId:'1234567890123456',title:'ok',createTime:1796434020,status:'2'}", "micro_props_status_invalid"),
])
async def test_content_js_classifies_micro_props_failure_reasons(
    props_js: str, expected_reason: str,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(f"""
                <div class="byte-tabs-header-title active">全部</div>
                <div class="filter-field status-filter-list">
                  <span class="filter-item selected">全部</span>
                </div>
                <div class="all-content-list">
                  <div class="search-result">共 1 条内容</div>
                  <div><div class="genre-item genre-item-in-all-tab">
                    <div class="post-item"></div>
                  </div></div>
                  <ul class="fake-pagination-list">
                    <li class="fake-pagination-item-icon disabled"><svg class="byte-icon-left"></svg></li>
                    <li class="fake-pagination-item active">1</li>
                    <li class="fake-pagination-item-icon disabled"><svg class="byte-icon-right"></svg></li>
                  </ul>
                </div>
                <script>
                  const el = document.querySelector('.post-item');
                  el.__reactInternalInstance$test = {{return: {{memoizedProps: {{item: {props_js}}}}}}};
                </script>
            """)
            observed = await page.evaluate(probe._CONTENT_JS)
            assert observed["rows"] == [{"kind": "unverified", "reason": expected_reason}]
            with pytest.raises(probe._Reject) as raised:
                probe._row_evidence(observed["rows"][0])
            assert raised.value.detail == expected_reason
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("inner_html,expected_detail", [
    ("", "row_kind_missing_empty"),
    ("<div class='byte-skeleton'>加载中</div>", "row_kind_missing_loading"),
    ("<div class='new-card'><a href='https://www.toutiao.com/item/123456/'>标题</a></div>", "row_kind_missing_item_link"),
    ("<div class='video-item'><a href='https://www.ixigua.com/video/123/'>视频</a></div>", "row_kind_missing_video"),
    ("<div class='wenda-card'><span>问答条目</span></div>", "row_kind_missing_other"),
])
async def test_content_js_classifies_row_kind_missing_shapes(
    inner_html: str, expected_detail: str,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(f"""
                <div class="byte-tabs-header-title active">全部</div>
                <div class="filter-field status-filter-list">
                  <span class="filter-item selected">全部</span>
                </div>
                <div class="all-content-list">
                  <div class="search-result">共 1 条内容</div>
                  <div><div class="genre-item genre-item-in-all-tab">{inner_html}</div></div>
                  <ul class="fake-pagination-list">
                    <li class="fake-pagination-item-icon disabled"><svg class="byte-icon-left"></svg></li>
                    <li class="fake-pagination-item active">1</li>
                    <li class="fake-pagination-item-icon disabled"><svg class="byte-icon-right"></svg></li>
                  </ul>
                </div>
            """)
            observed = await page.evaluate(probe._CONTENT_JS)
            with pytest.raises(probe._Reject) as raised:
                probe._row_evidence(observed["rows"][0])
            assert raised.value.detail == expected_detail
        finally:
            await browser.close()


class _Arrow:
    def __init__(self, page: "_Page", direction: int) -> None:
        self.page = page
        self.direction = direction

    async def click(self, **_kwargs) -> None:
        self.page.number += self.direction
        if self.direction < 0:
            self.page.previous_clicks += 1


class _First:
    def __init__(self, page: "_Page") -> None:
        self.page = page

    async def click(self, **_kwargs) -> None:
        self.page.number = 1


class _Locator:
    def __init__(self, page: "_Page", selector: str) -> None:
        self.page = page
        self.selector = selector

    def nth(self, number: int) -> _Arrow:
        assert number in (0, 1)
        return _Arrow(self.page, -1 if number == 0 else 1)

    def filter(self, **_kwargs) -> "_Locator":
        return self

    async def count(self) -> int:
        if "fake-pagination-item-icon" in self.selector:
            if ":not(.fake-pagination-item-icon-more)" in self.selector:
                return self.page.arrow_count
            return 3 if self.page.total > 50 else 2
        if ("fake-pagination-item" in self.selector and
                self.page.windowed_pages and self.page.number > 1):
            return 0
        return 1

    async def wait_for(self, **_kwargs) -> None:
        self.page.ready = True
        return None

    async def click(self, **_kwargs) -> None:
        await _First(self.page).click()


class _Page:
    def __init__(self, *, total: int = 468, duplicate_at: int = -1,
                 legacy_at: int = -1, prior_at: int = -1, micro_at: tuple[int, ...] = ()) -> None:
        self.url = "about:blank"
        self.context = type("Context", (), {"pages": [self]})()
        self.number = 1
        self.total = total
        self.duplicate_at = duplicate_at
        self.legacy_at = legacy_at
        self.prior_at = prior_at
        self.micro_at = micro_at
        self.filter_ok = True
        self.status = "已发布"
        self.subject = SUBJECT_ID
        self.recheck_changed = False
        self.navigations: list[str] = []
        self.content_reads = 0
        self.ready = True
        self.delay_ready = False
        self.windowed_pages = False
        self.previous_clicks = 0
        self.arrow_count = 2

    def is_closed(self) -> bool:
        return False

    async def goto(self, url: str, **_kwargs) -> None:
        self.url = url
        self.navigations.append(urlsplit(url).path)
        self.number = 1
        self.ready = not self.delay_ready

    async def evaluate(self, script: str):
        if not self.ready:
            return None
        if script == probe._SUBJECT_JS:
            return f"/c/user/{self.subject}/"
        if script == probe._DRAFT_JS:
            return {"total": "共 0 条内容", "empty_count": 1, "card_count": 0}
        assert script == probe._CONTENT_JS
        self.content_reads += 1
        pages = (self.total + 9) // 10
        start = (self.number - 1) * 10
        end = min(self.number * 10, self.total)
        rows = []
        for index in range(start, end):
            path = f"/item/{index + 1000}/"
            if self.recheck_changed and self.number == 1 and self.content_reads > pages:
                path = f"/item/{index + 2000}/"
            if index in self.micro_at:
                rows.append({"kind": "weitoutiao", "micro_id": f"{index + 1000:016d}",
                             "title": SAMPLE if index == self.duplicate_at else f"existing-{index}",
                             "time": "1796434020", "state": "2"})
                continue
            rows.append({
                "kind": "article", "title_count": 1,
                "title": (SAMPLE if index == self.duplicate_at else
                          LEGACY_SAMPLE if index == self.legacy_at else
                          PRIOR_SAMPLE if index == self.prior_at else f"existing-{index}"),
                "path": path,
                "time_count": 1,
                "time": "11-23 09:00",
                "state_count": 1,
                "state": self.status,
            })
        visible_pages = (
            range(max(1, self.number - 2), min(pages, self.number + 2) + 1)
            if self.windowed_pages else {1, 2, self.number, pages - 1, pages}
        )
        return {
            "total": f"共 {self.total} 条内容",
            "filter_verified": self.filter_ok,
            "active": str(self.number),
            "numbers": [str(n) for n in sorted(visible_pages)],
            "icons_count": 2,
            "more_count": 1 if pages > 5 else 0,
            "icons_classified": True,
            "previous_disabled": self.number == 1,
            "next_disabled": self.number == pages,
            "rows": rows,
        }

    def locator(self, selector: str) -> _Locator:
        return _Locator(self, selector)

    async def wait_for_function(self, _script: str, *, arg, **_kwargs):
        expected, previous_path = arg
        assert self.number == expected
        first_index = (self.number - 1) * 10
        new_path = (f"weitoutiao:{first_index + 1000:016d}" if first_index in self.micro_at
                    else f"article:/item/{first_index + 1000}/")
        assert new_path != previous_path
        return True


@pytest.mark.asyncio
async def test_live_walk_scans_all_47_pages_then_rechecks_both_lists() -> None:
    page = _Page()
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert (result.code, result.pages_checked, result.rows_seen) == ("clear", 48, 468)
    assert page.navigations == [
        "/profile_v4/manage/draft",
        "/profile_v4/manage/content/all",
        "/profile_v4/manage/draft",
    ]
    assert page.content_reads == 48


@pytest.mark.asyncio
async def test_live_walk_waits_for_async_management_content() -> None:
    page = _Page(total=20)
    page.delay_ready = True
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert (result.code, result.rows_seen) == ("clear", 20)


@pytest.mark.asyncio
async def test_live_walk_blocks_duplicate_title_and_changed_first_page() -> None:
    duplicate = await probe.inspect_toutiao_no_duplicate(
        _Page(duplicate_at=12), SUBJECT_HASH, SAMPLE,
    )
    assert duplicate.code == "duplicate_title"
    legacy = await probe.inspect_toutiao_no_duplicate(
        _Page(legacy_at=12), SUBJECT_HASH, SAMPLE,
    )
    assert legacy.code == "duplicate_title"
    prior = await probe.inspect_toutiao_no_duplicate(
        _Page(prior_at=12), SUBJECT_HASH, SAMPLE,
    )
    assert prior.code == "duplicate_title"
    changed_page = _Page()
    changed_page.recheck_changed = True
    changed = await probe.inspect_toutiao_no_duplicate(changed_page, SUBJECT_HASH, SAMPLE)
    assert changed.code == "page_changed"


@pytest.mark.asyncio
async def test_live_walk_blocks_unverified_filter_status_and_identity() -> None:
    wrong_filter = _Page()
    wrong_filter.filter_ok = False
    assert (await probe.inspect_toutiao_no_duplicate(
        wrong_filter, SUBJECT_HASH, SAMPLE,
    )).code == "filter_unverified"
    unknown_status = _Page()
    unknown_status.status = "未知状态"
    assert (await probe.inspect_toutiao_no_duplicate(
        unknown_status, SUBJECT_HASH, SAMPLE,
    )).code == "row_unverified"
    wrong_subject = _Page()
    wrong_subject.subject = "789"
    assert (await probe.inspect_toutiao_no_duplicate(
        wrong_subject, SUBJECT_HASH, SAMPLE,
    )).code == "identity_unverified"


@pytest.mark.asyncio
async def test_live_walk_rejects_an_extra_browser_tab_before_navigation() -> None:
    page = _Page()
    page.context.pages.append(object())
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert (result.code, page.navigations) == ("page_unavailable", [])


@pytest.mark.asyncio
async def test_pager_walk_ignores_verified_ellipsis_control() -> None:
    page = _Page(total=217)
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert (result.code, result.rows_seen, result.pages_checked) == ("clear", 217, 23)
    assert page.content_reads == 23


@pytest.mark.asyncio
async def test_unclassified_or_excess_pager_icons_block() -> None:
    for change in ({"icons_classified": False}, {"more_count": 3}):
        page = _Page(total=217)
        original = page.evaluate

        async def changed(script, *, change=change):
            result = await original(script)
            if script == probe._CONTENT_JS:
                result.update(change)
            return result

        page.evaluate = changed
        result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
        assert result.code == "pagination_arrows_unverified"



@pytest.mark.asyncio
async def test_sliding_pager_window_still_proves_all_22_pages_and_returns_to_first() -> None:
    page = _Page(total=217)
    page.windowed_pages = True
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert (result.code, result.rows_seen, result.pages_checked) == ("clear", 217, 23)
    assert page.previous_clicks == 21
    assert page.content_reads == 23


@pytest.mark.asyncio
async def test_unknown_verifier_reports_page_and_fixed_row_failure(monkeypatch) -> None:
    page = _Page(total=217)
    page.subject = SUBJECT_ID
    page.windowed_pages = True
    original = page.evaluate

    async def missing_row(script):
        value = await original(script)
        if script == probe._CONTENT_JS and page.number == 12:
            value["rows"] = value["rows"][:-1]
        return value

    async def checked_rows(_page, _checked):
        return []

    page.evaluate = missing_row
    monkeypatch.setattr(probe, "_ROW_SETTLE_SECONDS", 0.01)
    monkeypatch.setattr(probe, "_ROW_POLL_SECONDS", 0.001)
    monkeypatch.setattr(verifier, "_read_rows", checked_rows)
    request = UnknownVerifyRequest(
        platform_code="toutiao",
        account=Account(id=1, platform_code="toutiao", platform_subject_hash=SUBJECT_HASH),
        title="sample", checkpoint_at=datetime(2026, 12, 5, tzinfo=timezone.utc),
        window_start=datetime(2026, 12, 4, tzinfo=timezone.utc),
        window_end=datetime(2026, 12, 6, tzinfo=timezone.utc),
    )
    result = await verifier.verify_toutiao_unknown(page, request)
    assert result.failure_substage == "pagination_rows_initial_incomplete"
    assert result.pages_scanned == 11
    assert (result.row_count_observed, result.row_count_expected) == (9, 10)
    assert not result.complete and not result.candidates



@pytest.mark.asyncio
@pytest.mark.parametrize("change, expected", [
    ({"total": "unavailable"}, "pagination_total_unverified"),
    ({"numbers": ["2", "3"]}, "pagination_window_unverified"),
    ({"rows": []}, "pagination_rows_initial_incomplete"),
])
async def test_fixed_pagination_failures_do_not_expose_page_data(change, expected, monkeypatch) -> None:
    monkeypatch.setattr(probe, "_ROW_SETTLE_SECONDS", 0.01)
    monkeypatch.setattr(probe, "_ROW_POLL_SECONDS", 0.001)
    page = _Page(total=217)
    original = page.evaluate

    async def changed(script):
        value = await original(script)
        if script == probe._CONTENT_JS:
            value.update(change)
        return value

    page.evaluate = changed
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert result.code == expected


@pytest.mark.asyncio
async def test_missing_next_arrow_stops_before_incomplete_walk() -> None:
    page = _Page(total=217)
    page.arrow_count = 1
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert result.code == "pagination_turn_unverified"
    assert result.rows_seen == 10



@pytest.mark.asyncio
async def test_delayed_rows_settle_without_reclicking_or_skipping_pages(monkeypatch) -> None:
    page = _Page(total=217)
    page.windowed_pages = True
    original = page.evaluate
    page_four_reads = 0

    async def delayed(script):
        nonlocal page_four_reads
        value = await original(script)
        if script == probe._CONTENT_JS and page.number == 4:
            page_four_reads += 1
            if page_four_reads <= 2:
                value["rows"] = value["rows"][:6]
        return value

    page.evaluate = delayed
    monkeypatch.setattr(probe, "_ROW_SETTLE_SECONDS", 0.1)
    monkeypatch.setattr(probe, "_ROW_POLL_SECONDS", 0.001)
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert (result.code, result.rows_seen, result.pages_checked) == ("clear", 217, 23)
    assert page_four_reads == 3
    assert page.previous_clicks == 21


@pytest.mark.asyncio
async def test_virtualized_partial_rows_never_clear_full_listing(monkeypatch) -> None:
    page = _Page(total=217)
    original = page.evaluate

    async def partial(script):
        value = await original(script)
        if script == probe._CONTENT_JS and page.number == 4:
            value["rows"] = value["rows"][:6]
        return value

    page.evaluate = partial
    monkeypatch.setattr(probe, "_ROW_SETTLE_SECONDS", 0.01)
    monkeypatch.setattr(probe, "_ROW_POLL_SECONDS", 0.001)
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert result.code == "pagination_rows_initial_incomplete"
    assert result.rows_seen == 30


@pytest.mark.asyncio
async def test_mixed_article_and_micro_pages_still_require_all_22_pages() -> None:
    page = _Page(total=217, micro_at=(0, 31, 33, 108, 210))
    page.windowed_pages = True
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert (result.code, result.rows_seen, result.pages_checked) == ("clear", 217, 23)
    assert page.content_reads == 23


@pytest.mark.asyncio
async def test_micro_title_blocks_pre_submit_dedup() -> None:
    page = _Page(total=40, duplicate_at=31, micro_at=(31,))
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert result.code == "duplicate_title"


@pytest.mark.asyncio
async def test_unclassified_micro_item_fails_closed() -> None:
    page = _Page(total=20, micro_at=(11,))
    original = page.evaluate
    async def malformed(script):
        value = await original(script)
        if script == probe._CONTENT_JS and page.number == 2:
            value["rows"][1]["micro_id"] = "bad"
        return value
    page.evaluate = malformed
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert result.code == "row_unverified"


@pytest.mark.asyncio
async def test_page_with_only_micro_items_still_turns_and_rechecks() -> None:
    page = _Page(total=20, micro_at=tuple(range(10)))
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert (result.code, result.rows_seen, result.pages_checked) == ("clear", 20, 3)


@pytest.mark.asyncio
async def test_micro_id_repeated_on_another_page_is_not_complete() -> None:
    page = _Page(total=20, micro_at=(1, 11))
    original = page.evaluate
    async def repeated(script):
        value = await original(script)
        if script == probe._CONTENT_JS and page.number == 2:
            value["rows"][1]["micro_id"] = f"{1001:016d}"
        return value
    page.evaluate = repeated
    result = await probe.inspect_toutiao_no_duplicate(page, SUBJECT_HASH, SAMPLE)
    assert result.code == "duplicate_row"


def test_list_json_version_and_selectors_are_pinned(monkeypatch, tmp_path) -> None:
    import json
    expected = json.loads(probe._LIST_RULES_PATH.read_text())
    wrong = json.loads(json.dumps(expected))
    wrong["management_list"]["item_css"] = ".article-card-wrap"
    rule_file = tmp_path / "toutiao-list.json"
    rule_file.write_text(json.dumps(wrong))
    monkeypatch.setattr(probe, "_LIST_RULES_PATH", rule_file)
    with pytest.raises(probe._Reject) as raised:
        probe._validate_list_rules()
    assert raised.value.code == "extractor_unavailable"


@pytest.mark.asyncio
@pytest.mark.parametrize("tags,expected_state,expected_error", [
    (["已发布", "原创"], "已发布", ""),
    (["原创", "首发", "已发布"], "已发布", ""),
    (["审核中", "首发"], "审核中", ""),
    (["未通过", "原创"], "未通过", ""),
    (["仅我可见", "置顶"], "仅我可见", ""),
    (["已发布", "审核中"], "", "article_state_multiple"),
    (["原创", "已发布", "未通过"], "", "article_state_multiple"),
    (["原创", "首发"], "", "article_state_unknown"),
    ([], "", "article_state_missing"),
])
async def test_content_js_filters_article_lifecycle_status_badges_and_fails_closed(
    tags: list[str], expected_state: str, expected_error: str,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            badges_html = "".join(f'<span class="byte-tag">{tag}</span>' for tag in tags)
            await page.set_content(f"""
                <div class="byte-tabs-header-title active">全部</div>
                <div class="filter-field status-filter-list">
                  <span class="filter-item selected">全部</span>
                </div>
                <div class="all-content-list">
                  <div class="search-result">共 1 条内容</div>
                  <div><div class="genre-item genre-item-in-all-tab">
                    <div class="article-card-wrap">
                      <a class="title" href="https://www.toutiao.com/item/7654321/">多标签文章</a>
                      <span class="label create-time">12-07 22:15</span>
                      <div class="abstruct">{badges_html}</div>
                    </div>
                  </div></div>
                  <ul class="fake-pagination-list">
                    <li class="fake-pagination-item-icon disabled"><svg class="byte-icon-left"></svg></li>
                    <li class="fake-pagination-item active">1</li>
                    <li class="fake-pagination-item-icon disabled"><svg class="byte-icon-right"></svg></li>
                  </ul>
                </div>
            """)
            observed = await page.evaluate(probe._CONTENT_JS)
            row = observed["rows"][0]
            if expected_error:
                with pytest.raises(probe._Reject) as raised:
                    probe._row_evidence(row)
                assert raised.value.code == "row_unverified"
                assert raised.value.detail == expected_error
            else:
                _row_hash, _title_hash, state, _time, _key, kind = probe._row_evidence(row)
                assert kind == "article"
                assert state == expected_state
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_first_page_backward_walk_waits_for_async_rows_on_every_step() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content("""
                <div class="all-content-list">
                  <div id="row-host">
                    <div class="genre-item genre-item-in-all-tab">
                      <div class="article-card-wrap">
                        <a id="first-link" class="title" href="https://www.toutiao.com/item/4000/">page-4</a>
                      </div>
                    </div>
                  </div>
                </div>
                <ul class="fake-pagination-list">
                  <li id="prev-btn" class="fake-pagination-item-icon"><svg class="byte-icon-left"></svg></li>
                  <li id="active-page" class="fake-pagination-item active">4</li>
                  <li id="next-btn" class="fake-pagination-item-icon disabled"><svg class="byte-icon-right"></svg></li>
                </ul>
                <script>
                  window.__current = 4;
                  window.__busy = false;
                  window.__droppedClicks = 0;
                  document.getElementById('prev-btn').addEventListener('click', () => {
                    if (window.__busy) {
                      window.__droppedClicks += 1;
                      return;
                    }
                    window.__busy = true;
                    window.__current -= 1;
                    // Active page updates immediately while XHR rows arrive 60ms later.
                    document.getElementById('active-page').textContent = String(window.__current);
                    const target = window.__current;
                    setTimeout(() => {
                      document.getElementById('first-link').href =
                        'https://www.toutiao.com/item/' + (target * 1000) + '/';
                      window.__busy = false;
                    }, 60);
                  });
                </script>
            """)
            await probe._first_page(page, "article:/item/4000/", 4)
            state = await page.evaluate("""() => ({
                current: window.__current,
                busy: window.__busy,
                dropped: window.__droppedClicks,
                href: document.getElementById('first-link').getAttribute('href'),
            })""")
            assert state == {
                "current": 1,
                "busy": False,
                "dropped": 0,
                "href": "https://www.toutiao.com/item/1000/",
            }
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_playwright_timeout_in_pager_turns_maps_to_pagination_turn_unverified() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    pw_timeout = playwright.TimeoutError("Timeout 8000ms exceeded.")
    assert not isinstance(pw_timeout, TimeoutError)

    page = _Page(total=30)
    page.windowed_pages = True

    async def timed_out_wait(*_args, **_kwargs):
        raise pw_timeout

    page.wait_for_function = timed_out_wait
    with pytest.raises(probe._Reject) as next_exc:
        await probe._next_page(page, 2, "article:/item/1000/")
    assert next_exc.value.code == "pagination_turn_unverified"

    page.number = 3
    with pytest.raises(probe._Reject) as first_exc:
        await probe._first_page(page, "article:/item/1020/", 3)
    assert first_exc.value.code == "pagination_turn_unverified"

    request = UnknownVerifyRequest(
        platform_code="toutiao",
        account=Account(id=1, platform_code="toutiao", platform_subject_hash=SUBJECT_HASH),
        title="sample", checkpoint_at=datetime(2026, 12, 5, tzinfo=timezone.utc),
        window_start=datetime(2026, 12, 4, tzinfo=timezone.utc),
        window_end=datetime(2026, 12, 6, tzinfo=timezone.utc),
    )
    result = await verifier.verify_toutiao_unknown(page, request)
    assert result.failure_substage == "pagination_turn_unverified"


@pytest.mark.asyncio
async def test_navigate_retries_once_on_blank_page_and_tolerates_committed_dcl_timeout(monkeypatch) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    pw_timeout = playwright.TimeoutError("Timeout 25000ms exceeded.")

    page = _Page(total=10)
    attempts = 0
    original_goto = page.goto

    async def flaky_blank_goto(url: str, **kwargs) -> None:
        nonlocal attempts
        attempts += 1
        if attempts == 1:
            raise pw_timeout
        await original_goto(url, **kwargs)

    page.goto = flaky_blank_goto
    await probe._navigate(page, probe._CONTENT_URL, probe._CONTENT_PATH)
    assert attempts == 2

    committed_page = _Page(total=10)

    async def committed_dcl_timeout(url: str, **_kwargs) -> None:
        committed_page.url = url
        raise pw_timeout

    committed_page.goto = committed_dcl_timeout
    await probe._navigate(committed_page, probe._CONTENT_URL, probe._CONTENT_PATH)
    assert probe._route(committed_page, probe._CONTENT_PATH)
