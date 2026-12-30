"""搜狐编辑器入口、错误分类与单次 HTML 粘贴回归测试。"""

import asyncio
import contextvars
import json
import os
import re
import shutil
import subprocess
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import (  # noqa: E402
    AccountBannedError,
    CaptchaError,
    ContentRejectedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from app.publishers import mdrender, sohu as sohu_mod  # noqa: E402
from app.publishers.sohu import SohuPublisher  # noqa: E402
from app.logging import safe_publish_fields  # noqa: E402
from app.schemas import Account, Article, PublishOpts  # noqa: E402


@pytest.fixture(autouse=True)
def _stub_portal_renderer_for_editor_unit_tests(monkeypatch):
    async def render(_page, source: str) -> str:
        return mdrender.render_markdown_to_html(source)

    monkeypatch.setattr(sohu_mod, "render_publish_body_html", render)


@pytest.mark.asyncio
async def test_sohu_uses_shared_enterprise_html_unchanged(monkeypatch):
    page = object()
    rendered = "<table><tr><td>甲</td></tr></table>"
    render = AsyncMock(return_value=rendered)
    monkeypatch.setattr(sohu_mod, "render_publish_body_html", render)

    html = await SohuPublisher()._render_body_html(page, "| 甲 |\n| --- |")

    assert html == rendered
    render.assert_awaited_once_with(page, "| 甲 |\n| --- |")


class FakePage:
    def __init__(self, url: str = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page") -> None:
        self.url = url

    async def evaluate(self, _script, _arg=None):
        return "quill"

    def is_closed(self):
        return False


@pytest.mark.skipif(shutil.which("node") is None, reason="Node is required for DOM fixture")
def test_sohu_review_pending_row_never_counts_as_published() -> None:
    """Execute the actual page probe against a small management-list DOM."""
    script = r"""
const input = JSON.parse(process.argv[1]);
const location = {origin: 'https://mp.sohu.com', href: 'https://mp.sohu.com/mpfe/v4/contentManagement/first/page'};
const link = href => ({textContent: '样例标题', getClientRects: () => [1], getAttribute: () => href});
const row = (href, pending) => ({
  getClientRects: () => [1],
  querySelectorAll: () => [link(href)],
  querySelector: selector => pending && (selector === '.status-text-2' || selector === '[class*="status-text-"]') ? {} : null,
});
const rows = input.rows.map(item => row(item.href, item.pending));
const document = {readyState: 'complete', querySelectorAll: () => rows};
const probe = eval(input.probe);
process.stdout.write(JSON.stringify(probe({postId: '123', title: '样例标题'})));
"""
    def run(rows):
        completed = subprocess.run(
            ["node", "-e", script, json.dumps({"probe": sohu_mod._MATCH_SUBMITTED_LIST_JS, "rows": rows})],
            check=True, capture_output=True, text=True,
        )
        return json.loads(completed.stdout)

    pending = {"href": "/articlepreview?id=123&accountId=456", "pending": True}
    published = {"href": "https://www.sohu.com/a/123_456", "pending": False}
    assert run([pending]) == "review_pending:456"
    assert run([published]) == "456"
    assert run([pending, published]) is None
    assert run([{"href": "/articlepreview?id=999&accountId=456", "pending": True}]) is None


@pytest.mark.asyncio
async def test_sohu_reviewed_wait_observes_delayed_list_without_resubmission(monkeypatch):
    pub = SohuPublisher()
    pub._online_page_rules = {"post_submit_observation": {"management_list_wait_seconds": 2}}
    classify = AsyncMock(side_effect=[None, "submitted_list"])
    monkeypatch.setattr(pub, "classify_post_submit_navigation", classify)

    await pub._wait_for_reviewed_result(FakePage(), Article(title="样例标题", content="正文"))

    assert classify.await_count == 2


@pytest.mark.asyncio
async def test_sohu_reviewed_wait_keeps_review_pending_unknown(monkeypatch):
    pub = SohuPublisher()
    pub._online_page_rules = {"post_submit_observation": {"management_list_wait_seconds": 1}}
    pub._post_submit_classification = "review_pending"
    classify = AsyncMock(return_value=None)
    monkeypatch.setattr(pub, "classify_post_submit_navigation", classify)

    await pub._wait_for_reviewed_result(FakePage(), Article(title="样例标题", content="正文"))

    assert classify.await_count >= 1


@pytest.mark.asyncio
async def test_sohu_reviewed_wait_reloads_management_on_review_pending_until_published(monkeypatch):
    monkeypatch.setattr(sohu_mod, "_REVIEW_PENDING_RELOAD_INTERVAL_SECONDS", 0.05)
    monkeypatch.setattr(sohu_mod, "_REVIEW_PENDING_MAX_RELOADS", 3)
    pub = SohuPublisher()
    pub._online_page_rules = {
        "post_submit_observation": {
            "management_list_wait_seconds": 1,
            "timeout_seconds": 25,
        }
    }
    page = FakePage()
    reloads = []

    async def fake_reload(**kwargs):
        reloads.append(kwargs)

    page.reload = fake_reload
    results = iter([
        (None, "review_pending"),
        (None, "review_pending"),
        (None, "row_not_unique"),  # transient SPA loading gap right after reload
        ("submitted_list", "verified"),
    ])

    async def fake_classify(_page, _article):
        kind, stage = next(results, ("submitted_list", "verified"))
        pub._post_submit_classification = stage
        return kind

    monkeypatch.setattr(pub, "classify_post_submit_navigation", fake_classify)

    await pub._wait_for_reviewed_result(page, Article(title="样例标题", content="正文"))

    assert len(reloads) >= 1
    assert pub._post_submit_classification == "verified"


@pytest.mark.asyncio
async def test_sohu_reviewed_wait_never_reloads_editor_route(monkeypatch):
    monkeypatch.setattr(sohu_mod, "_REVIEW_PENDING_RELOAD_INTERVAL_SECONDS", 0.01)
    pub = SohuPublisher()
    pub._online_page_rules = {
        "post_submit_observation": {
            "management_list_wait_seconds": 1,
            "timeout_seconds": 25,
        }
    }
    pub._post_submit_classification = "review_pending"
    editor = FakePage("https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle?contentStatus=1")
    editor.reload = AsyncMock()
    monkeypatch.setattr(pub, "classify_post_submit_navigation", AsyncMock(return_value=None))

    await pub._wait_for_reviewed_result(editor, Article(title="样例标题", content="正文"))

    editor.reload.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_reviewed_wait_tolerates_unhydrated_empty_header_after_reload_but_aborts_on_wrong_child(
    monkeypatch,
):
    import hashlib

    monkeypatch.setattr(sohu_mod, "_REVIEW_PENDING_RELOAD_INTERVAL_SECONDS", 0.05)
    monkeypatch.setattr(sohu_mod, "_REVIEW_PENDING_MAX_RELOADS", 3)
    pub = SohuPublisher()
    pub._online_page_rules = {
        "rules_version": "2026-12-06.2",
        "post_submit_observation": {
            "management_list_wait_seconds": 1,
            "timeout_seconds": 25,
        },
    }
    pub._online_child_binding_persisted = True
    pub._online_matrix_child_id = "456"
    pub._online_matrix_name = "目标子号"
    pub._submission_receipt = "publish_api_accepted"
    pub._accepted_post_id = "123"
    pub._accepted_account_id = ""
    pub._online_subject_hash = hashlib.sha256(b"sohu\0" + b"111").hexdigest()

    reloads = 0
    post_reload_probes = 0
    page = FakePage()

    async def fake_reload(**_kwargs):
        nonlocal reloads
        reloads += 1

    page.reload = fake_reload
    monkeypatch.setattr(sohu_mod.bk, "classify_loaded_article_page", AsyncMock(return_value=None))

    async def read_evidence(_page, _selector, *, default, _func, _arg):
        nonlocal post_reload_probes
        if _func == sohu_mod._MANAGEMENT_IDENTITY_JS:
            if reloads == 0:
                return {"state": "ready", "id": "111", "name": "父账号", "names": ["目标子号"]}
            post_reload_probes += 1
            if post_reload_probes == 1:
                # Immediately after reload, sessionStorage is ready before Vue mounts .user-name.
                return {"state": "ready", "id": "111", "name": "父账号", "names": []}
            return {"state": "ready", "id": "111", "name": "父账号", "names": ["目标子号"]}
        assert _func == sohu_mod._MATCH_SUBMITTED_LIST_JS
        return "review_pending:456" if reloads == 0 else "456"

    monkeypatch.setattr(sohu_mod.bk, "eval_script", read_evidence)

    await pub._wait_for_reviewed_result(page, Article(title="样例标题", content="正文"))

    assert reloads == 1
    assert post_reload_probes >= 2
    assert pub._post_submit_classification == "verified"

    # A genuinely wrong visible child name must still abort immediately without reloading.
    pub2 = SohuPublisher()
    pub2._online_page_rules = pub._online_page_rules
    pub2._online_child_binding_persisted = True
    pub2._online_matrix_child_id = "456"
    pub2._online_matrix_name = "目标子号"
    pub2._submission_receipt = "publish_api_accepted"
    pub2._accepted_post_id = "123"
    pub2._online_subject_hash = pub._online_subject_hash
    wrong_page = FakePage()
    wrong_page.reload = AsyncMock()
    calls = 0

    async def wrong_child_evidence(_page, _selector, *, default, _func, _arg):
        nonlocal calls
        calls += 1
        return {"state": "ready", "id": "111", "name": "父账号", "names": ["其他子号"]}

    monkeypatch.setattr(sohu_mod.bk, "eval_script", wrong_child_evidence)
    await pub2._wait_for_reviewed_result(wrong_page, Article(title="样例标题", content="正文"))
    assert calls == 1
    assert pub2._post_submit_classification == "child_name_mismatch"
    wrong_page.reload.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("transition_to_published", [True, False])
async def test_sohu_publish_endpoint_end_to_end_review_pending_reload_and_format_evidence(
    monkeypatch, transition_to_published: bool,
):
    import hashlib
    from app.api import publish as publish_api
    from app.publishers.sohu_page_rules import load_sohu_page_rules
    from app.schemas import CookieBundle, PublishRequest

    monkeypatch.setattr(sohu_mod, "_REVIEW_PENDING_RELOAD_INTERVAL_SECONDS", 0.05)
    monkeypatch.setattr(sohu_mod, "_REVIEW_PENDING_MAX_RELOADS", 2)
    monkeypatch.setattr(
        publish_api,
        "_reviewed_observation_timeout",
        lambda *_args: 5.0 if transition_to_published else 3.0,
    )
    monkeypatch.setattr(sohu_mod.bk, "classify_loaded_article_page", AsyncMock(return_value=None))

    editor_url = "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle?contentStatus=1"
    manage_url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
    parent_id = "111"
    child_id = "456"
    parent_hash = hashlib.sha256(b"sohu\0" + parent_id.encode("ascii")).hexdigest()
    article_text = "搜狐端到端回归测试正文内容，验证审核中重载转已发布后通过格式与导航门禁。" * 2

    class E2EPage:
        def __init__(self) -> None:
            self.url = editor_url
            self.listeners: dict[str, list] = {}
            self.reloads = 0
            self.post_reload_hydrating = False
            self.closed = False

        def on(self, name: str, cb) -> None:
            self.listeners.setdefault(name, []).append(cb)

        def remove_listener(self, name: str, cb) -> None:
            if name in self.listeners and cb in self.listeners[name]:
                self.listeners[name].remove(cb)

        def is_closed(self) -> bool:
            return self.closed

        async def add_init_script(self, _script: str) -> None:
            return None

        async def reload(self, **kwargs) -> None:
            assert kwargs["wait_until"] == "domcontentloaded"
            assert self.url == manage_url
            self.post_reload_hydrating = True
            await asyncio.sleep(0.05)
            self.reloads += 1
            self.post_reload_hydrating = False

        async def wait_for_load_state(self, _state: str, **_kwargs) -> None:
            return None

        async def close(self) -> None:
            self.closed = True

    page = E2EPage()
    pub = SohuPublisher()
    rules = dict(load_sohu_page_rules(version="2026-12-06.2"))
    rules["post_submit_observation"] = {
        **rules["post_submit_observation"],
        "management_list_wait_seconds": 1,
        "timeout_seconds": 25,
    }
    monkeypatch.setattr(sohu_mod, "desktop_editor_prepared", lambda _p: False)
    monkeypatch.setattr("app.publishers.sohu_page_rules.load_sohu_page_rules", lambda version="2026-12-06.2": rules)
    monkeypatch.setattr("app.publishers.sohu_page_rules.require_sohu_local_prefill_ready", lambda _rules: None)
    monkeypatch.setattr(publish_api.registry, "autodiscover", lambda: None)
    monkeypatch.setattr(publish_api.registry, "get", lambda _code: pub)

    async def fake_open_editor(_page, _target):
        page.url = editor_url

    async def fake_fill_body(_page, article, **_kwargs):
        expected = sohu_mod.bk.summarize_html_structure(f"<p>{article.content}</p>")
        pub._body_write_result = sohu_mod.bk.BodyWriteResult(
            strategy="html_only_paste",
            capability="rich_degraded",
            expected_structure=expected,
            actual_structure=sohu_mod.bk.StructureSummary(text_length=expected.text_length),
            text_coverage=1.0,
            format_preserved=False,
            dispatched=True,
            draft_reloaded=False,
            reason="editor_text_verified",
        )
        pub._online_expected_body_html = f"<p>{article.content}</p>"
        return pub._body_write_result

    async def fake_click_submit(*, timeout):
        assert timeout == 5000
        req_obj = type("Request", (), {
            "method": "POST",
            "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
        })()
        for cb in list(page.listeners.get("request", [])):
            cb(req_obj)
        resp_obj = type("Response", (), {
            "request": req_obj,
            "url": req_obj.url,
            "status": 200,
            "text": AsyncMock(return_value='{"code":2000000,"data":1034769977}'),
        })()
        for cb in list(page.listeners.get("response", [])):
            cb(resp_obj)
        page.url = manage_url

    submit_button = SimpleNamespace(click=AsyncMock(side_effect=fake_click_submit))

    pub._open_editor = fake_open_editor
    pub._assert_online_identity = AsyncMock(side_effect=lambda *_a, **_kw: setattr(pub, "_online_matrix_child_id", child_id))
    pub._fill_title = AsyncMock()
    pub._fill_body = fake_fill_body
    pub._fill_summary = AsyncMock()
    pub._upload_cover = AsyncMock()
    pub._select_creation_declaration = AsyncMock(return_value="无需声明")
    pub._online_form_ready = AsyncMock(return_value=True)
    pub._online_fields_ready = AsyncMock(return_value=True)
    pub._online_submit_button = AsyncMock(return_value=submit_button)
    pub._guard_after_publish = AsyncMock()

    async def fake_eval(_page, _sel, *, default, _func, _arg):
        if _func == sohu_mod._SCOPED_SUBMIT_ERROR_JS:
            return False
        if _func == sohu_mod._MANAGEMENT_LIST_READY_JS:
            return not page.post_reload_hydrating
        if _func == sohu_mod._MANAGEMENT_IDENTITY_JS:
            if page.post_reload_hydrating:
                raise RuntimeError("execution context destroyed during reload")
            return {"state": "ready", "id": parent_id, "name": "父账号", "names": ["目标子号"]}
        if _func == sohu_mod._MATCH_SUBMITTED_LIST_JS:
            if transition_to_published and page.reloads >= 1:
                return child_id
            return f"review_pending:{child_id}"
        return default

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)

    steps: list[tuple[str, str]] = []
    bound_children: list[str] = []

    async def fake_step(step: str, detail: str = "") -> None:
        steps.append((step, detail))

    async def fake_bind(cid: str) -> None:
        bound_children.append(cid)

    monkeypatch.setattr(publish_api, "make_on_step", lambda **_kw: fake_step)
    monkeypatch.setattr(publish_api, "make_sohu_child_binding", lambda **_kw: fake_bind)
    monkeypatch.setattr(publish_api, "make_solve_captcha", lambda **_kw: None)
    monkeypatch.setattr(
        publish_api, "FailureRecorder",
        lambda *_a, **_kw: SimpleNamespace(
            attach=lambda: None, detach=lambda: None,
            capture=AsyncMock(), last_bundle_rel="",
        ),
    )

    lease = SimpleNamespace(
        context=SimpleNamespace(
            apply_cookies=AsyncMock(),
            new_page=AsyncMock(return_value=page),
        )
    )
    pool = SimpleNamespace(acquire=AsyncMock(return_value=lease), release=AsyncMock())
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))

    req = PublishRequest(
        platform_code="sohu",
        account=Account(
            id=469,
            platform_code="sohu",
            platform_subject_hash=parent_hash,
            cookies=CookieBundle(
                primaryOrigin="https://mp.sohu.com",
                sessionStorage={"currentAccount": json.dumps({"id": 111, "name": "父账号", "status": 1})},
                extra={"sohu_target_account_name": "目标子号"},
            ),
        ),
        article=Article(title="搜狐端到端自动发布标题", content=article_text),
        opts=PublishOpts(
            page_rules_version="2026-12-06.2",
            callback_url="http://127.0.0.1/callback",
            attempt_id="attempt-sohu-e2e",
        ),
    )

    if not transition_to_published:
        # Keep the wait short when testing timeout while still exercising reload.
        rules["post_submit_observation"] = {
            **rules["post_submit_observation"],
            "management_list_wait_seconds": 1,
            "timeout_seconds": 17,
        }

    result = await publish_api.publish(req, request)

    assert bound_children == [child_id]
    assert ("提交搜狐最终发布", "final_submit_started") in steps
    if transition_to_published:
        assert page.reloads >= 1
        assert result.error_code is None
        assert result.submission_receipt == "post_submit_navigation"
        assert result.navigation_target_kind == "submitted_list"
        assert result.navigation_page_source == "same_tab"
        assert result.platform_post_id == ""
        assert result.url == ""
        assert result.format_validation is not None
        assert result.format_validation.reason == "editor_text_verified"
        assert result.format_validation.text_coverage == 1.0
        assert result.format_validation.format_preserved is False
    else:
        assert result.error_code is None
        assert result.submission_receipt == "final_click_submitted"
        assert result.navigation_target_kind is None


