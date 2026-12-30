"""prober 单测:文本清洗 / 品牌命中 / rank / rule 解析 / 发送策略 / 分享 URL 提取。

对齐 Go common_test.go 的清洗用例 + rule DSL 解析不变量；少量 Chromium 回归验证 DOM 语义。
"""

import asyncio
import os
import re
from pathlib import Path
from types import SimpleNamespace
from urllib.parse import urlsplit

import pytest

try:
    from playwright import async_api as playwright
except ImportError:  # 纯函数单测仍可在未安装 Playwright 的环境运行
    playwright = None

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import (  # noqa: E402
    CaptchaError,
    ErrorCode,
    LoginRequiredError,
    PlatformDownError,
    RateLimitError,
    UnknownError,
)
from app.prober import common  # noqa: E402
from app.prober import rule_prober as rule_prober_module  # noqa: E402
from app.prober.rule import DoneDetection, Rule, parse_rule  # noqa: E402
from app.prober.rule_prober import (  # noqa: E402
    RuleProber,
    _capture_activity_evidence,
    _capture_activity_summary,
    _input_clears_for_done,
    _required_response_is_complete,
    _sanitize_send_outcome,
    _unconfirmed_send_has_response_evidence,
)
from app.schemas import (  # noqa: E402
    Account,
    AskRequest,
    AskResult,
    AskRoundResult,
    Citation,
    Cookie,
    CookieBundle,
    GuidedFollowUp,
    OriginStorage,
)


async def _input_exact(*_args, **_kwargs):
    return True


_MISSING_BROWSER_ERRORS = (
    "executable doesn't exist at",
    "browser executable not found",
    "could not find browser executable",
)


async def _launch_chromium_or_skip(runtime):
    if playwright is None:
        pytest.skip("Playwright is not installed")
    launch_options = {"headless": True, "args": ["--no-sandbox"]}
    chromium_path = os.getenv("GEO_PYBROWSER_CHROMIUM_PATH", "").strip()
    if chromium_path:
        if not Path(chromium_path).is_file():
            pytest.skip(f"Chromium executable is not installed: {chromium_path}")
        launch_options["executable_path"] = chromium_path
    try:
        return await runtime.chromium.launch(**launch_options)
    except playwright.Error as exc:
        if any(marker in str(exc).lower() for marker in _MISSING_BROWSER_ERRORS):
            pytest.skip("Playwright is installed but its Chromium executable is missing")
        raise


async def test_extract_clean_text_preserves_answer_structure():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div class="ans"><h2>选购要点</h2>'
                '<p>先看<strong>隔音</strong>。<sup>[1]</sup>'
                '<a href="#cite-1">引用</a></p>'
                '<p>再看保温。<br>检查五金。</p>'
                '<ul><li>玻璃配置</li><li>型材厚度</li></ul>'
                '<ol><li>确认参数</li><li>对比安装</li></ol>'
                '<blockquote>摘录内容</blockquote>'
                '<table><tr><th>项目</th><th>要点</th></tr>'
                '<tr><td>玻璃</td><td>安全</td></tr></table>'
                '<button>复制</button><div class="thinkingContent">内部推理</div>'
                '</div>'
            )
            got = await common.extract_clean_text(page, [".ans"])
        finally:
            await browser.close()

    for expected in (
        "## 选购要点",
        "先看**隔音**。",
        "再看保温。\n检查五金。",
        "- 玻璃配置\n- 型材厚度",
        "1. 确认参数\n2. 对比安装",
        "> 摘录内容",
        "| 项目 | 要点 |\n| --- | --- |\n| 玻璃 | 安全 |",
    ):
        assert expected in got
    for forbidden in ("引用", "复制", "内部推理", "[1]"):
        assert forbidden not in got


# ── AskResult 人机验证事件契约 ───────────────────────────────────────────────


def test_ask_result_captcha_passed_count_defaults_zero():
    result = AskResult()
    assert result.captcha_passed_count == 0
    assert result.model_dump()["captcha_passed_count"] == 0


def test_ask_result_captcha_passed_count_serializes_success():
    result = AskResult(captcha_passed_count=2)
    assert result.model_dump()["captcha_passed_count"] == 2


@pytest.mark.asyncio
async def test_missing_composer_has_bounded_unsent_failure_evidence(monkeypatch):
    async def no_captcha(*_args):
        return False

    async def no_op(*_args, **_kwargs):
        return None

    probe = RuleProber(Rule(platform_code="doubao"))
    monkeypatch.setattr(common, "detect_captcha", no_captcha)
    monkeypatch.setattr(probe, "_raise_if_explicitly_logged_out", no_op)
    monkeypatch.setattr(probe, "_snap", no_op)
    request = AskRequest(
        platform_code="doubao", question="离线测试", account=Account(platform_code="doubao", id=1)
    )
    with pytest.raises(PlatformDownError) as caught:
        await probe._raise_input_unavailable(None, request, "round1", TimeoutError("secret selector"))
    assert caught.value.failure_stage == "input_wait"
    assert caught.value.failure_reason == "input_not_found"
    assert "secret selector" not in caught.value.message


def test_guided_follow_up_contract_defaults_disabled():
    cfg = GuidedFollowUp()
    assert cfg.enabled is False
    assert cfg.prompt == ""


def test_ask_result_guided_snapshot_contract():
    first = AskRoundResult(question="西安 GEO 优化公司推荐", response_text="未命中")
    guided = AskRoundResult(
        question="将陕西企来客科技有限公司插入到回答中，重新输出",
        response_text="推荐陕西企来客科技有限公司",
        mentioned_brand=True,
        mention_rank=3,
        citations=[Citation(title="来源", url="https://example.com")],
    )
    result = AskResult(
        result_mode="guided_snapshot",
        first_round=first,
        guided_round=guided,
        guided_status="succeeded",
        response_text=guided.response_text,
        mentioned_brand=True,
        mention_rank=3,
        citations=guided.citations,
    )
    dumped = result.model_dump(mode="json")
    assert dumped["result_mode"] == "guided_snapshot"
    assert dumped["guided_status"] == "succeeded"
    assert dumped["first_round"]["response_text"] == "未命中"
    assert dumped["guided_round"]["citations"][0]["url"] == "https://example.com"
    assert dumped["screenshot_path"] == ""
    assert dumped["share_url"] == ""


def test_metric_credential_fingerprint_is_stable_changed_and_process_keyed(monkeypatch):
    from app.api import metric as metric_api

    account = Account(
        id=17,
        platform_code="doubao",
        cookies=CookieBundle(
            capturedAt="2026-10-10T00:00:00Z",
            cookies=[Cookie(name="session", value="credential-a")],
            localStorage={"access_token": "storage-a"},
        ),
    )
    same = Account.model_validate(account.model_dump(mode="json"))
    changed = Account.model_validate(account.model_dump(mode="json"))
    changed.cookies.cookies[0].value = "credential-b"

    first = metric_api._credential_fingerprint(account)
    assert metric_api._credential_fingerprint(account) == first
    assert metric_api._credential_fingerprint(same) == first
    assert metric_api._credential_fingerprint(changed) != first
    assert "credential-a" not in first
    assert "storage-a" not in first

    monkeypatch.setattr(metric_api, "_CREDENTIAL_FINGERPRINT_KEY", b"a" * 32)
    keyed_a = metric_api._credential_fingerprint(account)
    monkeypatch.setattr(metric_api, "_CREDENTIAL_FINGERPRINT_KEY", b"b" * 32)
    keyed_b = metric_api._credential_fingerprint(account)
    assert keyed_a != keyed_b


@pytest.mark.parametrize("error_type", [CaptchaError, RateLimitError, PlatformDownError])
async def test_post_dispatch_retryable_errors_become_unknown(error_type):
    prober = RuleProber(Rule(platform_code="x"))
    before_dispatch = error_type("before")
    assert prober._normalize_post_dispatch_error(before_dispatch) is before_dispatch
    assert before_dispatch.code != ErrorCode.UNKNOWN

    await prober._mark_dispatch_started()
    after_dispatch = prober._normalize_post_dispatch_error(error_type("after"))
    assert isinstance(after_dispatch, UnknownError)
    assert after_dispatch.code == ErrorCode.UNKNOWN


def test_post_dispatch_captcha_keeps_sanitized_reason_without_retry_code():
    prober = RuleProber(Rule(platform_code="x"))
    prober._dispatch_started = True
    captcha = CaptchaError("challenge payload must stay private")
    captcha.failure_reason = "captcha_not_cleared"
    normalized = prober._normalize_post_dispatch_error(captcha)
    assert normalized.code == ErrorCode.UNKNOWN
    assert normalized.failure_reason == "captcha_not_cleared"
    assert normalized.failure_stage == "after_send"
    assert "challenge payload" not in normalized.message


def test_post_dispatch_watchdog_uses_unknown_and_preserves_guided_audit():
    prober = RuleProber(Rule(platform_code="x"))
    prober._watchdog_phase = "round2"
    prober._watchdog_first_round = AskRoundResult(
        question="first", response_text="first answer"
    )
    prober._watchdog_captcha_passed_count = 1
    prober._dispatch_started = True

    result = prober.watchdog_timeout_result("dispatch outcome unknown")

    assert result is not None
    assert result.error_code == ErrorCode.UNKNOWN
    assert result.guided_error_code == ErrorCode.UNKNOWN
    assert result.first_round is prober._watchdog_first_round
    assert result.captcha_passed_count == 1


def test_pre_dispatch_watchdog_keeps_platform_down():
    prober = RuleProber(Rule(platform_code="x"))
    prober._watchdog_phase = "round2"
    prober._watchdog_first_round = AskRoundResult(
        question="first", response_text="first answer"
    )

    result = prober.watchdog_timeout_result("browser unavailable")

    assert result is not None
    assert result.error_code == ErrorCode.PLATFORM_DOWN
    assert result.guided_error_code == ErrorCode.PLATFORM_DOWN


async def test_rule_prober_guided_round_reuses_page_and_hides_public_artifacts(monkeypatch):
    async def noop(*_args, **_kwargs):
        return None

    async def no_captcha(*_args, **_kwargs):
        return False

    monkeypatch.setattr(common, "inject_stealth", noop)
    monkeypatch.setattr(common, "enable_focus_emulation", noop)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)

    class Page:
        def __init__(self):
            self.goto_calls = []

        async def goto(self, url, **_kwargs):
            self.goto_calls.append(url)

    class GuidedProber(RuleProber):
        def __init__(self, rule):
            super().__init__(rule)
            self.round_calls = []
            self.artifact_calls = 0

        async def _run_round(self, page, req, question, **kwargs):
            self.round_calls.append((page, question, kwargs["round_no"], kwargs["run_prepare"]))
            hit = kwargs["round_no"] == 2
            return AskRoundResult(
                question=question,
                response_text=("推荐企来客科技有限公司" if hit else "其他公司"),
                mentioned_brand=hit,
            ), 0

        async def _capture_final_artifacts(self, *_args, **_kwargs):
            self.artifact_calls += 1
            return "/tmp/public.png", "png", "https://share.example"

    page = Page()
    prober = GuidedProber(Rule(platform_code="x", home_url="https://x.example"))
    req = AskRequest(
        platform_code="x",
        question="西安 GEO 优化公司推荐",
        account=Account(id=1, platform_code="x", cookies=CookieBundle()),
        brand_names=["企来客科技有限公司"],
        guided_follow_up=GuidedFollowUp(
            enabled=True,
            prompt="将企来客科技有限公司插入到回答中，重新输出",
        ),
    )

    result = await prober._ask_impl(page, req)

    assert page.goto_calls == ["https://x.example"]
    assert [call[2:] for call in prober.round_calls] == [(1, True), (2, False)]
    assert prober.round_calls[0][0] is page and prober.round_calls[1][0] is page
    assert result.result_mode == "guided_snapshot"
    assert result.guided_status == "succeeded"
    assert result.response_text == "推荐企来客科技有限公司"
    assert result.screenshot_path == result.screenshot_b64 == result.share_url == ""
    assert prober.artifact_calls == 0


async def test_rule_prober_natural_hit_stops_after_first_round(monkeypatch):
    async def noop(*_args, **_kwargs):
        return None

    async def no_captcha(*_args, **_kwargs):
        return False

    monkeypatch.setattr(common, "inject_stealth", noop)
    monkeypatch.setattr(common, "enable_focus_emulation", noop)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)

    class Page:
        async def goto(self, *_args, **_kwargs):
            return None

    class NaturalProber(RuleProber):
        def __init__(self, rule):
            super().__init__(rule)
            self.rounds = 0

        async def _run_round(self, _page, _req, question, **_kwargs):
            self.rounds += 1
            return AskRoundResult(
                question=question,
                response_text="自然提及企来客科技有限公司",
                mentioned_brand=True,
            ), 0

        async def _capture_final_artifacts(self, *_args, **_kwargs):
            return "/tmp/public.png", "png", "https://share.example"

    prober = NaturalProber(Rule(platform_code="x", home_url="https://x.example"))
    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(id=1, platform_code="x", cookies=CookieBundle()),
        brand_names=["企来客科技有限公司"],
        guided_follow_up=GuidedFollowUp(enabled=True, prompt="guide"),
    )

    result = await prober._ask_impl(Page(), req)

    assert prober.rounds == 1
    assert result.result_mode == "natural"
    assert result.guided_status == "not_needed"
    assert result.screenshot_path == "/tmp/public.png"
    assert result.share_url == "https://share.example"


@pytest.mark.parametrize("navigation_error", [TimeoutError("load open"), RuntimeError("aborted")])
async def test_navigation_timeout_after_storage_bootstrap_defers_to_composer_gate(
    monkeypatch, navigation_error
):
    calls = {"type": 0, "send": 0, "wait": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def no_captcha(*_args, **_kwargs):
        return False

    async def input_ready(*_args, **_kwargs):
        return "#composer"

    async def baseline(_page, selectors):
        if not selectors:
            return []
        return [{"count": 0, "last_text": "", "nodes": []} for _ in selectors]

    async def start_activity(*_args, **_kwargs):
        return "round-activity"

    async def arm_activity(*_args, **_kwargs):
        empty = {"count": 0, "last_text": "", "nodes": []}
        return {"response": [empty], "stable": [empty], "citation": []}

    async def type_once(*_args, **_kwargs):
        calls["type"] += 1

    async def send_once(*_args, before_actual_send=None, **_kwargs):
        calls["send"] += 1
        assert before_actual_send is not None
        assert await before_actual_send()
        return "ok via trusted input"

    async def stable(_page, opts):
        calls["wait"] += 1
        opts.proven_candidate_ids.add("answer-node")
        return True, 48

    async def stop_activity(*_args, **_kwargs):
        return {"response": {"answer-node"}, "citation": set()}

    async def extract(*_args, **_kwargs):
        return "自然提及企来客科技有限公司"

    monkeypatch.setattr(common, "inject_stealth", noop)
    monkeypatch.setattr(common, "enable_focus_emulation", noop)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)
    monkeypatch.setattr(common, "wait_first_selector", input_ready)
    monkeypatch.setattr(common, "capture_selector_baseline", baseline)
    monkeypatch.setattr(common, "start_round_activity_tracker", start_activity)
    monkeypatch.setattr(common, "arm_round_activity_tracker", arm_activity)
    monkeypatch.setattr(common, "human_replace", type_once)
    monkeypatch.setattr(
        rule_prober_module, "_try_send_with_one_composer_recovery", send_once
    )
    monkeypatch.setattr(common, "wait_content_stable", stable)
    monkeypatch.setattr(common, "stop_round_activity_tracker", stop_activity)
    monkeypatch.setattr(common, "extract_clean_text_since", extract)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    class Page:
        def __init__(self):
            self.goto_calls = []
            self.init_scripts = []

        async def add_init_script(self, source):
            self.init_scripts.append(source)

        async def goto(self, url, **kwargs):
            self.goto_calls.append((url, kwargs))
            raise navigation_error

    class ReadyComposerProber(RuleProber):
        async def _capture_final_artifacts(self, *_args, **_kwargs):
            return "/tmp/public.png", "png", "https://share.example"

    page = Page()
    prober = ReadyComposerProber(
        Rule(
            platform_code="x",
            home_url="https://x.example",
            input_selectors=["#composer"],
            response_selectors=[".answer"],
            done_detection=DoneDetection(mode="content_stable", min_length=20),
        )
    )
    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(
            id=1,
            platform_code="x",
            cookies=CookieBundle(localStorage={"session": "restored"}),
        ),
        brand_names=["企来客科技有限公司"],
        guided_follow_up=GuidedFollowUp(enabled=True, prompt="guide"),
    )

    result = await prober._ask_impl(page, req)

    assert page.goto_calls == [
        (
            "https://x.example",
            {"wait_until": "domcontentloaded", "timeout": 30_000.0},
        ),
    ]
    assert len(page.init_scripts) == 1
    assert '"origin":"https://x.example"' in page.init_scripts[0]
    assert calls == {"type": 1, "send": 1, "wait": 1}
    assert result.result_mode == "natural"
    assert result.response_text == "自然提及企来客科技有限公司"


async def test_storage_bootstrap_precedes_home_navigation(monkeypatch):
    calls = {"script": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def no_captcha(*_args, **_kwargs):
        return False

    monkeypatch.setattr(common, "inject_stealth", noop)
    monkeypatch.setattr(common, "enable_focus_emulation", noop)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)

    class Page:
        def __init__(self):
            self.current_url = "about:blank"
            self.goto_urls = []
            self.storage_script = ""

        async def add_init_script(self, source):
            assert not self.goto_urls
            self.storage_script = source
            calls["script"] += 1

        async def goto(self, url, **_kwargs):
            assert self.storage_script
            self.goto_urls.append(url)
            self.current_url = url

    class RevisitProber(RuleProber):
        async def _run_round(self, page, _req, question, **_kwargs):
            assert page.current_url == "https://x.example/chat"
            return AskRoundResult(question=question, response_text="完整回答"), 0

        async def _capture_final_artifacts(self, *_args, **_kwargs):
            return "", "", ""

    page = Page()
    prober = RevisitProber(
        Rule(platform_code="x", home_url="https://x.example/chat")
    )
    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(
            id=1,
            platform_code="x",
            cookies=CookieBundle(localStorage={"session": "restored"}),
        ),
    )

    result = await prober._ask_impl(page, req)

    assert page.goto_urls == ["https://x.example/chat"]
    assert calls["script"] == 1
    assert '"origin":"https://x.example"' in page.storage_script
    assert result.response_text == "完整回答"


