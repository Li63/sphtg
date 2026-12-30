"""Focused offline tests for Baijiahao bounded post-submit diagnostics."""

from __future__ import annotations

import json
import shutil
import subprocess
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.post_submit_navigation import (
    PostSubmitNavigationObserver,
    install_observer,
    note_final_publish_click,
    reset_observer,
)
from app.publishers import baijiahao
from app.publishers import browserkit as bk
from app.publishers.baijiahao import (
    BaijiahaoPublisher,
    _BaijiaPublishAPIWatcher,
    _baijia_creator_post_submit_kind,
    _baijia_post_submit_route_class,
    _classify_baijia_publish_payload,
    _is_baijia_publish_api_request,
    _sync_baijia_final_trace_status,
)
from app.schemas import Article


class _WatchPage:
    def __init__(self, url: str = "https://baijiahao.baidu.com/builder/rc/edit?type=news") -> None:
        self.url = url
        self.listeners: dict[str, list] = {}
        self.surface_result: object = {"articleLink": "absent", "statusMarker": "none"}
        self.guard_result: object = {"ready": True, "login": False, "captcha": False}
        self.rejection_result: object = ""
        self.evaluate_calls = 0

    def on(self, event: str, callback) -> None:
        self.listeners.setdefault(event, []).append(callback)

    def remove_listener(self, event: str, callback) -> None:
        callbacks = self.listeners.get(event, [])
        if callback in callbacks:
            callbacks.remove(callback)
        if not callbacks and event in self.listeners:
            del self.listeners[event]

    def emit(self, event: str, payload: object) -> None:
        for callback in tuple(self.listeners.get(event, ())):
            callback(payload)

    def is_closed(self) -> bool:
        return False

    async def evaluate(self, script: str, *args: object) -> object:
        if script == baijiahao._POST_SUBMIT_GUARD_JS:
            return self.guard_result
        if script == baijiahao._REJECTION_JS:
            return self.rejection_result
        assert script == baijiahao._BAIJIA_POST_SUBMIT_SURFACE_JS
        self.evaluate_calls += 1
        if isinstance(self.surface_result, Exception):
            raise self.surface_result
        return self.surface_result


@pytest.mark.parametrize(
    ("method", "url", "post_data", "expected"),
    [
        ("POST", "https://baijiahao.baidu.com/pcui/article/publish", None, True),
        ("POST", "https://baijiahao.baidu.com/builder/rc/article/submit", None, True),
        ("POST", "https://baijiahao.baidu.com/pcui/article/save", "type=news&status=publish", True),
        ("POST", "https://baijiahao.baidu.com/pcui/article/save", "type=news&status=audit", True),
        ("POST", "https://baijiahao.baidu.com/pcui/article/save", "type=news&status=draft", False),
        ("POST", "https://baijiahao.baidu.com/pcui/article/save", "type=news&title=a", False),
        ("POST", "https://baijiahao.baidu.com/pcui/log/report", None, False),
        ("POST", "https://hm.baidu.com/hm.gif?publish=1", None, False),
        ("GET", "https://baijiahao.baidu.com/pcui/article/publish", None, False),
        ("POST", "http://baijiahao.baidu.com/pcui/article/publish", None, False),
    ],
)
def test_is_baijia_publish_api_request_filters_draft_and_telemetry(
    method: str, url: str, post_data: str | None, expected: bool,
) -> None:
    req = SimpleNamespace(method=method, url=url, post_data=post_data)
    assert _is_baijia_publish_api_request(req) is expected


@pytest.mark.parametrize(
    ("payload", "expected_state", "expected_id"),
    [
        ({"errno": 0, "data": {"article_id": "1880725322464123451"}}, "accepted", "1880725322464123451"),
        ({"errno": "0", "ret": {"nid": 1880725322464123451}}, "accepted", "1880725322464123451"),
        ({"errno": 0, "data": {"article_id": True}}, "accepted", ""),
        ({"errno": 1002, "errmsg": "内容质量不足"}, "rejected", ""),
        ({"errno": "-1", "errmsg": "存在违规"}, "rejected", ""),
        ({"errno": False}, "unrecognized", ""),
        ({"errno": "not-an-int"}, "unrecognized", ""),
        ({"status": "ok"}, "unrecognized", ""),
        (["list"], "unrecognized", ""),
    ],
)
def test_classify_baijia_publish_payload_never_leaks_body(
    payload: object, expected_state: str, expected_id: str,
) -> None:
    assert _classify_baijia_publish_payload(payload) == (expected_state, expected_id)