@pytest.mark.asyncio
async def test_sohu_final_unknown_observation_uses_fixed_editor_category(monkeypatch):
    fields = []
    monkeypatch.setattr(
        sohu_mod._log, "info",
        lambda _message, *, extra: fields.append(extra["fields"]),
    )
    publisher = SohuPublisher()
    publisher._submission_receipt = "publish_api_accepted"

    result = await publisher._record_post_submit_unknown(FakePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle?contentStatus=1"
    ))

    assert result == {"sohuResult": "unavailable"}
    assert fields == [{
        "sohu_submit_request": "response_observed",
        "sohu_submit_response": "business_accepted",
        "sohu_submit_route": "editor_stayed",
        "sohu_submit_list": "not_checked",
        "sohu_submit_error": "none",
        "sohu_submit_classification": "not_checked",
    }]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("classification", "expected"),
    [
        ("review_pending", "review_pending"),
        ("verified", "published"),
        ("child_id_mismatch", "mismatch"),
        ("row_not_unique", "unavailable"),
    ],
)
async def test_sohu_unknown_result_diagnostic_is_fixed(classification, expected):
    publisher = SohuPublisher()
    publisher._post_submit_classification = classification
    page = FakePage("https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle")

    assert await publisher._record_post_submit_unknown(page) == {"sohuResult": expected}


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("route", "receipt", "post_id", "parent_account", "observed_parent", "observed_child", "row_account", "expected", "expected_stage"),
    [
        ("management", "publish_api_accepted", "123", "111", "111", "目标子号", "456", "submitted_list", "verified"),
        ("management", "publish_api_accepted", "123", "111", "111", "目标子号", "review_pending:456", None, "review_pending"),
        ("management", "publish_api_accepted", "123", "111", "222", "目标子号", "456", None, "parent_subject_mismatch"),
        ("management", "publish_api_accepted", "123", "111", "111", "其他子号", "456", None, "child_name_mismatch"),
        ("management", "publish_api_accepted", "123", "111", "111", "目标子号", None, None, "row_not_unique"),
        ("management", "post_submit_content_list", "123", "111", "111", "目标子号", "456", None, "management_preconditions_unverified"),
        ("management", "publish_api_accepted", "", "111", "111", "目标子号", "456", None, "management_preconditions_unverified"),
        ("editor", "publish_api_accepted", "123", "111", "111", "目标子号", "456", None, "management_preconditions_unverified"),
    ],
)
async def test_sohu_submitted_list_requires_attempt_and_bound_account(
    monkeypatch, route, receipt, post_id, parent_account, observed_parent,
    observed_child, row_account, expected, expected_stage,
):
    import hashlib

    page = FakePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
        if route == "management"
        else "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    pub = SohuPublisher()
    pub._submission_receipt = receipt
    pub._accepted_post_id = post_id
    pub._accepted_account_id = ""  # The real publish API returns no child ID.
    pub._online_matrix_name = "目标子号"
    pub._online_subject_hash = hashlib.sha256(
        b"sohu\0" + parent_account.encode("ascii")
    ).hexdigest()
    classify_public = AsyncMock(return_value=None)
    async def read_evidence(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._MANAGEMENT_IDENTITY_JS:
            return {"state": "ready", "id": observed_parent,
                    "name": "父账号", "names": [observed_child]}
        assert _func == sohu_mod._MATCH_SUBMITTED_LIST_JS
        return row_account
    read_list = AsyncMock(side_effect=read_evidence)
    monkeypatch.setattr(sohu_mod.bk, "classify_loaded_article_page", classify_public)
    monkeypatch.setattr(sohu_mod.bk, "eval_script", read_list)

    got = await pub.classify_post_submit_navigation(
        page, Article(title="完整标题", content="正文")
    )

    assert got == expected
    assert pub._post_submit_classification == expected_stage
    if route == "management" and receipt == "publish_api_accepted" and post_id:
        assert read_list.await_args_list[0].kwargs["_func"] == sohu_mod._MANAGEMENT_IDENTITY_JS
    if route == "management" and receipt == "publish_api_accepted" and post_id and observed_parent == parent_account and observed_child == "目标子号":
        assert read_list.await_args_list[1].kwargs["_func"] == sohu_mod._MATCH_SUBMITTED_LIST_JS
        assert read_list.await_args_list[1].kwargs["_arg"] == {
            "postId": post_id, "title": "完整标题",
        }
    elif route != "management" or receipt != "publish_api_accepted" or not post_id:
        read_list.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("subject", "names", "row_account", "expected", "expected_stage"),
    [
        ({"state": "missing", "names": ["目标子号"]}, ["目标子号"], "456", None, "management_identity_missing"),
        ({"state": "malformed", "names": ["目标子号"]}, ["目标子号"], "456", None, "management_identity_malformed"),
        ({"state": "ready", "id": "invalid", "name": "父账号", "names": ["目标子号"]}, ["目标子号"], "456", None, "parent_identity_invalid"),
        ({"state": "ready", "id": "222", "name": "父账号", "names": ["目标子号"]}, ["目标子号"], "456", None, "parent_subject_mismatch"),
        ({"state": "ready", "id": "111", "name": "父账号", "names": []}, [], "456", None, "child_name_mismatch"),
        ({"state": "ready", "id": "111", "name": "父账号", "names": ["目标子号", "其他子号"]}, ["目标子号", "其他子号"], "456", None, "child_name_mismatch"),
        ({"state": "ready", "id": "111", "name": "父账号", "names": ["目标子号"]}, ["目标子号"], "456", "submitted_list", "verified"),
    ],
)
async def test_sohu_management_result_requires_unique_current_child(
    monkeypatch, subject, names, row_account, expected, expected_stage,
):
    import hashlib

    page = FakePage()
    pub = SohuPublisher()
    pub._submission_receipt = "publish_api_accepted"
    pub._accepted_post_id = "123"
    pub._accepted_account_id = ""
    pub._online_matrix_name = "目标子号"
    pub._online_subject_hash = hashlib.sha256(b"sohu\0" + b"111").hexdigest()
    scripts = []

    async def read_evidence(_page, _selector, *, default, _func, _arg):
        scripts.append(_func)
        return subject if _func == sohu_mod._MANAGEMENT_IDENTITY_JS else row_account

    monkeypatch.setattr(sohu_mod.bk, "classify_loaded_article_page", AsyncMock(return_value=None))
    monkeypatch.setattr(sohu_mod.bk, "eval_script", AsyncMock(side_effect=read_evidence))

    assert subject.get("names") == names
    assert await pub.classify_post_submit_navigation(
        page, Article(title="完整标题", content="正文")
    ) == expected
    assert pub._post_submit_classification == expected_stage
    assert scripts == ([sohu_mod._MANAGEMENT_IDENTITY_JS, sohu_mod._MATCH_SUBMITTED_LIST_JS]
                       if expected else [sohu_mod._MANAGEMENT_IDENTITY_JS])


@pytest.mark.asyncio
async def test_sohu_management_child_id_mismatch_is_only_diagnostic(monkeypatch):
    import hashlib

    pub = SohuPublisher()
    pub._submission_receipt = "publish_api_accepted"
    pub._accepted_post_id = "123"
    pub._accepted_account_id = "789"
    pub._online_matrix_name = "目标子号"
    pub._online_subject_hash = hashlib.sha256(b"sohu\0" + b"111").hexdigest()

    async def read_evidence(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._MANAGEMENT_IDENTITY_JS:
            return {"state": "ready", "id": "111",
                    "name": "父账号", "names": ["目标子号"]}
        return "456"

    monkeypatch.setattr(sohu_mod.bk, "classify_loaded_article_page", AsyncMock(return_value=None))
    monkeypatch.setattr(sohu_mod.bk, "eval_script", AsyncMock(side_effect=read_evidence))

    assert await pub.classify_post_submit_navigation(
        FakePage(), Article(title="完整标题", content="正文")
    ) is None
    assert pub._post_submit_classification == "child_id_mismatch"
    assert safe_publish_fields({
        "sohu_submit_classification": "child_id_mismatch",
        "sohu_submit_raw_url": "https://example.invalid/secret",
    }) == {"sohu_submit_classification": "child_id_mismatch"}
    assert safe_publish_fields({
        "sohu_submit_classification": "raw page response",
    }) == {}


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("row", "expected", "stage"),
    [
        ("review_pending:456", None, "review_pending"),
        ("456", "submitted_list", "verified"),
        ("review_pending:789", None, "child_id_mismatch"),
    ],
)
async def test_sohu_reviewed_result_binds_pending_or_published_to_saved_child(
    monkeypatch, row, expected, stage,
):
    import hashlib

    pub = SohuPublisher()
    pub._online_page_rules = {"rules_version": "2026-12-06.2"}
    pub._online_child_binding_persisted = True
    pub._online_matrix_child_id = "456"
    pub._online_matrix_name = "目标子号"
    pub._submission_receipt = "publish_api_accepted"
    pub._accepted_post_id = "123"
    pub._accepted_account_id = ""
    pub._online_subject_hash = hashlib.sha256(b"sohu\0" + b"111").hexdigest()

    async def read_evidence(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._MANAGEMENT_IDENTITY_JS:
            return {"state": "ready", "id": "111", "name": "父账号", "names": ["目标子号"]}
        return row

    monkeypatch.setattr(sohu_mod.bk, "classify_loaded_article_page", AsyncMock(return_value=None))
    monkeypatch.setattr(sohu_mod.bk, "eval_script", AsyncMock(side_effect=read_evidence))

    assert await pub.classify_post_submit_navigation(
        FakePage(), Article(title="完整标题", content="正文")
    ) == expected
    assert pub._post_submit_classification == stage


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("accepted_account", "public_account", "expected"),
    [("456", "456", "public_article"), ("456", "789", None), ("", "456", None)],
)
async def test_sohu_public_article_uses_accepted_child_not_parent(
    monkeypatch, accepted_account, public_account, expected,
):
    import hashlib

    page = FakePage(f"https://www.sohu.com/a/123_{public_account}")
    pub = SohuPublisher()
    pub._submission_receipt = "publish_api_accepted"
    pub._accepted_post_id = "123"
    pub._accepted_account_id = accepted_account
    pub._online_subject_hash = hashlib.sha256(b"sohu\0" + b"111").hexdigest()
    monkeypatch.setattr(
        sohu_mod.bk, "classify_loaded_article_page",
        AsyncMock(return_value="public_article"),
    )

    assert await pub.classify_post_submit_navigation(
        page, Article(title="完整标题", content="正文")
    ) == expected


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("url_id", "url_child", "saved_child", "accepted_child", "persisted", "receipt", "loaded", "expected"),
    [
        ("123", "456", "456", "", True, "publish_api_accepted", "article", "article"),
        ("123", "456", "456", "456", True, "publish_api_accepted", "article", "article"),
        ("999", "456", "456", "", True, "publish_api_accepted", "article", None),
        ("123", "789", "456", "", True, "publish_api_accepted", "article", None),
        ("123", "456", "", "", True, "publish_api_accepted", "article", None),
        ("123", "456", "0456", "", True, "publish_api_accepted", "article", None),
        ("123", "456", "456", "789", True, "publish_api_accepted", "article", None),
        ("123", "456", "456", "", False, "publish_api_accepted", "article", None),
        ("123", "456", "456", "", True, None, "article", None),
        ("123", "456", "456", "", True, "publish_api_accepted", None, None),
    ],
)
async def test_sohu_versioned_public_article_uses_persisted_child_binding(
    monkeypatch, url_id, url_child, saved_child, accepted_child, persisted,
    receipt, loaded, expected,
):
    import hashlib

    page = FakePage(f"https://www.sohu.com/a/{url_id}_{url_child}")
    pub = SohuPublisher()
    pub._online_page_rules = {"rules_version": "2026-12-05.3"}
    pub._online_matrix_child_id = saved_child
    pub._online_child_binding_persisted = persisted
    pub._submission_receipt = receipt
    pub._accepted_post_id = "123"
    pub._accepted_account_id = accepted_child
    pub._online_subject_hash = hashlib.sha256(b"sohu\0" + b"111").hexdigest()
    monkeypatch.setattr(
        sohu_mod.bk, "classify_loaded_article_page", AsyncMock(return_value=loaded),
    )

    assert await pub.classify_post_submit_navigation(
        page, Article(title="完整标题", content="正文")
    ) == expected


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("url_id", "url_account", "accepted_id", "accepted_account", "receipt", "expected"),
    [
        ("123", "456", "123", "456", "publish_api_accepted", "article"),
        ("999", "456", "123", "456", "publish_api_accepted", None),
        ("123", "789", "123", "456", "publish_api_accepted", None),
        ("123", "456", "123", "456", None, None),
    ],
)
async def test_sohu_public_article_must_match_this_receipt_and_account(
    monkeypatch, url_id, url_account, accepted_id, accepted_account, receipt, expected,
):
    import hashlib

    page = FakePage(f"https://www.sohu.com/a/{url_id}_{url_account}")
    pub = SohuPublisher()
    pub._accepted_post_id = accepted_id
    pub._accepted_account_id = accepted_account
    pub._submission_receipt = receipt
    pub._online_subject_hash = hashlib.sha256(b"sohu\0" + b"456").hexdigest()
    monkeypatch.setattr(
        sohu_mod.bk, "classify_loaded_article_page", AsyncMock(return_value="article"),
    )

    assert await pub.classify_post_submit_navigation(
        page, Article(title="相同标题", content="正文")
    ) == expected