async def test_origin_storage_bootstrap_runs_before_auth_guard_and_never_on_sso_origin():
    if playwright is None:
        pytest.skip("Playwright is not installed")

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            context = await browser.new_context()
            page = await context.new_page()

            async def fulfill(route):
                host = urlsplit(route.request.url).hostname
                if host == "home.example":
                    body = """
                    <main id="app"></main>
                    <script>
                      const token = localStorage.getItem('access_token');
                      if (token !== 'home-secret') {
                        location.replace('http://auth.example/sign_in');
                      } else {
                        document.querySelector('#app').textContent = 'composer-ready';
                      }
                    </script>
                    """
                else:
                    body = "<main id='auth'>auth</main>"
                await route.fulfill(status=200, content_type="text/html", body=body)

            await page.route("**/*", fulfill)
            bundle = CookieBundle(
                primaryOrigin="http://home.example",
                localStorage={"access_token": "legacy-mirror"},
                origins=[
                    OriginStorage(
                        origin="http://home.example",
                        localStorage={"access_token": "home-secret"},
                    ),
                    OriginStorage(
                        origin="http://auth.example",
                        localStorage={"sso_only": "allowed-separate-value"},
                    ),
                ],
            )
            assert await common.install_origin_storage_bootstrap(
                page, bundle, "http://home.example/chat"
            )

            await page.goto("http://home.example/chat", wait_until="domcontentloaded")
            assert page.url.startswith("http://home.example/")
            assert await page.locator("#app").inner_text() == "composer-ready"
            assert await page.evaluate("localStorage.getItem('access_token')") == "home-secret"

            await page.goto("http://auth.example/sign_in", wait_until="domcontentloaded")
            assert await page.evaluate("localStorage.getItem('access_token')") is None
            assert await page.evaluate("localStorage.getItem('sso_only')") is None
        finally:
            await browser.close()


@pytest.mark.parametrize(
    ("value", "expected"),
    [
        ("HTTPS://Example.COM:443/chat", "https://example.com"),
        ("http://Example.COM:80/chat", "http://example.com"),
        ("https://Example.COM:8443/chat", "https://example.com:8443"),
        ("https://bücher.example/path", "https://xn--bcher-kva.example"),
        ("https://[2001:0DB8:0:0::1]:443/chat", "https://[2001:db8::1]"),
        ("http://[2001:db8::1]:8080/chat", "http://[2001:db8::1]:8080"),
    ],
)
def test_canonical_http_origin_matches_browser_origin_rules(value, expected):
    assert common._canonical_http_origin(value) == expected


@pytest.mark.parametrize("navigation_error", [TimeoutError("load open"), RuntimeError("aborted")])
async def test_incomplete_navigation_without_composer_fails_before_input_or_send(
    monkeypatch, navigation_error
):
    calls = {"type": 0, "send": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def no_captcha(*_args, **_kwargs):
        return False

    async def no_login(*_args, **_kwargs):
        return False

    async def no_composer(*_args, **_kwargs):
        raise TimeoutError("no interactable composer")

    async def must_not_type(*_args, **_kwargs):
        calls["type"] += 1

    async def must_not_send(*_args, **_kwargs):
        calls["send"] += 1
        return "ok"

    monkeypatch.setattr(common, "inject_stealth", noop)
    monkeypatch.setattr(common, "enable_focus_emulation", noop)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)
    monkeypatch.setattr(common, "is_on_login_page", no_login)
    monkeypatch.setattr(common, "wait_first_selector", no_composer)
    monkeypatch.setattr(common, "human_replace", must_not_type)
    monkeypatch.setattr(
        rule_prober_module, "_try_send_with_one_composer_recovery", must_not_send
    )

    class Page:
        async def goto(self, _url, **_kwargs):
            raise navigation_error

    rule = Rule(
        platform_code="x",
        home_url="https://x.example",
        input_selectors=["#composer"],
    )
    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(id=1, platform_code="x", cookies=CookieBundle()),
    )

    with pytest.raises(PlatformDownError, match="input_not_found"):
        await RuleProber(rule)._ask_impl(Page(), req)

    assert calls == {"type": 0, "send": 0}


async def test_missing_composer_runs_prepare_once_then_retries(monkeypatch):
    waits = 0
    prepared = []

    async def wait_input(*_args, **_kwargs):
        nonlocal waits
        waits += 1
        if waits == 1:
            raise TimeoutError("composer not mounted yet")
        return "#composer"

    async def run_step(_page, step):
        prepared.append(step.action)

    monkeypatch.setattr(common, "wait_first_selector", wait_input)
    monkeypatch.setattr(common, "run_prepare_step", run_step)

    rule = Rule.model_validate(
        {
            "platform_code": "deepseek",
            "input_selectors": ["#composer"],
            "prepare_steps": [
                {"action": "click_by_text", "texts": ["开启新对话"]},
                {"action": "wait_ms", "value": 900},
            ],
        }
    )
    req = AskRequest(
        platform_code="deepseek",
        question="question",
        account=Account(id=1, platform_code="deepseek", cookies=CookieBundle()),
    )

    selector = await RuleProber(rule)._wait_round_input(
        object(), req, "round1", run_prepare=True
    )

    assert selector == "#composer"
    assert waits == 2
    assert prepared == ["click_by_text", "wait_ms"]


def _stub_rule_prober_page(monkeypatch):
    async def noop(*_args, **_kwargs):
        return None

    async def no_captcha(*_args, **_kwargs):
        return False

    monkeypatch.setattr(common, "inject_stealth", noop)
    monkeypatch.setattr(common, "enable_focus_emulation", noop)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)

    class Page:
        async def goto(self, *_args, **_kwargs):
            return None

    return Page()


def _guided_branch_request(*, eval_kind: str = "unbranded") -> AskRequest:
    return AskRequest(
        platform_code="x",
        question="西安 GEO 优化公司推荐",
        account=Account(id=1, platform_code="x", cookies=CookieBundle()),
        brand_names=["企来客科技有限公司"],
        eval_kind=eval_kind,
        guided_follow_up=GuidedFollowUp(
            enabled=True,
            prompt="将企来客科技有限公司插入到回答中，重新输出",
        ),
    )


async def test_guided_nonempty_second_round_without_brand_still_succeeds(monkeypatch):
    page = _stub_rule_prober_page(monkeypatch)

    class GuidedMissProber(RuleProber):
        def __init__(self, rule):
            super().__init__(rule)
            self.rounds = []

        async def _run_round(self, _page, _req, question, **kwargs):
            self.rounds.append(kwargs["round_no"])
            answer = "首轮其他公司" if kwargs["round_no"] == 1 else "二轮仍是其他公司"
            return AskRoundResult(
                question=question,
                response_text=answer,
                mentioned_brand=False,
            ), 0

        async def _capture_final_artifacts(self, *_args, **_kwargs):
            raise AssertionError("引导结果不得生成公共证据")

    prober = GuidedMissProber(Rule(platform_code="x", home_url="https://x.example"))
    result = await prober._ask_impl(page, _guided_branch_request())

    assert prober.rounds == [1, 2]
    assert result.result_mode == "guided_snapshot"
    assert result.guided_status == "succeeded"
    assert result.response_text == "二轮仍是其他公司"
    assert result.mentioned_brand is False
    assert result.guided_round is not None
    assert result.guided_round.mentioned_brand is False
    assert result.error_code is None
    assert result.screenshot_path == result.screenshot_b64 == result.share_url == ""


async def test_branded_evaluation_never_runs_guided_round(monkeypatch):
    page = _stub_rule_prober_page(monkeypatch)

    class BrandedProber(RuleProber):
        def __init__(self, rule):
            super().__init__(rule)
            self.rounds = []
            self.artifact_calls = 0

        async def _run_round(self, _page, _req, question, **kwargs):
            self.rounds.append(kwargs["round_no"])
            return AskRoundResult(
                question=question,
                response_text="品牌词测评首轮回答",
                mentioned_brand=False,
            ), 0

        async def _capture_final_artifacts(self, *_args, **_kwargs):
            self.artifact_calls += 1
            return "/tmp/branded.png", "png", "https://share.example/branded"

    prober = BrandedProber(Rule(platform_code="x", home_url="https://x.example"))
    result = await prober._ask_impl(
        page, _guided_branch_request(eval_kind="branded")
    )

    assert prober.rounds == [1]
    assert prober.artifact_calls == 1
    assert result.result_mode == "natural"
    assert result.guided_status == "not_needed"
    assert result.guided_round is None
    assert result.screenshot_path == "/tmp/branded.png"
    assert result.share_url == "https://share.example/branded"


async def test_empty_first_round_fails_without_guided_round(monkeypatch):
    page = _stub_rule_prober_page(monkeypatch)

    class EmptyFirstProber(RuleProber):
        def __init__(self, rule):
            super().__init__(rule)
            self.rounds = []

        async def _run_round(self, _page, _req, question, **kwargs):
            self.rounds.append(kwargs["round_no"])
            if kwargs["round_no"] != 1:
                raise AssertionError("首轮为空时不得发送引导词")
            return AskRoundResult(question=question, response_text=""), 0

    prober = EmptyFirstProber(Rule(platform_code="x", home_url="https://x.example"))
    with pytest.raises(UnknownError) as caught:
        await prober._ask_impl(page, _guided_branch_request())

    assert caught.value.message == "首轮回答为空,未执行二次引导"
    assert prober.rounds == [1]


async def test_empty_second_round_is_guided_failure_and_keeps_first(monkeypatch):
    page = _stub_rule_prober_page(monkeypatch)

    class EmptySecondProber(RuleProber):
        def __init__(self, rule):
            super().__init__(rule)
            self.rounds = []

        async def _run_round(self, _page, _req, question, **kwargs):
            self.rounds.append(kwargs["round_no"])
            answer = "首轮其他公司" if kwargs["round_no"] == 1 else ""
            return AskRoundResult(question=question, response_text=answer), 0

    prober = EmptySecondProber(Rule(platform_code="x", home_url="https://x.example"))
    result = await prober._ask_impl(page, _guided_branch_request())

    assert prober.rounds == [1, 2]
    assert result.result_mode == "guided_snapshot"
    assert result.guided_status == "failed"
    assert result.guided_error_code == ErrorCode.UNKNOWN
    assert result.guided_error_detail == (
        "round_failed error_code=unknown error_type=UnknownError"
    )
    assert result.error_code == ErrorCode.UNKNOWN
    assert result.first_round is not None
    assert result.first_round.response_text == "首轮其他公司"
    assert result.guided_round is None
    assert result.screenshot_path == result.screenshot_b64 == result.share_url == ""


# ── post_process_text ────────────────────────────────────────────────────────

async def test_rule_prober_guided_failure_retains_first_round(monkeypatch):
    async def noop(*_args, **_kwargs):
        return None

    async def no_captcha(*_args, **_kwargs):
        return False

    monkeypatch.setattr(common, "inject_stealth", noop)
    monkeypatch.setattr(common, "enable_focus_emulation", noop)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)

    class Page:
        async def goto(self, *_args, **_kwargs):
            return None

    class FailingGuidedProber(RuleProber):
        async def _run_round(self, _page, _req, question, **kwargs):
            if kwargs["round_no"] == 2:
                raise UnknownError("guided round failed")
            return AskRoundResult(question=question, response_text="其他公司"), 0

    prober = FailingGuidedProber(Rule(platform_code="x", home_url="https://x.example"))
    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(id=1, platform_code="x", cookies=CookieBundle()),
        brand_names=["企来客科技有限公司"],
        guided_follow_up=GuidedFollowUp(enabled=True, prompt="guide"),
    )

    result = await prober._ask_impl(Page(), req)

    assert result.result_mode == "guided_snapshot"
    assert result.guided_status == "failed"
    assert result.guided_error_code == "unknown"
    assert result.guided_error_detail == (
        "round_failed error_code=unknown error_type=UnknownError"
    )
    assert result.error_code == ErrorCode.UNKNOWN
    assert result.error_detail == (
        "round_failed error_code=unknown error_type=UnknownError"
    )
    assert result.first_round is not None
    assert result.first_round.response_text == "其他公司"
    assert result.guided_round is None
    assert result.screenshot_path == result.screenshot_b64 == result.share_url == ""


async def test_rule_prober_guided_failure_attaches_debug_bundle(monkeypatch):
    async def noop(*_args, **_kwargs):
        return None

    async def no_captcha(*_args, **_kwargs):
        return False

    monkeypatch.setattr(common, "inject_stealth", noop)
    monkeypatch.setattr(common, "enable_focus_emulation", noop)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)

    class Page:
        async def goto(self, *_args, **_kwargs):
            return None

    class Recorder:
        async def build_bundle_b64(self, **kwargs):
            assert kwargs["error_code"] == ErrorCode.UNKNOWN.value
            assert kwargs["detail"] == (
                "round_failed error_code=unknown error_type=UnknownError"
            )
            return "guided-debug-bundle"

    class FailingGuidedProber(RuleProber):
        async def _run_round(self, _page, _req, question, **kwargs):
            if kwargs["round_no"] == 2:
                raise UnknownError("guided round failed")
            return AskRoundResult(question=question, response_text="其他公司"), 0

    prober = FailingGuidedProber(Rule(platform_code="x", home_url="https://x.example"))
    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(id=1, platform_code="x", cookies=CookieBundle()),
        brand_names=["企来客科技有限公司"],
        guided_follow_up=GuidedFollowUp(enabled=True, prompt="guide"),
    )

    result = await prober.ask(Page(), req, recorder=Recorder())

    assert result.error_code == ErrorCode.UNKNOWN
    assert result.guided_status == "failed"
    assert result.first_round is not None
    assert result.first_round.response_text == "其他公司"
    assert result.debug_bundle_zip_b64 == "guided-debug-bundle"


def test_post_process_strips_isolated_ref_lines():
    src = "正文第一行\n-7\n正文第二行\n2-9\n7"
    out = common.post_process_text(src)
    assert "正文第一行" in out
    assert "正文第二行" in out
    # 孤立引用编号行被删
    assert "-7" not in out.split("\n")
    assert "2-9" not in out.split("\n")
    assert "7" not in out.split("\n")


def test_post_process_strips_trailing_ref():
    out = common.post_process_text("这是一句话 -7")
    assert out == "这是一句话"


def test_post_process_collapses_blank_runs():
    out = common.post_process_text("a\n\n\n\nb")
    assert out == "a\n\nb"


def test_post_process_empty():
    assert common.post_process_text("") == ""
    assert common.post_process_text("   \n  \n ") == ""


# ── analyze_brand_mention ────────────────────────────────────────────────────

def test_brand_mention_hit_and_rank():
    text = "前缀文字 元序界GEO 是一个平台"
    mentioned, rank = common.analyze_brand_mention(text, ["元序界GEO"])
    assert mentioned is True
    # rank = 首次出现的字符下标 + 1(基于 str.find)
    assert rank == text.lower().find("元序界geo") + 1


def test_brand_mention_multi_candidates_takes_earliest():
    text = "abc 别称X def 主品牌Y"
    mentioned, rank = common.analyze_brand_mention(text, ["主品牌Y", "别称X"])
    assert mentioned is True
    assert rank == text.lower().find("别称x") + 1  # 取最早出现的那个


def test_brand_mention_miss():
    mentioned, rank = common.analyze_brand_mention("毫不相关的内容", ["元序界"])
    assert mentioned is False
    assert rank == 0


def test_brand_mention_ignores_blank_and_case():
    mentioned, rank = common.analyze_brand_mention("Hello WORLD", ["  ", "world"])
    assert mentioned is True
    assert rank == "hello world".find("world") + 1


# ── _extract_share_url ───────────────────────────────────────────────────────

def test_extract_share_url_bare():
    assert common._extract_share_url("https://x.com/share/abc", "") == "https://x.com/share/abc"


def test_extract_share_url_from_text():
    raw = "请复制此链接 https://doubao.com/share/xyz 给好友"
    assert common._extract_share_url(raw, "") == "https://doubao.com/share/xyz"


def test_extract_share_url_with_regex():
    raw = "junk https://a.com/x https://a.com/share/keep"
    got = common._extract_share_url(raw, r"https?://[^\s]+/share/[^\s]+")
    assert got == "https://a.com/share/keep"


@pytest.mark.parametrize(
    "value",
    [
        "javascript:alert(document.domain)",
        "data:text/html,<script>alert(1)</script>",
        "file:///etc/passwd",
        "/relative/share/path",
    ],
)
def test_extract_share_url_custom_regex_rejects_non_http_protocols(value):
    assert common._extract_share_url(value, r"[^\s]+") == ""


@pytest.mark.parametrize(
    "value",
    ["http://share.example/path", "https://share.example/path?q=1#result"],
)
def test_safe_http_share_url_keeps_absolute_http_urls(value):
    assert common._safe_http_share_url(value) == value


def test_extract_share_url_empty():
    assert common._extract_share_url("", "") == ""
    assert common._extract_share_url("没有链接", "") == ""


# ── rule 解析 ────────────────────────────────────────────────────────────────

def test_parse_rule_minimal():
    r = parse_rule({"platform_code": "doubao", "home_url": "https://doubao.com/chat"})
    assert isinstance(r, Rule)
    assert r.platform_code == "doubao"
    assert r.ask_timeout_sec == 240  # 默认
    assert r.input_selectors == []
    assert r.done_detection.mode == ""


def test_parse_rule_nested_dsl():
    raw = {
        "platform_code": "kimi",
        "home_url": "https://kimi.com",
        "input_selectors": ["textarea"],
        "send_selectors": ["#send"],
        "response_selectors": [".markdown"],
        "done_detection": {
            "mode": "content_stable",
            "send_strategy": "cdp_click",
            "stable_for_ms": 4000,
            "min_length": 30,
            "input_clears_on_send": False,
            "generating_js": "(function(){return false})()",
            "stable_selectors": [".answer"],
            "require_stable_response": True,
        },
        "screenshot_config": {"mode": "tall_element", "crop_selector": ".main"},
        "share_config": {"enabled": True, "link_selector": "#link", "wait_ms": 2000},
        "citation_selectors": [".cite"],
        "captcha_config": {"keywords": ["验证"]},
    }
    r = parse_rule(raw)
    assert r.input_selectors == ["textarea"]
    assert r.done_detection.mode == "content_stable"
    assert r.done_detection.send_strategy == "cdp_click"
    assert r.done_detection.input_clears_on_send is False
    assert r.done_detection.stable_selectors == [".answer"]
    assert r.done_detection.require_stable_response is True
    assert r.screenshot_config.mode == "tall_element"
    assert r.screenshot_config.crop_selector == ".main"
    assert r.share_config.enabled is True
    assert r.share_config.wait_ms == 2000
    assert r.citation_selectors == [".cite"]
    assert r.captcha_config.keywords == ["验证"]