@pytest.mark.parametrize(
    ("url", "expected"),
    [
        ("https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=123", "editor"),
        ("https://baijiahao.baidu.com/builder/rc/clue?type=news", "clue"),
        ("https://baijiahao.baidu.com/builder/rc/clue/success", "clue"),
        ("https://baijiahao.baidu.com/builder/rc/content", "content_list"),
        ("https://baijiahao.baidu.com/builder/rc/content/manage", "content_list"),
        ("https://baijiahao.baidu.com/s?id=1880725322464123451", "article"),
        ("https://baijiahao.baidu.com/s?nid=1880725322464123451", "article"),
        ("https://baijiahao.baidu.com/builder/rc/home", "other_baijia"),
        ("https://passport.baidu.com/v2/?login", "other"),
        ("about:blank", "other"),
        ("", "other"),
    ],
)
def test_baijia_post_submit_route_class_is_exact(url: str, expected: str) -> None:
    assert _baijia_post_submit_route_class(url) == expected


@pytest.mark.parametrize(
    ("url", "expected"),
    [
        ("https://baijiahao.baidu.com/builder/rc/clue?type=news", "success_page"),
        ("https://baijiahao.baidu.com/builder/rc/content", "submitted_list"),
        ("https://baijiahao.baidu.com/builder/rc/home", "success_page"),
        ("https://baijiahao.baidu.com/builder/rc/edit?type=news", None),
        ("https://baijiahao.baidu.com/builder/rc/login", None),
        ("https://baijiahao.baidu.com/builder/rc/register/confirm", None),
        ("https://baijiahao.baidu.com/s?id=1880725322464123451", None),
        ("https://baijiahao.baidu.com.evil.example/builder/rc/clue", None),
        ("http://baijiahao.baidu.com/builder/rc/clue", None),
    ],
)
def test_baijia_creator_post_submit_kind_is_strict(
    url: str, expected: str | None,
) -> None:
    assert _baijia_creator_post_submit_kind(url) == expected