async def _no_sleep(*_args, **_kwargs) -> None:
    return None


def _bool_by_pattern(true_patterns: set[str]):
    async def has_text(_page, pattern: str) -> bool:
        return pattern in true_patterns

    return has_text


@pytest.mark.parametrize(
    ("url", "patterns", "captcha_visible", "expected_type"),
    [
        ("https://passport.sohu.com/login", set(), False, LoginRequiredError),
        (
            "https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
            {sohu_mod._SMS_VERIFY_TEXT_PATTERN},
            False,
            LoginRequiredError,
        ),
        (
            "https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
            set(),
            True,
            CaptchaError,
        ),
        (
            "https://mp.sohu.com/mpfe/v4/contentManagement/news/addmoment",
            set(),
            False,
            AccountBannedError,
        ),
        (
            "https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
            {sohu_mod._INTEREST_CERT_EXPIRED_PATTERN},
            False,
            AccountBannedError,
        ),
        (
            "https://mp.sohu.com/accountSelect",
            set(),
            False,
            PlatformDownError,
        ),
        (
            "https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
            set(),
            False,
            PlatformDownError,
        ),
    ],
)
def test_editor_missing_error_classifies_actionable_causes(
    url, patterns, captcha_visible, expected_type
):
    pub = SohuPublisher()
    pub._has_text = _bool_by_pattern(patterns)

    async def visible(_page) -> bool:
        return captcha_visible

    async def not_stalled(_page) -> bool:
        return False

    pub._tencent_captcha_visible = visible
    pub._spa_stalled = not_stalled
    err = asyncio.run(pub._editor_missing_error(FakePage(url)))
    assert isinstance(err, expected_type)


@pytest.mark.asyncio
async def test_sohu_public_home_redirect_stops_before_editor_actions(monkeypatch):
    publisher = SohuPublisher()
    results = []
    monkeypatch.setattr(sohu_mod.bk, "mark_editor_navigation_result", results.append, raising=False)
    publisher._has_text = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._tencent_captcha_visible = AsyncMock(return_value=False)  # noqa: SLF001
    monkeypatch.setattr(sohu_mod, "_has", AsyncMock(return_value=False))

    with pytest.raises(PlatformDownError, match="公开首页"):
        await publisher._guard_risk_control(FakePage("https://mp.sohu.com/"))  # noqa: SLF001
    assert results == ["public_home"]


@pytest.mark.asyncio
async def test_sohu_management_fallback_public_home_never_clicks_entry(monkeypatch):
    publisher = SohuPublisher()
    clicked = AsyncMock()
    monkeypatch.setattr(publisher, "_handle_account_gate", AsyncMock())
    monkeypatch.setattr(publisher, "_click_publish_entry", clicked)
    monkeypatch.setattr(sohu_mod, "_wait_load", AsyncMock())

    class Page(FakePage):
        async def goto(self, _url, **_kwargs):
            self.url = "https://mp.sohu.com/?redirect=private"
            return SimpleNamespace(status=200)

    with pytest.raises(PlatformDownError, match="固定后台入口跳转到公开首页"):
        await publisher._open_editor_from_management(Page(), "财源广进客满满", 0)
    clicked.assert_not_awaited()


@pytest.mark.asyncio
async def test_account_selection_takes_priority_over_sparse_loading_screen(monkeypatch):
    results = []
    monkeypatch.setattr(sohu_mod.bk, "mark_editor_navigation_result", results.append, raising=False)
    publisher = SohuPublisher()
    publisher._has_text = AsyncMock(return_value=False)
    publisher._tencent_captcha_visible = AsyncMock(return_value=False)
    publisher._spa_stalled = AsyncMock(return_value=True)

    error = await publisher._editor_missing_error(FakePage("https://mp.sohu.com/accountSelect"))

    assert isinstance(error, PlatformDownError)
    assert results == ["account_selection"]
    publisher._spa_stalled.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_matrix_selection_never_clicks_ambiguous_cards():
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            await page.set_content("""
                <style>.account-item {display:block;width:240px;height:80px}</style>
                <h1>选择账号登录</h1>
                <div class="account-item"><span class="account-item-title-name">Alpha</span>
                  <button class="login-btn" onclick="window.clicked=(window.clicked||0)+1">进入</button></div>
                <div class="account-item"><span class="account-item-title-name">Beta</span>
                  <button class="login-btn" onclick="window.clicked=(window.clicked||0)+1">进入</button></div>
            """)
            for target in ("", "a", "Alpha Beta"):
                observed = await page.evaluate(sohu_mod._MATRIX_SELECT_JS, [target, False])
                assert not json.loads(observed)["matched"]
            assert await page.evaluate("window.clicked || 0") == 0
            observed = await page.evaluate(sohu_mod._MATRIX_SELECT_JS, ["Alpha", False])
            assert json.loads(observed)["matched"]
            assert await page.evaluate("window.clicked || 0") == 1
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_matrix_gate_stops_ambiguous_accounts_without_click(monkeypatch):
    class Clock:
        now = 0.0

        def time(self):
            self.now += 0.5
            return self.now

    class MatrixPage(FakePage):
        evaluations = 0

        async def evaluate(self, _script, args=None):
            assert args[1] is True
            self.evaluations += 1
            return json.dumps({"screen": True, "cards": 2, "matched": False})

    page = MatrixPage("https://mp.sohu.com/accountSelect")
    publisher = SohuPublisher()
    monkeypatch.setattr(sohu_mod, "_has", AsyncMock(return_value=False))
    with monkeypatch.context() as scoped:
        scoped.setattr(sohu_mod.asyncio, "get_event_loop", lambda: Clock())
        scoped.setattr(sohu_mod.asyncio, "sleep", AsyncMock())
        with pytest.raises(PlatformDownError, match="多个子账号"):
            await publisher._select_matrix_account(page, "")
    assert page.evaluations > 0


@pytest.mark.asyncio
async def test_matrix_gate_clicks_only_after_stable_unique_choice(monkeypatch):
    class Clock:
        now = 0.0

        def time(self):
            self.now += 0.4
            return self.now

    class MatrixPage(FakePage):
        observations = 0
        clicks = 0

        async def evaluate(self, _script, args=None):
            if args[1]:
                self.observations += 1
            else:
                self.clicks += 1
            return json.dumps({
                "screen": True, "cards": 1, "matched": True,
                "clicked": "login-btn" if not args[1] else None,
            })

    page = MatrixPage("https://mp.sohu.com/accountSelect")
    publisher = SohuPublisher()
    publisher._wait_account_screen_cleared = AsyncMock(return_value=True)
    monkeypatch.setattr(sohu_mod, "_has", AsyncMock(return_value=False))
    with monkeypatch.context() as scoped:
        scoped.setattr(sohu_mod.asyncio, "get_event_loop", lambda: Clock())
        scoped.setattr(sohu_mod.asyncio, "sleep", AsyncMock())
        assert await publisher._select_matrix_account(page, "") is True
    assert page.observations >= 3
    assert page.clicks == 1


@pytest.mark.parametrize(
    ("url", "stalled", "expected"),
    [
        ("https://passport.sohu.com/login", False, "login_page"),
        ("https://mp.sohu.com/accountSelect", False, "account_selection"),
        ("https://mp.sohu.com/mpfe/v4/contentManagement/first/page", True, "resource_stalled"),
        ("https://mp.sohu.com/mpfe/v4/contentManagement/first/page", False, "title_missing"),
    ],
)
def test_sohu_navigation_failure_reports_only_confirmed_outcome(
    monkeypatch, url, stalled, expected
):
    results = []
    monkeypatch.setattr(sohu_mod.bk, "mark_editor_navigation_result", results.append, raising=False)
    publisher = SohuPublisher()
    publisher._has_text = AsyncMock(return_value=False)
    publisher._tencent_captcha_visible = AsyncMock(return_value=False)
    publisher._spa_stalled = AsyncMock(return_value=stalled)

    error = asyncio.run(publisher._editor_missing_error(FakePage(url)))

    assert isinstance(error, (PlatformDownError, LoginRequiredError))
    assert results == [expected]


@pytest.mark.asyncio
async def test_sohu_navigation_marks_ready_only_after_editor_guard(monkeypatch):
    results = []
    failure_fields = []
    monkeypatch.setattr(sohu_mod.bk, "mark_editor_navigation_result", results.append, raising=False)
    monkeypatch.setattr(
        sohu_mod._log, "info",
        lambda *_a, **kw: failure_fields.append(kw["extra"]["fields"]),
    )
    monkeypatch.setattr(sohu_mod, "_wait_load", AsyncMock())
    monkeypatch.setattr(sohu_mod, "_wait_visible_ok", AsyncMock(return_value=True))
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", AsyncMock())
    publisher = SohuPublisher()
    publisher._handle_account_gate = AsyncMock()
    async def guard(_page):
        results.append("guard_checked")

    publisher._guard_risk_control = AsyncMock(side_effect=guard)
    page = FakePage()
    page.goto = AsyncMock()

    await publisher._open_editor(page, "")

    assert results == ["guard_checked", "guard_checked", "editor_ready"]
    assert failure_fields == []
    publisher._guard_risk_control.assert_awaited_with(page)


@pytest.mark.asyncio
async def test_sohu_navigation_error_does_not_expose_exception_text(monkeypatch):
    results = []
    monkeypatch.setattr(sohu_mod.bk, "mark_editor_navigation_result", results.append, raising=False)
    publisher = SohuPublisher()
    page = FakePage()
    page.goto = AsyncMock(side_effect=TimeoutError("https://private.invalid/token"))

    with pytest.raises(PlatformDownError):
        await publisher._open_editor(page, "")

    assert results == ["navigation_error"]


@pytest.mark.asyncio
async def test_sohu_public_home_direct_route_tries_private_management_once(monkeypatch):
    publisher = SohuPublisher()
    page = FakePage("https://mp.sohu.com/")
    visited = []

    async def goto(url, **_kwargs):
        visited.append(url)
        page.url = "https://mp.sohu.com/" if url == publisher.editor_url else publisher.home_url
        return SimpleNamespace(status=200)

    async def click_private_entry(_page):
        assert page.url == publisher.home_url
        return True

    page.goto = AsyncMock(side_effect=goto)
    publisher._handle_account_gate = AsyncMock()
    publisher._guard_risk_control = AsyncMock()
    publisher._click_publish_entry = AsyncMock(side_effect=click_private_entry)
    monkeypatch.setattr(sohu_mod, "_wait_load", AsyncMock())
    monkeypatch.setattr(sohu_mod, "_wait_visible_ok", AsyncMock(return_value=True))
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", AsyncMock())

    trace = sohu_mod.bk.start_pre_submit_trace()
    try:
        await publisher._open_editor(page, "")
    finally:
        sohu_mod.bk.clear_pre_submit_trace()

    assert visited == [publisher.editor_url, publisher.home_url]
    publisher._click_publish_entry.assert_awaited_once_with(page)
    assert trace.sohu_navigation is not None
    assert (trace.sohu_navigation.direct_route, trace.sohu_navigation.direct_status) == (
        "public_home", "2xx",
    )
    assert (trace.sohu_navigation.management_route, trace.sohu_navigation.management_status) == (
        "creator_management", "2xx",
    )
    assert trace.sohu_navigation.account_binding == "unverified"


@pytest.mark.asyncio
async def test_sohu_public_home_navigation_logs_only_fixed_failure_enums(monkeypatch):
    fields = []
    monkeypatch.setattr(
        sohu_mod._log, "info",
        lambda *_a, **kw: fields.append(kw["extra"]["fields"]),
    )
    monkeypatch.setattr(sohu_mod, "_wait_load", AsyncMock())
    publisher = SohuPublisher()
    publisher._handle_account_gate = AsyncMock()
    original = PlatformDownError("搜狐创作中心跳转到公开首页")
    publisher._guard_risk_control = AsyncMock(side_effect=original)
    publisher._click_publish_entry = AsyncMock()
    page = FakePage("https://mp.sohu.com/?private=redacted")
    page.goto = AsyncMock(return_value=SimpleNamespace(status=200))

    trace = sohu_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError) as raised:
            await publisher._open_editor(page, "")
    finally:
        sohu_mod.bk.clear_pre_submit_trace()

    assert "固定后台入口跳转到公开首页" in str(raised.value)
    assert page.goto.await_count == 2
    publisher._click_publish_entry.assert_not_awaited()
    assert [entry["strategy"] for entry in fields] == [
        "sohu_nav_target_editor", "sohu_nav_final_public_home",
        "sohu_nav_goto_status_2xx", "sohu_nav_exception_none",
        "sohu_nav_target_management", "sohu_nav_final_public_home",
        "sohu_nav_goto_status_2xx", "sohu_nav_exception_none",
    ]
    assert all(safe_publish_fields(entry) == entry for entry in fields)
    assert all("private" not in str(entry) for entry in fields)
    assert trace.sohu_navigation is not None
    assert trace.sohu_navigation.direct_route == "public_home"
    assert trace.sohu_navigation.management_route == "public_home"
    assert trace.sohu_navigation.direct_status == "2xx"
    assert trace.sohu_navigation.management_status == "2xx"


@pytest.mark.asyncio
async def test_sohu_navigation_timeout_logs_safe_exception_class(monkeypatch):
    fields = []
    monkeypatch.setattr(
        sohu_mod._log, "info",
        lambda *_a, **kw: fields.append(kw["extra"]["fields"]),
    )
    publisher = SohuPublisher()
    page = FakePage("https://mp.sohu.com/mpfe/v4/contentManagement/first/page")
    page.goto = AsyncMock(side_effect=TimeoutError("https://private.invalid/token"))

    with pytest.raises(PlatformDownError):
        await publisher._open_editor(page, "")

    assert [entry["strategy"] for entry in fields] == [
        "sohu_nav_target_editor", "sohu_nav_final_creator_management",
        "sohu_nav_goto_status_none", "sohu_nav_exception_timeout",
    ]
    assert all(safe_publish_fields(entry) == entry for entry in fields)
    assert all("private" not in str(entry) for entry in fields)


@pytest.mark.parametrize(
    ("status", "expected"),
    [(302, "3xx"), (403, "4xx"), (503, "5xx"), (0, "other"), (True, "probe_error")],
)
def test_sohu_navigation_status_uses_fixed_class(status, expected):
    assert sohu_mod._navigation_status_class(SimpleNamespace(status=status)) == expected