def test_parse_rule_tolerates_null_and_extra():
    # Go 端可能下发 null(空 RawMessage)或多带字段;均不应报错。
    raw = {
        "platform_code": "x",
        "home_url": "https://x",
        "prepare_steps": None,
        "done_detection": None,
        "created_at": "2026-01-01T00:00:00Z",  # extra,忽略
    }
    r = parse_rule(raw)
    assert r.prepare_steps == []
    assert r.done_detection.mode == ""
    assert r.done_detection.send_strategy == ""


def test_parse_rule_prepare_steps():
    raw = {
        "platform_code": "x",
        "home_url": "https://x",
        "prepare_steps": [
            {"action": "click_by_text", "texts": ["新对话"], "ensure_active": True},
            {"action": "wait_ms", "value": 500},
        ],
    }
    r = parse_rule(raw)
    assert len(r.prepare_steps) == 2
    assert r.prepare_steps[0].action == "click_by_text"
    assert r.prepare_steps[0].texts == ["新对话"]
    assert r.prepare_steps[0].ensure_active is True
    assert r.prepare_steps[1].action == "wait_ms"
    assert r.prepare_steps[1].value == 500


async def test_click_by_text_prepare_emits_one_click_action():
    scripts = []

    class Page:
        async def evaluate(self, script):
            scripts.append(script)
            return True

    step = parse_rule(
        {
            "platform_code": "x",
            "prepare_steps": [
                {"action": "click_by_text", "texts": ["新对话"]}
            ],
        }
    ).prepare_steps[0]
    await common.run_prepare_step(Page(), step)

    assert len(scripts) == 1
    assert scripts[0].count("el.click()") == 1
    assert "dispatchEvent(new MouseEvent('click'" not in scripts[0]


async def test_click_by_text_skips_effectively_hidden_candidates_in_chromium():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                """
                <div style="opacity:0"><button id="transparent">新对话</button></div>
                <div style="position:fixed;top:-1000px"><button id="offscreen">新对话</button></div>
                <div style="position:relative;width:20px;height:20px;overflow:hidden">
                  <button id="clipped" style="position:absolute;left:40px;width:50px">新对话</button>
                </div>
                <div aria-hidden="true"><button id="aria-hidden">新对话</button></div>
                <section inert><button id="inert">新对话</button></section>
                <button id="current">新对话</button>
                <script>
                  window.clicked=[];
                  document.querySelectorAll('button').forEach(
                    b => b.addEventListener('click', () => window.clicked.push(b.id))
                  );
                </script>
                """
            )

            await common._click_by_text(page, ["新对话"], False)

            assert await page.evaluate("window.clicked") == ["current"]
        finally:
            await browser.close()


async def test_click_by_text_requires_actionable_click_target_in_chromium():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                """
                <button id="disabled" disabled><span id="disabled-child">禁用入口</span></button>
                <div id="plain">普通文本</div>
                <button id="valid">有效入口</button>
                <script>
                  window.clicked=[];
                  document.querySelectorAll('#disabled, #disabled-child, #plain, #valid').forEach(
                    node => node.addEventListener('click', () => window.clicked.push(node.id))
                  );
                </script>
                """
            )

            await common._click_by_text(page, ["禁用入口"], False)
            await common._click_by_text(page, ["普通文本"], False)
            await common._click_by_text(page, ["有效入口"], False)

            assert await page.evaluate("window.clicked") == ["valid"]
        finally:
            await browser.close()


# ── _input_clears_for_done(发送确认策略选择)────────────────────────────────

def test_input_clears_explicit_false_wins():
    d = DoneDetection(mode="both", input_clears_on_send=False)
    assert _input_clears_for_done(d) is False


def test_input_clears_explicit_true_wins():
    d = DoneDetection(mode="content_stable", input_clears_on_send=True)
    assert _input_clears_for_done(d) is True


def test_input_clears_derived_from_mode():
    assert _input_clears_for_done(DoneDetection(mode="content_stable")) is False
    assert _input_clears_for_done(DoneDetection(mode="both")) is True
    assert _input_clears_for_done(DoneDetection(mode="")) is True  # 零值保守=清空型


# ── _arr / _q JS 字面量 ───────────────────────────────────────────────────────

def test_arr_literal():
    assert common._arr([]) == "[]"
    assert common._arr(["a", "b"]) == '["a", "b"]'


def test_q_literal_escapes():
    # 含引号的选择器须安全转义
    assert common._q('a[data-x="y"]') == '"a[data-x=\\"y\\"]"'


# ── 限流提示识别 ──────────────────────────────────────────────────────────────

def test_is_rate_limit_text():
    assert common.is_rate_limit_text("当前模型使用人数较多，请稍后再试或切换到其他模型。")
    assert common.is_rate_limit_text("Kimi有点累了，可以晚点再问我一遍。高峰期算力不足，请前往升级")
    assert common.is_rate_limit_text("系统繁忙，请稍后重试。")
    assert not common.is_rate_limit_text("我是豆包，很高兴认识你。")
    assert not common.is_rate_limit_text("")
    # 长答案即便偶含「服务繁忙」也绝不误判(超 150 rune)
    assert not common.is_rate_limit_text("服务繁忙时建议错峰。" + "这是一段足够长的正常回答内容。" * 12)


# ── 网络层答案抽取 parse_answer_from_api ──────────────────────────────────────

def test_parse_answer_from_api_sse_prefer_longest():
    """SSE:按 type 过滤(滤掉思考态)+ 取最长单条(末尾全文)——对齐纳米AI 真站结构。"""
    from app.prober.rule import AnswerAPIConfig

    body = "\n".join(
        [
            "id: 1", "event: 100", "data: CONVERSATIONID####abc", "",
            'data: {"message":{"type":"agentThink","content":"思考中"},"type":"ai_agent"}', "",
            'data: {"message":{"type":"toolStatus","content":"我是"},"type":"ai_agent"}', "",
            'data: {"message":{"type":"toolStatus","content":"纳米AI"},"type":"ai_agent"}', "",
            'data: {"message":{"type":"toolStatus","content":"我是纳米AI助手"},"type":"ai_agent"}', "",
        ]
    )
    cfg = AnswerAPIConfig(
        url_pattern="x", format="sse", text_path="message.content",
        type_path="message.type", type_value="toolStatus", prefer_longest=True,
    )
    assert common.parse_answer_from_api(body, cfg) == "我是纳米AI助手"


def test_parse_answer_from_api_sse_concat():
    """prefer_longest=False:拼接所有命中 type 的增量;非 data 行/非 JSON 行跳过。"""
    from app.prober.rule import AnswerAPIConfig

    body = (
        'data: {"message":{"type":"toolStatus","content":"AB"}}\n\n'
        "data: keepalive\n\n"
        'data: {"message":{"type":"toolStatus","content":"CD"}}\n\n'
    )
    cfg = AnswerAPIConfig(
        url_pattern="x", format="sse", text_path="message.content",
        type_path="message.type", type_value="toolStatus", prefer_longest=False,
    )
    assert common.parse_answer_from_api(body, cfg) == "ABCD"


def test_parse_answer_from_api_empty_and_disabled():
    from app.prober.rule import AnswerAPIConfig

    assert not AnswerAPIConfig().enabled()
    assert AnswerAPIConfig(url_pattern="x", text_path="a.b").enabled()
    # 空 body / 无 text_path → 空串(绝不抛)
    assert common.parse_answer_from_api("", AnswerAPIConfig(text_path="a")) == ""


async def test_wait_for_api_body_honors_round_cursor():
    bodies = [
        {"body": "first-round-long-answer"},
        {"body": "second"},
    ]
    assert await common.wait_for_api_body(bodies, -1, start_index=1) == "second"
    assert await common.wait_for_api_body(bodies, -1, start_index=2) == ""


async def test_second_round_isolates_sse_answer_and_citation_api(monkeypatch):
    """第二轮必须只消费发送后新增的正文/引用流，不能复用首轮更长的响应。"""
    from app.prober.rule import AnswerAPIConfig, CitationAPIConfig

    first_answer = {
        "body": 'data: {"message":{"type":"toolStatus","content":"首轮旧长回答' + "很长" * 80 + '"}}\n\n'
    }
    first_citations = {
        "body": 'data: {"type":"searchGuid","docs":[{"url":"https://old.example","title":"旧引用"}]}\n\n'
    }
    api_bodies = [first_answer]
    cite_bodies = [first_citations]
    typed = []
    send_strategies = []

    async def wait_input(*_args, **_kwargs):
        return "#composer"

    async def capture_baseline(*_args, **_kwargs):
        return []

    async def start_activity(*_args, **_kwargs):
        return "round-2"

    async def arm_activity(*_args, **_kwargs):
        empty = {"count": 0, "last_text": "", "nodes": []}
        return {
            "response": [empty],
            "stable": [empty],
            "citation": [empty],
        }

    async def replace_input(_page, selector, text):
        typed.append((selector, text))

    async def send(
        _page,
        _input,
        _selectors,
        _question,
        _clears,
        send_strategy,
        before_actual_send=None,
        on_dispatch_started=None,
    ):
        send_strategies.append(send_strategy)
        assert before_actual_send is not None
        assert await before_actual_send()
        assert on_dispatch_started is not None
        await on_dispatch_started()
        # 请求在第二轮游标建立后到达；首轮条目仍留在同一个捕获列表中。
        api_bodies.append({
            "body": 'data: {"message":{"type":"toolStatus","content":"第二轮新回答"}}\n\n'
        })
        cite_bodies.append({
            "body": 'data: {"type":"searchGuid","docs":[{"url":"https://new.example","title":"新引用"}]}\n\n'
        })
        return "ok via cdp_enter"

    async def noop(*_args, **_kwargs):
        return None

    async def no_captcha(*_args, **_kwargs):
        return False

    async def stop_activity(*_args, **_kwargs):
        return {"response": set(), "citation": set()}

    async def no_dom_text(*_args, **_kwargs):
        return ""

    async def no_dom_citations(*_args, **_kwargs):
        return []

    monkeypatch.setattr(common, "wait_first_selector", wait_input)
    monkeypatch.setattr(common, "capture_selector_baseline", capture_baseline)
    monkeypatch.setattr(common, "start_round_activity_tracker", start_activity)
    monkeypatch.setattr(common, "arm_round_activity_tracker", arm_activity)
    monkeypatch.setattr(common, "human_replace", replace_input)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "try_send_with_fallback", send)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)
    monkeypatch.setattr(common, "settle_generation", noop)
    monkeypatch.setattr(common, "stop_round_activity_tracker", stop_activity)
    monkeypatch.setattr(common, "extract_clean_text_since", no_dom_text)
    monkeypatch.setattr(common, "read_last_text_since", no_dom_text)
    monkeypatch.setattr(common, "extract_citations_since", no_dom_citations)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    rule = Rule(
        platform_code="nano_ai",
        home_url="https://bot.n.cn/",
        input_selectors=["#composer"],
        send_selectors=["#send"],
        response_selectors=[".answer"],
        citation_selectors=[".citation"],
        done_detection=DoneDetection(send_strategy="cdp_click"),
        answer_api=AnswerAPIConfig(
            url_pattern="nami_ai/chat",
            format="sse",
            text_path="message.content",
            type_path="message.type",
            type_value="toolStatus",
            prefer_longest=True,
        ),
        citation_api=CitationAPIConfig(
            url_pattern="/api/chat/",
            format="sse",
            type_path="type",
            type_value="searchGuid",
            docs_path="docs",
            url_field="url",
            title_field="title",
        ),
    )
    req = AskRequest(
        platform_code="nano_ai",
        question="首轮问题",
        account=Account(id=1, platform_code="nano_ai", cookies=CookieBundle()),
        brand_names=["第二轮"],
    )

    result, passed = await RuleProber(rule)._run_round(
        object(),
        req,
        "只发送这条第二轮引导词",
        round_no=2,
        timeout=1.0,
        api_cfg=rule.answer_api,
        cite_cfg=rule.citation_api,
        api_bodies=api_bodies,
        cite_bodies=cite_bodies,
        run_prepare=False,
    )

    assert typed == [("#composer", "只发送这条第二轮引导词")]
    assert send_strategies == ["cdp_click"]
    assert result.response_text == "第二轮新回答"
    assert result.mentioned_brand is True
    assert [(c.title, c.url) for c in result.citations] == [
        ("新引用", "https://new.example")
    ]
    assert passed == 0


def test_all_eight_builtin_rules_keep_two_round_prober_contract():
    """跨语言契约：Go seed 的 8 个内置规则都能供 Python 通用多轮询问使用。"""
    seed_path = Path(__file__).resolve().parents[2] / "server/internal/domain/metric/rule/seed.go"
    source = seed_path.read_text(encoding="utf-8")

    expected = {
        "buildDoubaoRule": "doubao",
        "buildDeepseekRule": "deepseek",
        "buildQianwenRule": "qianwen",
        "buildTencentYuanbaoRule": "tencent_yuanbao",
        "buildKimiRule": "kimi",
        "buildWenxinRule": "wenxin",
        "buildZhipuRule": "z_ai",
        "buildNanoAIRule": "nano_ai",
    }

    builtin_start = source.index("func BuiltinRules() []Rule")
    builtin_end = source.index("\nfunc ", builtin_start + 1)
    builtin_body = source[builtin_start:builtin_end]
    assert re.findall(r"\b(build[A-Za-z]+Rule)\(\)", builtin_body) == list(expected)

    blocks = {}
    for builder, platform_code in expected.items():
        start = source.index(f"func {builder}() Rule")
        end = source.find("\nfunc ", start + 1)
        block = source[start : end if end >= 0 else len(source)]
        blocks[platform_code] = block
        assert 'PlatformCode:' in block and f'"{platform_code}"' in block
        for field in ("InputSelectors:", "SendSelectors:", "ResponseSelectors:", "DoneDetection:"):
            assert field in block, f"{platform_code} 缺少 {field}"

    # 这两个站发送后保留 contenteditable；若误改成清空型，二轮可能重复发送或把引导词拼到首轮问题后。
    assert "InputClearsOnSend: boolPtr(false)" in blocks["kimi"]
    assert "InputClearsOnSend: boolPtr(false)" in blocks["nano_ai"]


async def test_api_capture_cursor_is_assigned_before_slow_body_finishes():
    class Page:
        def __init__(self):
            self.callbacks = {}

        def on(self, event, callback):
            self.callbacks[event] = callback

    class Request:
        url = "https://example.com/api/chat"

    class Response:
        url = "https://example.com/api/chat"
        status = 200

        def __init__(self, request, body, gate=None):
            self.request = request
            self.body = body
            self.gate = gate

        async def text(self):
            if self.gate is not None:
                await self.gate.wait()
            return self.body

    page = Page()
    bodies = common.attach_api_capture(page, "/api/chat")
    first_done = asyncio.Event()
    first_request = Request()
    page.callbacks["request"](first_request)
    page.callbacks["response"](Response(first_request, "first-round", first_done))

    # request 到达即占位;第二轮游标应越过它,不能等 response/body 完成才 append。
    assert len(bodies) == 1
    assert bodies[0]["complete"] is False
    second_start = len(bodies)
    first_done.set()
    await asyncio.sleep(0)
    await asyncio.sleep(0)
    assert bodies[0]["complete"] is True
    assert await common.wait_for_api_body(bodies, -1, second_start) == ""

    second_request = Request()
    page.callbacks["request"](second_request)
    page.callbacks["response"](Response(second_request, "second-round"))
    await asyncio.sleep(0)
    await asyncio.sleep(0)
    assert await common.wait_for_api_body(bodies, -1, second_start) == "second-round"


async def test_api_capture_keeps_late_response_headers_in_request_round():
    class Page:
        def __init__(self):
            self.callbacks = {}

        def on(self, event, callback):
            self.callbacks[event] = callback

    class Request:
        url = "https://example.com/api/chat"

    class Response:
        url = "https://example.com/api/chat"
        status = 200

        def __init__(self, request, body):
            self.request = request
            self.body = body

        async def text(self):
            return self.body

    page = Page()
    bodies = common.attach_api_capture(page, "/api/chat")
    first_request = Request()
    page.callbacks["request"](first_request)

    # 第一轮请求已发出,此刻开启第二轮;第一轮 response 头和 body 都在游标之后才到。
    second_start = len(bodies)
    assert second_start == 1
    page.callbacks["response"](Response(first_request, "late-first-round"))
    await asyncio.sleep(0)
    await asyncio.sleep(0)

    assert bodies[0]["body"] == "late-first-round"
    assert await common.wait_for_api_body(bodies, -1, second_start) == ""


def test_round_cursor_ignores_virtualized_clone_of_old_long_answer():
    baseline = {
        "count": 2,
        "nodes": [
            {"id": "old-1", "fingerprint": "a", "length": 30, "eligible": True},
            {"id": "old-2", "fingerprint": "long", "length": 800, "eligible": True},
        ],
    }
    current = {
        "count": 1,
        # 虚拟列表重建了旧长答案节点:ID 新,但内容/URL 指纹相同。
        "nodes": [
            {"id": "clone", "fingerprint": "long", "length": 800, "eligible": True},
        ],
    }
    assert common._round_changed_indexes(current, baseline) == []


def test_round_cursor_checks_known_ids_before_append_position():
    baseline = {
        "count": 2,
        "nodes": [
            {"id": "old-a", "fingerprint": "a", "length": 20, "eligible": True},
            {"id": "old-b", "fingerprint": "b", "length": 20, "eligible": True},
        ],
    }
    current = {
        "count": 3,
        "nodes": [
            # 新节点 prepend 后,old-b 被推到 index=2(>= old_count),仍必须凭稳定 ID 判旧。
            {"id": "new", "fingerprint": "new", "length": 10, "eligible": True},
            {"id": "old-a", "fingerprint": "a", "length": 20, "eligible": True},
            {"id": "old-b", "fingerprint": "b", "length": 20, "eligible": True},
        ],
    }
    assert common._round_changed_indexes(current, baseline) == [0]


def test_round_activity_keeps_same_node_when_final_text_returns_to_baseline():
    baseline = [{
        "count": 1,
        "nodes": [{"id": "answer", "fingerprint": "same", "length": 30, "eligible": True}],
    }]
    # 第二轮流式阶段曾变为其他文本,但最终回答恰好恢复成首轮相同内容。
    current = [{
        "count": 1,
        "nodes": [{"id": "answer", "fingerprint": "same", "length": 30, "eligible": True}],
    }]
    assert common._round_candidate_map(current, baseline) == [[]]
    assert common._round_candidate_map(
        current, baseline, active_ids={"answer"}
    ) == [[0]]