@pytest.mark.asyncio
async def test_publish_api_watcher_tracks_states_and_never_downgrades_loaded_destination() -> None:
    trace = bk.start_pre_submit_trace()
    try:
        page = _WatchPage()
        watcher = _BaijiaPublishAPIWatcher(page)
        watcher.attach(strict=True)

        # Pre-arm request sets submit_request_seen guard but does not count as post-click publish API.
        pre_req = SimpleNamespace(method="POST", url="https://baijiahao.baidu.com/pcui/article/publish")
        page.emit("request", pre_req)
        assert watcher.submit_request_seen.is_set()
        assert watcher.request_state == "none"
        assert watcher.business_state == "none"

        # Armed publish request -> 200 accepted JSON.
        watcher.arm()
        pub_req = SimpleNamespace(method="POST", url="https://baijiahao.baidu.com/pcui/article/publish")
        page.emit("request", pub_req)
        assert watcher.request_state == "sent_no_response"
        assert trace.final_request_status == "dispatched"

        pub_res = SimpleNamespace(
            status=200,
            request=pub_req,
            json=AsyncMock(return_value={"errno": 0, "data": {"article_id": "1880725322464123451"}}),
        )
        page.emit("response", pub_res)
        await watcher.flush()
        assert watcher.request_state == "response_2xx"
        assert watcher.business_state == "accepted"
        assert watcher.accepted_article_id == "1880725322464123451"
        assert trace.final_request_status == "response_observed"
        assert trace.final_receipt_status == "business_accepted"

        # Once loaded_destination is marked, _sync_baijia_final_trace_status never downgrades it.
        bk.mark_final_receipt_status("loaded_destination")
        _sync_baijia_final_trace_status("response_2xx", "accepted")
        _sync_baijia_final_trace_status("response_2xx", "rejected")
        assert trace.final_receipt_status == "loaded_destination"

        await watcher.close()
        assert page.listeners == {}
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("mode", "expected_req", "expected_biz", "expected_trace_req", "expected_trace_receipt"),
    [
        ("non2xx", "response_non2xx", "http_failure", "failed", ""),
        ("aborted", "request_aborted", "http_failure", "failed", ""),
        ("net_fail", "request_failed", "http_failure", "failed", ""),
        ("bad_json", "response_2xx", "read_failed", "response_observed", ""),
        ("rejected", "response_2xx", "rejected", "response_observed", "business_rejected"),
        ("multiple", "multiple_requests", "multiple_requests", "dispatched", ""),
    ],
)
async def test_publish_api_watcher_failure_and_multiple_request_modes(
    mode: str, expected_req: str, expected_biz: str,
    expected_trace_req: str, expected_trace_receipt: str,
) -> None:
    trace = bk.start_pre_submit_trace()
    try:
        page = _WatchPage()
        watcher = _BaijiaPublishAPIWatcher(page)
        watcher.attach(strict=True)
        watcher.arm()

        req1 = SimpleNamespace(
            method="POST",
            url="https://baijiahao.baidu.com/pcui/article/publish",
            failure="net::ERR_ABORTED" if mode == "aborted" else "net::ERR_CONNECTION_RESET",
        )
        page.emit("request", req1)
        if mode == "non2xx":
            page.emit("response", SimpleNamespace(status=503, request=req1))
        elif mode in {"aborted", "net_fail"}:
            page.emit("requestfailed", req1)
        elif mode == "bad_json":
            page.emit("response", SimpleNamespace(
                status=200, request=req1, json=AsyncMock(side_effect=ValueError("bad json")),
            ))
        elif mode == "rejected":
            page.emit("response", SimpleNamespace(
                status=200, request=req1, json=AsyncMock(return_value={"errno": 403, "errmsg": "forbidden"}),
            ))
        elif mode == "multiple":
            req2 = SimpleNamespace(method="POST", url="https://baijiahao.baidu.com/pcui/article/publish")
            page.emit("request", req2)

        await watcher.close()
        assert watcher.request_state == expected_req
        assert watcher.business_state == expected_biz
        assert trace.final_request_status == expected_trace_req
        assert trace.final_receipt_status == expected_trace_receipt
        assert page.listeners == {}
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_record_post_submit_unknown_skips_editor_dom_and_probes_creator_surface() -> None:
    trace = bk.start_pre_submit_trace()
    try:
        publisher = BaijiahaoPublisher()
        publisher._online_native_body_route = (
            "https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=1880725322464123451"
        )

        # On editor route, draft body text must never be inspected for status markers.
        editor_page = _WatchPage("https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=1880725322464123451")
        editor_page.surface_result = {"articleLink": "matched", "statusMarker": "published"}
        diag_editor = await publisher._record_post_submit_unknown(editor_page)
        assert editor_page.evaluate_calls == 0
        assert diag_editor == {
            "baijiaRoute": "editor",
            "baijiaRequestState": "none",
            "baijiaBusinessState": "none",
            "baijiaArticleLink": "absent",
            "baijiaStatusMarker": "none",
        }

        # On /builder/rc/clue with accepted publish API response, probes surface and syncs trace.
        clue_page = _WatchPage("https://baijiahao.baidu.com/builder/rc/clue?type=news")
        clue_page.surface_result = {"articleLink": "matched", "statusMarker": "reviewing"}
        watcher = _BaijiaPublishAPIWatcher(clue_page)
        watcher._request_state = "response_2xx"
        watcher._business_state = "accepted"
        publisher._publish_api_watcher = watcher

        diag_clue = await publisher._record_post_submit_unknown(clue_page)
        assert clue_page.evaluate_calls == 1
        assert diag_clue == {
            "baijiaRoute": "clue",
            "baijiaRequestState": "response_2xx",
            "baijiaBusinessState": "accepted",
            "baijiaArticleLink": "matched",
            "baijiaStatusMarker": "reviewing",
        }
        assert trace.final_request_status == "response_observed"
        assert trace.final_receipt_status == "business_accepted"

        # The same tab left the editor and the publish API accepted the submit;
        # review is a platform follow-up state, not a failed publishing flow.
        publisher._final_submit_source_page = clue_page
        publisher._final_submit_source_was_editor = True
        assert await publisher.classify_post_submit_navigation(
            clue_page, Article(title="测试标题"),
        ) == "success_page"
        assert publisher._submission_receipt == "publish_api_accepted"
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "failure",
    [
        "no_acceptance",
        "still_editor",
        "not_ready",
        "login",
        "captcha",
        "rejection_copy",
        "rejected_marker",
        "ambiguous_marker",
        "multiple_links_unbound",
        "mismatch_link",
        "content_list_none_marker",
        "different_tab",
    ],
)
async def test_creator_navigation_without_every_hard_condition_fails_closed(
    failure: str,
) -> None:
    publisher = BaijiahaoPublisher()
    page = _WatchPage("https://baijiahao.baidu.com/builder/rc/clue?type=news")
    page.surface_result = {"articleLink": "absent", "statusMarker": "reviewing"}
    watcher = _BaijiaPublishAPIWatcher(page)
    watcher._request_state = "response_2xx"
    watcher._business_state = "accepted"
    publisher._publish_api_watcher = watcher
    publisher._final_submit_source_page = page
    publisher._final_submit_source_was_editor = True

    if failure == "no_acceptance":
        watcher._business_state = "none"
    elif failure == "still_editor":
        page.url = "https://baijiahao.baidu.com/builder/rc/edit?type=news"
    elif failure == "not_ready":
        page.guard_result = {"ready": False, "login": False, "captcha": False}
    elif failure == "login":
        page.guard_result = {"ready": True, "login": True, "captcha": False}
    elif failure == "captcha":
        page.guard_result = {"ready": True, "login": False, "captcha": True}
    elif failure == "rejection_copy":
        page.rejection_result = "发布失败"
    elif failure == "rejected_marker":
        page.surface_result = {"articleLink": "absent", "statusMarker": "rejected"}
    elif failure == "ambiguous_marker":
        page.surface_result = {"articleLink": "absent", "statusMarker": "multiple"}
    elif failure == "multiple_links_unbound":
        page.url = "https://baijiahao.baidu.com/builder/rc/content"
        page.surface_result = {"articleLink": "multiple", "statusMarker": "none"}
    elif failure == "mismatch_link":
        page.url = "https://baijiahao.baidu.com/builder/rc/content"
        page.surface_result = {"articleLink": "mismatch", "statusMarker": "reviewing"}
    elif failure == "content_list_none_marker":
        page.url = "https://baijiahao.baidu.com/builder/rc/content"
        page.surface_result = {"articleLink": "absent", "statusMarker": "none"}
    elif failure == "different_tab":
        publisher._final_submit_source_page = _WatchPage()

    assert await publisher.classify_post_submit_navigation(
        page, Article(title="测试标题"),
    ) is None


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("url", "marker", "expected"),
    [
        ("https://baijiahao.baidu.com/builder/rc/clue", "reviewing", "success_page"),
        ("https://baijiahao.baidu.com/builder/rc/content", "reviewing", "submitted_list"),
        ("https://baijiahao.baidu.com/builder/rc/home", "none", "success_page"),
    ],
)
async def test_accepted_same_tab_creator_navigation_is_success(
    url: str, marker: str, expected: str,
) -> None:
    publisher = BaijiahaoPublisher()
    page = _WatchPage(url)
    page.surface_result = {"articleLink": "absent", "statusMarker": marker}
    watcher = _BaijiaPublishAPIWatcher(page)
    watcher._request_state = "response_2xx"
    watcher._business_state = "accepted"
    publisher._publish_api_watcher = watcher
    publisher._final_submit_source_page = page
    publisher._final_submit_source_was_editor = True

    assert await publisher.classify_post_submit_navigation(
        page, Article(title="测试标题"),
    ) == expected
    assert publisher._submission_receipt == "publish_api_accepted"