def test_click_publish_entry_accepts_new_direct_entry(monkeypatch):
    async def fake_eval(_page, _handle, *, default, _func, _arg):
        return "direct-entry"

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    clicked = asyncio.run(SohuPublisher()._click_publish_entry(FakePage()))
    assert clicked is True


@pytest.mark.parametrize(("count", "expected", "clicked"), [
    (1, "text-entry", 1), (2, "wait", 0),
])
def test_sohu_entry_script_uses_only_unique_visible_text_leaf(
    count: int, expected: str, clicked: int,
) -> None:
    if shutil.which("node") is None:
        pytest.skip("Node.js is needed to execute the browser entry script")
    script = """
      let clicks = 0;
      const leaves = Array.from({length: COUNT}, () => ({
        textContent: '发布内容', getClientRects: () => [1],
        contains: () => false, click: () => { clicks += 1; }
      }));
      globalThis.document = {querySelectorAll: selector =>
        selector.includes('div,li,span') ? leaves : []};
      globalThis.getComputedStyle = () => ({visibility: 'visible'});
      const entry = ENTRY;
      console.log(JSON.stringify({result: entry(), clicks}));
    """.replace("COUNT", str(count)).replace(
        "ENTRY", sohu_mod._PUBLISH_ENTRY_JS,
    )
    result = subprocess.run(
        ["node", "-e", script], capture_output=True, text=True, check=True,
    )
    assert json.loads(result.stdout) == {"result": expected, "clicks": clicked}


def test_sohu_versioned_entry_rejects_unreviewed_label() -> None:
    if shutil.which("node") is None:
        pytest.skip("Node.js is needed to execute the browser entry script")
    script = """
      let clicks = 0;
      const leaf = {textContent: '发布文章', getClientRects: () => [1],
        contains: () => false, click: () => { clicks += 1; }};
      globalThis.document = {querySelectorAll: selector =>
        selector.includes('div,li,span') ? [leaf] : []};
      globalThis.getComputedStyle = () => ({visibility: 'visible'});
      const entry = ENTRY;
      console.log(JSON.stringify({result: entry({exactVisibleLabels:['发布内容']}), clicks}));
    """.replace("ENTRY", sohu_mod._PUBLISH_ENTRY_JS)
    result = subprocess.run(
        ["node", "-e", script], capture_output=True, text=True, check=True,
    )
    assert json.loads(result.stdout) == {"result": "wait", "clicks": 0}


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "source",
    [
        "| 名称 | 结果 |\n| --- | --- |\n| 甲 | 通过 |",
        "- 主项\n  - 子项",
        "- 第一项\n\n- 第二项",
    ],
)
async def test_sohu_shared_renderer_pastes_previously_rejected_markdown(monkeypatch, source):
    publisher = SohuPublisher()
    page = object()
    editor = SimpleNamespace(root=page, selector='[data-geo-sohu-body="1"]', priority="dedicated")
    resolve = AsyncMock(return_value=editor)
    monkeypatch.setattr(sohu_mod.fk, "resolve_body_editor", resolve)
    upload = AsyncMock(side_effect=lambda _root, _sel, html, _inline: html)
    publisher._upload_and_rewrite_images = upload
    writes: list[str] = []

    async def evaluate(_root, _script, *, default, _func, _arg):
        if _func == sohu_mod._CLEAR_QUILL_JS:
            return True
        if _func == sohu_mod._PASTE_QUILL_HTML_JS:
            writes.append(_arg[1])
            return True
        if _func == sohu_mod._READ_QUILL_MODEL_HTML_JS:
            return writes[-1] if writes else None
        raise AssertionError("unexpected write path")

    monkeypatch.setattr(sohu_mod.bk, "eval_script", evaluate)
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", _no_sleep)

    result = await publisher._fill_body(page, Article(title="标题长度合格", content=source))

    assert result.strategy == "html_only_paste"
    assert result.dispatched is True
    assert len(writes) == 1
    if source.startswith("|"):
        assert "<table>" in writes[0]
    resolve.assert_awaited_once()
    upload.assert_awaited_once()