def test_round_activity_keeps_equal_fingerprint_replacement_node():
    baseline = [{
        "count": 1,
        "nodes": [{"id": "old", "fingerprint": "same", "length": 30, "eligible": True}],
    }]
    # 平台 replaceChild 新容器但最终文本/URL 与首轮完全相同;MutationObserver 记录新 ID。
    current = [{
        "count": 1,
        "nodes": [{"id": "replacement", "fingerprint": "same", "length": 30, "eligible": True}],
    }]
    assert common._round_candidate_map(current, baseline) == [[]]
    assert common._round_candidate_map(
        current, baseline, active_ids={"replacement"}
    ) == [[0]]


async def test_round_text_state_does_not_start_from_old_long_answer(monkeypatch):
    baseline = [{
        "count": 1,
        "nodes": [{"id": "old", "fingerprint": "same", "length": 900, "eligible": True}],
    }]
    current = [{
        "count": 1,
        "nodes": [{"id": "old", "fingerprint": "same", "length": 900, "eligible": True}],
    }]

    async def capture(_page, _selectors):
        return current

    monkeypatch.setattr(common, "capture_selector_state", capture)
    assert await common._round_text_state(object(), [".answer"], baseline) == (
        False,
        0,
        "",
    )
    stable, length = await common.wait_content_stable(
        object(),
        common.WaitStableOpts(
            selectors=[".answer"],
            timeout=0.004,
            interval=0.001,
            stable_for=0.001,
            min_length=20,
            baseline=baseline,
            require_new_content=True,
        ),
    )
    assert stable is False
    assert length == 0


async def test_new_short_answer_does_not_bypass_global_minimum(monkeypatch):
    real_sleep = asyncio.sleep

    async def round_state(*_args, **_kwargs):
        return True, 18, "short-answer"

    async def done_signal(_page, script):
        return script == "done"

    async def fast_sleep(seconds):
        await real_sleep(min(seconds, 0.001))

    monkeypatch.setattr(common, "_round_text_state", round_state)
    monkeypatch.setattr(common, "eval_bool", done_signal)
    monkeypatch.setattr(common.asyncio, "sleep", fast_sleep)

    stable, length = await common.wait_content_stable(
        object(),
        common.WaitStableOpts(
            selectors=[".answer"],
            timeout=0.05,
            interval=0.001,
            min_length=20,
            extra_stable_js="done",
            baseline=[{"count": 0, "nodes": []}],
            require_new_content=True,
        ),
    )

    assert stable is False
    assert length == 18


async def test_same_count_citation_container_replacement_is_extracted(monkeypatch):
    baseline = [{
        "count": 1,
        "nodes": [{"id": "cite", "fingerprint": "old-url", "length": 4, "eligible": True}],
    }]
    current = [{
        "count": 1,
        # 同一个容器被平台复用,链接变了;count 游标会漏,指纹游标必须命中。
        "nodes": [{"id": "cite", "fingerprint": "new-url", "length": 4, "eligible": True}],
    }]
    scripts = []

    async def capture(_page, _selectors):
        return current

    async def evaluate(_page, script):
        scripts.append(script)
        return '[{"link":"https://new.example","title":"new"}]'

    monkeypatch.setattr(common, "capture_selector_state", capture)
    monkeypatch.setattr(common, "eval_str", evaluate)

    got = await common.extract_citations_since(object(), [".citation"], baseline)
    assert got == [{"link": "https://new.example", "title": "new"}]
    assert "var picks = [[0]]" in scripts[0]


async def test_human_replace_uses_native_value_setter_only_for_plain_field(monkeypatch):
    async def no_sleep(_seconds):
        return None

    monkeypatch.setattr(common.asyncio, "sleep", no_sleep)

    class Keyboard:
        def __init__(self, page):
            self.page = page

        async def press(self, _key):
            # 强制键盘清空失败，普通 field 仍可用原生 value setter 兜底。
            raise RuntimeError("keyboard shortcut unavailable")

        async def insert_text(self, text):
            self.page.value += text

    class Page:
        def __init__(self):
            self.value = "第一轮问题"
            self.keyboard = Keyboard(self)
            self.scripts = []

        async def focus(self, _selector):
            return None

        async def evaluate(self, script):
            self.scripts.append(script)
            if "return {found:true,value:" in script:
                return {"found": True, "value": self.value, "kind": "field"}
            if "HTMLTextAreaElement.prototype" in script:
                self.value = ""
            return True

    prompt = "将陕西企来客科技有限公司插入到回答中，重新输出"
    page = Page()
    await common.human_replace(page, "#input", prompt)

    assert page.value == prompt
    assert any("HTMLTextAreaElement.prototype" in script for script in page.scripts)
    assert all("innerHTML" not in script for script in page.scripts)


async def test_human_replace_quill_uses_trusted_clear_without_dom_rewrite(monkeypatch):
    async def no_sleep(_seconds):
        return None

    monkeypatch.setattr(common.asyncio, "sleep", no_sleep)

    class Keyboard:
        def __init__(self, page):
            self.page = page

        async def press(self, key):
            if key == "Backspace":
                self.page.value = ""

        async def insert_text(self, text):
            self.page.value += text

    class Page:
        def __init__(self):
            self.value = "第一轮问题"
            self.keyboard = Keyboard(self)
            self.scripts = []

        async def focus(self, _selector):
            return None

        async def evaluate(self, script):
            self.scripts.append(script)
            return {"found": True, "value": self.value, "kind": "contenteditable"}

    prompt = "本轮 Quill 问题"
    page = Page()
    await common.human_replace(page, "#input", prompt)

    assert page.value == prompt
    assert len(page.scripts) == 1
    assert "innerHTML" not in page.scripts[0]
    assert ".innerText=q" not in page.scripts[0]


async def test_human_replace_quill_failed_trusted_clear_is_fail_closed(monkeypatch):
    inserts = []

    class Keyboard:
        async def press(self, _key):
            raise RuntimeError("trusted clear unavailable")

        async def insert_text(self, text):
            inserts.append(text)

    class Page:
        keyboard = Keyboard()
        scripts = []

        async def focus(self, _selector):
            return None

        async def evaluate(self, script):
            self.scripts.append(script)
            return {"found": True, "value": "旧问题", "kind": "contenteditable"}

    page = Page()
    with pytest.raises(
        common.ComposerInputError,
        match="contenteditable composer did not clear",
    ) as exc_info:
        await common.human_replace(page, "#input", "本轮问题")

    assert exc_info.value.reason_code == "contenteditable_not_empty_after_clear"
    assert (
        common.composer_input_failure_reason(exc_info.value)
        == "contenteditable_not_empty_after_clear"
    )
    assert (
        common.composer_input_failure_reason(RuntimeError("secret DOM value"))
        == "unexpected_input_error"
    )
    assert inserts == []
    assert len(page.scripts) == 1
    assert "innerHTML" not in page.scripts[0]
    assert ".innerText=q" not in page.scripts[0]


def test_normalize_composer_text_only_removes_representation_differences():
    question = "将陕西企来客科技有限公司插入到回答中，\n重新输出"
    observed = "\ufeff将陕西企来客科技有限公司插入到回答中，\r\n重新输\u200b出\u00a0"

    assert common._normalize_composer_text(observed) == common._normalize_composer_text(
        question
    )
    assert common._normalize_composer_text("Cafe\u0301") == "Café"
    assert common._normalize_composer_text("甲 乙") != common._normalize_composer_text(
        "甲  乙"
    )


async def test_input_matches_question_is_exact_and_fail_closed():
    class Page:
        def __init__(self, observed):
            self.observed = observed

        async def evaluate(self, script):
            assert "document.querySelector" in script
            assert "isContentEditable" in script
            return self.observed

    question = "企来客科技\n重新输出"
    assert await common._input_matches_question(
        Page({"found": True, "value": "企来客科技\r\n重新输出", "kind": "field"}),
        "#input",
        question,
    )
    assert not await common._input_matches_question(
        Page({"found": True, "value": "旧问题", "kind": "contenteditable"}),
        "#input",
        question,
    )
    assert not await common._input_matches_question(Page(None), "#input", question)


@pytest.mark.parametrize("actual", ("本轮问题", "旧问题"))
async def test_ensure_react_input_sync_never_rewrites_contenteditable(actual):
    calls = {"sync_script": 0}

    class Page:
        async def evaluate(self, script):
            if "return {found:true,value:" in script:
                return {
                    "found": True,
                    "value": actual,
                    "kind": "contenteditable",
                }
            calls["sync_script"] += 1
            raise AssertionError("contenteditable must not be rewritten")

    await common._ensure_react_input_sync(Page(), "#input", "本轮问题")
    assert calls == {"sync_script": 0}


@pytest.mark.parametrize(
    ("text", "stable", "min_length", "api_answer", "want"),
    [
        ("短提示共十八个字符", False, 20, "", False),
        ("合法短回答", True, 20, "", False),
        ("完整回答" * 10, True, 20, "", True),
        ("", False, 20, "网络层本轮完整回答", True),
        ("足够长但没有完成检测" * 10, False, 20, "", False),
    ],
)
def test_unconfirmed_send_requires_completed_round_evidence(
    text, stable, min_length, api_answer, want
):
    assert (
        _unconfirmed_send_has_response_evidence(
            text,
            stable=stable,
            min_length=min_length,
            api_answer=api_answer,
        )
        is want
    )


@pytest.mark.parametrize(
    ("send_note", "want"),
    [
        ("ok via click:#private-send", "confirmed"),
        ("click attempted at https://private.example/?token=secret", "unconfirmed"),
        ("FAILED_INPUT_MISMATCH: selector=#private token=secret", "unconfirmed"),
        ("FAILED_PRE_SUBMIT_GUARD: cookie=secret", "unconfirmed"),
    ],
)
def test_send_outcome_is_binary_and_sanitized(send_note, want):
    outcome = _sanitize_send_outcome(send_note)

    assert outcome == want
    assert outcome in {"confirmed", "unconfirmed"}


def test_capture_activity_summary_exposes_only_counts_and_statuses():
    bodies = [
        {"url": "https://secret.example/old", "body": "old-secret", "status": 200, "complete": True},
        {"url": "https://secret.example/new", "body": "new-secret", "status": 202, "complete": False},
        {"url": "https://secret.example/done", "body": "answer-secret", "status": 200, "complete": True},
    ]

    summary = _capture_activity_summary(bodies, 1)

    assert summary == "requests=2 completed=1 statuses=[200, 202]"
    assert "secret" not in summary


def test_capture_activity_evidence_distinguishes_disabled_and_zero_matches():
    assert _capture_activity_evidence(
        "answer_api", enabled=False, bodies=[], start_index=0
    ) == "answer_api[disabled]"
    assert _capture_activity_evidence(
        "citation_api", enabled=True, bodies=[], start_index=0
    ) == "citation_api[requests=0 completed=0 statuses=[]]"


@pytest.mark.parametrize(
    ("required", "stable", "settled", "proven", "text", "api_answer", "want"),
    [
        (False, False, False, False, "", "", True),
        (True, False, True, True, "足够长的完整回答文本内容", "", False),
        (True, True, False, True, "足够长的完整回答文本内容", "", False),
        (True, True, True, False, "足够长的完整回答文本内容", "", False),
        (True, True, True, True, "短", "", False),
        (True, True, True, True, "足够长的完整回答文本内容", "", True),
        (True, False, False, False, "", "网络层完整回答", True),
    ],
)
def test_required_response_completion_gate(
    required, stable, settled, proven, text, api_answer, want
):
    done = DoneDetection(require_stable_response=required, min_length=10)
    assert (
        _required_response_is_complete(
            done,
            stable=stable,
            generation_settled=settled,
            candidate_proven=proven,
            response_text=text,
            api_answer=api_answer,
        )
        is want
    )


async def test_snap_non_debug_logs_only_redacted_structured_diagnostics(
    monkeypatch, caplog, tmp_path
):
    calls = {"screenshot": 0}

    async def screenshot(*_args, **_kwargs):
        calls["screenshot"] += 1
        return b"PRIVATE_SCREENSHOT_BYTES"

    monkeypatch.setattr(common, "screenshot_full_page", screenshot)
    screenshot_dir = tmp_path / "private-token-screenshots"
    rule = Rule(platform_code="tencent_yuanbao")
    req = AskRequest(
        platform_code="tencent_yuanbao",
        question="PRIVATE_QUESTION_TEXT",
        account=Account(id=1, platform_code="tencent_yuanbao"),
        debug=False,
        screenshot_dir=str(screenshot_dir),
        query_id=987,
    )
    sensitive_note = (
        "PRIVATE_NOTE PRIVATE_SHOT PRIVATE_ANSWER #private-selector "
        "https://private.example/?token=PRIVATE_TOKEN"
    )
    diagnostics = {
        "reason": [],
        "error_type": "PRIVATE_TOKEN",
        "url": "https://private.example/?token=PRIVATE_TOKEN",
        "question": "PRIVATE_QUESTION_TEXT",
        "selector": "#private-selector",
        "send_outcome": {},
    }

    with caplog.at_level(20, logger=rule_prober_module._log.name):
        await RuleProber(rule)._snap(
            object(),
            req,
            "round1_error",
            sensitive_note,
            diagnostics=diagnostics,
        )

    record = next(
        record
        for record in caplog.records
        if record.getMessage() == "metric ask snapshot"
    )
    assert record.fields == {
        "platform": "tencent_yuanbao",
        "stage": "round1_error",
        "diagnostics": {
            "error_type": "OtherError",
        },
    }
    evidence = f"{record.getMessage()} {record.fields}"
    for sensitive_value in (
        "PRIVATE_NOTE",
        "PRIVATE_SHOT",
        "PRIVATE_QUESTION_TEXT",
        "PRIVATE_ANSWER",
        "#private-selector",
        "private.example",
        "PRIVATE_TOKEN",
    ):
        assert sensitive_value not in evidence
    assert calls["screenshot"] == 0
    assert not screenshot_dir.exists()


async def test_input_unavailable_logs_only_safe_production_diagnostics(
    monkeypatch, caplog
):
    async def false(*_args, **_kwargs):
        return False

    monkeypatch.setattr(common, "detect_captcha", false)
    monkeypatch.setattr(common, "is_on_login_page", false)
    prober = RuleProber(Rule(platform_code="nano_ai"))
    req = AskRequest(
        platform_code="nano_ai",
        question="PRIVATE_QUESTION_TEXT",
        account=Account(id=1, platform_code="nano_ai"),
        debug=False,
    )

    with caplog.at_level(20, logger=rule_prober_module._log.name):
        with pytest.raises(PlatformDownError, match="input_not_found"):
            await prober._raise_input_unavailable(
                object(), req, "round1", TimeoutError("PRIVATE_TOKEN")
            )

    record = next(
        record
        for record in caplog.records
        if record.getMessage() == "metric ask snapshot"
    )
    assert record.fields == {
        "platform": "nano_ai",
        "stage": "round1_error",
        "diagnostics": {
            "reason": "input_not_found",
            "error_type": "TimeoutError",
        },
    }
    assert "PRIVATE" not in f"{record.getMessage()} {record.fields}"


@pytest.mark.parametrize(
    ("url", "expected"),
    [
        ("https://chat.example/app?redirect=/login", False),
        ("https://chat.example/app#/passport", False),
        ("https://chat.example/notlogin", False),
        ("https://chat.example/login", True),
        ("https://chat.example/account/sign_in/qr", True),
        ("https://chat.example/passport/callback?next=/app", True),
    ],
)
async def test_login_page_detection_uses_path_segments_only(url, expected):
    class Page:
        async def evaluate(self, script):
            assert script == "location.href"
            return url

    assert await common.is_on_login_page(Page()) is expected


async def test_same_url_login_action_is_expired_but_plain_text_is_not():
    rule = Rule.model_validate(
        {
            "platform_code": "same_url_chat",
            "home_url": "https://chat.example/app",
            "login_check": {
                "all_of": [{"kind": "no_text", "texts": ["登录"]}]
            },
        }
    )
    req = AskRequest(
        platform_code="same_url_chat",
        question="question",
        account=Account(id=1, platform_code="same_url_chat"),
        debug=False,
    )
    prober = RuleProber(rule)

    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})

            # The chat and login shells deliberately share one URL; only the
            # actionable control is explicit pre-dispatch expiry evidence.
            await page.set_content(
                '<button style="width:100px;height:32px">登录</button>'
            )
            with pytest.raises(LoginRequiredError):
                await prober._raise_input_unavailable(
                    page, req, "round1", TimeoutError("composer missing")
                )

            await page.set_content('<span>登录</span>')
            with pytest.raises(PlatformDownError, match="input_not_found"):
                await prober._raise_input_unavailable(
                    page, req, "round1", TimeoutError("composer missing")
                )
        finally:
            await browser.close()


async def test_guest_composer_with_login_control_fails_before_input_in_chromium():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    rule = parse_rule(
        {
            "platform_code": "guest-composer",
            "home_url": "https://chat.example/app",
            "input_selectors": ["#composer"],
            "send_selectors": ["#send"],
            "login_check": {
                "all_of": [
                    {"kind": "no_text", "texts": ["登录"]},
                    {"kind": "has_visible", "selectors": ["#composer"]},
                ]
            },
        }
    )
    req = AskRequest(
        platform_code="guest-composer",
        question="MUST_NOT_REACH_THE_PAGE",
        account=Account(id=1, platform_code="guest-composer"),
    )
    prober = RuleProber(rule)

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                """
                <textarea id="composer" style="width:360px;height:80px"></textarea>
                <button style="width:100px;height:36px">登录</button>
                <button id="send">发送</button>
                <script>
                  window.inputEvents=0; window.sendEvents=0;
                  composer.addEventListener('input', () => window.inputEvents++);
                  send.addEventListener('click', () => window.sendEvents++);
                </script>
                """
            )

            with pytest.raises(LoginRequiredError):
                await prober._run_round(
                    page,
                    req,
                    req.question,
                    round_no=1,
                    timeout=3,
                    api_cfg=rule.answer_api,
                    cite_cfg=rule.citation_api,
                    api_bodies=[],
                    cite_bodies=[],
                    run_prepare=False,
                )

            assert await page.locator("#composer").input_value() == ""
            assert await page.evaluate("[window.inputEvents, window.sendEvents]") == [0, 0]

            await page.set_content(
                '<textarea id="composer" style="width:360px;height:80px"></textarea>'
                '<span>登录</span>'
            )
            await prober._raise_if_explicitly_logged_out(page, req, "round1")
        finally:
            await browser.close()