@pytest.mark.asyncio
async def test_observer_emits_same_tab_success_page_for_accepted_review_navigation() -> None:
    publisher = BaijiahaoPublisher()
    page = _WatchPage("https://baijiahao.baidu.com/builder/rc/edit?type=news")
    page.surface_result = {"articleLink": "absent", "statusMarker": "reviewing"}
    watcher = _BaijiaPublishAPIWatcher(page)
    watcher._request_state = "response_2xx"
    watcher._business_state = "accepted"
    publisher._publish_api_watcher = watcher
    publisher._final_submit_source_page = page
    publisher._final_submit_source_was_editor = True
    observer = PostSubmitNavigationObserver(
        platform_code="baijiahao",
        article=Article(title="测试标题"),
        publisher=publisher,
        checkpointed=lambda: True,
    )
    token = install_observer(observer)
    try:
        note_final_publish_click(page)
        page.url = "https://baijiahao.baidu.com/builder/rc/clue?type=news"
        evidence = await observer.wait(1.0)
        assert evidence is not None
        assert evidence.kind == "success_page"
        assert evidence.page_source == "same_tab"
        assert evidence.article_url == ""
    finally:
        reset_observer(token)
        await observer.close()


@pytest.mark.parametrize(
    ("location_href", "bound_id", "anchors", "body_text", "expected_link", "expected_marker"),
    [
        # /builder/rc/clue with bound /s?id= link and reviewing copy
        (
            "https://baijiahao.baidu.com/builder/rc/clue",
            "1880725322464123451",
            [{"href": "https://baijiahao.baidu.com/s?id=1880725322464123451", "rowText": "提交成功，正在审核"}],
            "提交成功，正在审核",
            "matched",
            "reviewing",
        ),
        # /builder/rc/clue without link, reviewing copy only
        (
            "https://baijiahao.baidu.com/builder/rc/clue",
            "1880725322464123451",
            [],
            "作品已提交审核，请耐心等待",
            "absent",
            "reviewing",
        ),
        # /builder/rc/content with multiple rows where bound row is reviewing and older row is published
        (
            "https://baijiahao.baidu.com/builder/rc/content",
            "1880725322464123451",
            [
                {"href": "https://baijiahao.baidu.com/s?id=1880725322464123451", "rowText": "本次标题 审核中"},
                {"href": "https://baijiahao.baidu.com/s?id=1770000000000000000", "rowText": "历史文章 已发布"},
            ],
            "本次标题 审核中 历史文章 已发布",
            "matched",
            "reviewing",
        ),
        # /builder/rc/content with multiple historical published rows and bound row having no /s?id= link yet
        (
            "https://baijiahao.baidu.com/builder/rc/content",
            "1880725322464123451",
            [
                {"href": "https://baijiahao.baidu.com/s?id=1770000000000000001", "rowText": "历史1 已发布"},
                {"href": "https://baijiahao.baidu.com/s?id=1770000000000000002", "rowText": "历史2 已发布"},
            ],
            "历史1 已发布 历史2 已发布",
            "multiple",
            "none",
        ),
        # Single mismatched link
        (
            "https://baijiahao.baidu.com/builder/rc/clue",
            "1880725322464123451",
            [{"href": "https://baijiahao.baidu.com/s?id=1999999999999999999", "rowText": "发布成功"}],
            "发布成功",
            "mismatch",
            "published",
        ),
        # Rejected copy
        (
            "https://baijiahao.baidu.com/builder/rc/clue",
            "",
            [],
            "审核不通过：内容质量不足",
            "absent",
            "rejected",
        ),
    ],
)
def test_baijia_post_submit_surface_js_contract(
    location_href: str, bound_id: str, anchors: list[dict[str, str]],
    body_text: str, expected_link: str, expected_marker: str,
) -> None:
    if shutil.which("node") is None:
        pytest.skip("Node.js is needed to execute the browser surface probe")
    script = """
      const anchorsData = ANCHORS_VAL;
      const makeEl = (href, rowText, rootBody) => {
        const anchor = {
          getAttribute: (k) => k === 'href' ? href : null,
          href,
          innerText: '',
          getBoundingClientRect: () => ({width: 80, height: 20}),
          querySelectorAll: () => [],
        };
        const row = {
          innerText: rowText,
          parentElement: rootBody,
          getBoundingClientRect: () => ({width: 400, height: 40}),
          querySelectorAll: (sel) => sel === 'a[href]' ? [anchor] : [],
        };
        anchor.parentElement = row;
        return anchor;
      };
      const body = {innerText: BODY_TEXT_VAL, parentElement: null};
      const anchorEls = anchorsData.map(item => makeEl(item.href, item.rowText, body));
      body.querySelectorAll = (sel) => sel === 'a[href]' ? anchorEls : [];
      globalThis.location = {href: HREF_VAL, origin: 'https://baijiahao.baidu.com'};
      globalThis.getComputedStyle = () => ({display: 'block', visibility: 'visible'});
      globalThis.document = {
        body,
        querySelectorAll: (sel) => sel === 'a[href]' ? anchorEls : [],
      };
      const fn = eval('(' + SOURCE + ')');
      console.log(JSON.stringify(fn(BOUND_VAL)));
    """.replace("ANCHORS_VAL", json.dumps(anchors)).replace(
        "BODY_TEXT_VAL", json.dumps(body_text),
    ).replace("HREF_VAL", json.dumps(location_href)).replace(
        "BOUND_VAL", json.dumps(bound_id),
    ).replace("SOURCE", json.dumps(baijiahao._BAIJIA_POST_SUBMIT_SURFACE_JS))
    proc = subprocess.run(["node", "-e", script], capture_output=True, text=True, check=True)
    assert json.loads(proc.stdout) == {
        "articleLink": expected_link,
        "statusMarker": expected_marker,
    }