@pytest.mark.asyncio
async def test_sohu_pastes_enterprise_html_without_heading_conversion(monkeypatch):
    publisher = SohuPublisher()
    page = object()
    html = '<h2 id="section">小标题</h2><p><strong>重点</strong></p>'
    publisher._render_body_html = AsyncMock(return_value=html)
    publisher._upload_and_rewrite_images = AsyncMock(side_effect=lambda _root, _sel, value, _inline: value)
    editor = SimpleNamespace(root=page, selector='[data-geo-sohu-body="1"]', priority="dedicated")
    monkeypatch.setattr(sohu_mod.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    writes = []

    async def evaluate(_root, _script, *, default, _func, _arg):
        if _func == sohu_mod._CLEAR_QUILL_JS:
            return True
        if _func == sohu_mod._PASTE_QUILL_HTML_JS:
            writes.append(_arg[1])
            return True
        if _func == sohu_mod._READ_QUILL_MODEL_HTML_JS:
            return writes[-1] if writes else None
        return default

    monkeypatch.setattr(sohu_mod.bk, "eval_script", evaluate)
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", _no_sleep)

    result = await publisher._fill_body(
        page, Article(title="标题长度合格", content="## 小标题\n\n**重点**")
    )

    assert result.dispatched is True
    assert writes == [html]
    publisher._render_body_html.assert_awaited_once_with(page, "## 小标题\n\n**重点**")


@pytest.mark.asyncio
async def test_sohu_body_uses_one_html_paste_without_draft_action(monkeypatch):
    publisher = SohuPublisher()
    captured: dict[str, object] = {}
    events: list[str] = []
    rich_html = (
        "<p><strong>小标题</strong></p>"
        "<ul><li>第一项</li><li>第二项</li></ul>"
    )

    class Page:
        async def reload(self, **kwargs) -> None:
            assert kwargs == {"wait_until": "commit", "timeout": 30000}
            events.append("reload")

        async def wait_for_load_state(self, state: str, **kwargs) -> None:
            assert state == "load"
            assert kwargs == {"timeout": 20000}
            events.append("load")

    async def execute(**kwargs):
        captured.update(kwargs)
        source = kwargs["authoritative_source"]
        for path in kwargs["strategies"]:
            assert await path.render(source) == rich_html
        assert "save_draft" not in kwargs
        assert "reload_draft" not in kwargs
        expected = sohu_mod.bk.summarize_html_structure(rich_html)
        return sohu_mod.bk.BodyWriteResult(
            strategy="html_only_paste",
            capability="rich_degraded",
            expected_structure=expected,
            actual_structure=sohu_mod.bk.StructureSummary(),
            text_coverage=0.0,
            format_preserved=False,
            dispatched=True,
            draft_reloaded=False,
            reason="write_dispatched",
        )

    publisher._upload_and_rewrite_images = AsyncMock(return_value=rich_html)
    page = Page()
    resolver = AsyncMock(
        return_value=SimpleNamespace(
            root=page, selector='[data-geo-sohu-body="1"]', priority="dedicated"
        )
    )
    monkeypatch.setattr(sohu_mod.fk, "resolve_body_editor", resolver)
    monkeypatch.setattr(sohu_mod.bk, "execute_body_write_repair", execute)
    monkeypatch.setattr(
        sohu_mod.bk, "wait_full_editor_text",
        AsyncMock(return_value=sohu_mod.bk.BodyTextReadback(
            True, True, sohu_mod.bk.summarize_html_structure(rich_html),
        )),
    )

    result = await publisher._fill_body(  # noqa: SLF001
        page, Article(title="标题长度合格", content="## 小标题\n\n- 第一项\n- 第二项")
    )

    assert captured["authoritative_source"].startswith("## 小标题")
    assert captured["capability"] == "rich_degraded"
    assert [path.strategy for path in captured["strategies"]] == ["html_only_paste"]
    assert publisher._upload_and_rewrite_images.await_count == 1
    assert events == []
    assert resolver.await_count == 1
    resolver.assert_any_await(
        page,
        sohu_mod._BODY_SELECTORS,
        timeout=20.0,
        marker="data-geo-sohu-body",
    )
    assert result.draft_reloaded is False


@pytest.mark.asyncio
async def test_sohu_clear_failure_stops_after_single_image_upload(monkeypatch, tmp_path):
    image = tmp_path / "inline.png"
    image.write_bytes(b"image bytes")
    publisher = SohuPublisher()
    page = object()
    editor = SimpleNamespace(
        root=page, selector='[data-geo-sohu-body="1"]', priority="dedicated"
    )
    monkeypatch.setattr(sohu_mod.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    upload = AsyncMock(return_value="https://res.mp.sohu.com/inline.png")
    publisher._upload_inline_image = upload  # noqa: SLF001
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", _no_sleep)
    clears = 0
    writes = []

    async def evaluate(_root, _script, *, default, _func, _arg):
        nonlocal clears
        if _func == sohu_mod._CLEAR_QUILL_JS:  # noqa: SLF001
            clears += 1
            return False
        if _func == sohu_mod._PASTE_QUILL_HTML_JS:  # noqa: SLF001
            writes.append(_arg[1])
            return True
        raise AssertionError("unexpected editor operation")

    monkeypatch.setattr(sohu_mod.bk, "eval_script", evaluate)
    with pytest.raises(PlatformDownError, match="粘贴未确认派发"):
        await publisher._fill_body(  # noqa: SLF001
            page,
            Article(
                title="搜狐单次上传测试",
                content="正文\n\n![配图](inline.png)",
                inline_images={"inline.png": str(image)},
            ),
        )

    assert clears == 1
    upload.assert_awaited_once()
    assert writes == []


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "failure",
    [asyncio.TimeoutError("paste timed out"), RuntimeError("context destroyed")],
)
async def test_sohu_unknown_image_paste_stops_before_body_strategy(
    monkeypatch, tmp_path, failure
):
    image = tmp_path / "inline.png"
    image.write_bytes(b"image bytes")
    publisher = SohuPublisher()
    page = SimpleNamespace(evaluate=AsyncMock(side_effect=failure))
    editor = SimpleNamespace(
        root=page, selector='[data-geo-sohu-body="1"]', priority="dedicated"
    )
    monkeypatch.setattr(sohu_mod.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    execute = AsyncMock()
    monkeypatch.setattr(sohu_mod.bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="结果不确定"):
        await publisher._fill_body(  # noqa: SLF001
            page,
            Article(
                title="搜狐不明上传测试",
                content="正文\n\n![配图](inline.png)",
                inline_images={"inline.png": str(image)},
            ),
        )

    page.evaluate.assert_awaited_once()
    execute.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_missing_image_mapping_stops_before_any_upload(monkeypatch, tmp_path):
    image = tmp_path / "first.png"
    image.write_bytes(b"image bytes")
    publisher = SohuPublisher()
    upload = AsyncMock()
    publisher._upload_inline_image = upload  # noqa: SLF001

    with pytest.raises(PlatformDownError, match="缺少可上传的本地文件"):
        await publisher._upload_and_rewrite_images(  # noqa: SLF001
            object(),
            '[data-geo-sohu-body="1"]',
            '<p>正文</p><img src="first.png"><img src="missing.png">',
            {"first.png": str(image)},
        )

    upload.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_repeated_local_image_uploads_once(monkeypatch, tmp_path):
    image = tmp_path / "repeat.png"
    image.write_bytes(b"image bytes")
    publisher = SohuPublisher()
    upload = AsyncMock(return_value="https://res.mp.sohu.com/repeat.png")
    publisher._upload_inline_image = upload  # noqa: SLF001

    html = await publisher._upload_and_rewrite_images(  # noqa: SLF001
        object(),
        '[data-geo-sohu-body="1"]',
        '<p>前</p><img src="repeat.png"><p>后</p><img src="repeat.png">',
        {"repeat.png": str(image)},
    )

    assert html.count('src="https://res.mp.sohu.com/repeat.png"') == 2
    upload.assert_awaited_once()


@pytest.mark.asyncio
async def test_sohu_image_rewrite_keeps_enterprise_rendered_attributes(monkeypatch, tmp_path):
    image = tmp_path / "inline.png"
    image.write_bytes(b"image bytes")
    publisher = SohuPublisher()
    publisher._upload_inline_image = AsyncMock(return_value="https://res.mp.sohu.com/inline.png")
    source = '<p><img src="inline.png" alt="说明" class="hero" width="640"></p>'

    html = await publisher._upload_and_rewrite_images(
        object(), '[data-geo-sohu-body="1"]', source,
        {"inline.png": str(image)},
    )

    assert html == source.replace('src="inline.png"', 'src="https://res.mp.sohu.com/inline.png"')
    publisher._upload_inline_image.assert_awaited_once()


@pytest.mark.asyncio
async def test_sohu_empty_body_is_content_rejected_before_editor_write(monkeypatch):
    resolve = AsyncMock()
    monkeypatch.setattr(sohu_mod.fk, "resolve_body_editor", resolve)

    with pytest.raises(sohu_mod.ContentRejectedError, match="正文为空"):
        await SohuPublisher()._fill_body(  # noqa: SLF001
            object(), Article(title="标题长度合格", content=" \n ")
        )

    resolve.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_pending_inline_image_stops_before_editor_write(monkeypatch):
    resolve = AsyncMock()
    monkeypatch.setattr(sohu_mod.fk, "resolve_body_editor", resolve)

    with pytest.raises(sohu_mod.ContentRejectedError, match="未完成的插图占位符"):
        await SohuPublisher()._fill_body(
            object(), Article(title="标题长度合格", content="正文 ![插图](inline://7)")
        )

    resolve.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_body_resolver_prefers_dedicated_selector_without_detector(
    monkeypatch,
):
    class Candidate:
        async def evaluate(self, _script, arg):
            if isinstance(arg, dict):
                return {"eligible": True, "kind": "quill", "tag_name": "div"}
            assert arg == sohu_mod._BODY_MARKER
            return True

    page = object()
    candidate = Candidate()
    monkeypatch.setattr(
        sohu_mod.fk,
        "_dedicated_body_editor",
        AsyncMock(
            return_value=(
                candidate,
                page,
                0,
                {"kind": "quill", "tag_name": "div"},
            )
        ),
    )
    detector = AsyncMock(side_effect=AssertionError("detector must not run"))
    monkeypatch.setattr(sohu_mod.fk, "detect_body_editor", detector)
    monkeypatch.setattr(
        sohu_mod.fk, "_replace_editor_marker", AsyncMock(return_value=True)
    )

    resolved = await sohu_mod.fk.resolve_body_editor(
        page,
        sohu_mod._BODY_SELECTORS,
        timeout=0,
        marker=sohu_mod._BODY_MARKER,
    )

    assert resolved is not None
    assert resolved.priority == "dedicated"
    assert resolved.root is page
    assert resolved.selector == '[data-geo-sohu-body="1"]'
    detector.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_body_resolver_uses_detector_fallback(monkeypatch):
    page = object()
    fallback = sohu_mod.fk.DetectedEditor(
        kind="contenteditable",
        selector=".fallback-editor",
        priority="semantic",
        frame_scope="main",
        tag_name="div",
        locator=object(),
        root=page,
    )
    monkeypatch.setattr(
        sohu_mod.fk, "_dedicated_body_editor", AsyncMock(return_value=None)
    )
    detector = AsyncMock(return_value=fallback)
    monkeypatch.setattr(sohu_mod.fk, "detect_body_editor", detector)
    monkeypatch.setattr(
        sohu_mod.fk, "_replace_editor_marker", AsyncMock(return_value=True)
    )

    resolved = await sohu_mod.fk.resolve_body_editor(
        page,
        sohu_mod._BODY_SELECTORS,
        timeout=0,
        marker=sohu_mod._BODY_MARKER,
    )

    assert resolved is not None
    assert resolved.priority == "semantic"
    assert resolved.selector == '[data-geo-sohu-body="1"]'
    detector.assert_awaited_once_with(page, timeout=0)


@pytest.mark.asyncio
async def test_sohu_unsafe_or_missing_body_fails_before_write(monkeypatch):
    executor = AsyncMock(side_effect=AssertionError("write executor must not run"))
    monkeypatch.setattr(
        sohu_mod.fk, "resolve_body_editor", AsyncMock(return_value=None)
    )
    monkeypatch.setattr(sohu_mod.bk, "execute_body_write_repair", executor)

    with pytest.raises(PlatformDownError, match="正文编辑器未找到或不安全"):
        await SohuPublisher()._fill_body(  # noqa: SLF001
            object(), Article(title="标题长度合格", content="正文内容")
        )

    executor.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_generic_markdown_candidate_never_receives_quill_html(monkeypatch):
    page = object()
    generic = SimpleNamespace(
        root=page,
        selector='[data-geo-sohu-body="1"]',
        priority="semantic",
        kind="textarea",
    )
    executor = AsyncMock(side_effect=AssertionError("Quill write must not run"))
    monkeypatch.setattr(
        sohu_mod.fk, "resolve_body_editor", AsyncMock(return_value=generic)
    )
    monkeypatch.setattr(sohu_mod.bk, "execute_body_write_repair", executor)

    with pytest.raises(PlatformDownError, match="不是已验证的 Quill 模式"):
        await SohuPublisher()._fill_body(  # noqa: SLF001
            page, Article(title="标题长度合格", content="## 原始 Markdown\n\n**重点**")
        )

    executor.assert_not_awaited()












def test_sohu_dry_run_stops_after_controls_without_body_readback(monkeypatch):
    events: list[str] = []
    pub = SohuPublisher()
    expected = sohu_mod.bk.summarize_html_structure(
        "<p><strong>小标题</strong></p><ul><li>第一项</li><li>第二项</li></ul>"
    )
    write_result = sohu_mod.bk.BodyWriteResult(
        mode="quill",
        capability="rich_degraded",
        expected_structure=expected,
        actual_structure=expected,
        format_preserved=True,
        dispatched=True,
    )

    async def guard(_page):
        events.append("guard")

    async def fill_title(_page, _title):
        events.append("title")

    async def fill_body(_page, _article):
        events.append("body")
        return write_result

    async def fill_summary(_page, _summary):
        events.append("summary")

    async def upload_cover(_page, _path, _step):
        events.append("cover")

    async def declaration(_page, _declare_ai):
        events.append("declaration")
        return "无需声明"

    async def visible(_page, _selector, _timeout):
        events.append("publish-button")
        return True

    publish_eval = AsyncMock(
        side_effect=AssertionError("dry-run evaluated irreversible publish click")
    )

    monkeypatch.setattr(sohu_mod, "desktop_editor_prepared", lambda _page: True)
    monkeypatch.setattr(sohu_mod, "_wait_visible_ok", visible)
    monkeypatch.setattr(sohu_mod.bk, "eval_script", publish_eval)
    pub._guard_risk_control = guard
    pub._fill_title = fill_title
    pub._fill_body = fill_body
    pub._fill_summary = fill_summary
    pub._upload_cover = upload_cover
    pub._select_creation_declaration = declaration

    result = asyncio.run(
        pub.publish(
            FakePage(),
            Account(id=1, platform_code="sohu"),
            Article(title="标题长度合格", content="正文"),
            PublishOpts(dry_run=True),
        )
    )

    assert result.platform_post_id == "dry-run"
    assert events[-2:] == ["declaration", "publish-button"]
    publish_eval.assert_not_awaited()


def test_title_selector_covers_visible_control_variants():
    assert 'input[placeholder*="请输入标题"]' in sohu_mod._TITLE_SELECTOR
    assert 'textarea[placeholder*="请输入标题"]' in sohu_mod._TITLE_SELECTOR
    assert '[contenteditable="true"]' in sohu_mod._TITLE_SELECTOR




def test_sohu_confirmation_is_scoped_and_checkpointed_once(monkeypatch):
    events: list[tuple[str, str]] = []
    reads = iter(["absent", "ready", True])

    async def fake_eval(*_args, **_kwargs):
        return next(reads)

    async def on_step(step: str, state: str) -> None:
        events.append((step, state))

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", _no_sleep)

    clicked = asyncio.run(
        SohuPublisher()._click_publish_confirmation_once(
            FakePage(), on_step, timeout=1.0
        )
    )

    assert clicked is True
    assert events == [
        ("确认搜狐最终发布", "final_submit_continuation"),
        ("搜狐确认阶段结束", "final_submit_continuation_end"),
    ]


def test_sohu_confirmation_click_uncertainty_never_retries(monkeypatch):
    calls = 0

    async def fake_eval(*_args, **_kwargs):
        nonlocal calls
        calls += 1
        return "ready" if calls == 1 else False

    async def on_step(_step: str, _state: str) -> None:
        return None

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)

    with pytest.raises(UnknownError, match="禁止再次点击"):
        asyncio.run(
            SohuPublisher()._click_publish_confirmation_once(
                FakePage(), on_step, timeout=1.0
            )
        )
    assert calls == 2


def test_sohu_confirmation_skips_click_if_receipt_arrives_during_checkpoint(monkeypatch):
    calls = 0

    async def fake_eval(*_args, **_kwargs):
        nonlocal calls
        calls += 1
        return "ready"

    async def run():
        receipt = asyncio.get_running_loop().create_future()

        async def on_step(_step: str, _state: str) -> None:
            receipt.set_result(("1034769977", ""))

        return await SohuPublisher()._click_publish_confirmation_once(
            FakePage(), on_step, timeout=1.0, receipt=receipt
        )

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    assert asyncio.run(run()) is False
    assert calls == 1


@pytest.mark.parametrize("change", ["navigation", "failure"])
def test_sohu_confirmation_rechecks_after_probe_before_checkpoint(monkeypatch, change):
    page = FakePage()
    page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    failed = False
    clicks = 0
    on_step = AsyncMock()

    async def may_confirm():
        return (not failed and sohu_mod._navigation_route_class(page.url) == "creator_editor")

    async def fake_eval(_page, _selector, *, default, _func, _arg):
        nonlocal failed, clicks
        if _func == sohu_mod._PROBE_PUBLISH_CONFIRM_JS:
            if change == "navigation":
                page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
            else:
                failed = True
            return "ready"
        if _func == sohu_mod._CLICK_MARKED_PUBLISH_CONFIRM_JS:
            clicks += 1
            return True
        return default

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    assert asyncio.run(SohuPublisher()._click_publish_confirmation_once(
        page, on_step, timeout=1.0, can_confirm=may_confirm
    )) is False
    assert clicks == 0
    on_step.assert_not_awaited()


def test_sohu_confirmation_rechecks_after_continuation_checkpoint(monkeypatch):
    failed = False
    clicks = 0

    async def may_confirm():
        return not failed

    async def on_step(_step, _state):
        nonlocal failed
        failed = True

    async def fake_eval(_page, _selector, *, default, _func, _arg):
        nonlocal clicks
        if _func == sohu_mod._PROBE_PUBLISH_CONFIRM_JS:
            return "ready"
        if _func == sohu_mod._CLICK_MARKED_PUBLISH_CONFIRM_JS:
            clicks += 1
            return True
        return default

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    assert asyncio.run(SohuPublisher()._click_publish_confirmation_once(
        FakePage(), on_step, timeout=1.0, can_confirm=may_confirm
    )) is False
    assert clicks == 0


_RICH_DEGRADED_FIXTURE_MARKDOWN = """## 映射标题

正文 **重点**。

- 列表一
- 列表二

> 引用内容

```python
print("ok")
```

![示例图](fixture-image.png)

收尾段落。
"""


def _damage_persisted_sohu_html(html: str, damage: str | None) -> str:
    """Model the editor DOM returned by Sohu after a successful draft reload."""
    if damage == "title":
        return html.replace(
            "<p><strong>映射标题</strong></p>", "<p>映射标题</p>", 1
        )
    if damage == "list":
        return html.replace(
            "<ul><li>列表一</li><li>列表二</li></ul>",
            "<p>列表一列表二</p>",
            1,
        )
    if damage == "blockquote":
        return html.replace(
            "<blockquote><p>引用内容</p></blockquote>", "<p>引用内容</p>", 1
        )
    if damage == "code":
        return re.sub(
            r'<pre><code class="language-python">(.*?)</code></pre>',
            r"<p>\1</p>",
            html,
            count=1,
            flags=re.S,
        )
    if damage == "image":
        return re.sub(r"<img\b[^>]*>", "", html, count=1, flags=re.I)
    if damage == "partial":
        return html.replace("<p>收尾段落。</p>", "", 1)
    return html


class _SohuDomLocator:
    def __init__(self, page: "_SohuDraftDomPage", selector: str) -> None:
        self.page = page
        self.selector = selector

    def nth(self, index: int):
        assert index == 0
        return self

    async def count(self) -> int:
        if self.selector == sohu_mod._QUILL_SELECTOR:
            return 1
        if self.selector == f'[{sohu_mod._BODY_MARKER}="1"]':
            return int(self.page.marker_set)
        return 0

    async def is_visible(self) -> bool:
        return True

    async def evaluate(self, script: str, arg=None):
        if isinstance(arg, dict):
            return {"eligible": True, "kind": "quill", "tag_name": "div"}
        if arg == sohu_mod._BODY_MARKER:
            self.page.marker_set = True
            self.page.marker_sets += 1
            return True
        if "disabled || el.readOnly" in script:
            return False
        if "HTMLTextAreaElement" in script and "isContentEditable" in script:
            return True
        raise AssertionError("unexpected locator evaluation")

    async def evaluate_all(self, _script: str, marker: str) -> None:
        assert marker == sohu_mod._BODY_MARKER
        self.page.marker_set = False


class _SohuDraftDomPage:
    """Small stateful Quill DOM: write -> save -> remount -> persisted readback."""

    def __init__(
        self,
        damage: str | None = None,
        write_outcomes: dict[str, str] | None = None,
    ) -> None:
        self.frames = [self]
        self.damage = damage
        self.write_outcomes = write_outcomes or {}
        self.current_html = ""
        self.saved_html = ""
        self.marker_set = False
        self.marker_sets = 0
        self.saves = 0
        self.reloads = 0
        self.writes = 0
        self.write_attempts: list[str] = []

    def locator(self, selector: str) -> _SohuDomLocator:
        return _SohuDomLocator(self, selector)

    async def evaluate(self, script: str, arg=None):
        if script == sohu_mod._CLEAR_QUILL_JS:
            self.current_html = ""
            return True
        if script in {
            sohu_mod._SET_QUILL_API_JS,
            sohu_mod._PASTE_QUILL_HTML_JS,
            sohu_mod._QUILL_DOM_INPUT_JS,
        }:
            strategy = {
                sohu_mod._SET_QUILL_API_JS: "quill_api",
                sohu_mod._PASTE_QUILL_HTML_JS: "html_only_paste",
                sohu_mod._QUILL_DOM_INPUT_JS: "dom_compatible_html",
            }[script]
            self.write_attempts.append(strategy)
            outcome = self.write_outcomes.get(strategy, "success")
            if outcome == "fail":
                return False
            assert arg[0] == f'[{sohu_mod._BODY_MARKER}="1"]'
            self.current_html = (
                "<p>只写入部分正文</p>" if outcome == "partial" else
                arg[1].rsplit("<p>", 1)[0] if outcome == "prefix" else arg[1]
            )
            self.writes += 1
            return True
        if script == sohu_mod._READ_QUILL_MODEL_HTML_JS:
            return self.current_html
        if script == sohu_mod._REPLACE_QUILL_MODEL_JS:
            self.current_html = arg[1]
            self.write_attempts.append("quill_model_replace")
            return True
        raise AssertionError("unexpected page evaluation")

    async def save_draft(self, _page) -> bool:
        self.saves += 1
        self.saved_html = _damage_persisted_sohu_html(
            self.current_html, self.damage
        )
        return True

    async def reload(self, **kwargs) -> None:
        assert kwargs == {"wait_until": "commit", "timeout": 30000}
        self.reloads += 1
        self.marker_set = False
        self.current_html = self.saved_html

    async def wait_for_load_state(self, state: str, **kwargs) -> None:
        assert state == "load"
        assert kwargs == {"timeout": 20000}


def _wire_sohu_dom_fixture(
    monkeypatch, publisher: SohuPublisher, page: _SohuDraftDomPage
) -> None:

    async def rewrite_fixture_image(_root, _selector, html: str, _inline) -> str:
        return html.replace(
            'src="fixture-image.png"',
            'src="https://res.mp.sohu.com/fixture-image.png"',
        )

    publisher._upload_and_rewrite_images = rewrite_fixture_image
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", _no_sleep)
    wait_full = sohu_mod.bk.wait_full_editor_text

    async def fast_wait(read_html, expected_html, *, timeout_s):
        return await wait_full(read_html, expected_html, timeout_s=min(timeout_s, 0.05))

    monkeypatch.setattr(sohu_mod.bk, "wait_full_editor_text", fast_wait)


@pytest.mark.asyncio
async def test_sohu_real_resolver_repair_preserves_complete_mapping_without_save(
    monkeypatch,
):
    publisher = SohuPublisher()
    page = _SohuDraftDomPage()
    _wire_sohu_dom_fixture(monkeypatch, publisher, page)

    result = await publisher._fill_body(  # noqa: SLF001
        page,
        Article(
            title="搜狐完整映射测试",
            content=_RICH_DEGRADED_FIXTURE_MARKDOWN,
        ),
    )

    assert result.strategy == "html_only_paste"
    assert result.capability == "rich_degraded"
    assert result.format_preserved is False
    assert result.draft_reloaded is False
    assert result.actual_structure.text_length == result.expected_structure.text_length
    assert result.reason == "editor_text_verified"
    assert result.expected_structure.heading >= 1
    assert result.expected_structure.bold >= 1
    assert result.expected_structure.list_item == 2
    assert result.expected_structure.blockquote == 1
    assert result.expected_structure.code == 1
    assert result.expected_structure.image == 1
    assert page.saves == 0
    assert page.reloads == 0
    assert page.writes == 1
    assert page.marker_sets == 1
    assert publisher._body_editor_root is page


@pytest.mark.asyncio
async def test_sohu_failed_first_write_stops_without_repeated_dispatch(monkeypatch):
    publisher = SohuPublisher()
    page = _SohuDraftDomPage(write_outcomes={"html_only_paste": "fail"})
    _wire_sohu_dom_fixture(monkeypatch, publisher, page)
    with pytest.raises(PlatformDownError, match="粘贴未确认派发"):
        await publisher._fill_body(  # noqa: SLF001
            page, Article(title="搜狐失败写入", content=_RICH_DEGRADED_FIXTURE_MARKDOWN)
        )
    assert page.write_attempts == ["html_only_paste"]
    assert page.saves == page.reloads == 0


@pytest.mark.asyncio
async def test_sohu_partial_nonprefix_stops_without_duplicate_paste(monkeypatch):
    publisher = SohuPublisher()
    page = _SohuDraftDomPage(write_outcomes={"html_only_paste": "partial"})
    _wire_sohu_dom_fixture(monkeypatch, publisher, page)
    with pytest.raises(PlatformDownError, match="正文未完整进入编辑器"):
        await publisher._fill_body(  # noqa: SLF001
            page, Article(title="搜狐派发测试", content=_RICH_DEGRADED_FIXTURE_MARKDOWN)
        )
    assert page.write_attempts == ["html_only_paste"]
    assert page.saves == page.reloads == 0


@pytest.mark.asyncio
async def test_sohu_long_prefix_is_replaced_once_in_quill_model(monkeypatch):
    publisher = SohuPublisher()
    page = _SohuDraftDomPage(write_outcomes={"html_only_paste": "prefix"})
    _wire_sohu_dom_fixture(monkeypatch, publisher, page)
    article = Article(
        title="搜狐长文修复测试",
        content=_RICH_DEGRADED_FIXTURE_MARKDOWN + "\n\n" + "完整长段落" * 600 + "\n\n收尾段落。",
    )
    result = await publisher._fill_body(page, article)  # noqa: SLF001
    assert result.reason == "editor_text_verified"
    assert result.text_coverage == 1.0
    assert page.write_attempts == ["html_only_paste", "quill_model_replace"]
    assert page.saves == page.reloads == 0


def _quill_chromium_fixture(body_html: str = "", *, handle_paste: bool = True) -> str:
    """Representative Sohu Quill DOM with an optional paste handler.

    This is deliberately a browser fixture rather than another Python fake:
    production JavaScript must resolve ``Quill.find``, update the editable DOM,
    dispatch an input event, survive a complete document remount, and then be
    read through the production selector again.
    """
    paste_handler = """
        editor.addEventListener('paste', event => {
          event.preventDefault();
          editor.innerHTML = event.clipboardData.getData('text/html');
          notify('insertFromPaste');
        });
    """ if handle_paste else ""
    return f"""
    <style>
      .ql-container {{ display:block; width:720px; min-height:360px; }}
      .ql-editor {{ display:block; width:700px; min-height:320px; }}
    </style>
    <div id="save-state">已保存</div>
    <div class="ql-container">
      <div class="ql-editor" contenteditable="true" aria-label="文章正文编辑器">
        {body_html}
      </div>
    </div>
    <script>
      (() => {{
        const editor = document.querySelector('.ql-editor');
        const notify = inputType => editor.dispatchEvent(new InputEvent('input', {{
          bubbles: true, inputType
        }}));
        {paste_handler}
        const instance = {{
          root: editor,
          getContents() {{
            const ops = [];
            const walk = node => {{
              if (node.nodeType === Node.TEXT_NODE) {{
                if (node.nodeValue) ops.push({{insert: node.nodeValue}});
              }} else if (node.nodeType === Node.ELEMENT_NODE) {{
                if (node.tagName === 'IMG') {{
                  ops.push({{insert: {{image: node.src}}}});
                  return;
                }}
                for (const child of node.childNodes) walk(child);
                if (['P','DIV','LI','BLOCKQUOTE','PRE','H1','H2','H3'].includes(node.tagName))
                  ops.push({{insert: '\\n'}});
              }}
            }};
            for (const child of editor.childNodes) walk(child);
            return {{ops}};
          }},
          clipboard: {{
            convert(value) {{
              const html = typeof value === 'string' ? value : value.html;
              const plain = new DOMParser().parseFromString(html,'text/html').body.textContent || '';
              return {{ops:[{{insert: plain}}], html}};
            }},
            dangerouslyPasteHTML(_index, html) {{
              editor.innerHTML = html;
              notify('insertFromPaste');
            }}
          }},
          setContents(delta) {{
            editor.innerHTML = Array.isArray(delta) ? '' : (delta.html || delta.ops?.[0]?.insert || '');
            notify('deleteContentBackward');
          }}
        }};
        editor.__quill = instance;
        window.Quill = {{ find(node) {{ return node === editor ? instance : null; }} }};
      }})();
    </script>
    """


def _damage_quill_reload(html: str, damage: str | None) -> str:
    if damage == "plain_heading":
        return html.replace(
            "<p><strong>映射标题</strong></p>", "<p>映射标题</p>", 1
        )
    if damage == "flattened_list":
        return html.replace(
            "<ul><li>列表一</li><li>列表二</li></ul>",
            "<p>列表一列表二</p>",
            1,
        )
    if damage == "flattened_quote":
        return html.replace(
            "<blockquote><p>引用内容</p></blockquote>", "<p>引用内容</p>", 1
        )
    if damage == "flattened_code":
        return re.sub(
            r'<pre><code class="language-python">(.*?)</code></pre>',
            r"<p>\1</p>",
            html,
            count=1,
            flags=re.S,
        )
    if damage == "missing_image":
        return re.sub(r"<img\b[^>]*>", "", html, count=1, flags=re.I)
    if damage == "truncated_tail":
        return html.replace("<p>收尾段落。</p>", "", 1)
    return html




@pytest.mark.asyncio
async def test_sohu_real_quill_write_verifies_full_text_without_draft(monkeypatch):
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page(viewport={"width": 960, "height": 720})
            await page.set_content(_quill_chromium_fixture())
            publisher = SohuPublisher()
            async def rewrite_fixture_image(_root, _selector, html: str, _inline) -> str:
                return html.replace(
                    'src="fixture-image.png"',
                    'src="https://res.mp.sohu.com/fixture-image.png"',
                )
            publisher._upload_and_rewrite_images = rewrite_fixture_image  # type: ignore[method-assign]  # noqa: SLF001
            monkeypatch.setattr(sohu_mod.asyncio, "sleep", _no_sleep)
            result = await publisher._fill_body(  # noqa: SLF001
                page,
                Article(title="搜狐 Chromium Quill 测试", content=_RICH_DEGRADED_FIXTURE_MARKDOWN),
            )
            assert result.strategy == "html_only_paste"
            assert result.dispatched is True
            assert result.format_preserved is False
            assert result.reason == "editor_text_verified"
            assert result.text_coverage == 1.0
            assert "收尾段落" in await page.locator('.ql-editor').inner_text()
            await page.set_content(_quill_chromium_fixture(handle_paste=False))
            with pytest.raises(PlatformDownError, match="粘贴未确认派发"):
                await SohuPublisher()._fill_body(  # noqa: SLF001
                    page, Article(title="搜狐未处理粘贴测试", content="正文内容")
                )
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_sohu_quill_model_replacement_script_overwrites_partial_body() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            await page.set_content(_quill_chromium_fixture("<p>长文前段</p>"))
            # A Quill 1 style converter may return a syntactically valid but
            # wrong Delta for Quill 2's object argument.
            await page.evaluate("""() => {
                document.querySelector('.ql-editor').__quill.clipboard.convert = value =>
                    typeof value === 'string' ? {
                        ops:[{insert:new DOMParser().parseFromString(value,'text/html').body.textContent || ''}],
                        html:value,
                    } : {ops:[{insert:'错误转换'}]};
            }""")
            target = "<p>长文前段</p><p>长文后段</p>"
            assert await page.evaluate(
                sohu_mod._REPLACE_QUILL_MODEL_JS, [sohu_mod._QUILL_SELECTOR, target],
            )
            actual = await page.evaluate(
                sohu_mod._READ_QUILL_MODEL_HTML_JS, sohu_mod._QUILL_SELECTOR,
            )
            assert sohu_mod.bk.normalized_html_visible_text(actual) == (
                sohu_mod.bk.normalized_html_visible_text(target)
            )
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_sohu_current_editor_without_public_quill_reads_ordered_dom() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            await page.set_content("""
                <div class="ql-editor" contenteditable="true">
                  <p>第一段完整文字</p><p>第二段完整文字</p>
                </div>
            """)
            observed = await page.evaluate(
                sohu_mod._READ_QUILL_MODEL_HTML_JS, ".ql-editor[contenteditable='true']",
            )
            expected = "<p>第一段完整文字</p><p>第二段完整文字</p>"
            assert sohu_mod.bk.normalized_html_visible_text(observed) == (
                sohu_mod.bk.normalized_html_visible_text(expected)
            )
            assert sohu_mod.bk.format_structure_preserved(
                sohu_mod.bk.summarize_html_structure(expected),
                sohu_mod.bk.summarize_html_structure(observed),
                "rich_degraded",
            )
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_sohu_quill_readback_rejects_full_dom_with_partial_delta() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            await page.set_content(_quill_chromium_fixture("<p>完整前段和后段</p>"))
            await page.evaluate("""() => {
                document.querySelector('.ql-editor').__quill.getContents = () =>
                    ({ops:[{insert:'完整前段'}]});
            }""")
            observed = await page.evaluate(
                sohu_mod._READ_QUILL_MODEL_HTML_JS, sohu_mod._QUILL_SELECTOR,
            )
            assert sohu_mod.bk.normalized_html_visible_text(observed) == "完整前段"
        finally:
            await browser.close()

@pytest.mark.parametrize(
    ("url", "status", "body", "expected"),
    [
        (
            "https://mp.sohu.com/api/news/addarticle",
            200,
            '{"code":0,"data":{"articleId":"1034769977","accountId":"122806174"}}',
            None,
        ),
        (
            "https://mp.sohu.com/api/news/addarticle",
            200,
            '{"code":500,"data":{"articleId":"1034769977"}}',
            None,
        ),
        (
            "https://mp.sohu.com/api/news/addarticle",
            200,
            '{"success":false,"code":0,"data":{"articleId":"1034769977"}}',
            None,
        ),
        (
            "https://mp.sohu.com/api/news/addarticle",
            200,
            '{"code":500,"data":{"code":0,"articleId":"1034769977"}}',
            None,
        ),
        (
            "https://mp.sohu.com/api/news/saveDraft",
            200,
            '{"code":0,"data":{"articleId":"1034769977"}}',
            None,
        ),
        (
            "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
            200,
            '{"code":2000000,"data":1034769977}',
            ("1034769977", ""),
        ),
        (
            "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
            200,
            '{"code":2000000,"data":{"id":1034769977}}',
            None,
        ),
        (
            "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
            200,
            '{"code":2000000,"data":1034769977,"success":false}',
            None,
        ),
        (
            "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
            200,
            '{"code":2000000,"data":1034769977,"errorCode":500}',
            None,
        ),
        (
            "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
            200,
            '{"code":3003,"data":1034769977}',
            None,
        ),
        (
            "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
            200,
            '{"code":200,"data":1034769977}',
            None,
        ),
        (
            "https://mp.sohu.com/mpbp/bp/news/v4/news/draft/v2",
            200,
            '{"code":2000000,"data":1034769977}',
            None,
        ),
    ],
)
def test_sohu_publish_api_receipt_requires_explicit_business_success(
    url, status, body, expected
):
    evidence = (
        sohu_mod._publish_response_evidence(status, body, url)  # noqa: SLF001
        if sohu_mod._is_publish_api_url(url)  # noqa: SLF001
        else None
    )
    assert evidence == expected


class _PublishEvidencePage:
    def __init__(self, url: str) -> None:
        self.url = url
        self.listeners: dict[str, object] = {}

    def on(self, event: str, callback) -> None:
        self.listeners[event] = callback

    def remove_listener(self, event: str, callback) -> None:
        if self.listeners.get(event) is callback:
            del self.listeners[event]


async def _prepare_publish_evidence_test(pub, monkeypatch, page, eval_script):
    monkeypatch.setattr(sohu_mod, "_wait_visible_ok", AsyncMock(return_value=True))
    monkeypatch.setattr(sohu_mod.bk, "eval_script", eval_script)
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", _no_sleep)
    pub._dismiss_overlays = AsyncMock()
    pub._verify_body_before_submit = AsyncMock()
    pub._click_publish_confirmation_once = AsyncMock(return_value=False)
    pub._guard_after_publish = AsyncMock()
    pub._has_text = AsyncMock(return_value=False)


def _capture_sohu_submit_diagnostic(monkeypatch):
    events = []
    monkeypatch.setattr(sohu_mod, "_log", SimpleNamespace(
        info=lambda message, *, extra: events.append((message, extra["fields"]))
    ))
    return events


@pytest.mark.asyncio
async def test_sohu_main_publish_checkpoint_then_unknown_without_retry(monkeypatch):
    pub = SohuPublisher()
    events = _capture_sohu_submit_diagnostic(monkeypatch)
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    checkpoints: list[tuple[str, str]] = []
    publish_calls = 0

    async def on_step(message: str, state: str) -> None:
        checkpoints.append((message, state))

    async def fake_eval(_page, _selector, *, default, _func, _arg):
        nonlocal publish_calls
        if _func == sohu_mod._CLICK_SEL_JS:
            publish_calls += 1
            # Models delivery followed by execution-context destruction.
            return False
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, fake_eval)
    monkeypatch.setattr(sohu_mod, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.03)

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await pub._click_publish_and_extract(page, on_step)

    assert publish_calls == 1
    assert checkpoints == [("提交搜狐最终发布", "final_submit_started")]
    assert page.listeners == {}
    assert events == [("sohu submit observation", {
        "sohu_submit_request": "not_observed",
        "sohu_submit_response": "not_observed",
        "sohu_submit_route": "editor_stayed",
        "sohu_submit_list": "not_checked",
        "sohu_submit_error": "none",
    })]