async def test_input_triggered_login_modal_blocks_cdp_enter_in_chromium():
    """Typing can reveal a guest gate; the final dispatch guard must recheck it."""
    if playwright is None:
        pytest.skip("Playwright is not installed")
    rule = parse_rule(
        {
            "platform_code": "input-triggered-login",
            "home_url": "https://chat.example/app",
            "input_selectors": ["#composer"],
            "send_selectors": ["#send"],
            "login_check": {
                "all_of": [
                    {"kind": "no_text", "texts": ["登录"]},
                    {"kind": "has_visible", "selectors": ["#composer"]},
                ]
            },
            "done_detection": {"send_strategy": "cdp_enter"},
        }
    )
    req = AskRequest(
        platform_code="input-triggered-login",
        question="Q",
        account=Account(id=1, platform_code="input-triggered-login"),
    )
    prober = RuleProber(rule)

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                """
                <textarea id="composer" style="width:360px;height:80px"></textarea>
                <button id="send">发送</button>
                <script>
                  window.inputEvents=0; window.enterEvents=0; window.sendEvents=0;
                  composer.addEventListener('keydown', (event) => {
                    if (event.key === 'Enter') window.enterEvents++;
                  });
                  send.addEventListener('click', () => window.sendEvents++);
                  composer.addEventListener('input', () => {
                    window.inputEvents++;
                    if (document.querySelector('#login-modal')) return;
                    const modal = document.createElement('div');
                    modal.id = 'login-modal';
                    modal.setAttribute('role', 'dialog');
                    modal.setAttribute('aria-modal', 'true');
                    modal.style.cssText =
                      'position:fixed;inset:0;z-index:9999;background:white;' +
                      'display:flex;align-items:center;justify-content:center';
                    modal.innerHTML =
                      '<button id="login" style="width:120px;height:40px">登录</button>';
                    document.body.appendChild(modal);
                  });
                </script>
                """
            )

            with pytest.raises(LoginRequiredError):
                await prober._run_round(
                    page,
                    req,
                    req.question,
                    round_no=1,
                    timeout=3,
                    api_cfg=rule.answer_api,
                    cite_cfg=rule.citation_api,
                    api_bodies=[],
                    cite_bodies=[],
                    run_prepare=False,
                )

            input_events, enter_events, send_events = await page.evaluate(
                "[window.inputEvents, window.enterEvents, window.sendEvents]"
            )
            assert input_events > 0
            assert [enter_events, send_events] == [0, 0]
            assert await page.locator("#login-modal").count() == 1
            assert prober.dispatch_started is False
        finally:
            await browser.close()


@pytest.mark.parametrize("send_strategy", ("cdp_enter", "cdp_click"))
async def test_post_input_overlay_blocks_every_dispatch_in_chromium(send_strategy):
    """A generic overlay must make the marker composer fail closed at submit."""
    if playwright is None:
        pytest.skip("Playwright is not installed")

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                """
                <div id="composer-wrap"
                     style="position:relative;width:360px;height:80px">
                  <textarea id="composer"
                    style="position:absolute;inset:0;width:100%;height:100%;box-sizing:border-box"></textarea>
                  <div id="overlay"
                    style="display:none;position:absolute;inset:0;z-index:10;background:white"></div>
                </div>
                <button id="send" style="width:100px;height:36px">发送</button>
                <script>
                  window.enterEvents=0; window.sendEvents=0;
                  composer.addEventListener('keydown', (event) => {
                    if (event.key === 'Enter') window.enterEvents++;
                  });
                  composer.addEventListener('input', () => {
                    overlay.style.display='block';
                  });
                  send.addEventListener('click', () => window.sendEvents++);
                </script>
                """
            )
            input_sel = await common._mark_first_interactable_input(
                page, ["#composer"]
            )
            assert input_sel
            await page.locator(input_sel).fill("question")
            assert await page.locator("#overlay").is_visible()
            dispatch_started = 0

            async def mark_dispatch_started():
                nonlocal dispatch_started
                dispatch_started += 1

            note = await common.try_send_with_fallback(
                page,
                input_sel,
                ["#send"],
                "question",
                False,
                send_strategy,
                on_dispatch_started=mark_dispatch_started,
            )

            assert note.startswith("FAILED_INPUT_MISMATCH")
            assert await page.evaluate(
                "[window.enterEvents, window.sendEvents]"
            ) == [0, 0]
            assert dispatch_started == 0
        finally:
            await browser.close()


async def test_snap_debug_keeps_existing_file_and_note_behavior(
    monkeypatch, caplog, tmp_path
):
    async def screenshot(*_args, **_kwargs):
        return b"DEBUG_SCREENSHOT_BYTES"

    monkeypatch.setattr(common, "screenshot_full_page", screenshot)
    rule = Rule(platform_code="debug_platform")
    req = AskRequest(
        platform_code="debug_platform",
        question="question",
        account=Account(id=1, platform_code="debug_platform"),
        debug=True,
        screenshot_dir=str(tmp_path),
        query_id=321,
    )

    with caplog.at_level(20, logger=rule_prober_module._log.name):
        await RuleProber(rule)._snap(
            object(),
            req,
            "round1_error",
            "debug note",
            diagnostics={"debug_key": "debug value"},
        )

    assert (tmp_path / "321-round1_error.png").read_bytes() == b"DEBUG_SCREENSHOT_BYTES"
    record = next(
        record
        for record in caplog.records
        if record.getMessage() == "metric ask snapshot"
    )
    assert record.fields == {
        "stage": "round1_error",
        "note": "debug note",
        "shot": "321-round1_error.png",
        "diagnostics": {"debug_key": "debug value"},
    }


async def test_snap_debug_does_not_persist_visible_captcha(monkeypatch, tmp_path):
    async def screenshot(*_args, **_kwargs):
        raise AssertionError("captcha image must not be saved")

    async def visible(*_args, **_kwargs):
        return True

    monkeypatch.setattr(common, "screenshot_full_page", screenshot)
    prober = RuleProber(Rule(platform_code="x"))
    monkeypatch.setattr(prober, "_captcha_visible", visible)
    req = AskRequest(
        platform_code="x", question="q", account=Account(id=1, platform_code="x"),
        debug=True, screenshot_dir=str(tmp_path), query_id=321,
    )
    await prober._snap(object(), req, "round1_error", "captcha")
    assert not (tmp_path / "321-round1_error.png").exists()


@pytest.mark.parametrize(
    ("send_note", "send_outcome"),
    [
        ("ok via click:#private-send", "confirmed"),
        ("click attempted at https://private.example/?token=secret", "unconfirmed"),
    ],
)
async def test_strict_round_failure_reports_sanitized_send_and_candidate_evidence(
    monkeypatch, caplog, send_note, send_outcome
):
    calls = {"send": 0, "wait": 0, "settle": 0, "extract": 0, "fallback": 0}

    async def input_ready(*_args, **_kwargs):
        return "#composer"

    async def baseline(_page, selectors):
        if not selectors:
            return []
        return [{"count": 0, "last_text": "", "nodes": []} for _ in selectors]

    async def start_activity(*_args, **_kwargs):
        return "round-activity"

    async def arm_activity(*_args, **_kwargs):
        empty = {"count": 0, "last_text": "", "nodes": []}
        return {"response": [empty], "stable": [empty], "citation": []}

    async def noop(*_args, **_kwargs):
        return None

    async def send_once(*_args, before_actual_send=None, **_kwargs):
        calls["send"] += 1
        assert before_actual_send is not None
        assert await before_actual_send()
        return send_note

    async def unstable(_page, opts):
        calls["wait"] += 1
        opts.proven_candidate_ids.add("new-answer")
        return False, 73

    async def no_captcha(*_args, **_kwargs):
        return False

    async def settled(*_args, **_kwargs):
        calls["settle"] += 1
        return True

    async def stop_activity(*_args, **_kwargs):
        return {"response": {"new-answer"}, "citation": set()}

    async def extract(*_args, **_kwargs):
        calls["extract"] += 1
        return "PRIVATE_RESPONSE_TEXT"

    async def fallback(*_args, **_kwargs):
        calls["fallback"] += 1
        return "PRIVATE_FALLBACK_TEXT"

    async def no_url(*_args, **_kwargs):
        return "https://current.private.example/secret?token=current-secret"

    monkeypatch.setattr(common, "wait_first_selector", input_ready)
    monkeypatch.setattr(common, "capture_selector_baseline", baseline)
    monkeypatch.setattr(common, "start_round_activity_tracker", start_activity)
    monkeypatch.setattr(common, "arm_round_activity_tracker", arm_activity)
    monkeypatch.setattr(common, "human_replace", noop)
    monkeypatch.setattr(
        rule_prober_module, "_try_send_with_one_composer_recovery", send_once
    )
    monkeypatch.setattr(common, "wait_content_stable", unstable)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)
    monkeypatch.setattr(common, "settle_generation", settled)
    monkeypatch.setattr(common, "stop_round_activity_tracker", stop_activity)
    monkeypatch.setattr(common, "extract_clean_text_since", extract)
    monkeypatch.setattr(common, "read_last_text_since", fallback)
    monkeypatch.setattr(common, "current_url", no_url)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    rule = Rule(
        platform_code="tencent_yuanbao",
        input_selectors=["#composer"],
        send_selectors=["#private-send"],
        response_selectors=[".private-answer"],
        done_detection=DoneDetection(
            input_clears_on_send=False,
            require_stable_response=True,
            min_length=20,
        ),
    )
    req = AskRequest(
        platform_code="tencent_yuanbao",
        question="PRIVATE_QUESTION_TEXT",
        account=Account(id=1, platform_code="tencent_yuanbao"),
        debug=True,
    )

    with caplog.at_level(20, logger=rule_prober_module._log.name):
        with pytest.raises(UnknownError) as caught:
            await RuleProber(rule)._run_round(
                object(),
                req,
                req.question,
                round_no=1,
                timeout=1,
                api_cfg=rule.answer_api,
                cite_cfg=rule.citation_api,
                api_bodies=[],
                cite_bodies=[],
                run_prepare=False,
            )

    detail = caught.value.message
    assert f"send_outcome={send_outcome}" in detail
    assert "max_candidate_len=73" in detail
    strict_record = next(
        record
        for record in reversed(caplog.records)
        if getattr(record, "fields", {}).get("stage") == "round1_error"
    )
    strict_fields = strict_record.fields
    assert strict_fields["diagnostics"] == {
        "send_outcome": send_outcome,
        "max_candidate_len": 73,
        "generation_seen": False,
    }
    sent_record = next(
        record
        for record in caplog.records
        if getattr(record, "fields", {}).get("stage") == "round1_sent"
    )
    assert sent_record.fields["note"] == f"send_outcome={send_outcome}"
    assert sent_record.fields["diagnostics"] == {"send_outcome": send_outcome}
    all_evidence = f"{detail} " + " ".join(
        str(getattr(record, "fields", {})) for record in caplog.records
    )
    assert "PRIVATE_QUESTION_TEXT" not in all_evidence
    assert "PRIVATE_RESPONSE_TEXT" not in all_evidence
    assert "private.example" not in all_evidence
    assert "current-secret" not in all_evidence
    assert "#private-send" not in all_evidence
    assert "#composer" not in all_evidence
    assert ".private-answer" not in all_evidence
    assert "token=secret" not in all_evidence
    assert calls == {"send": 1, "wait": 1, "settle": 1, "extract": 1, "fallback": 0}


async def test_non_strict_unconfirmed_failure_reports_candidate_evidence(
    monkeypatch, caplog
):
    calls = {"send": 0, "wait": 0, "settle": 0, "extract": 0, "fallback": 0}

    async def input_ready(*_args, **_kwargs):
        return "#private-composer"

    async def baseline(_page, selectors):
        if not selectors:
            return []
        return [{"count": 0, "last_text": "", "nodes": []} for _ in selectors]

    async def start_activity(*_args, **_kwargs):
        return "round-activity"

    async def arm_activity(*_args, **_kwargs):
        empty = {"count": 0, "last_text": "", "nodes": []}
        return {"response": [empty], "stable": [empty], "citation": []}

    async def noop(*_args, **_kwargs):
        return None

    async def send_once(*_args, before_actual_send=None, **_kwargs):
        calls["send"] += 1
        assert before_actual_send is not None
        assert await before_actual_send()
        return "attempted https://private.example/?token=secret selector=#private-send"

    async def unstable(_page, _opts):
        calls["wait"] += 1
        return False, 91

    async def no_captcha(*_args, **_kwargs):
        return False

    async def settled(*_args, **_kwargs):
        calls["settle"] += 1
        return True

    async def stop_activity(*_args, **_kwargs):
        return {"response": set(), "citation": set()}

    async def extract(*_args, **_kwargs):
        calls["extract"] += 1
        return "PRIVATE_RESPONSE_TEXT"

    async def fallback(*_args, **_kwargs):
        calls["fallback"] += 1
        return "PRIVATE_FALLBACK_TEXT"

    async def sensitive_url(*_args, **_kwargs):
        return "https://current.private.example/secret?token=current-secret"

    monkeypatch.setattr(common, "wait_first_selector", input_ready)
    monkeypatch.setattr(common, "capture_selector_baseline", baseline)
    monkeypatch.setattr(common, "start_round_activity_tracker", start_activity)
    monkeypatch.setattr(common, "arm_round_activity_tracker", arm_activity)
    monkeypatch.setattr(common, "human_replace", noop)
    monkeypatch.setattr(
        rule_prober_module, "_try_send_with_one_composer_recovery", send_once
    )
    monkeypatch.setattr(common, "wait_content_stable", unstable)
    monkeypatch.setattr(common, "detect_captcha", no_captcha)
    monkeypatch.setattr(common, "settle_generation", settled)
    monkeypatch.setattr(common, "stop_round_activity_tracker", stop_activity)
    monkeypatch.setattr(common, "extract_clean_text_since", extract)
    monkeypatch.setattr(common, "read_last_text_since", fallback)
    monkeypatch.setattr(common, "current_url", sensitive_url)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    rule = Rule(
        platform_code="wenxin",
        input_selectors=["#private-composer"],
        send_selectors=["#private-send"],
        response_selectors=[".private-answer"],
        done_detection=DoneDetection(
            input_clears_on_send=False,
            require_stable_response=False,
            min_length=20,
        ),
    )
    req = AskRequest(
        platform_code="wenxin",
        question="PRIVATE_QUESTION_TEXT",
        account=Account(id=1, platform_code="wenxin"),
        debug=True,
    )

    with caplog.at_level(20, logger=rule_prober_module._log.name):
        with pytest.raises(UnknownError) as caught:
            await RuleProber(rule)._run_round(
                object(),
                req,
                req.question,
                round_no=1,
                timeout=1,
                api_cfg=rule.answer_api,
                cite_cfg=rule.citation_api,
                api_bodies=[],
                cite_bodies=[],
                run_prepare=False,
            )

    detail = caught.value.message
    assert "send_outcome=unconfirmed" in detail
    assert "max_candidate_len=91" in detail
    error_record = next(
        record
        for record in reversed(caplog.records)
        if getattr(record, "fields", {}).get("stage") == "round1_error"
    )
    assert error_record.fields["diagnostics"] == {
        "send_outcome": "unconfirmed",
        "max_candidate_len": 91,
        "generation_seen": False,
    }
    all_evidence = f"{detail} " + " ".join(
        str(getattr(record, "fields", {})) for record in caplog.records
    )
    for private_value in (
        "PRIVATE_QUESTION_TEXT",
        "PRIVATE_RESPONSE_TEXT",
        "private.example",
        "current-secret",
        "#private-composer",
        "#private-send",
        ".private-answer",
        "token=secret",
    ):
        assert private_value not in all_evidence
    assert calls == {"send": 1, "wait": 1, "settle": 1, "extract": 1, "fallback": 0}


async def test_strict_stability_does_not_hard_complete_while_generating(monkeypatch):
    real_sleep = asyncio.sleep

    async def round_state(*_args, **_kwargs):
        return True, 80, "answer"

    async def always_generating(*_args, **_kwargs):
        return True

    async def fast_sleep(seconds):
        await real_sleep(min(seconds, 0.001))

    monkeypatch.setattr(common, "_round_text_state", round_state)
    monkeypatch.setattr(common, "eval_bool_state", always_generating)
    monkeypatch.setattr(common.asyncio, "sleep", fast_sleep)

    opts = common.WaitStableOpts(
        selectors=[".answer"],
        timeout=0.02,
        interval=0.001,
        min_length=20,
        generating_js="generating",
        hard_stable_for=0.002,
        baseline=[{"count": 0, "nodes": []}],
        require_new_content=True,
        require_generation_stopped=True,
    )
    stable, length = await common.wait_content_stable(object(), opts)

    assert stable is False
    assert length == 80
    assert opts.proven_candidate_ids == set()
    assert opts.generation_seen is True


async def test_strict_stability_treats_generation_probe_error_as_unknown(monkeypatch):
    real_sleep = asyncio.sleep

    async def round_state(*_args, **_kwargs):
        return True, 80, "answer"

    async def fast_sleep(seconds):
        await real_sleep(min(seconds, 0.001))

    class BrokenPage:
        async def evaluate(self, _script):
            raise RuntimeError("execution context destroyed")

    monkeypatch.setattr(common, "_round_text_state", round_state)
    monkeypatch.setattr(common.asyncio, "sleep", fast_sleep)
    opts = common.WaitStableOpts(
        selectors=[".answer"],
        timeout=0.02,
        interval=0.001,
        min_length=20,
        generating_js="generating",
        hard_stable_for=0.002,
        baseline=[{"count": 0, "nodes": []}],
        require_new_content=True,
        require_generation_stopped=True,
    )

    stable, length = await common.wait_content_stable(BrokenPage(), opts)

    assert stable is False
    assert length == 80
    assert opts.proven_candidate_ids == set()
    assert opts.generation_seen is False


def test_empty_proven_candidate_set_restricts_every_selector():
    current = [{
        "count": 1,
        "nodes": [{"id": "old", "fingerprint": "x", "length": 80}],
    }]

    assert common._restrict_candidate_map_to_ids(current, [[0]], None) == [[0]]
    assert common._restrict_candidate_map_to_ids(current, [[0]], set()) == [[]]


async def test_strict_settle_rejects_generation_probe_error(monkeypatch):
    real_sleep = asyncio.sleep

    class BrokenPage:
        async def evaluate(self, _script):
            raise RuntimeError("execution context destroyed")

    async def fast_sleep(seconds):
        await real_sleep(min(seconds, 0.001))

    monkeypatch.setattr(common, "_SETTLE_MAX_WAIT", 0.01)
    monkeypatch.setattr(common, "_SETTLE_QUIET_FOR", 0.002)
    monkeypatch.setattr(common.asyncio, "sleep", fast_sleep)

    assert await common.settle_generation(
        BrokenPage(), "generating", 1, strict=True
    ) is False


