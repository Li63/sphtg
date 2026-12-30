"""Headed, single-query adapter for the shared metric rule engine."""

from __future__ import annotations

import asyncio
import base64
import tempfile
import time
from pathlib import Path
from urllib.parse import urlsplit

from .errors import PyBrowserError
from .login_service import _cookie_for_playwright
from .pool.fingerprint import account_fingerprint_seed
from .prober import common, parse_rule
from .prober.login_detector import detect_logged_in_by_rule, has_explicit_logged_out_evidence
from .prober.rule_prober import RuleProber
from .schemas import Account, AskRequest

_HUMAN_SECONDS = 120
_POLL_SECONDS = 0.5


class MetricError(Exception):
    def __init__(self, code: str, message: str):
        super().__init__(message)
        self.code = code


class DesktopProber(RuleProber):
    def __init__(self, rule, progress):
        super().__init__(rule)
        self.progress = progress
        self.paused = 0.0

    def _budget_time(self):
        return time.monotonic() - self.paused

    async def _challenge(self, page, *, verify_login=False):
        if await super()._captcha_visible(page):
            return "captcha_timeout"
        if (
            await common.is_on_login_page(page)
            or await has_explicit_logged_out_evidence(page, self.rule)
        ):
            return "login_required"
        for selector in self.rule.qrcode_selectors:
            if await common.has_visible_selector(page, selector):
                return "login_required"
        if not verify_login:
            return ""
        if self.rule.logged_in_check_js or not self.rule.login_check.is_empty():
            if not await detect_logged_in_by_rule(page, self.rule):
                return "login_required"
        elif self.rule.logged_in_selectors:
            for selector in self.rule.logged_in_selectors:
                if await common.has_visible_selector(page, selector):
                    return ""
            return "login_required"
        return ""

    async def _captcha_visible(self, page):
        return bool(await self._challenge(page))

    async def _wait_for_human(self, page, *, verify_login=False):
        reason = await self._challenge(page, verify_login=verify_login)
        if not reason:
            return
        if self.progress:
            self.progress("waiting_human")
        started = time.monotonic()

        async def wait_clear():
            nonlocal reason
            await page.bring_to_front()
            while True:
                await asyncio.sleep(_POLL_SECONDS)
                current = await self._challenge(page, verify_login=verify_login)
                if not current:
                    return
                reason = current

        try:
            await asyncio.wait_for(wait_clear(), max(0, _HUMAN_SECONDS - self.paused))
        except asyncio.TimeoutError as exc:
            message = "请重新登录平台账号" if reason == "login_required" else "等待人工完成验证码超时"
            raise MetricError(reason, message) from exc
        finally:
            self.paused += time.monotonic() - started
        if self.progress:
            self.progress("asking")

    async def _try_pass_captcha(self, page, req, stage):
        await self._wait_for_human(page)
        return True

    async def _raise_if_explicitly_logged_out(self, page, req, prefix, *, cause=None):
        await self._wait_for_human(page, verify_login=True)

    async def _raise_captcha(self, page, req, stage, msg, cause=None):
        await self._wait_for_human(page)
        raise MetricError("unknown", "人工处理后无法安全继续提问")

    async def _capture_final_artifacts(self, page, req, prefix):
        await self._wait_for_human(page)
        return await super()._capture_final_artifacts(page, req, prefix)


def _request(params):
    try:
        platform = params["platformCode"]
        account = Account(id=params["accountId"], platform_code=platform, cookies=params["bundle"])
        req = AskRequest(
            query_id=params["queryId"], platform_code=platform, question=params["question"],
            account=account, rule=params["rule"], brand_names=params.get("brandNames") or [],
            eval_kind=params.get("evalKind") or "unbranded",
        )
        rule = parse_rule(req.rule)
        home = urlsplit(rule.home_url)
        if (
            not req.question.strip() or not platform or req.query_id <= 0 or account.id <= 0
            or home.scheme != "https" or not home.hostname or home.username is not None
            or (rule.platform_code and rule.platform_code != platform) or not rule.input_selectors
        ):
            raise ValueError
        return req, rule
    except (KeyError, TypeError, ValueError) as exc:
        raise MetricError("invalid_params", "桌面监测参数无效") from exc


async def metric_ask(pool, params, progress=None):
    req, rule = _request(params)
    prober = DesktopProber(rule, progress)
    bundle = req.account.cookies
    home = urlsplit(rule.home_url)
    origin = f"{home.scheme}://{home.netloc}"
    try:
        cookies = [_cookie_for_playwright(cookie, origin, {origin}) for cookie in bundle.cookies]
    except (ValueError, KeyError) as exc:
        raise MetricError("invalid_params", "平台登录凭据格式无效") from exc
    lease = await pool.acquire(
        req.account.id, "", ephemeral=True, no_viewport=True,
        fingerprint_seed=account_fingerprint_seed(req.account),
    )
    try:
        page = await lease.context.new_page()
        await lease.context.apply_cookies(cookies)
        result = await asyncio.wait_for(prober.ask(page, req), timeout=750)
        if result.error_code:
            raise MetricError(result.error_code.value, "平台提问失败")
        if not result.response_text.strip():
            raise MetricError("empty_answer", "平台未返回回答")
        if result.screenshot_b64:
            png = base64.b64decode(result.screenshot_b64, validate=True)
        else:
            await prober._wait_for_human(page)
            png = await asyncio.wait_for(common.capture(page, rule.screenshot_config), timeout=30)
        if not png or not png.startswith(b"\x89PNG\r\n\x1a\n"):
            raise MetricError("screenshot_failed", "无法获取回答截图")
    except PyBrowserError as exc:
        raise MetricError(exc.code.value, "平台提问失败") from exc
    except asyncio.TimeoutError as exc:
        raise MetricError("ask_timeout", "平台提问超时") from exc
    finally:
        await asyncio.wait_for(pool.discard(lease), timeout=10)

    directory = params.get("screenshotDir") or None
    path = None
    try:
        with tempfile.NamedTemporaryFile(dir=directory, prefix="metric-", suffix=".png", delete=False) as file:
            path = Path(file.name)
            file.write(png)
    except OSError as exc:
        if path is not None:
            path.unlink(missing_ok=True)
        raise MetricError("screenshot_failed", "无法保存回答截图") from exc
    return {
        "screenshotPath": str(path), "responseText": result.response_text,
        "shareUrl": result.share_url, "durationMs": result.duration_ms,
        "citations": result.citations, "resultMode": result.result_mode,
    }