class _PublishObservationClock:
    def __init__(self, step: float):
        self.now = 0.0
        self.step = step

    def time(self):
        self.now += self.step
        return self.now

    def create_future(self):
        return asyncio.get_running_loop().create_future()


@pytest.mark.asyncio
async def test_sohu_uncertain_click_accepts_receipt_after_old_eight_second_window(monkeypatch):
    assert sohu_mod._UNCERTAIN_CLICK_OBSERVE_SECONDS == 90.0
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    clock = _PublishObservationClock(1.0)
    real_sleep = asyncio.sleep
    request = type("Request", (), {
        "method": "POST",
        "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
    })()
    response_sent = False

    class Response:
        status = 200

        def __init__(self):
            self.url = request.url
            self.request = request

        async def text(self):
            return '{"code":2000000,"data":1034769977}'

    async def evaluate(_page, _selector, *, default, _func, _arg):
        nonlocal response_sent
        if _func == sohu_mod._CLICK_SEL_JS:
            page.listeners["request"](request)
            return False
        if (_func == sohu_mod._SCOPED_SUBMIT_ERROR_JS and
                clock.now > 10 and not response_sent):
            page.listeners["response"](Response())
            response_sent = True
            await real_sleep(0)
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    with monkeypatch.context() as scoped:
        scoped.setattr(sohu_mod.asyncio, "get_event_loop", lambda: clock)
        result = await pub._click_publish_and_extract(page, AsyncMock())

    assert result == ""
    assert response_sent and clock.now > 8
    assert pub._submission_receipt == "publish_api_accepted"
    assert pub._accepted_post_id == "1034769977"
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_accepted_receipt_marks_publish_task_trace_across_callback_context(monkeypatch):
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    real_sleep = asyncio.sleep
    request = type("Request", (), {
        "method": "POST",
        "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
    })()

    class Response:
        status = 200
        url = request.url

        def __init__(self):
            self.request = request

        async def text(self):
            return '{"code":2000000,"data":1034769977}'

    async def evaluate(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._CLICK_SEL_JS:
            page.listeners["request"](request)
            # Playwright may dispatch the response callback from its own
            # ContextVar context rather than the current publish task.
            contextvars.Context().run(page.listeners["response"], Response())
            await real_sleep(0)
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    trace = sohu_mod.bk.start_pre_submit_trace()
    try:
        assert await pub._click_publish_and_extract(page, AsyncMock()) == ""
        assert pub._submission_receipt == "publish_api_accepted"
        assert trace.final_request_status == "response_observed"
        assert trace.final_receipt_status == "business_accepted"
    finally:
        sohu_mod.bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_sohu_final_observation_timeout_remains_unknown_without_second_click(monkeypatch):
    assert sohu_mod._PUBLISH_RESULT_TIMEOUT_SECONDS == 90.0
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    clock = _PublishObservationClock(30.0)
    clicks = 0

    async def evaluate(_page, _selector, *, default, _func, _arg):
        nonlocal clicks
        if _func == sohu_mod._CLICK_SEL_JS:
            clicks += 1
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    with monkeypatch.context() as scoped:
        scoped.setattr(sohu_mod.asyncio, "get_event_loop", lambda: clock)
        with pytest.raises(UnknownError, match="可归属于本次提交"):
            await pub._click_publish_and_extract(page, AsyncMock())

    assert clicks == 1
    assert clock.now >= 90
    assert pub._submission_receipt is None
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_accepts_fresh_publish_api_receipt(monkeypatch):
    pub = SohuPublisher()
    events = _capture_sohu_submit_diagnostic(monkeypatch)
    page = _PublishEvidencePage("https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle")
    real_sleep = asyncio.sleep

    class Response:
        url = "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2"
        status = 200
        request = type("Request", (), {
            "method": "POST",
            "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
        })()

        async def text(self):
            return '{"code":2000000,"data":1034769977}'

    async def fake_eval(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._CLICK_SEL_JS:
            page.listeners["request"](Response.request)
            page.listeners["response"](Response())
            await real_sleep(0)
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, fake_eval)
    result = await pub._click_publish_and_extract(page, AsyncMock())

    assert result == ""
    assert pub._submission_receipt == "publish_api_accepted"
    assert pub._accepted_post_id == "1034769977"
    pub._click_publish_confirmation_once.assert_not_awaited()  # noqa: SLF001
    assert page.listeners == {}
    assert events[0][1] == {
        "sohu_submit_request": "response_observed",
        "sohu_submit_response": "business_accepted",
        "sohu_submit_route": "editor_stayed",
        "sohu_submit_list": "not_checked",
        "sohu_submit_error": "none",
    }
    assert not any("1034769977" in str(value) for value in events[0][1].values())


@pytest.mark.asyncio
@pytest.mark.parametrize("probe_failure", ["confirmation", "page_guard"])
async def test_sohu_keeps_fresh_receipt_when_post_click_probe_raises(
    monkeypatch, probe_failure,
):
    pub = SohuPublisher()
    events = _capture_sohu_submit_diagnostic(monkeypatch)
    page = _PublishEvidencePage("https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle")
    real_sleep = asyncio.sleep
    clicks = 0
    request = type("Request", (), {
        "method": "POST",
        "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
    })()

    class Response:
        status = 200

        def __init__(self):
            self.url = request.url
            self.request = request

        async def text(self):
            return '{"code":2000000,"data":1034769977}'

    async def emit_receipt():
        page.listeners["request"](request)
        page.listeners["response"](Response())
        await real_sleep(0.01)

    async def fake_eval(_page, _selector, *, default, _func, _arg):
        nonlocal clicks
        if _func == sohu_mod._CLICK_SEL_JS:
            clicks += 1
            if probe_failure == "page_guard":
                page.listeners["request"](request)
            return True
        if _func == sohu_mod._SCOPED_SUBMIT_ERROR_JS:
            return False
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, fake_eval)
    if probe_failure == "confirmation":
        async def confirmation(*_args, **_kwargs):
            await emit_receipt()
            raise RuntimeError("editor context destroyed")

        pub._click_publish_confirmation_once = confirmation
    else:
        async def guard(_page):
            page.listeners["response"](Response())
            await real_sleep(0.01)
            raise RuntimeError("editor context destroyed")

        pub._guard_after_publish = guard

    assert await pub._click_publish_and_extract(page, AsyncMock()) == ""
    assert pub._submission_receipt == "publish_api_accepted"
    assert clicks == 1
    assert page.listeners == {}
    assert events[0][1]["sohu_submit_response"] == "business_accepted"
    assert events[0][1]["sohu_submit_error"] == "observer_error"