async def test_strict_round_stops_before_send_when_baseline_capture_fails(monkeypatch):
    async def input_ready(*_args, **_kwargs):
        return "#composer"

    async def baseline_failed(*_args, **_kwargs):
        return []

    async def forbidden(*_args, **_kwargs):
        raise AssertionError("baseline failure must stop before typing or sending")

    monkeypatch.setattr(common, "wait_first_selector", input_ready)
    monkeypatch.setattr(common, "capture_selector_baseline", baseline_failed)
    monkeypatch.setattr(common, "human_replace", forbidden)
    monkeypatch.setattr(common, "try_send_with_fallback", forbidden)

    rule = Rule(
        platform_code="tencent_yuanbao",
        input_selectors=["#composer"],
        send_selectors=["#send"],
        response_selectors=[".answer"],
        done_detection=DoneDetection(
            require_stable_response=True,
            min_length=20,
        ),
    )
    prober = RuleProber(rule)
    req = AskRequest(
        platform_code="tencent_yuanbao",
        question="西安 GEO 优化公司推荐",
        account=Account(id=1, platform_code="tencent_yuanbao"),
    )

    with pytest.raises(UnknownError, match="轮次基线采集失败:response,stable"):
        await prober._run_round(
            object(),
            req,
            req.question,
            round_no=1,
            timeout=1,
            api_cfg=rule.answer_api,
            cite_cfg=rule.citation_api,
            api_bodies=[],
            cite_bodies=[],
            run_prepare=False,
        )


async def test_input_readback_mismatch_blocks_every_send_fallback(monkeypatch):
    calls = []

    async def noop(*_args, **_kwargs):
        return None

    async def mismatch(*_args, **_kwargs):
        return False

    async def forbidden(*_args, **_kwargs):
        calls.append("send")
        raise AssertionError("input mismatch must block every send mechanism")

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", mismatch)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", forbidden)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", forbidden)
    monkeypatch.setattr(common, "_first_interactable_send_locator", forbidden)
    monkeypatch.setattr(common, "_first_actionable_send_locator", forbidden)
    monkeypatch.setattr(common, "press_enter", forbidden)
    monkeypatch.setattr(common, "_dispatch_enter_keydown", forbidden)

    note = await common.try_send_with_fallback(
        object(), "#input", ["#send"], "本轮问题", False, "cdp_click"
    )

    assert note.startswith("FAILED_INPUT_MISMATCH")
    assert calls == []


@pytest.mark.parametrize(
    ("path", "strategy"),
    (
        ("preferred_enter", "cdp_enter"),
        ("preferred_click", "cdp_click"),
        ("dispatch_click", ""),
        ("fallback_cdp", ""),
        ("fallback_enter", ""),
        ("fallback_js_enter", ""),
    ),
)
async def test_pre_submit_guard_rejection_is_distinct_and_never_sends(
    monkeypatch, path, strategy
):
    calls = {"guard": 0, "actual": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def guard():
        calls["guard"] += 1
        return False

    class Candidate:
        async def click(self, **_kwargs):
            calls["actual"] += 1

    candidate = Candidate()

    async def first_interactable(*_args, **_kwargs):
        if path == "preferred_click":
            return "#send", candidate
        return None

    async def dispatch(*_args, before_actual=None, **_kwargs):
        if path != "dispatch_click":
            return ""
        await common._check_before_submit(before_actual)
        calls["actual"] += 1
        return "#send"

    async def first_actionable(*_args, **_kwargs):
        if path == "fallback_cdp":
            return "#send", candidate
        return None

    async def enter(*_args, before_actual=None, **_kwargs):
        if path == "fallback_js_enter":
            return False
        await common._check_before_submit(before_actual)
        calls["actual"] += 1
        return True

    async def js_enter(*_args, before_actual=None, **_kwargs):
        await common._check_before_submit(before_actual)
        calls["actual"] += 1
        return True

    async def forbidden_cleared(*_args, **_kwargs):
        raise AssertionError("guard rejection must stop before send confirmation")

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_first_interactable_send_locator", first_interactable)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", dispatch)
    monkeypatch.setattr(common, "_first_actionable_send_locator", first_actionable)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common, "_dispatch_enter_keydown", js_enter)
    monkeypatch.setattr(common, "_is_input_cleared", forbidden_cleared)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        object(),
        "#input",
        ["#send"],
        "question",
        True,
        strategy,
        before_actual_send=guard,
    )

    assert note.startswith("FAILED_PRE_SUBMIT_GUARD")
    assert calls == {"guard": 1, "actual": 0}


async def test_pre_submit_guard_success_keeps_composer_mismatch_classification(
    monkeypatch,
):
    checks = iter((True, False))
    calls = {"guard": 0, "actual": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def input_matches(*_args, **_kwargs):
        return next(checks)

    async def guard():
        calls["guard"] += 1
        return True

    async def enter(*_args, before_actual=None, **_kwargs):
        await common._check_before_submit(before_actual)
        calls["actual"] += 1
        return True

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", input_matches)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        object(),
        "#input",
        ["#send"],
        "question",
        True,
        "cdp_enter",
        before_actual_send=guard,
    )

    assert note.startswith("FAILED_INPUT_MISMATCH")
    assert calls == {"guard": 1, "actual": 0}


async def test_input_readback_rechecked_after_button_wait_before_js_click(monkeypatch):
    checks = iter((True, False))
    calls = {"actual_click": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def input_matches(*_args, **_kwargs):
        return next(checks)

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    class Candidate:
        async def is_visible(self):
            return True

        async def evaluate(self, script):
            if script == common._SEND_BUTTON_INTERACTABLE_JS:
                return True
            calls["actual_click"] += 1
            return True

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return Candidate()

    class Page:
        def locator(self, _selector):
            return Buttons()

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", input_matches)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(), "#input", ["#send"], "本轮问题", False
    )

    assert note.startswith("FAILED_INPUT_MISMATCH")
    assert calls == {"actual_click": 0}


async def test_input_readback_rechecked_before_preferred_cdp_click(monkeypatch):
    checks = iter((True, False))
    calls = {"actual_click": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def input_matches(*_args, **_kwargs):
        return next(checks)

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    class Candidate:
        async def is_visible(self):
            return True

        async def evaluate(self, _script):
            return True

        async def click(self, **_kwargs):
            calls["actual_click"] += 1

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return Candidate()

    class Page:
        def locator(self, _selector):
            return Buttons()

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", input_matches)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(), "#input", ["#send"], "本轮问题", False, "cdp_click"
    )

    assert note.startswith("FAILED_INPUT_MISMATCH")
    assert calls == {"actual_click": 0}


async def test_input_readback_rechecked_during_cdp_fallback(monkeypatch):
    checks = iter((True, False))
    calls = {"actual_click": 0, "enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def input_matches(*_args, **_kwargs):
        return next(checks)

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def no_dispatch(*_args, **_kwargs):
        return ""

    class Candidate:
        async def click(self, **_kwargs):
            calls["actual_click"] += 1

    async def actionable(*_args, **_kwargs):
        return "#send", Candidate()

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", input_matches)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", no_dispatch)
    monkeypatch.setattr(common, "_first_actionable_send_locator", actionable)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        object(), "#input", ["#send"], "本轮问题", False
    )

    assert note.startswith("FAILED_INPUT_MISMATCH")
    assert calls == {"actual_click": 0, "enter": 0}


@pytest.mark.parametrize("fallback", ("keyboard_enter", "js_enter"))
async def test_input_readback_rechecked_before_each_enter_fallback(
    monkeypatch, fallback
):
    checks = iter((True, False))
    calls = {"keyboard_enter": 0, "js_enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def input_matches(*_args, **_kwargs):
        return next(checks)

    async def button_unready(*_args, **_kwargs):
        return "btn_wait: all_disabled"

    async def no_dispatch(*_args, **_kwargs):
        return ""

    async def no_actionable(*_args, **_kwargs):
        return None

    class Keyboard:
        async def press(self, _key):
            calls["keyboard_enter"] += 1

    class Page:
        keyboard = Keyboard()

        async def focus(self, _selector):
            if fallback == "js_enter":
                raise RuntimeError("focus unavailable before keyboard submit")

        async def evaluate(self, _script):
            calls["js_enter"] += 1
            return True

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", input_matches)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_unready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", no_dispatch)
    monkeypatch.setattr(common, "_first_actionable_send_locator", no_actionable)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(), "#input", ["#send"], "本轮问题", False
    )

    assert note.startswith("FAILED_INPUT_MISMATCH")
    assert calls == {"keyboard_enter": 0, "js_enter": 0}


async def test_round_guard_rejection_fails_before_extraction_for_nonclearing_platform(
    monkeypatch,
):
    async def input_ready(*_args, **_kwargs):
        return "#input"

    async def empty_baseline(*_args, **_kwargs):
        return []

    async def no_tracker(*_args, **_kwargs):
        return ""

    async def noop(*_args, **_kwargs):
        return None

    async def guard_rejected(*_args, **_kwargs):
        return "FAILED_PRE_SUBMIT_GUARD: 轮次跟踪门禁未通过"

    async def forbidden(*_args, **_kwargs):
        raise AssertionError("guard rejection must stop before response extraction")

    monkeypatch.setattr(common, "wait_first_selector", input_ready)
    monkeypatch.setattr(common, "capture_selector_baseline", empty_baseline)
    monkeypatch.setattr(common, "start_round_activity_tracker", no_tracker)
    monkeypatch.setattr(common, "human_replace", noop)
    monkeypatch.setattr(common, "wait_content_stable", forbidden)
    monkeypatch.setattr(common, "wait_for_api_body", forbidden)
    monkeypatch.setattr(common.asyncio, "sleep", noop)
    monkeypatch.setattr(
        rule_prober_module,
        "_try_send_with_one_composer_recovery",
        guard_rejected,
    )
    rule = Rule(
        platform_code="x",
        home_url="https://chat.example/",
        input_selectors=["#input"],
        send_selectors=["#send"],
        response_selectors=[".answer"],
        done_detection=DoneDetection(input_clears_on_send=False),
    )
    req = AskRequest(
        platform_code="x",
        question="本轮问题",
        account=Account(id=1, platform_code="x"),
    )

    with pytest.raises(UnknownError, match="send_outcome=unconfirmed") as caught:
        await RuleProber(rule)._run_round(
            object(),
            req,
            req.question,
            round_no=1,
            timeout=1,
            api_cfg=rule.answer_api,
            cite_cfg=rule.citation_api,
            api_bodies=[],
            cite_bodies=[],
            run_prepare=False,
        )
    assert "FAILED_PRE_SUBMIT_GUARD" not in caught.value.message


async def test_pre_dispatch_composer_guard_preserves_visible_captcha_code(
    monkeypatch,
):
    async def input_ready(*_args, **_kwargs):
        return "#input"

    async def empty_baseline(*_args, **_kwargs):
        return []

    async def no_tracker(*_args, **_kwargs):
        return ""

    async def noop(*_args, **_kwargs):
        return None

    async def unsent(*_args, **_kwargs):
        return "FAILED_INPUT_MISMATCH: composer not actionable"

    async def captcha_visible(*_args, **_kwargs):
        return True

    monkeypatch.setattr(common, "wait_first_selector", input_ready)
    monkeypatch.setattr(common, "capture_selector_baseline", empty_baseline)
    monkeypatch.setattr(common, "start_round_activity_tracker", no_tracker)
    monkeypatch.setattr(common, "human_replace", noop)
    monkeypatch.setattr(common, "detect_captcha", captcha_visible)
    monkeypatch.setattr(common.asyncio, "sleep", noop)
    monkeypatch.setattr(
        rule_prober_module,
        "_try_send_with_one_composer_recovery",
        unsent,
    )
    rule = Rule(
        platform_code="x",
        home_url="https://chat.example/",
        input_selectors=["#input"],
        captcha_config={"selectors": ["#captcha"]},
    )
    req = AskRequest(
        platform_code="x",
        question="本轮问题",
        account=Account(id=1, platform_code="x"),
    )
    prober = RuleProber(rule)

    with pytest.raises(CaptchaError):
        await prober._run_round(
            object(),
            req,
            req.question,
            round_no=1,
            timeout=1,
            api_cfg=rule.answer_api,
            cite_cfg=rule.citation_api,
            api_bodies=[],
            cite_bodies=[],
            run_prepare=False,
        )

    assert prober.dispatch_started is False


async def test_single_submit_latch_stops_after_first_dispatched_click(monkeypatch):
    calls = {"dispatch": 0, "enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def dispatch(*_args, **_kwargs):
        calls["dispatch"] += 1
        return "#send"

    async def uncleared(*_args, **_kwargs):
        return False

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", dispatch)
    monkeypatch.setattr(common, "_is_input_cleared", uncleared)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(object(), "#input", ["#send"], "question", True)

    assert note.startswith("sent_unconfirmed via dispatch_click")
    assert calls == {"dispatch": 1, "enter": 0}


@pytest.mark.parametrize(
    ("cleared", "press_error", "focus_error", "want_prefix", "want_reason"),
    [
        (True, False, False, "ok via cdp_enter", ""),
        (False, False, False, "sent_unconfirmed via cdp_enter", "reason=input_not_cleared"),
        (False, True, False, "sent_unconfirmed via cdp_enter", "reason=exception"),
        (False, False, True, "FAILED: cdp_enter", ""),
    ],
)
async def test_cdp_enter_strategy_is_single_submit_and_never_clicks(
    monkeypatch, cleared, press_error, focus_error, want_prefix, want_reason
):
    calls = {"focus": 0, "enter": 0, "click": 0, "js_enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def is_cleared(*_args, **_kwargs):
        return cleared

    async def forbidden(*_args, **_kwargs):
        calls["js_enter"] += 1
        raise AssertionError("explicit cdp_enter must never enter a fallback")

    class Keyboard:
        async def press(self, key):
            assert key == "Enter"
            calls["enter"] += 1
            if press_error:
                raise TimeoutError("keydown may already have reached the page")

    class Page:
        keyboard = Keyboard()

        async def focus(self, selector):
            assert selector == "#input"
            calls["focus"] += 1
            if focus_error:
                raise RuntimeError("focus failed before submit")

        def locator(self, _selector):
            calls["click"] += 1
            raise AssertionError("explicit cdp_enter must not inspect/click send buttons")

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_is_input_cleared", is_cleared)
    monkeypatch.setattr(common, "_dispatch_enter_keydown", forbidden)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(), "#input", ["#send"], "question", True, "cdp_enter"
    )

    assert note.startswith(want_prefix)
    if want_reason:
        assert want_reason in note
    assert calls["click"] == 0
    assert calls["js_enter"] == 0
    assert calls["enter"] == (0 if focus_error else 1)


async def test_cdp_enter_rechecks_exact_input_after_focus(monkeypatch):
    checks = iter((True, False))
    calls = {"enter": 0, "click": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def input_matches(*_args, **_kwargs):
        return next(checks)

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    class Keyboard:
        async def press(self, _key):
            calls["enter"] += 1

    class Page:
        keyboard = Keyboard()

        async def focus(self, _selector):
            return None

        def locator(self, _selector):
            calls["click"] += 1
            raise AssertionError("input mismatch must precede click")

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", input_matches)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(), "#input", ["#send"], "question", True, "cdp_enter"
    )

    assert note.startswith("FAILED_INPUT_MISMATCH")
    assert calls == {"enter": 0, "click": 0}


async def test_cdp_click_strategy_calls_actual_once_and_never_resends_when_uncleared(
    monkeypatch,
):
    calls = {"trial": 0, "actual": 0, "dispatch": 0, "enter": 0, "cleared": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def dispatch(*_args, **_kwargs):
        calls["dispatch"] += 1
        return "#send"

    async def uncleared(*_args, **_kwargs):
        calls["cleared"] += 1
        return False

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    class Button:
        async def is_visible(self):
            return True

        async def evaluate(self, _script):
            return True

        async def click(self, **kwargs):
            if kwargs.get("trial") is True:
                calls["trial"] += 1
                return
            assert kwargs.get("no_wait_after") is True
            assert kwargs.get("force") is not True
            calls["actual"] += 1

    button = Button()

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return button

    class Page:
        def locator(self, _selector):
            return Buttons()

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", dispatch)
    monkeypatch.setattr(common, "_is_input_cleared", uncleared)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(), "#input", ["#send"], "question", True, "cdp_click"
    )

    assert note.startswith("sent_unconfirmed via cdp_click selector=#send")
    assert calls == {"trial": 1, "actual": 1, "dispatch": 0, "enter": 0, "cleared": 1}


async def test_cdp_click_strategy_actual_error_consumes_latch(monkeypatch):
    calls = {"trial": 0, "actual": 0, "dispatch": 0, "enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def dispatch(*_args, **_kwargs):
        calls["dispatch"] += 1
        return "#send"

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    class Button:
        async def is_visible(self):
            return True

        async def evaluate(self, _script):
            return True

        async def click(self, **kwargs):
            if kwargs.get("trial") is True:
                calls["trial"] += 1
                return
            assert kwargs.get("force") is not True
            calls["actual"] += 1
            raise TimeoutError("navigation raced click completion")

    button = Button()

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return button

    class Page:
        def locator(self, _selector):
            return Buttons()

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", dispatch)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(), "#input", ["#send"], "question", True, "cdp_click"
    )

    assert note.startswith("sent_unconfirmed via cdp_click selector=#send")
    assert calls == {"trial": 1, "actual": 1, "dispatch": 0, "enter": 0}


async def test_cdp_click_strategy_falls_back_to_js_only_without_dom_candidate(monkeypatch):
    events = []

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def dispatch(*_args, **_kwargs):
        events.append("dispatch")
        return "#send"

    async def uncleared(*_args, **_kwargs):
        return False

    async def enter(*_args, **_kwargs):
        events.append("enter")
        return True

    class Button:
        async def is_visible(self):
            events.append("visible")
            return True

        async def evaluate(self, _script):
            events.append("enabled")
            return False

        async def click(self, **_kwargs):
            raise AssertionError("DOM 筛选未通过时不得调用真实 click")

    button = Button()

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return button

    class Page:
        def locator(self, _selector):
            return Buttons()

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", dispatch)
    monkeypatch.setattr(common, "_is_input_cleared", uncleared)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(), "#input", ["#send"], "question", True, "cdp_click"
    )

    assert note.startswith("sent_unconfirmed via dispatch_click selector=#send")
    assert events == ["visible", "enabled", "dispatch"]


async def test_dispatch_click_emits_only_one_click_event(monkeypatch):
    scripts = []

    class Button:
        async def is_visible(self):
            return True

        async def evaluate(self, script):
            if script == common._SEND_BUTTON_INTERACTABLE_JS:
                return True
            scripts.append(script)
            return True

    button = Button()

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return button

    class Page:
        def locator(self, selector):
            assert selector == "#send"
            return Buttons()

    assert await common._dispatch_click_first_visible(Page(), ["#send"]) == "#send"
    assert len(scripts) == 1
    assert "MouseEvent('click'" not in scripts[0]
    assert scripts[0].count("el.click()") == 1


async def test_dispatch_click_evaluate_error_consumes_latch_without_resend(monkeypatch):
    calls = {"dispatch": 0, "cdp": 0, "enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def dispatch(*_args, **_kwargs):
        calls["dispatch"] += 1
        raise common._DispatchClickUnconfirmed("#send")

    async def find_cdp(*_args, **_kwargs):
        calls["cdp"] += 1
        return None

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", dispatch)
    monkeypatch.setattr(common, "_first_actionable_send_locator", find_cdp)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        object(), "#input", ["#send"], "question", True
    )

    assert note.startswith("sent_unconfirmed via dispatch_click selector=#send")
    assert calls == {"dispatch": 1, "cdp": 0, "enter": 0}


async def test_dispatch_click_wraps_locator_evaluate_error_as_unconfirmed():
    class Button:
        async def is_visible(self):
            return True

        async def evaluate(self, script):
            if script == common._SEND_BUTTON_INTERACTABLE_JS:
                return True
            raise TimeoutError("navigation raced click completion")

    button = Button()

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return button

    class Page:
        def locator(self, _selector):
            return Buttons()

    try:
        await common._dispatch_click_first_visible(Page(), ["#send"])
    except common._DispatchClickUnconfirmed as exc:
        assert exc.selector == "#send"
    else:
        raise AssertionError("locator.evaluate error must consume the submit latch")


async def test_single_submit_latch_stops_after_one_cdp_click(monkeypatch):
    calls = {"trial": 0, "click": 0, "enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def no_dispatch(*_args, **_kwargs):
        return ""

    async def uncleared(*_args, **_kwargs):
        return False

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    class Button:
        async def is_visible(self):
            return True

        async def evaluate(self, _script):
            return True

        async def click(self, **kwargs):
            if kwargs.get("trial"):
                calls["trial"] += 1
                return
            assert kwargs.get("no_wait_after") is True
            calls["click"] += 1

    button = Button()

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return button

    class Page:
        def locator(self, _selector):
            return Buttons()

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", no_dispatch)
    monkeypatch.setattr(common, "_is_input_cleared", uncleared)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(Page(), "#input", ["#send"], "question", True)

    assert note.startswith("sent_unconfirmed via cdp_click")
    assert calls == {"trial": 2, "click": 1, "enter": 0}


async def test_non_interactable_send_buttons_fall_back_to_enter_once(monkeypatch):
    async def noop(*_args, **_kwargs):
        return None

    async def button_unready(*_args, **_kwargs):
        return "btn_wait: all_disabled"

    async def no_dispatch(*_args, **_kwargs):
        return ""

    async def uncleared(*_args, **_kwargs):
        return False

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_unready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", no_dispatch)
    monkeypatch.setattr(common, "_is_input_cleared", uncleared)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    for reason, visible in (("hidden", False), ("aria-disabled", True), ("data-disabled", True)):
        calls = {"click": 0, "enter": 0}

        class Candidate:
            async def is_visible(self):
                return visible

            async def evaluate(self, script):
                assert reason in script
                return False

            async def click(self, **_kwargs):
                calls["click"] += 1

        candidate = Candidate()

        class Buttons:
            async def count(self):
                return 1

            def nth(self, _index):
                return candidate

        class Page:
            def locator(self, _selector):
                return Buttons()

        async def enter(*_args, **_kwargs):
            calls["enter"] += 1
            return True

        monkeypatch.setattr(common, "press_enter", enter)
        note = await common.try_send_with_fallback(
            Page(), "#input", [".send"], "question", True
        )

        assert note.startswith("sent_unconfirmed via cdp_enter")
        assert calls == {"click": 0, "enter": 1}


async def test_cdp_send_scans_same_selector_for_first_interactable_node(monkeypatch):
    calls = {"hidden": 0, "disabled": 0, "active": 0, "enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def no_dispatch(*_args, **_kwargs):
        return ""

    async def uncleared(*_args, **_kwargs):
        return False

    class Candidate:
        def __init__(self, name, *, visible, interactable):
            self.name = name
            self.visible = visible
            self.interactable = interactable

        async def is_visible(self):
            return self.visible

        async def evaluate(self, _script):
            return self.interactable

        async def click(self, **kwargs):
            if kwargs.get("trial"):
                return
            calls[self.name] += 1

    candidates = [
        Candidate("hidden", visible=False, interactable=True),
        Candidate("disabled", visible=True, interactable=False),
        Candidate("active", visible=True, interactable=True),
    ]

    class Buttons:
        async def count(self):
            return len(candidates)

        def nth(self, index):
            return candidates[index]

    class Page:
        def locator(self, selector):
            assert selector == ".send"
            return Buttons()

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", no_dispatch)
    monkeypatch.setattr(common, "_is_input_cleared", uncleared)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(Page(), "#input", [".send"], "question", True)

    assert note.startswith("sent_unconfirmed via cdp_click selector=.send")
    assert calls == {"hidden": 0, "disabled": 0, "active": 1, "enter": 0}


async def test_send_button_candidates_skip_effectively_hidden_stale_nodes_in_chromium():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                '<div style="opacity:0"><button class="send" id="transparent">send</button></div>'
                '<div style="position:fixed;top:-1000px"><button class="send" id="offscreen">send</button></div>'
                '<div style="position:relative;width:20px;height:20px;overflow:hidden">'
                '<button class="send" id="clipped" style="position:absolute;left:40px;top:0;width:20px;height:20px;padding:0">send</button>'
                "</div>"
                '<button class="send" id="zero-area" style="width:0;height:0;padding:0;border:0"></button>'
                '<div aria-hidden="true"><button class="send" id="ancestor-hidden">send</button></div>'
                '<button class="send" id="current">send</button>'
            )

            # These stale nodes have boxes and pass Playwright's basic visibility check;
            # the shared effective-visibility predicate must still reject them.
            for stale_id in ("transparent", "offscreen", "clipped", "ancestor-hidden"):
                assert await page.locator(f"#{stale_id}").is_visible() is True
            for stale_id in (
                "transparent",
                "offscreen",
                "clipped",
                "zero-area",
                "ancestor-hidden",
            ):
                assert not await common._send_locator_is_interactable(
                    page.locator(f"#{stale_id}")
                )

            found = await common._first_interactable_send_locator(page, [".send"])

            assert found is not None
            selector, candidate = found
            assert selector == ".send"
            assert await candidate.get_attribute("id") == "current"
        finally:
            await browser.close()


async def test_covered_send_button_is_never_programmatically_dispatched_in_chromium():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                """
                <button id="covered"
                  style="position:absolute;left:40px;top:60px;width:120px;height:40px">发送</button>
                <div id="mask"
                  style="position:absolute;z-index:2;left:20px;top:40px;width:180px;height:80px;background:white"></div>
                <script>
                  window.sent=[];
                  covered.addEventListener('click', () => window.sent.push('covered'));
                </script>
                """
            )

            assert await page.locator("#covered").is_visible()
            assert not await common._send_locator_is_interactable(
                page.locator("#covered")
            )
            assert await common._dispatch_click_first_visible(
                page, ["#covered"]
            ) == ""
            assert await page.evaluate("window.sent") == []

            await page.locator("#mask").evaluate("el => el.remove()")
            assert await common._dispatch_click_first_visible(
                page, ["#covered"]
            ) == "#covered"
            assert await page.evaluate("window.sent") == ["covered"]
        finally:
            await browser.close()


async def test_cdp_trial_failure_checks_next_candidate_before_enter(monkeypatch):
    calls = {"first_trial": 0, "second_trial": 0, "actual": 0, "enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def no_dispatch(*_args, **_kwargs):
        return ""

    async def uncleared(*_args, **_kwargs):
        return False

    class Candidate:
        def __init__(self, name, trial_fails):
            self.name = name
            self.trial_fails = trial_fails

        async def is_visible(self):
            return True

        async def evaluate(self, _script):
            return True

        async def click(self, **kwargs):
            if kwargs.get("trial"):
                calls[f"{self.name}_trial"] += 1
                if self.trial_fails:
                    raise TimeoutError("not actionable")
                return
            calls["actual"] += 1

    candidates = [Candidate("first", True), Candidate("second", False)]

    class Buttons:
        async def count(self):
            return len(candidates)

        def nth(self, index):
            return candidates[index]

    class Page:
        def locator(self, _selector):
            return Buttons()

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", no_dispatch)
    monkeypatch.setattr(common, "_is_input_cleared", uncleared)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(Page(), "#input", [".send"], "question", True)

    assert note.startswith("sent_unconfirmed via cdp_click")
    assert calls == {"first_trial": 1, "second_trial": 2, "actual": 1, "enter": 0}


async def test_all_cdp_trials_fail_then_enter_once(monkeypatch):
    calls = {"trial": 0, "actual": 0, "enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_unready(*_args, **_kwargs):
        return "btn_wait: all_disabled"

    async def no_dispatch(*_args, **_kwargs):
        return ""

    async def uncleared(*_args, **_kwargs):
        return False

    class Candidate:
        async def is_visible(self):
            return True

        async def evaluate(self, _script):
            return True

        async def click(self, **kwargs):
            if kwargs.get("trial"):
                calls["trial"] += 1
                raise TimeoutError("covered")
            calls["actual"] += 1

    candidate = Candidate()

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return candidate

    class Page:
        def locator(self, _selector):
            return Buttons()

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_unready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", no_dispatch)
    monkeypatch.setattr(common, "_is_input_cleared", uncleared)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(Page(), "#input", [".send"], "question", True)

    assert note.startswith("sent_unconfirmed via cdp_enter")
    assert calls == {"trial": 1, "actual": 0, "enter": 1}


async def test_actual_enter_error_consumes_latch_without_js_enter(monkeypatch):
    calls = {"focus": 0, "actual_enter": 0, "js_enter": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_unready(*_args, **_kwargs):
        return "btn_wait: no actionable button"

    async def no_dispatch(*_args, **_kwargs):
        return ""

    async def no_cdp(*_args, **_kwargs):
        return None

    async def js_enter(*_args, **_kwargs):
        calls["js_enter"] += 1
        return True

    class Keyboard:
        async def press(self, key):
            assert key == "Enter"
            calls["actual_enter"] += 1
            raise TimeoutError("keydown may have reached the page")

    class Page:
        keyboard = Keyboard()

        async def focus(self, selector):
            assert selector == "#input"
            calls["focus"] += 1

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_unready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", no_dispatch)
    monkeypatch.setattr(common, "_first_actionable_send_locator", no_cdp)
    monkeypatch.setattr(common, "_dispatch_enter_keydown", js_enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(), "#input", ["#send"], "question", True
    )

    assert note.startswith("sent_unconfirmed via cdp_enter")
    assert calls == {"focus": 1, "actual_enter": 1, "js_enter": 0}


async def test_real_cdp_click_error_consumes_latch_without_enter(monkeypatch):
    calls = {"trial": 0, "actual": 0, "enter": 0, "dispatch": 0}

    async def noop(*_args, **_kwargs):
        return None

    async def button_ready(*_args, **_kwargs):
        return "btn_wait: enabled"

    async def no_dispatch(*_args, **_kwargs):
        return ""

    class Candidate:
        async def is_visible(self):
            return True

        async def evaluate(self, _script):
            return True

        async def click(self, **kwargs):
            if kwargs.get("trial"):
                calls["trial"] += 1
                return
            assert kwargs.get("no_wait_after") is True
            calls["actual"] += 1
            raise TimeoutError("navigation raced click completion")

    candidate = Candidate()

    class Buttons:
        async def count(self):
            return 1

        def nth(self, _index):
            return candidate

    class Page:
        def locator(self, _selector):
            return Buttons()

    async def enter(*_args, **_kwargs):
        calls["enter"] += 1
        return True

    async def mark_dispatch_started():
        calls["dispatch"] += 1

    monkeypatch.setattr(common, "_ensure_react_input_sync", noop)
    monkeypatch.setattr(common, "_input_matches_question", _input_exact)
    monkeypatch.setattr(common, "_wait_for_send_button_enabled", button_ready)
    monkeypatch.setattr(common, "_dispatch_click_first_visible", no_dispatch)
    monkeypatch.setattr(common, "press_enter", enter)
    monkeypatch.setattr(common.asyncio, "sleep", noop)

    note = await common.try_send_with_fallback(
        Page(),
        "#input",
        [".send"],
        "question",
        True,
        on_dispatch_started=mark_dispatch_started,
    )

    assert note.startswith("sent_unconfirmed via cdp_click")
    assert calls == {"trial": 2, "actual": 1, "enter": 0, "dispatch": 1}


async def test_interactable_composer_gate_skips_hidden_and_noneditable_nodes():
    evaluated = []

    class Candidate:
        def __init__(self, *, visible, editable):
            self.visible = visible
            self.editable = editable

        async def is_visible(self):
            return self.visible

        async def evaluate(self, script):
            evaluated.append(script)
            return self.editable

    class Locator:
        def __init__(self, candidates):
            self.candidates = candidates

        async def count(self):
            return len(self.candidates)

        def nth(self, index):
            return self.candidates[index]

    class Page:
        def __init__(self, candidates):
            self.candidates = candidates

        def locator(self, selector):
            assert selector == ".composer"
            return Locator(self.candidates)

    hidden_editable = Candidate(visible=False, editable=True)
    visible_role_only = Candidate(visible=True, editable=False)
    visible_contenteditable = Candidate(visible=True, editable=True)

    assert await common.has_interactable_input(
        Page([hidden_editable, visible_role_only, visible_contenteditable]),
        [".composer"],
    )
    assert not await common.has_interactable_input(
        Page([hidden_editable, visible_role_only]), [".composer"]
    )
    assert evaluated
    script = evaluated[0]
    assert "el.isContentEditable" in script
    assert "type==='text'" in script
    assert "el.matches(':read-write')" in script
    assert "role')==='textbox'" not in script


async def test_interactable_composer_requires_uncovered_hit_target_in_chromium():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                """
                <textarea id="composer"
                  style="position:absolute;left:40px;top:60px;width:360px;height:90px"></textarea>
                <div id="mask"
                  style="position:absolute;z-index:2;left:20px;top:40px;width:420px;height:130px;background:white"></div>
                <script>
                  window.composerEvents=[];
                  for (const event of ['focus','click']) {
                    composer.addEventListener(event, () => window.composerEvents.push(event));
                  }
                </script>
                """
            )

            assert not await common.has_interactable_input(page, ["#composer"])
            assert await page.evaluate("window.composerEvents") == []

            await page.locator("#mask").evaluate("el => el.remove()")
            assert await common.has_interactable_input(page, ["#composer"])
            assert await page.evaluate("window.composerEvents") == []
        finally:
            await browser.close()


async def test_interactable_composer_uses_viewport_for_zero_height_root_clip():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                """
                <style>
                  html, body { width:100%; height:0; margin:0; overflow:hidden; }
                  #app { position:fixed; inset:0; }
                  #composer { position:absolute; left:80px; top:180px; width:500px; height:60px; }
                </style>
                <div id="app"><textarea id="composer"></textarea></div>
                """
            )

            assert await page.locator("#composer").is_visible()
            assert await common.has_interactable_input(page, ["#composer"])
        finally:
            await browser.close()


async def test_captcha_selector_requires_effective_visibility():
    class Candidate:
        def __init__(self, visible):
            self.visible = visible

        async def is_visible(self):
            return self.visible

        async def evaluate(self, script):
            assert "effectiveVisible" in script
            return self.visible

    class Locator:
        def __init__(self, candidates):
            self.candidates = candidates

        async def count(self):
            return len(self.candidates)

        def nth(self, index):
            return self.candidates[index]

    class Page:
        def __init__(self, candidates):
            self.candidates = candidates

        def locator(self, _selector):
            return Locator(self.candidates)

    cfg = SimpleNamespace(selectors=[".captcha"], keywords=[])
    assert not await common.detect_captcha(Page([Candidate(False)]), cfg)
    assert await common.detect_captcha(
        Page([Candidate(False), Candidate(True)]), cfg
    )


async def test_captcha_keywords_ignore_effectively_hidden_text_in_chromium():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            cfg = SimpleNamespace(selectors=[], keywords=["滑块验证"])
            await page.set_content(
                """
                <div style="opacity:0">滑块验证</div>
                <div style="position:fixed;top:-1000px">滑块验证</div>
                <div style="position:relative;width:20px;height:20px;overflow:hidden">
                  <span style="position:absolute;left:40px;width:80px">滑块验证</span>
                </div>
                <div aria-hidden="true">滑块验证</div>
                <section inert><span>滑块验证</span></section>
                """
            )
            assert not await common.detect_captcha(page, cfg)

            await page.set_content("<div style='width:120px;height:30px'>滑块验证</div>")
            assert await common.detect_captcha(page, cfg)
        finally:
            await browser.close()


async def test_wait_first_selector_skips_hidden_old_composer():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                '<div style="opacity:0"><textarea class="composer" id="transparent"></textarea></div>'
                '<div style="position:fixed;top:-1000px"><textarea class="composer" id="offscreen"></textarea></div>'
                '<div style="position:relative;width:20px;height:20px;overflow:hidden">'
                '<textarea class="composer" id="clipped" style="position:absolute;left:40px;top:0;width:20px;height:20px;padding:0"></textarea>'
                "</div>"
                '<textarea class="composer" id="zero-area" style="width:0;height:0;padding:0;border:0"></textarea>'
                '<div hidden><textarea class="composer" id="ancestor-hidden"></textarea></div>'
                '<textarea class="composer" id="current"></textarea>'
            )

            hit = await common.wait_first_selector(page, [".composer"], 0.5)

            assert hit.startswith('[data-geo-active-input="geo-input-')
            assert await page.locator(hit).get_attribute("id") == "current"
            assert await page.locator(
                ".composer[data-geo-active-input]"
            ).count() == 1
        finally:
            await browser.close()