@pytest.mark.asyncio
async def test_sohu_waits_for_accepted_receipt_after_post_click_login_redirect(
    monkeypatch,
):
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    request = type("Request", (), {
        "method": "POST",
        "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
    })()

    class Response:
        status = 200

        def __init__(self):
            self.url = request.url
            self.request = request

        async def text(self):
            return '{"code":2000000,"data":1034769977}'

    async def fake_eval(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._CLICK_SEL_JS:
            page.listeners["request"](request)
            return True
        if _func == sohu_mod._SCOPED_SUBMIT_ERROR_JS:
            return False
        return default

    real_sleep = asyncio.sleep
    await _prepare_publish_evidence_test(pub, monkeypatch, page, fake_eval)

    async def yield_once(*_args, **_kwargs):
        await real_sleep(0)

    monkeypatch.setattr(sohu_mod.asyncio, "sleep", yield_once)
    guard_calls = 0

    async def guard(_page):
        nonlocal guard_calls
        guard_calls += 1
        if guard_calls == 1:
            page.listeners["response"](Response())
        raise LoginRequiredError("post-click login redirect")

    pub._guard_after_publish = guard
    result = await pub._click_publish_and_extract(page, AsyncMock())

    assert result == ""
    assert pub._submission_receipt == "publish_api_accepted"
    assert guard_calls == 1
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_post_click_login_redirect_without_receipt_stays_unknown(
    monkeypatch,
):
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    clicks = 0

    async def fake_eval(_page, _selector, *, default, _func, _arg):
        nonlocal clicks
        if _func == sohu_mod._CLICK_SEL_JS:
            clicks += 1
            return True
        if _func == sohu_mod._SCOPED_SUBMIT_ERROR_JS:
            return False
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, fake_eval)
    pub._guard_after_publish = AsyncMock(
        side_effect=LoginRequiredError("post-click login redirect")
    )
    monkeypatch.setattr(sohu_mod, "_PUBLISH_RESULT_TIMEOUT_SECONDS", 0)

    with pytest.raises(UnknownError):
        await pub._click_publish_and_extract(page, AsyncMock())

    assert clicks == 1
    assert pub._submission_receipt is None
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_body_success_words_and_management_or_old_article_urls_are_not_evidence(
    monkeypatch,
):
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
    )
    patterns: list[str] = []

    async def fake_eval(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._CLICK_SEL_JS:
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, fake_eval)

    async def body_contains_words(_page, pattern):
        patterns.append(pattern)
        return bool(re.search(r"发布成功|已发布", pattern))

    pub._has_text = body_contains_words
    monkeypatch.setattr(sohu_mod, "_PUBLISH_RESULT_TIMEOUT_SECONDS", 0.0)

    with pytest.raises(UnknownError, match="可归属于本次提交"):
        await pub._click_publish_and_extract(page, AsyncMock())

    assert all("发布成功" not in pattern and "已发布" not in pattern for pattern in patterns)
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_uncertain_first_click_accepts_editor_to_loaded_list_once(monkeypatch):
    pub = SohuPublisher()
    events = _capture_sohu_submit_diagnostic(monkeypatch)
    real_sleep = asyncio.sleep
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    clicks = 0
    checkpoints = []

    async def evaluate(_page, _selector, *, default, _func, _arg):
        nonlocal clicks
        if _func == sohu_mod._CLICK_SEL_JS:
            clicks += 1
            request = type("Request", (), {
                "method": "POST",
                "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
            })()
            page.listeners["request"](request)
            response = type("Response", (), {
                "request": request, "url": request.url, "status": 200,
                "text": AsyncMock(return_value="{}"),
            })()
            page.listeners["response"](response)
            page.listeners["requestfinished"](request)
            page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
            await real_sleep(0)
            return False  # navigation destroyed the click context
        if _func == sohu_mod._MANAGEMENT_LIST_READY_JS:
            return True
        return default

    async def checkpoint(message, state):
        checkpoints.append((message, state))

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    assert await pub._click_publish_and_extract(page, checkpoint) == ""
    assert pub._submission_receipt == "post_submit_content_list"
    assert clicks == 1
    assert checkpoints == [("提交搜狐最终发布", "final_submit_started")]
    pub._click_publish_confirmation_once.assert_not_awaited()
    assert page.listeners == {}
    assert events[0][1] == {
        "sohu_submit_request": "response_observed",
        "sohu_submit_response": "no_acceptance_evidence",
        "sohu_submit_route": "editor_to_management",
        "sohu_submit_list": "loaded",
        "sohu_submit_error": "none",
    }


@pytest.mark.asyncio
@pytest.mark.parametrize("failure_mode", ["unfinished", "requestfailed", "multiple"])
async def test_sohu_loaded_old_list_cannot_replace_unique_completed_submit(
    monkeypatch, failure_mode,
):
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    clicks = 0
    real_sleep = asyncio.sleep

    async def evaluate(_page, _selector, *, default, _func, _arg):
        nonlocal clicks
        if _func == sohu_mod._CLICK_SEL_JS:
            clicks += 1
            request = type("Request", (), {
                "method": "POST",
                "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
            })()
            page.listeners["request"](request)
            page.listeners["response"](type("Response", (), {
                "request": request, "url": request.url, "status": 200,
                "text": AsyncMock(return_value="{}"),
            })())
            if failure_mode == "requestfailed":
                page.listeners["requestfailed"](request)
            elif failure_mode == "multiple":
                page.listeners["requestfinished"](request)
                page.listeners["request"](type("Request", (), {
                    "method": "POST", "url": request.url,
                })())
            page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
            await real_sleep(0)
            return False
        if _func == sohu_mod._MANAGEMENT_LIST_READY_JS:
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    monkeypatch.setattr(sohu_mod, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.03)
    with pytest.raises(UnknownError, match="禁止再次点击"):
        await pub._click_publish_and_extract(page, AsyncMock())
    assert clicks == 1
    assert pub._submission_receipt is None
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_explicit_publish_api_failure_vetoes_list_navigation(monkeypatch):
    pub = SohuPublisher()
    events = _capture_sohu_submit_diagnostic(monkeypatch)
    real_sleep = asyncio.sleep
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    request = type("Request", (), {
        "method": "POST",
        "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
    })()

    class Response:
        status = 200

        def __init__(self):
            self.url = request.url
            self.request = request

        async def text(self):
            return '{"code":40001,"success":false,"data":1034769977}'

    async def evaluate(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._CLICK_SEL_JS:
            page.listeners["request"](request)
            page.listeners["response"](Response())
            page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
            await real_sleep(0)
            return False
        if _func == sohu_mod._MANAGEMENT_LIST_READY_JS:
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    with pytest.raises(UnknownError, match="请求返回失败"):
        await pub._click_publish_and_extract(page, AsyncMock())
    assert pub._submission_receipt is None
    assert events[0][1]["sohu_submit_request"] == "response_observed"
    assert events[0][1]["sohu_submit_response"] == "business_failure"
    assert events[0][1]["sohu_submit_route"] == "editor_to_management"
    assert events[0][1]["sohu_submit_list"] == "loaded"
    assert events[0][1]["sohu_submit_error"] == "publish_response"


@pytest.mark.asyncio
async def test_sohu_delayed_publish_failure_vetoes_loaded_list(monkeypatch):
    pub = SohuPublisher()
    real_sleep = asyncio.sleep
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    request = type("Request", (), {
        "method": "POST",
        "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
    })()
    delayed_response = False

    class Response:
        status = 400

        def __init__(self):
            self.url = request.url
            self.request = request

        async def text(self):
            return '{"code":40001,"success":false}'

    async def evaluate(_page, _selector, *, default, _func, _arg):
        nonlocal delayed_response
        if _func == sohu_mod._CLICK_SEL_JS:
            page.listeners["request"](request)
            page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
            return False
        if _func == sohu_mod._MANAGEMENT_LIST_READY_JS:
            assert "response" in page.listeners
            page.listeners["response"](Response())
            delayed_response = True
            await real_sleep(0)
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    with pytest.raises(UnknownError, match="请求返回失败"):
        await pub._click_publish_and_extract(page, AsyncMock())
    assert delayed_response
    assert pub._submission_receipt is None
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_unsettled_publish_request_does_not_promote_old_list(monkeypatch):
    pub = SohuPublisher()
    events = _capture_sohu_submit_diagnostic(monkeypatch)
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )

    async def evaluate(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._CLICK_SEL_JS:
            page.listeners["request"](type("Request", (), {
                "method": "POST",
                "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
            })())
            page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
            return False
        if _func == sohu_mod._MANAGEMENT_LIST_READY_JS:
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    monkeypatch.setattr(sohu_mod, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.03)
    with pytest.raises(UnknownError, match="禁止再次点击"):
        await pub._click_publish_and_extract(page, AsyncMock())
    assert pub._submission_receipt is None
    assert events[0][1] == {
        "sohu_submit_request": "dispatched",
        "sohu_submit_response": "not_observed",
        "sohu_submit_route": "editor_to_management",
        "sohu_submit_list": "loaded",
        "sohu_submit_error": "none",
    }


@pytest.mark.asyncio
async def test_sohu_list_without_fresh_publish_request_remains_unknown(monkeypatch):
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )

    async def evaluate(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._CLICK_SEL_JS:
            page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
            return False
        if _func == sohu_mod._MANAGEMENT_LIST_READY_JS:
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    monkeypatch.setattr(sohu_mod, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.0)
    with pytest.raises(UnknownError, match="禁止再次点击"):
        await pub._click_publish_and_extract(page, AsyncMock())
    assert pub._submission_receipt is None


@pytest.mark.asyncio
async def test_sohu_navigation_before_list_render_never_clicks_confirmation(monkeypatch):
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )

    async def evaluate(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._CLICK_SEL_JS:
            page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    monkeypatch.setattr(sohu_mod, "_PUBLISH_RESULT_TIMEOUT_SECONDS", 0.0)
    with pytest.raises(UnknownError, match="可归属于本次提交"):
        await pub._click_publish_and_extract(page, AsyncMock())
    pub._click_publish_confirmation_once.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_list_navigation_requires_no_fresh_submit_error(monkeypatch):
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    clicks = 0

    async def evaluate(_page, _selector, *, default, _func, _arg):
        nonlocal clicks
        if _func == sohu_mod._CLICK_SEL_JS:
            clicks += 1
            page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
            return False
        if _func == sohu_mod._SCOPED_SUBMIT_ERROR_JS:
            return clicks > 0
        if _func == sohu_mod._MANAGEMENT_LIST_READY_JS:
            return True
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    with pytest.raises(ContentRejectedError, match="平台错误提示"):
        await pub._click_publish_and_extract(page, AsyncMock())
    assert pub._submission_receipt is None
    assert clicks == 1


@pytest.mark.asyncio
async def test_sohu_old_request_response_cannot_prove_new_submit(monkeypatch):
    pub = SohuPublisher()
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    request = type("Request", (), {
        "method": "POST", "url": "https://mp.sohu.com/mpbp/bp/news/v4/news/publish/v2",
    })()

    class Response:
        url = request.url
        status = 200

        async def text(self):
            return '{"code":2000000,"data":1034769977}'

    response = Response()
    response.request = request

    async def evaluate(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._CLICK_SEL_JS:
            page.listeners["response"](response)  # request began before arming
            return False
        return default

    await _prepare_publish_evidence_test(pub, monkeypatch, page, evaluate)
    monkeypatch.setattr(sohu_mod, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.0)
    with pytest.raises(UnknownError, match="禁止再次点击"):
        await pub._click_publish_and_extract(page, AsyncMock())
    assert pub._submission_receipt is None


@pytest.mark.asyncio
@pytest.mark.parametrize("image_readback", ["complete", "missing", "reordered"])
async def test_sohu_quill_readback_requires_both_inline_images_in_order(
    monkeypatch, image_readback: str,
) -> None:
    publisher = SohuPublisher()

    class ImageReadbackPage(_SohuDraftDomPage):
        async def evaluate(self, script: str, arg=None):
            html = await super().evaluate(script, arg)
            if script != sohu_mod._READ_QUILL_MODEL_HTML_JS or not isinstance(html, str):
                return html
            if image_readback == "missing":
                return re.sub(r"<img\b[^>]*>", "", html, count=1, flags=re.I)
            if image_readback == "reordered":
                return (html.replace("first-cdn.png", "swapped-temp.png")
                        .replace("second-cdn.png", "first-cdn.png")
                        .replace("swapped-temp.png", "second-cdn.png"))
            return html

    page = ImageReadbackPage()
    _wire_sohu_dom_fixture(monkeypatch, publisher, page)

    async def rewrite_images(_root, _selector, html: str, _inline) -> str:
        return (html.replace('src="first.png"', 'src="https://res.mp.sohu.com/first-cdn.png"')
                .replace('src="second.png"', 'src="https://res.mp.sohu.com/second-cdn.png"'))

    publisher._upload_and_rewrite_images = rewrite_images  # type: ignore[method-assign]  # noqa: SLF001
    article = Article(
        title="搜狐双图顺序测试",
        content="前文\n\n![图一](first.png)\n\n中间\n\n![图二](second.png)\n\n后文",
    )
    if image_readback == "complete":
        result = await publisher._fill_body(page, article)  # noqa: SLF001
        assert result.text_coverage == 1.0
    else:
        with pytest.raises(PlatformDownError):
            await publisher._fill_body(page, article)  # noqa: SLF001
        assert page.write_attempts == ["html_only_paste"]


@pytest.mark.asyncio
async def test_sohu_long_tail_truncation_without_atomic_repair_stops_before_submit(
    monkeypatch,
) -> None:
    publisher = SohuPublisher()

    class UnrepairablePage(_SohuDraftDomPage):
        async def evaluate(self, script: str, arg=None):
            if script == sohu_mod._REPLACE_QUILL_MODEL_JS:
                self.write_attempts.append("quill_model_replace_rejected")
                return False
            return await super().evaluate(script, arg)

    page = UnrepairablePage(write_outcomes={"html_only_paste": "prefix"})
    _wire_sohu_dom_fixture(monkeypatch, publisher, page)
    article = Article(
        title="搜狐长文截断测试",
        content="前段正文" * 700 + "\n\n最后一段必须完整保留。",
    )
    with pytest.raises(PlatformDownError, match="正文未完整进入编辑器"):
        await publisher._fill_body(page, article)  # noqa: SLF001
    assert page.write_attempts == ["html_only_paste", "quill_model_replace_rejected"]
    assert page.saves == page.reloads == 0


@pytest.mark.asyncio
async def test_sohu_online_submit_rechecks_after_checkpoint_without_click(monkeypatch):
    pub = SohuPublisher()
    pub._online_rules_enabled = True  # noqa: SLF001
    pub._online_expected_title = "固定标题"  # noqa: SLF001
    pub._online_fields_ready = AsyncMock(return_value=True)  # noqa: SLF001
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    button = SimpleNamespace(click=AsyncMock())
    pub._online_submit_button = AsyncMock(side_effect=[button, None])
    pub._dismiss_overlays = AsyncMock()
    monkeypatch.setattr(sohu_mod.bk, "eval_script", AsyncMock(return_value=False))
    checkpoints = []

    async def checkpoint(step, state):
        checkpoints.append((step, state))

    with pytest.raises(UnknownError, match="检查点后搜狐发布按钮已变化"):
        await pub._click_publish_and_extract(page, checkpoint)

    assert checkpoints == [("提交搜狐最终发布", "final_submit_started")]
    assert pub._online_submit_button.await_count == 2
    button.click.assert_not_awaited()
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_online_submit_stops_when_content_changes_after_checkpoint(monkeypatch):
    pub = SohuPublisher()
    pub._online_rules_enabled = True  # noqa: SLF001
    pub._online_expected_title = "固定标题"  # noqa: SLF001
    pub._online_fields_ready = AsyncMock(return_value=False)  # noqa: SLF001
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    button = SimpleNamespace(click=AsyncMock())
    pub._online_submit_button = AsyncMock(return_value=button)  # noqa: SLF001
    monkeypatch.setattr(sohu_mod.bk, "eval_script", AsyncMock(return_value=False))
    checkpoints = []

    async def checkpoint(step, state):
        checkpoints.append((step, state))

    with pytest.raises(UnknownError, match="账号或必填内容已变化"):
        await pub._click_publish_and_extract(page, checkpoint)  # noqa: SLF001

    assert checkpoints == [("提交搜狐最终发布", "final_submit_started")]
    pub._online_fields_ready.assert_awaited_once_with(page, "固定标题")  # noqa: SLF001
    button.click.assert_not_awaited()
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_online_confirmation_rechecks_after_continuation_checkpoint(monkeypatch):
    pub = SohuPublisher()
    pub._online_rules_enabled = True  # noqa: SLF001
    pub._online_expected_title = "固定标题"  # noqa: SLF001
    pub._online_fields_ready = AsyncMock(side_effect=[True, False])  # noqa: SLF001
    button = SimpleNamespace(count=AsyncMock(return_value=1), click=AsyncMock())
    dialog = SimpleNamespace(
        count=AsyncMock(return_value=1),
        get_by_role=lambda *_args, **_kwargs: button,
    )
    page = SimpleNamespace(locator=lambda _selector: dialog)
    monkeypatch.setattr(
        sohu_mod.bk, "note_final_publish_click",
        lambda _page: (_ for _ in ()).throw(AssertionError("must not click")),
    )
    checkpoints = []

    async def checkpoint(step, state):
        checkpoints.append((step, state))

    with pytest.raises(UnknownError, match="最终确认前账号或必填内容已变化"):
        await pub._click_publish_confirmation_once(  # noqa: SLF001
            page, checkpoint, timeout=1.0, desktop_execution=True,
        )

    assert checkpoints == [("确认搜狐最终发布", "final_submit_continuation")]
    assert pub._online_fields_ready.await_count == 2  # noqa: SLF001
    button.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_online_submit_ignores_old_failure_text_after_navigation(monkeypatch):
    pub = SohuPublisher()
    pub._online_rules_enabled = True  # noqa: SLF001
    pub._online_expected_title = "固定标题"  # noqa: SLF001
    pub._online_fields_ready = AsyncMock(return_value=True)  # noqa: SLF001
    page = _PublishEvidencePage(
        "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
    )
    checkpoints = []

    async def checkpoint(step, state):
        checkpoints.append((step, state))

    async def click_once(*, timeout):
        assert timeout == 5000
        assert checkpoints == [("提交搜狐最终发布", "final_submit_started")]
        page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/news/manage"

    button = SimpleNamespace(click=AsyncMock(side_effect=click_once))
    pub._online_submit_button = AsyncMock(return_value=button)
    pub._guard_after_publish = AsyncMock()
    pub._post_submit_content_list = AsyncMock(return_value=False)
    # A previous management row says "发布失败". A whole-page text probe would
    # misclassify this new submission, while the scoped error probe is clear.
    pub._has_text = AsyncMock(return_value=True)
    monkeypatch.setattr(sohu_mod.bk, "eval_script", AsyncMock(return_value=False))
    monkeypatch.setattr(sohu_mod.bk, "note_final_publish_click", lambda _page: None)
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", _no_sleep)
    monkeypatch.setattr(sohu_mod, "_PUBLISH_RESULT_TIMEOUT_SECONDS", 0.01)

    with pytest.raises(UnknownError, match="发布结果未知"):
        await pub._click_publish_and_extract(page, checkpoint)

    assert checkpoints == [("提交搜狐最终发布", "final_submit_started")]
    assert pub._online_submit_button.await_count == 2
    button.click.assert_awaited_once_with(timeout=5000)
    pub._has_text.assert_not_awaited()
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_sohu_online_management_entry_uses_versioned_json(monkeypatch):
    from app.publishers.sohu_page_rules import load_sohu_page_rules

    page = FakePage()
    page.context = SimpleNamespace(pages=[page])
    publisher = SohuPublisher()
    publisher._online_page_rules = load_sohu_page_rules()
    observed = []

    async def fake_eval(_page, _handle, *, default, _func, _arg):
        if _func == sohu_mod._PUBLISH_ENTRY_COUNT_JS:
            return 1
        if _func == sohu_mod._PUBLISH_ENTRY_JS:
            observed.append(_arg)
            return "text-entry"
        return default

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    assert await publisher._click_publish_entry(page)
    assert observed == [{
        "directSelector": publisher._online_page_rules["management_entry"]["direct_selector"],
        "exactVisibleLabels": ["发布内容"],
    }]


@pytest.mark.asyncio
async def test_sohu_entry_failure_records_bounded_editor_surface(monkeypatch):
    from app.publishers import browserkit as bk

    page = FakePage()
    page.context = SimpleNamespace(pages=[page])
    popup = FakePage("https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle")
    publisher = SohuPublisher()

    async def fake_eval(_page, _handle, *, default, _func, _arg):
        if _func == sohu_mod._PUBLISH_ENTRY_COUNT_JS:
            return 1
        if _func == sohu_mod._PUBLISH_ENTRY_JS:
            return "text-entry"
        if _func == sohu_mod._EDITOR_SURFACE_COUNT_JS:
            assert _arg["title"] == sohu_mod._TITLE_SELECTOR
            return [0, 1]
        return default

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    trace = bk.start_pre_submit_trace()
    try:
        assert await publisher._click_publish_entry(page)
        page.context.pages.append(popup)
        await publisher._record_editor_surface_probe(page)
        nav = trace.sohu_navigation
        assert nav is not None
        assert nav.entry_candidates == "1"
        assert nav.after_click_route == "creator_management"
        assert nav.new_editor_tabs == "1"
        assert nav.title_candidates == "0"
        assert nav.body_editors == "1"
    finally:
        bk.clear_pre_submit_trace()


def test_sohu_editor_probe_rejects_raw_values():
    from app.publishers import browserkit as bk

    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(ValueError):
            bk.mark_sohu_editor_probe(after_click_route="https://private.invalid/token")
        with pytest.raises(ValueError):
            bk.mark_sohu_editor_probe(title_candidates="37")
        assert trace.sohu_navigation is None
        assert sohu_mod._editor_count_bucket(99) == "2_plus"
        assert sohu_mod._editor_count_bucket("private") == "probe_error"
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_sohu_page_legs_are_recorded_separately(monkeypatch):
    from app.publishers import browserkit as bk

    page = FakePage("https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle")
    publisher = SohuPublisher()

    async def fake_eval(_page, _handle, *, default, _func, _arg):
        if _func == sohu_mod._PAGE_LEG_DOM_JS:
            assert _arg["title"] == sohu_mod._TITLE_SELECTOR
            if page.url.endswith("addarticle"):
                return {"root": "root_empty", "frames": 1, "titles": 0}
            return {"root": "root_mounted", "frames": 0, "titles": 0}
        if _func == sohu_mod._PUBLISH_ENTRY_COUNT_JS:
            return 0 if page.url.endswith("addarticle") else 1
        return default

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    trace = bk.start_pre_submit_trace()
    try:
        await publisher._record_page_leg_probe(page, "direct")
        page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
        await publisher._record_page_leg_probe(page, "management")
        nav = trace.sohu_navigation
        assert nav is not None
        assert (nav.direct_root_state, nav.direct_frame_count, nav.direct_title_candidates,
                nav.direct_entry_candidates) == ("root_empty", "1", "0", "0")
        assert (nav.management_root_state, nav.management_frame_count,
                nav.management_title_candidates, nav.management_entry_candidates) == (
                    "root_mounted", "0", "0", "1")
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_sohu_page_leg_malformed_probe_is_bounded(monkeypatch):
    from app.publishers import browserkit as bk

    async def fake_eval(_page, _handle, *, default, _func, _arg):
        return {"root": "private text", "frames": "secret", "titles": 9999} if _func == sohu_mod._PAGE_LEG_DOM_JS else "secret"

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    trace = bk.start_pre_submit_trace()
    try:
        await SohuPublisher()._record_page_leg_probe(FakePage(), "direct")
        nav = trace.sohu_navigation
        assert nav is not None
        assert (nav.direct_root_state, nav.direct_frame_count,
                nav.direct_title_candidates, nav.direct_entry_candidates) == (
                    "probe_error", "probe_error", "2_plus", "probe_error")
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_sohu_direct_probe_runs_before_management_fallback(monkeypatch):
    publisher = SohuPublisher()
    page = FakePage()

    async def goto(url, **_kwargs):
        page.url = url
        return SimpleNamespace(status=200)

    page.goto = AsyncMock(side_effect=goto)
    publisher._handle_account_gate = AsyncMock()
    publisher._guard_risk_control = AsyncMock()
    publisher._spa_stalled = AsyncMock(return_value=False)
    publisher._dismiss_overlays = AsyncMock()
    publisher._click_publish_entry = AsyncMock(return_value=False)
    publisher._open_editor_from_management = AsyncMock()
    publisher._record_page_leg_probe = AsyncMock()
    monkeypatch.setattr(sohu_mod, "_wait_load", AsyncMock())
    monkeypatch.setattr(sohu_mod, "_wait_visible_ok", AsyncMock(return_value=False))

    await publisher._open_editor(page, "")

    publisher._record_page_leg_probe.assert_awaited_once_with(page, "direct")
    publisher._open_editor_from_management.assert_awaited_once()


@pytest.mark.asyncio
async def test_sohu_management_probe_rechecks_when_entry_absent(monkeypatch):
    publisher = SohuPublisher()
    page = FakePage()

    async def goto(url, **_kwargs):
        page.url = url
        return SimpleNamespace(status=200)

    page.goto = AsyncMock(side_effect=goto)
    publisher._handle_account_gate = AsyncMock()
    publisher._guard_risk_control = AsyncMock()
    publisher._click_publish_entry = AsyncMock(return_value=False)
    publisher._record_page_leg_probe = AsyncMock()
    publisher._editor_missing_error = AsyncMock(return_value=PlatformDownError("editor missing"))
    monkeypatch.setattr(sohu_mod, "_wait_load", AsyncMock())
    monkeypatch.setattr(sohu_mod, "_wait_visible_ok", AsyncMock(return_value=False))

    with pytest.raises(PlatformDownError):
        await publisher._open_editor_from_management(page, "", 0)

    assert publisher._record_page_leg_probe.await_count == 2
    publisher._record_page_leg_probe.assert_any_await(page, "management")