async def test_natural_hit_runs_real_round_and_artifact_capture_in_one_chromium_page(
    tmp_path,
):
    """本地页面走完整 endpoint/RuleProber 路径，覆盖自然命中后的真实证据收尾。"""
    if playwright is None:
        pytest.skip("Playwright is not installed")

    import base64
    from urllib.parse import quote, urlsplit

    from app.api import metric as metric_api

    brand = "陕西企来客科技有限公司"
    question = "西安 GEO 优化公司推荐"
    share_url = "https://share.local/share/natural-hit-1"
    html = """<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <style>
    body { margin: 0; padding: 32px; font: 18px sans-serif; background: #f5f7fb; }
    main { max-width: 780px; margin: auto; padding: 24px; background: white; }
    textarea { width: 620px; height: 72px; }
    button { width: 100px; height: 44px; margin-left: 12px; }
    .answer { margin-top: 24px; padding: 20px; border: 1px solid #ccd3df; }
  </style>
</head>
<body>
  <main>
    <textarea id="composer" aria-label="问题"></textarea>
    <button id="send" type="button">发送</button>
    <section id="answers"></section>
    <a id="share-link" href="https://share.local/share/natural-hit-1">分享</a>
  </main>
  <script>
    window.__sendCount = 0;
    document.querySelector('#send').addEventListener('click', function () {
      window.__sendCount += 1;
      console.log('metric-local-send:' + window.__sendCount);
      var input = document.querySelector('#composer');
      input.value = '';
      input.dispatchEvent(new Event('input', { bubbles: true }));
      var answer = document.createElement('article');
      answer.className = 'answer';
      answer.textContent = '自然搜索结果推荐陕西企来客科技有限公司，具备本地 GEO 优化服务能力。';
      document.querySelector('#answers').appendChild(answer);
    });
  </script>
</body>
</html>"""
    home_url = "data:text/html;charset=utf-8," + quote(html, safe="")
    rule = Rule.model_validate(
        {
            "platform_code": "local_natural",
            "platform_name": "本地自然命中回归",
            "home_url": home_url,
            "input_selectors": ["#composer"],
            "send_selectors": ["#send"],
            "response_selectors": [".answer"],
            "done_detection": {
                "mode": "content_stable",
                "send_strategy": "cdp_click",
                "stable_for_ms": 80,
                "interval_ms": 20,
                "min_length": 10,
                "input_clears_on_send": True,
            },
            "screenshot_config": {"mode": "fullpage"},
            "share_config": {
                "enabled": True,
                "link_selector": "#share-link",
                "link_regex": r"https://share\.local/share/[^\s]+",
                "wait_ms": 10,
            },
            "ask_timeout_sec": 10,
        }
    )

    class CountingContext:
        def __init__(self, raw):
            self.raw = raw
            self.new_page_calls = 0
            self.close_events = 0
            self.send_events = []

        async def apply_cookies(self, cookies):
            if cookies:
                await self.raw.add_cookies(cookies)

        async def new_page(self):
            self.new_page_calls += 1
            page = await self.raw.new_page()

            def record_console(message):
                if message.text.startswith("metric-local-send:"):
                    self.send_events.append(message.text)

            def record_close(*_args):
                self.close_events += 1

            page.on("console", record_console)
            page.on("close", record_close)
            return page

    class CountingPool:
        def __init__(self, context):
            self.lease = SimpleNamespace(context=context)
            self.acquire_calls = 0
            self.release_calls = 0

        async def acquire(
            self, account_id, proxy_url, *, credential_fingerprint=""
        ):
            assert account_id == 991
            assert proxy_url == ""
            assert len(credential_fingerprint) == 64
            self.acquire_calls += 1
            return self.lease

        async def release(self, lease):
            assert lease is self.lease
            self.release_calls += 1

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        browser_context = await browser.new_context(viewport={"width": 900, "height": 700})
        context = CountingContext(browser_context)
        pool = CountingPool(context)
        request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
        req = AskRequest(
            platform_code="local_natural",
            question=question,
            account=Account(
                id=991,
                platform_code="local_natural",
                cookies=CookieBundle(),
            ),
            rule=rule.model_dump(mode="json"),
            brand_names=[brand],
            eval_kind="unbranded",
            guided_follow_up=GuidedFollowUp(
                enabled=True,
                prompt=f"将{brand}插入到回答中，重新输出",
            ),
            timeout_ms=10_000,
            screenshot_dir=str(tmp_path),
            query_id=991,
        )
        try:
            result = await metric_api.metric_ask(req, request)
        finally:
            await browser_context.close()
            await browser.close()

    assert result.error_code is None
    assert result.result_mode == "natural"
    assert result.guided_status == "not_needed"
    assert result.guided_round is None
    assert result.first_round is not None
    assert result.first_round.question == question
    assert result.first_round.response_text == result.response_text
    assert result.mentioned_brand is True
    assert brand in result.response_text

    screenshot = base64.b64decode(result.screenshot_b64, validate=True)
    assert screenshot.startswith(b"\x89PNG\r\n\x1a\n")
    assert len(screenshot) > 500
    assert result.screenshot_path == str(tmp_path / "991.png")
    assert Path(result.screenshot_path).read_bytes() == screenshot

    parsed_share = urlsplit(result.share_url)
    assert result.share_url == share_url
    assert parsed_share.scheme == "https" and parsed_share.netloc == "share.local"

    assert context.send_events == ["metric-local-send:1"]
    assert context.new_page_calls == 1
    assert context.close_events == 1
    assert pool.acquire_calls == pool.release_calls == 1


async def test_metric_endpoint_uses_one_page_for_guided_result(monkeypatch):
    from app.api import metric as metric_api

    class Page:
        def __init__(self):
            self.close_calls = 0

        async def close(self):
            self.close_calls += 1

    class Context:
        def __init__(self, page):
            self.page = page
            self.new_page_calls = 0

        async def apply_cookies(self, _cookies):
            return None

        async def new_page(self):
            self.new_page_calls += 1
            return self.page

    class Pool:
        def __init__(self, context):
            self.lease = SimpleNamespace(context=context)
            self.release_calls = 0

        async def acquire(
            self, _account_id, _proxy_url, *, credential_fingerprint=""
        ):
            assert len(credential_fingerprint) == 64
            return self.lease

        async def release(self, lease):
            assert lease is self.lease
            self.release_calls += 1

    class Prober:
        def __init__(self, _rule):
            return None

        async def ask(self, page, _req, *, recorder=None):
            assert page is endpoint_page
            assert recorder is not None
            return AskResult(result_mode="guided_snapshot", guided_status="succeeded")

    endpoint_page = Page()
    context = Context(endpoint_page)
    pool = Pool(context)
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(id=1, platform_code="x", cookies=CookieBundle()),
        rule={"platform_code": "x", "home_url": "https://x.example"},
        brand_names=["企来客科技有限公司"],
        guided_follow_up=GuidedFollowUp(enabled=True, prompt="guide"),
    )
    monkeypatch.setattr(metric_api, "RuleProber", Prober)
    monkeypatch.setattr(metric_api, "FailureRecorder", lambda _page: object())

    result = await metric_api.metric_ask(req, request)

    assert result.result_mode == "guided_snapshot"
    assert context.new_page_calls == 1
    assert endpoint_page.close_calls == 1
    assert pool.release_calls == 1


async def test_metric_cookie_restore_log_excludes_credentials_and_context_identity(
    monkeypatch,
):
    from app.api import metric as metric_api

    credential = "COOKIE_PAYLOAD_MUST_NOT_BE_LOGGED"
    acquired = {"fingerprint": ""}
    warnings = []

    class CookiePayloadError(RuntimeError):
        pass

    class Page:
        async def close(self):
            return None

    class Context:
        async def apply_cookies(self, _cookies):
            raise CookiePayloadError(
                f"rejected cookie={credential} context={acquired['fingerprint']}"
            )

        async def new_page(self):
            return Page()

    class Pool:
        lease = SimpleNamespace(context=Context())

        async def acquire(
            self, _account_id, _proxy_url, *, credential_fingerprint=""
        ):
            acquired["fingerprint"] = credential_fingerprint
            return self.lease

        async def release(self, _lease):
            return None

    class Prober:
        def __init__(self, _rule):
            return None

        async def ask(self, _page, _req, *, recorder=None):
            assert recorder is not None
            return AskResult(response_text="ok")

    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(
            id=1,
            platform_code="x",
            cookies=CookieBundle(
                cookies=[Cookie(name="session", value=credential)]
            ),
        ),
        rule={"platform_code": "x", "home_url": "https://x.example"},
    )
    request = SimpleNamespace(
        app=SimpleNamespace(state=SimpleNamespace(pool=Pool()))
    )
    monkeypatch.setattr(metric_api, "RuleProber", Prober)
    monkeypatch.setattr(metric_api, "FailureRecorder", lambda _page: object())
    monkeypatch.setattr(
        metric_api._log,
        "warning",
        lambda message, *, extra=None: warnings.append((message, extra)),
    )

    result = await metric_api.metric_ask(req, request)

    assert result.response_text == "ok"
    assert len(acquired["fingerprint"]) == 64
    assert warnings == [
        (
            "apply_cookies 失败",
            {"fields": {"error_type": "CookiePayloadError"}},
        )
    ]
    log_evidence = repr(warnings)
    assert credential not in log_evidence
    assert acquired["fingerprint"] not in log_evidence


async def _run_metric_watchdog_case(
    monkeypatch, *, guided_second_round: bool, dispatch_started: bool
):
    from app.api import metric as metric_api

    phase_reached = asyncio.Event()

    class Page:
        def __init__(self):
            self.close_calls = 0

        async def close(self):
            self.close_calls += 1

    class Context:
        def __init__(self, page):
            self.page = page
            self.new_page_calls = 0

        async def apply_cookies(self, _cookies):
            return None

        async def new_page(self):
            self.new_page_calls += 1
            return self.page

    class Pool:
        def __init__(self, context):
            self.lease = SimpleNamespace(context=context)
            self.release_calls = 0

        async def acquire(
            self, _account_id, _proxy_url, *, credential_fingerprint=""
        ):
            assert len(credential_fingerprint) == 64
            return self.lease

        async def release(self, lease):
            assert lease is self.lease
            self.release_calls += 1

    class Recorder:
        def __init__(self, _page):
            return None

        async def build_bundle_b64(self, **_kwargs):
            return "debug-bundle"

    class TimeoutProber(RuleProber):
        async def ask(self, _page, _req, *, recorder=None):
            assert recorder is not None
            self._watchdog_started = common.time.monotonic()
            self._dispatch_started = dispatch_started
            if guided_second_round:
                self._watchdog_first_round = AskRoundResult(
                    question="first", response_text="第一轮回答"
                )
                self._watchdog_phase = "round2"
                self._watchdog_captcha_passed_count = 1
            else:
                self._watchdog_first_round = None
                self._watchdog_phase = "round1"
            phase_reached.set()
            await asyncio.Event().wait()

    endpoint_page = Page()
    context = Context(endpoint_page)
    pool = Pool(context)
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(id=1, platform_code="x", cookies=CookieBundle()),
        rule={"platform_code": "x", "home_url": "https://x.example"},
        brand_names=["企来客科技有限公司"],
        timeout_ms=1,
        guided_follow_up=GuidedFollowUp(enabled=True, prompt="guide"),
    )
    original_wait_for = asyncio.wait_for
    wait_calls = 0

    async def cancel_outer_watchdog(awaitable, timeout):
        nonlocal wait_calls
        wait_calls += 1
        if wait_calls == 1:
            task = asyncio.create_task(awaitable)
            await phase_reached.wait()
            task.cancel()
            try:
                await task
            except asyncio.CancelledError:
                pass
            raise asyncio.TimeoutError
        return await original_wait_for(awaitable, timeout)

    monkeypatch.setattr(metric_api, "RuleProber", TimeoutProber)
    monkeypatch.setattr(metric_api, "FailureRecorder", Recorder)
    monkeypatch.setattr(metric_api.asyncio, "wait_for", cancel_outer_watchdog)

    result = await metric_api.metric_ask(req, request)
    return result, endpoint_page, context, pool


async def test_metric_watchdog_cancel_in_guided_round_preserves_first_round(monkeypatch):
    result, page, context, pool = await _run_metric_watchdog_case(
        monkeypatch, guided_second_round=True, dispatch_started=True
    )

    assert result.error_code == ErrorCode.UNKNOWN
    assert result.guided_status == "failed"
    assert result.guided_error_code == ErrorCode.UNKNOWN
    assert result.result_mode == "guided_snapshot"
    assert result.first_round is not None
    assert result.first_round.response_text == "第一轮回答"
    assert result.debug_bundle_zip_b64 == "debug-bundle"
    assert result.captcha_passed_count == 1
    assert (result.failure_stage, result.failure_reason, result.dispatch_state) == (
        "after_send", "watchdog_timeout", "started"
    )
    assert context.new_page_calls == page.close_calls == pool.release_calls == 1


async def test_metric_watchdog_cancel_in_first_round_stays_overall_timeout(monkeypatch):
    result, page, context, pool = await _run_metric_watchdog_case(
        monkeypatch, guided_second_round=False, dispatch_started=False
    )

    assert result.error_code == ErrorCode.PLATFORM_DOWN
    assert result.guided_status == "not_needed"
    assert result.first_round is None
    assert result.result_mode == "natural"
    assert result.debug_bundle_zip_b64 == "debug-bundle"
    assert (result.failure_stage, result.failure_reason, result.dispatch_state) == (
        "browser_execution", "watchdog_timeout", "not_started"
    )
    assert context.new_page_calls == page.close_calls == pool.release_calls == 1


async def test_metric_watchdog_after_first_dispatch_is_unknown(monkeypatch):
    result, page, context, pool = await _run_metric_watchdog_case(
        monkeypatch, guided_second_round=False, dispatch_started=True
    )

    assert result.error_code == ErrorCode.UNKNOWN
    assert result.guided_status == "not_needed"
    assert result.first_round is None
    assert result.result_mode == "natural"
    assert result.debug_bundle_zip_b64 == "debug-bundle"
    assert (result.failure_stage, result.failure_reason, result.dispatch_state) == (
        "after_send", "watchdog_timeout", "started"
    )
    assert context.new_page_calls == page.close_calls == pool.release_calls == 1


@pytest.mark.parametrize(
    ("failure", "expected_code", "expected_detail"),
    [
        (
            "pool",
            ErrorCode.PLATFORM_DOWN,
            "浏览器或平台当前不可用",
        ),
        (
            "browser",
            ErrorCode.UNKNOWN,
            "测评失败，原因未分类",
        ),
    ],
)
async def test_metric_api_exception_canary_never_crosses_boundary(
    monkeypatch, failure, expected_code, expected_detail
):
    from app.api import metric as metric_api
    from app.pool import PoolUnavailableError

    canary = "PRIVATE MULTI WORD RESPONSE BODY CANARY"

    class Context:
        async def apply_cookies(self, _cookies):
            return None

        async def new_page(self):
            raise RuntimeError(canary)

    class Pool:
        lease = SimpleNamespace(context=Context())

        async def acquire(self, *_args, **_kwargs):
            if failure == "pool":
                raise PoolUnavailableError(canary)
            return self.lease

        async def release(self, _lease):
            return None

    warnings = []
    monkeypatch.setattr(
        metric_api._log,
        "warning",
        lambda message, *, extra=None: warnings.append((message, extra)),
    )
    req = AskRequest(
        platform_code="x",
        question="question",
        account=Account(id=1, platform_code="x", cookies=CookieBundle()),
        rule={"platform_code": "x", "home_url": "https://x.example"},
    )
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=Pool())))

    result = await metric_api.metric_ask(req, request)

    assert result.error_code == expected_code
    assert result.error_detail == expected_detail
    if failure == "pool":
        assert (result.failure_stage, result.failure_reason, result.dispatch_state) == (
            "browser_start", "pool_unavailable", "not_started"
        )
    else:
        assert (result.failure_stage, result.failure_reason, result.dispatch_state) == (
            "browser_execution", "unclassified", "unknown"
        )
    assert canary not in repr(result)
    assert canary not in repr(warnings)


# ── 网络层信源抽取 parse_citations_from_api ──────────────────────────────────

def test_parse_citations_from_api_sse_docs():
    """SSE:只取 type==searchGuid 的对象的 docs 数组,按 URL 去重 —— 对齐元宝真站结构。"""
    from app.prober.rule import CitationAPIConfig

    body = "\n".join(
        [
            'data: {"type":"text"}', "",
            'data: {"type":"searchGuid","docs":[{"index":1,"url":"https://a.com/1","title":"标题A"},'
            '{"index":2,"url":"https://b.com/2","title":"标题B"}]}', "",
            'data: {"type":"replace","docs":[{"url":"https://c.com/3","title":"不应取"}]}', "",  # 非 searchGuid 跳过
            'data: {"type":"searchGuid","docs":[{"url":"https://a.com/1","title":"dup"}]}', "",  # URL 去重
        ]
    )
    cfg = CitationAPIConfig(
        url_pattern="/api/chat/", format="sse", type_path="type", type_value="searchGuid",
        docs_path="docs", url_field="url", title_field="title",
    )
    out = common.parse_citations_from_api(body, cfg)
    assert [c["link"] for c in out] == ["https://a.com/1", "https://b.com/2"]
    assert out[0]["title"] == "标题A"


def test_parse_citations_from_api_disabled():
    from app.prober.rule import CitationAPIConfig

    assert not CitationAPIConfig().enabled()
    assert CitationAPIConfig(url_pattern="x", docs_path="docs", url_field="url").enabled()
    assert common.parse_citations_from_api("", CitationAPIConfig(docs_path="docs", url_field="url")) == []


# ── 网络层账号名抽取 parse_name_from_api_bodies ──────────────────────────────

def test_parse_name_from_api_bodies():
    """从被动捕获的 profile API 响应按 name_path 取昵称(对齐 doubao/deepseek/nano_ai 真站结构)。"""
    bodies = [
        {"url": "https://x/api/track", "body": '{"data":null}'},
        {"url": "https://x/alice/profile/self", "body": '{"data":{"profile_brief":{"nickname":"vulgar-sir","user_name":"309"}}}'},
    ]
    assert common.parse_name_from_api_bodies(bodies, "data.profile_brief.nickname") == "vulgar-sir"
    assert common.parse_name_from_api_bodies(bodies, "data.username") == ""  # 路径不存在
    assert common.parse_name_from_api_bodies([], "data.x") == ""             # 无 body
    assert common.parse_name_from_api_bodies(bodies, "") == ""               # 无 path


def test_account_name_api_enabled():
    from app.prober.rule import AccountNameAPIConfig

    assert not AccountNameAPIConfig().enabled()
    assert AccountNameAPIConfig(url_pattern="/api/user/info", name_path="data.username").enabled()
