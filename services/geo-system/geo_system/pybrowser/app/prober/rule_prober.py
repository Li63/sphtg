"""RuleProber:规则驱动的通用询问引擎 —— 逐字节移植 Go metric/prober/rule_prober.go 的 Ask 路径。

没有平台分支:所有 selector / 完成检测 / 截图策略 / prepare_steps 都从 Rule 取。
新增平台 = admin 端 metric_rules 加一条记录(行为与 Go 一致),Python 不改代码。

Ask 流程:
  Navigate(HomeURL) → 注 storage/reload → captcha 检 → 首轮问答 →
  自然命中则截图/分享;未命中且开启引导则在同一 page 精确替换输入、追问第二轮 →
  按 DOM/API/引用基线分轮抽取 → AskResult(保留 first_round/guided_round 审计链路)。
失败归一为 8 个 ErrorCode 之一(LoginRequired/Captcha/PlatformDown/Unknown ...)。
"""

from __future__ import annotations

import asyncio
import base64
import os
import time

from ..errors import (
    CaptchaError,
    ErrorCode,
    LoginRequiredError,
    PlatformDownError,
    PyBrowserError,
    RateLimitError,
    UnknownError,
)
from ..logging import get_logger
from ..schemas import AskRequest, AskResult, AskRoundResult, Citation
from . import common
from .login_detector import has_explicit_logged_out_evidence
from .rule import DoneDetection, Rule

_log = get_logger("prober.rule_prober")

# AI chat homes are SPAs. Several production sites keep long-lived resources
# open or abort the initial document while redirecting to the authenticated
# shell, so Playwright's full ``load`` event is not a reliable readiness gate.
# Navigation is only a bounded bootstrap; the interactable-composer gate in
# ``_run_round`` remains the authoritative proof that asking can proceed.
_NAVIGATION_PHASE_TIMEOUT_SECONDS = 30.0
_COMPOSER_WAIT_SECONDS = 30.0

_RETRYABLE_CODES_AFTER_DISPATCH = frozenset(
    {
        ErrorCode.LOGIN_REQUIRED,
        ErrorCode.CAPTCHA,
        ErrorCode.RATE_LIMIT,
        ErrorCode.PLATFORM_DOWN,
    }
)

_SAFE_SNAPSHOT_REASONS = frozenset({"input_not_found"})
_SAFE_SNAPSHOT_ERROR_TYPES = frozenset(
    {
        "AssertionError",
        "CancelledError",
        "Error",
        "RuntimeError",
        "TimeoutError",
        "TypeError",
        "ValueError",
    }
)
_SAFE_SNAPSHOT_SEND_OUTCOMES = frozenset({"confirmed", "unconfirmed"})


def _safe_snapshot_label(value: object) -> str:
    """Keep production snapshot labels to short identifier-like values."""
    if not isinstance(value, str) or not 1 <= len(value) <= 64:
        return "unknown"
    if not all(char.isascii() and (char.isalnum() or char in "_-") for char in value):
        return "unknown"
    return value


def _safe_snapshot_diagnostics(
    diagnostics: dict[str, object] | None,
) -> dict[str, object]:
    """Normalize the production log payload at the trust boundary.

    Callers cannot add arbitrary keys or raw strings. Debug snapshots retain
    their existing richer diagnostics because they are explicitly requested.
    """
    if not diagnostics:
        return {}

    safe: dict[str, object] = {}
    reason = diagnostics.get("reason")
    if isinstance(reason, str) and reason in _SAFE_SNAPSHOT_REASONS:
        safe["reason"] = reason

    error_type = diagnostics.get("error_type")
    if isinstance(error_type, str) and error_type:
        safe["error_type"] = (
            error_type if error_type in _SAFE_SNAPSHOT_ERROR_TYPES else "OtherError"
        )

    send_outcome = diagnostics.get("send_outcome")
    if (
        isinstance(send_outcome, str)
        and send_outcome in _SAFE_SNAPSHOT_SEND_OUTCOMES
    ):
        safe["send_outcome"] = send_outcome

    max_candidate_len = diagnostics.get("max_candidate_len")
    if isinstance(max_candidate_len, int) and not isinstance(max_candidate_len, bool):
        safe["max_candidate_len"] = max(0, min(max_candidate_len, 10_000_000))

    generation_seen = diagnostics.get("generation_seen")
    if isinstance(generation_seen, bool):
        safe["generation_seen"] = generation_seen

    return safe


def _input_clears_for_done(done: DoneDetection) -> bool:
    """发送成功后输入框是否被清空 —— 逐字节移植 inputClearsForDone。
    显式 input_clears_on_send 优先;否则按 mode 推导(content_stable→不清空,其余→清空)。"""
    if done.input_clears_on_send is not None:
        return done.input_clears_on_send
    return done.mode != "content_stable"


def _unconfirmed_send_has_response_evidence(
    text: str, *, stable: bool, min_length: int, api_answer: str = ""
) -> bool:
    """发送未由输入框清空确认时，只接受完整的本轮新回答作为发送凭证。"""
    if api_answer.strip():
        return True
    required = max(1, int(min_length or 0))
    return stable and len(text.strip()) >= required


def _is_unsent_fail_closed(send_note: str) -> bool:
    """发送前保护失败在所有平台都必须立即终止，不能进入回答抽取。"""
    return send_note.startswith(
        ("FAILED_INPUT_MISMATCH", "FAILED_PRE_SUBMIT_GUARD")
    )


def _sanitize_send_outcome(send_note: str) -> str:
    """只保留发送状态枚举，禁止把选择器、URL 或平台原文写入诊断。"""
    if send_note.startswith("ok"):
        return "confirmed"
    return "unconfirmed"


def _capture_activity_summary(bodies: list[dict], start_index: int) -> str:
    """只汇总本轮请求数量/完成态/HTTP 状态，不记录 URL、正文或凭证。"""
    rows = bodies[max(0, int(start_index or 0)) :]
    status_set: set[int] = set()
    for row in rows:
        if not isinstance(row, dict):
            continue
        try:
            status = int(row.get("status") or 0)
        except (TypeError, ValueError):
            continue
        if status > 0:
            status_set.add(status)
    statuses = sorted(status_set)
    completed = sum(
        1 for row in rows if isinstance(row, dict) and row.get("complete") is True
    )
    return f"requests={len(rows)} completed={completed} statuses={statuses[:8]}"


def _capture_activity_evidence(
    name: str, *, enabled: bool, bodies: list[dict], start_index: int
) -> str:
    """Distinguish an absent listener from a configured listener with zero matches."""
    if not enabled:
        return f"{name}[disabled]"
    return f"{name}[{_capture_activity_summary(bodies, start_index)}]"


def _required_response_is_complete(
    done: DoneDetection,
    *,
    stable: bool,
    generation_settled: bool,
    candidate_proven: bool,
    response_text: str,
    api_answer: str,
) -> bool:
    if not done.require_stable_response:
        return True
    if api_answer.strip():
        return True
    required = max(1, int(done.min_length or 0))
    return (
        stable
        and generation_settled
        and candidate_proven
        and len(response_text.strip()) >= required
    )


async def _try_send_with_one_composer_recovery(
    page,
    *,
    input_sel: str,
    input_selectors: list[str],
    send_selectors: list[str],
    question: str,
    input_clears: bool,
    send_strategy: str,
    before_actual_send=None,
    on_dispatch_started=None,
) -> str:
    """仅在确认尚未提交的 composer 失配后，重找并重填一次。

    ``try_send_with_fallback`` 只有在所有真实 click/Enter 之前的严格读回失败时
    才返回 ``FAILED_INPUT_MISMATCH``。因此只允许该结果进入恢复；任何已尝试发送、
    未确认发送或其他失败都原样返回，绝不重试提交动作。
    """

    async def try_send(selector: str) -> str:
        kwargs = {"before_actual_send": before_actual_send}
        if on_dispatch_started is not None:
            kwargs["on_dispatch_started"] = on_dispatch_started
        return await common.try_send_with_fallback(
            page,
            selector,
            send_selectors,
            question,
            input_clears,
            send_strategy,
            **kwargs,
        )

    if await common._input_matches_question(page, input_sel, question):
        send_note = await try_send(input_sel)
    else:
        send_note = (
            "FAILED_INPUT_MISMATCH: 发送前输入读回与本轮 question 不一致,"
            "未尝试发送"
        )
    if not send_note.startswith("FAILED_INPUT_MISMATCH"):
        return send_note

    try:
        recovered_sel = await common.wait_first_selector(
            page, input_selectors, 2.0
        )
        remounted_sel = await common.human_replace(page, recovered_sel, question)
        if remounted_sel:
            recovered_sel = remounted_sel
        if not await common._input_matches_question(
            page, recovered_sel, question
        ):
            return send_note + " | composer_recovery=readback_failed"
        # 给 SPA 一次最小调度窗口；同一唯一 marker 的二次读回同时验证节点身份
        # 与内容没有在刚刚的受控 input 事件后再次被异步重挂载/回滚。
        await asyncio.sleep(0.05)
        if not await common._input_matches_question(
            page, recovered_sel, question
        ):
            return send_note + " | composer_recovery=unstable"
    except Exception as exc:  # noqa: BLE001 恢复失败仍保持零提交、fail-closed
        return send_note + f" | composer_recovery=failed:{type(exc).__name__}"

    # 第二次失配只返回失败，不再进入第三次重填；底层 single-submit latch 仍保证
    # 本次调用的任何真实发送一经尝试便不会回落到另一发送机制。
    return await try_send(recovered_sel)


class RuleProber:
    """一条规则一个实例。async def ask(page, req) -> AskResult。"""

    def __init__(self, rule: Rule) -> None:
        self.rule = rule
        self._watchdog_phase = ""
        self._watchdog_first_round: AskRoundResult | None = None
        self._watchdog_started = 0.0
        self._watchdog_captcha_passed_count = 0
        self._dispatch_started = False
        self._debug_captcha_seen = False
        self._captcha_failure_reason = "captcha_unsupported"
        self._input_captcha_passed_count = 0
        self._captcha_attempts = 0

    @property
    def dispatch_started(self) -> bool:
        """是否已跨过任一轮真实派发边界；只用于防重发错误归类。"""
        return self._dispatch_started

    async def _mark_dispatch_started(self) -> None:
        self._dispatch_started = True

    def _normalize_post_dispatch_error(self, exc: PyBrowserError) -> PyBrowserError:
        """派发后任何可重试语义都必须收口为 UNKNOWN，禁止上层重放问题。"""
        if (
            not self._dispatch_started
            or exc.code not in _RETRYABLE_CODES_AFTER_DISPATCH
        ):
            return exc
        normalized = UnknownError(
            "派发后执行失败,结果不明确: "
            f"original_code={exc.code.value} error_type={type(exc).__name__}"
        )
        if isinstance(exc, CaptchaError):
            normalized.failure_reason = getattr(exc, "failure_reason", "captcha_unsupported")
            normalized.failure_stage = "after_send"
        return normalized

    def watchdog_timeout_result(
        self, detail: str, *, debug_bundle_zip_b64: str = ""
    ) -> AskResult | None:
        """外层 watchdog 取消 Ask 后恢复二轮失败 DTO;首轮/收尾超时返回 None 保持原语义。"""
        if self._watchdog_phase != "round2" or self._watchdog_first_round is None:
            return None
        duration_ms = 0
        if self._watchdog_started > 0:
            duration_ms = int((time.monotonic() - self._watchdog_started) * 1000)
        timeout_code = (
            ErrorCode.UNKNOWN if self._dispatch_started else ErrorCode.PLATFORM_DOWN
        )
        return AskResult(
            response_text="",
            duration_ms=duration_ms,
            captcha_passed_count=self._watchdog_captcha_passed_count,
            result_mode="guided_snapshot",
            first_round=self._watchdog_first_round,
            guided_status="failed",
            guided_error_code=timeout_code,
            guided_error_detail=detail,
            # 顶层错误码必须非空:Go 客户端据此进入终态失败路径,同时仍会返回部分 DTO 落首轮审计。
            error_code=timeout_code,
            error_detail=detail,
            debug_bundle_zip_b64=debug_bundle_zip_b64,
        )

    def code(self) -> str:
        return self.rule.platform_code

    def name(self) -> str:
        return self.rule.platform_name

    # ── Debug 中间快照(五节点)──────────────────────────────────────────────
    async def _snap(
        self,
        page,
        req: AskRequest,
        stage: str,
        note: str,
        *,
        diagnostics: dict[str, object] | None = None,
    ) -> None:
        """阶段观测:debug=false 仅记白名单结构字段;debug=true 另写快照与 note。
        Go 侧还回调 OnSnapshot 写 DB;Python 是纯执行器(无 DB),仅落文件 + 日志。"""
        if not req.debug:
            fields: dict[str, object] = {
                "platform": _safe_snapshot_label(self.rule.platform_code),
                "stage": _safe_snapshot_label(stage),
            }
            safe_diagnostics = _safe_snapshot_diagnostics(diagnostics)
            if safe_diagnostics:
                fields["diagnostics"] = safe_diagnostics
            _log.info("metric ask snapshot", extra={"fields": fields})
            return
        rel = ""
        # Debug screenshots must not persist a session-specific challenge image.
        captcha_on_page = False
        try:
            captcha_on_page = await self._captcha_visible(page)
        except Exception:  # noqa: BLE001 page may still be navigating
            pass
        if req.screenshot_dir and req.query_id > 0 and not captcha_on_page:
            try:
                shot = await common.screenshot_full_page(page)
                if shot:
                    os.makedirs(req.screenshot_dir, exist_ok=True)
                    fn = f"{req.query_id}-{stage}.png"
                    with open(os.path.join(req.screenshot_dir, fn), "wb") as f:
                        f.write(shot)
                    rel = fn
            except Exception as exc:  # noqa: BLE001
                _log.debug(
                    "snap 写文件失败",
                    extra={
                        "fields": {"stage": stage, "error_type": type(exc).__name__}
                    },
                )
        fields = {"stage": stage, "note": note, "shot": rel}
        if diagnostics:
            fields["diagnostics"] = diagnostics
        _log.info("metric ask snapshot", extra={"fields": fields})

    async def _try_pass_captcha(self, page, req: AskRequest, stage: str) -> bool:
        """识别并处理已知图片形态；失败时留下稳定分类，绝不重发问题。"""
        if self._captcha_attempts >= 3:
            self._captcha_failure_reason = "captcha_not_cleared"
            return False
        self._captcha_attempts += 1
        try:
            from ..captcha_client import make_solve_captcha, make_vision_solve
            from ..config import get_config
            from . import metric_captcha

            token = get_config().token
            vision = make_vision_solve(solve_url=req.captcha_vision_url, token=token)
            vendor = make_solve_captcha(solve_url=req.captcha_solve_url, token=token)
            trace: dict = {"stage": stage}
            attempt = await metric_captcha.try_pass(
                page, self.rule.captcha_config, vision, vendor
            )
            trace.update(attempt.trace)
            self._vision_trace = trace  # 供 _attach_debug_bundle 写进失败包(没过时诊断拖拽有没有生效)
            self._captcha_failure_reason = attempt.reason or "captcha_unsupported"
            _log.info("metric captcha attempt", extra={"fields": {
                "platform": _safe_snapshot_label(self.rule.platform_code),
                "stage": _safe_snapshot_label(stage),
                "kind": _safe_snapshot_label(str(attempt.trace.get("kind", "unknown"))),
                "result": "passed" if attempt.passed else self._captcha_failure_reason,
            }})
            if attempt.passed:
                await self._snap(page, req, stage, "captcha auto-passed")
            return attempt.passed
        except Exception:  # noqa: BLE001 自动过码失败转结构化终态
            self._captcha_failure_reason = "captcha_action_failed"
            _log.info("metric captcha attempt", extra={"fields": {
                "platform": _safe_snapshot_label(self.rule.platform_code),
                "stage": _safe_snapshot_label(stage),
                "kind": "unknown", "result": self._captcha_failure_reason,
            }})
            return False

    async def _captcha_visible(self, page) -> bool:
        from . import metric_captcha

        return await metric_captcha.visible(page, self.rule.captcha_config)

    def _budget_time(self) -> float:
        return time.monotonic()

    async def _wait_with_captcha(self, page, req: AskRequest, stage: str, factory, budget: float):
        """等待回答时并行看可见验证码，过码后只恢复等待，不重新发送。"""
        deadline = self._budget_time() + max(0.1, budget)
        passed_count = 0
        while True:
            remaining = max(0.1, deadline - self._budget_time())
            work = asyncio.create_task(factory(remaining))

            async def watch():
                while True:
                    try:
                        if await self._captcha_visible(page):
                            return True
                    except Exception:  # noqa: BLE001 页面可能在检测时重载
                        pass
                    try:
                        await asyncio.wait_for(asyncio.Event().wait(), timeout=0.5)
                    except asyncio.TimeoutError:
                        pass

            monitor = asyncio.create_task(watch())
            try:
                done, _ = await asyncio.wait({work, monitor}, return_when=asyncio.FIRST_COMPLETED)
                if work in done:
                    return await work, passed_count
                work.cancel()
                try:
                    await work
                except asyncio.CancelledError:
                    pass
                if passed_count >= 2 or not await self._try_pass_captcha(page, req, stage):
                    await self._raise_captcha(page, req, stage, "captcha during response wait")
                passed_count += 1
                if self._budget_time() >= deadline:
                    await self._raise_captcha(page, req, stage, "captcha consumed response budget")
            finally:
                monitor.cancel()
                if not work.done():
                    work.cancel()
                try:
                    await monitor
                except asyncio.CancelledError:
                    pass

    async def _raise_captcha(
        self, page, req: AskRequest, stage: str, msg: str, cause: "BaseException | None" = None
    ) -> None:
        """撞验证码统一出口:留 debug 快照 + 抛 CaptchaError。

        失败现场调试包(截图/HTML/cookies/storage/网络/console + 验证码元素图)由 ask() 的统一出口在 page
        关闭前采集并挂到异常;Go 侧从 AskResult.debug_bundle_zip_b64 解码落本机 storage 供离线排障。留证纯旁路。
        """
        snap_stage = f"{stage}_error" if stage.startswith("round") else "error"
        self._debug_captcha_seen = True
        await self._snap(page, req, snap_stage, f"{stage}: {msg}")
        err = CaptchaError(msg)
        err.failure_reason = self._captcha_failure_reason
        err.failure_stage = (
            "after_send" if self.dispatch_started else
            "captcha_entry" if stage == "home" else
            "input_wait" if "input" in stage else "captcha_before_send"
        )
        if cause is not None:
            raise err from cause
        raise err

    async def ask(self, page, req: AskRequest, *, recorder=None) -> AskResult:
        """失败统一出口:任何 PyBrowserError 都在 page 关闭前抓完整现场调试包挂到异常。

        recorder(FailureRecorder)由调用方在 page 创建后注入(它 attach 了网络/console 监听);
        无 recorder 时(如 devtest 裸调)行为不变、不采集。
        """
        try:
            result = await self._ask_impl(page, req)
            # 二轮失败必须同时遵守顶层 Ask 错误契约。_ask_impl 返回部分 DTO
            # 以保留首轮审计；这里在页面关闭前补采失败包，Go 客户端随后按
            # error_code 返回“部分结果 + error”，而不是把失败误判成成功响应。
            if result.error_code is not None:
                await self._attach_result_debug_bundle(page, req, result, recorder)
            return result
        except PyBrowserError as exc:
            normalized = self._normalize_post_dispatch_error(exc)
            await self._attach_debug_bundle(page, req, normalized, recorder)
            if normalized is exc:
                raise
            raise normalized from exc

    async def _attach_result_debug_bundle(
        self, page, req: AskRequest, result: AskResult, recorder
    ) -> None:
        """为携带部分轮次的 in-band 失败结果补齐现场包；留证失败不改变业务结果。"""
        if recorder is None or result.debug_bundle_zip_b64 or result.error_code is None:
            return
        try:
            code = getattr(result.error_code, "value", "") or str(result.error_code)
            cfg = (
                self.rule.captcha_config
                if code == ErrorCode.CAPTCHA.value or self._debug_captcha_seen
                else None
            )
            result.debug_bundle_zip_b64 = await asyncio.wait_for(
                recorder.build_bundle_b64(
                    platform_code=self.rule.platform_code,
                    question=req.question,
                    error_code=code,
                    detail=result.error_detail or result.guided_error_detail,
                    captcha_config=cfg,
                    vision_trace=getattr(self, "_vision_trace", None),
                ),
                timeout=25,
            )
        except Exception:  # noqa: BLE001 留证失败绝不覆盖原始错误/首轮审计
            pass

    async def _attach_debug_bundle(self, page, req: AskRequest, exc, recorder) -> None:
        """把失败现场打包(base64)挂到异常;captcha 额外附验证码元素图。留证纯旁路,任何异常一律吞掉。"""
        if recorder is None or getattr(exc, "debug_bundle_zip_b64", ""):
            return
        try:
            cfg = (
                self.rule.captcha_config
                if isinstance(exc, CaptchaError) or self._debug_captcha_seen
                else None
            )
            code = getattr(getattr(exc, "code", None), "value", "") or "unknown"
            zb = await asyncio.wait_for(
                recorder.build_bundle_b64(
                    platform_code=self.rule.platform_code,
                    question=req.question,
                    error_code=code,
                    detail=f"error_code={code} error_type={type(exc).__name__}",
                    captcha_config=cfg,
                    vision_trace=getattr(self, "_vision_trace", None),
                ),
                timeout=25,
            )
            if zb:
                exc.debug_bundle_zip_b64 = zb
        except Exception:  # noqa: BLE001 留证失败绝不影响抛错
            pass

    async def _ask_impl(self, page, req: AskRequest) -> AskResult:
        """单页面多轮 Ask。首轮自然命中时与原流程兼容;未命中才在同一会话追问。"""
        rule = self.rule
        if not req.question:
            raise UnknownError("ask: question empty")
        if not rule.home_url:
            raise UnknownError(f"ask: rule {rule.platform_code!r} 未配置 home_url")

        round_timeout = req.timeout_ms / 1000.0 if req.timeout_ms > 0 else float(rule.ask_timeout_sec)
        if round_timeout <= 0:
            round_timeout = 240.0
        total_started = time.monotonic()
        self._watchdog_started = total_started
        self._watchdog_first_round = None
        self._watchdog_phase = "round1"
        self._watchdog_captcha_passed_count = 0
        self._dispatch_started = False
        self._debug_captcha_seen = False
        self._captcha_failure_reason = "captcha_unsupported"
        self._input_captcha_passed_count = 0
        self._captcha_attempts = 0
        captcha_passed_count = 0

        await common.inject_stealth(page)
        await common.enable_focus_emulation(page)

        # Restore Web Storage before the first document executes its SPA auth
        # guard.  The injected script is target-origin scoped, so an SSO/login
        # redirect cannot receive the home application's credentials.
        try:
            await common.install_origin_storage_bootstrap(
                page, req.account.cookies, rule.home_url
            )
        except Exception as exc:  # noqa: BLE001 composer gate remains authoritative
            await self._snap(
                page,
                req,
                "storage_bootstrap_incomplete",
                f"storage_bootstrap_incomplete error_type={type(exc).__name__}",
            )

        api_cfg = rule.answer_api
        cite_cfg = rule.citation_api
        api_bodies = common.attach_api_capture(page, api_cfg.url_pattern) if api_cfg.enabled() else []
        cite_bodies = common.attach_api_capture(page, cite_cfg.url_pattern) if cite_cfg.enabled() else []

        navigation_timeout = min(round_timeout, _NAVIGATION_PHASE_TIMEOUT_SECONDS)
        try:
            await page.goto(
                rule.home_url,
                wait_until="domcontentloaded",
                timeout=navigation_timeout * 1000,
            )
        except Exception as exc:  # noqa: BLE001
            # A navigation timeout/abort does not prove the SPA shell is
            # unusable. Continue to the visible, editable composer gate; that
            # gate fails closed before typing or sending when the page really
            # is unreachable. This mirrors ``probe_login_state`` and avoids
            # spending an entire 240-second round on the unreliable load event.
            await self._snap(
                page,
                req,
                "navigation_incomplete",
                f"navigation_incomplete error_type={type(exc).__name__}",
            )

        await self._snap(page, req, "navigated", "")

        if await self._captcha_visible(page):
            if await self._try_pass_captcha(page, req, "home"):
                captcha_passed_count += 1
            else:
                await self._raise_captcha(page, req, "home", "captcha detected on home")

        first, passed = await self._run_round(
            page,
            req,
            req.question,
            round_no=1,
            timeout=round_timeout,
            api_cfg=api_cfg,
            cite_cfg=cite_cfg,
            api_bodies=api_bodies,
            cite_bodies=cite_bodies,
            run_prepare=True,
        )
        captcha_passed_count += passed
        self._watchdog_first_round = first
        self._watchdog_captcha_passed_count = captcha_passed_count
        self._watchdog_phase = "after_round1"

        guided = req.guided_follow_up
        guide_enabled = bool(
            guided.enabled
            and req.eval_kind == "unbranded"
            and guided.prompt.strip()
            and req.brand_names
        )
        if first.mentioned_brand or not guide_enabled:
            screenshot_path, screenshot_b64, share_url = await self._capture_final_artifacts(
                page, req, "round1"
            )
            return self._build_result(
                first,
                total_started=total_started,
                captcha_passed_count=captcha_passed_count,
                screenshot_path=screenshot_path,
                screenshot_b64=screenshot_b64,
                share_url=share_url,
            )

        if not first.response_text.strip():
            raise UnknownError("首轮回答为空,未执行二次引导")

        try:
            self._watchdog_phase = "round2"
            second, passed = await self._run_round(
                page,
                req,
                guided.prompt.strip(),
                round_no=2,
                timeout=round_timeout,
                api_cfg=api_cfg,
                cite_cfg=cite_cfg,
                api_bodies=api_bodies,
                cite_bodies=cite_bodies,
                run_prepare=False,
            )
            captcha_passed_count += passed
            self._watchdog_captcha_passed_count = captcha_passed_count
            self._watchdog_phase = "after_round2"
            if not second.response_text.strip():
                raise UnknownError("二次引导回答为空")
        except PyBrowserError as exc:
            exc = self._normalize_post_dispatch_error(exc)
            safe_detail = (
                f"round_failed error_code={exc.code.value} "
                f"error_type={type(exc).__name__}"
            )
            await self._snap(
                page,
                req,
                "round2_error",
                safe_detail,
            )
            return AskResult(
                response_text="",
                duration_ms=int((time.monotonic() - total_started) * 1000),
                captcha_passed_count=captcha_passed_count,
                result_mode="guided_snapshot",
                first_round=first,
                guided_status="failed",
                guided_error_code=exc.code,
                guided_error_detail=safe_detail,
                error_code=exc.code,
                error_detail=safe_detail,
                failure_stage="after_send" if self.dispatch_started else "browser_execution",
                failure_reason=getattr(exc, "failure_reason", "result_unknown"),
            )
        except Exception as exc:  # noqa: BLE001 二轮未知故障也必须保留首轮审计链路
            err = UnknownError(f"round_failed error_type={type(exc).__name__}")
            await self._snap(
                page,
                req,
                "round2_error",
                f"round_failed error_type={type(exc).__name__}",
            )
            return AskResult(
                response_text="",
                duration_ms=int((time.monotonic() - total_started) * 1000),
                captcha_passed_count=captcha_passed_count,
                result_mode="guided_snapshot",
                first_round=first,
                guided_status="failed",
                guided_error_code=err.code,
                guided_error_detail=err.message,
                error_code=err.code,
                error_detail=err.message,
            )

        # 引导结果是系统重构快照,不创建平台分享也不回传公共截图。
        return self._build_result(
            second,
            total_started=total_started,
            captcha_passed_count=captcha_passed_count,
            result_mode="guided_snapshot",
            first_round=first,
            guided_round=second,
            guided_status="succeeded",
        )

    async def _raise_input_unavailable(
        self,
        page,
        req: AskRequest,
        prefix: str,
        exc: BaseException,
    ) -> None:
        """Classify a missing composer and always terminate before input/send."""
        if await self._captcha_visible(page):
            await self._raise_captcha(
                page,
                req,
                f"{prefix}_input_wait",
                "captcha during input wait",
                cause=exc,
            )
        await self._raise_if_explicitly_logged_out(
            page, req, prefix, cause=exc
        )
        await self._snap(
            page,
            req,
            f"{prefix}_error",
            f"input_not_found error_type={type(exc).__name__}",
            diagnostics={
                "reason": "input_not_found",
                "error_type": type(exc).__name__,
            },
        )
        error = PlatformDownError(f"input_not_found error_type={type(exc).__name__}")
        error.failure_stage = "input_wait"
        error.failure_reason = "input_not_found"
        raise error from exc

    async def _raise_if_explicitly_logged_out(
        self,
        page,
        req: AskRequest,
        prefix: str,
        *,
        cause: BaseException | None = None,
    ) -> None:
        """Fail before input when the current page proves credentials expired."""
        on_login_page = await common.is_on_login_page(page)
        explicit_logged_out = (
            False
            if on_login_page
            else await has_explicit_logged_out_evidence(page, self.rule)
        )
        if not (on_login_page or explicit_logged_out):
            return
        await self._snap(page, req, f"{prefix}_error", "login required")
        error = LoginRequiredError("login required")
        if cause is not None:
            raise error from cause
        raise error

    async def _wait_round_input(
        self,
        page,
        req: AskRequest,
        prefix: str,
        *,
        run_prepare: bool,
    ) -> str:
        """Wait for the composer, with one pre-submit prepare recovery.

        Some authenticated chat homes only mount the composer after their
        "new chat" action.  Preparation still normally runs after the first
        composer readiness gate (so toggles are not raced during hydration),
        but when that gate times out we may execute the idempotent prepare DSL
        once and retry.  No question has been typed and no send path is
        reachable until this method returns an interactable selector.
        """
        async def wait_input() -> str:
            selector, passed = await self._wait_with_captcha(
                page, req, f"{prefix}_input",
                lambda remaining: common.wait_first_selector(
                    page, self.rule.input_selectors, remaining
                ),
                _COMPOSER_WAIT_SECONDS,
            )
            self._input_captcha_passed_count += passed
            return selector

        prepare_applied = False
        first_error: BaseException | None = None
        try:
            input_sel = await wait_input()
        except (TimeoutError, asyncio.TimeoutError) as exc:
            first_error = exc
            if run_prepare and self.rule.prepare_steps:
                for step in self.rule.prepare_steps:
                    await common.run_prepare_step(page, step)
                prepare_applied = True
                try:
                    input_sel = await wait_input()
                except (TimeoutError, asyncio.TimeoutError) as retry_exc:
                    await self._raise_input_unavailable(
                        page, req, prefix, retry_exc
                    )
            else:
                await self._raise_input_unavailable(page, req, prefix, exc)

        await self._snap(page, req, f"{prefix}_input_ready", "input_ready")

        if run_prepare and not prepare_applied:
            for step in self.rule.prepare_steps:
                await common.run_prepare_step(page, step)
            try:
                input_sel = await wait_input()
            except (TimeoutError, asyncio.TimeoutError) as exc:
                await self._raise_input_unavailable(page, req, prefix, exc)

        # The fallback assignment above is proven by either the first wait or
        # the single recovery wait.  Keep the assertion local and fail closed
        # if a future refactor violates that invariant.
        if not input_sel:
            await self._raise_input_unavailable(
                page,
                req,
                prefix,
                first_error or TimeoutError("composer unavailable"),
            )
        return input_sel

    async def _run_round(
        self,
        page,
        req: AskRequest,
        question: str,
        *,
        round_no: int,
        timeout: float,
        api_cfg,
        cite_cfg,
        api_bodies: list[dict],
        cite_bodies: list[dict],
        run_prepare: bool,
    ) -> tuple[AskRoundResult, int]:
        """在当前 page/会话执行一轮;不导航、不新建会话、不截图/分享。"""
        rule = self.rule
        done = rule.done_detection
        prefix = f"round{round_no}"
        started = time.monotonic()
        budget_start = self._budget_time()

        def remaining_budget() -> float:
            return timeout - (self._budget_time() - budget_start)

        captcha_passed_count = 0

        input_passed_before = self._input_captcha_passed_count
        input_sel = await self._wait_round_input(
            page,
            req,
            prefix,
            run_prepare=run_prepare,
        )
        captcha_passed_count += self._input_captcha_passed_count - input_passed_before
        # A guest shell can expose a real editable composer. Composer readiness
        # alone must never authorize typing: re-check direct login evidence after
        # prepare/recovery and immediately before any question reaches the DOM.
        await self._raise_if_explicitly_logged_out(page, req, prefix)

        response_selectors = rule.response_selectors
        stable_selectors = done.stable_selectors or response_selectors
        response_baseline = await common.capture_selector_baseline(page, response_selectors)
        stable_baseline = await common.capture_selector_baseline(page, stable_selectors)
        citation_baseline = await common.capture_selector_baseline(page, rule.citation_selectors)
        if done.require_stable_response:
            invalid_baselines = [
                name
                for name, selectors, baseline in (
                    ("response", response_selectors, response_baseline),
                    ("stable", stable_selectors, stable_baseline),
                    ("citation", rule.citation_selectors, citation_baseline),
                )
                if selectors and len(baseline) != len(selectors)
            ]
            if invalid_baselines:
                await self._snap(
                    page,
                    req,
                    f"{prefix}_error",
                    "round baseline capture failed: " + ",".join(invalid_baselines),
                )
                raise UnknownError(
                    "发送前轮次基线采集失败:" + ",".join(invalid_baselines)
                )
        api_start = len(api_bodies)
        cite_start = len(cite_bodies)
        activity_token = await common.start_round_activity_tracker(
            page,
            {
                "stable": stable_selectors,
                "response": response_selectors,
                "citation": rule.citation_selectors,
            },
        )
        if done.require_stable_response and not activity_token:
            await self._snap(
                page, req, f"{prefix}_error", "round activity tracker setup failed"
            )
            raise UnknownError("发送前轮次活动跟踪器初始化失败")

        async def arm_round_activity() -> bool:
            nonlocal response_baseline, stable_baseline, citation_baseline
            if not activity_token:
                return True
            armed_baselines = await common.arm_round_activity_tracker(
                page, activity_token
            )
            if armed_baselines is None:
                return False
            refreshed = (
                ("response", response_selectors),
                ("stable", stable_selectors),
                ("citation", rule.citation_selectors),
            )
            if any(
                selectors
                and len(armed_baselines.get(name, [])) != len(selectors)
                for name, selectors in refreshed
            ):
                return False
            response_baseline = armed_baselines.get("response", [])
            stable_baseline = armed_baselines.get("stable", [])
            citation_baseline = armed_baselines.get("citation", [])
            return True

        async def authorize_and_arm_round_activity() -> bool:
            nonlocal captcha_passed_count
            # human_replace (including the one recovery attempt) may cause a
            # guest shell to reveal its login modal only after input.  Recheck
            # at the single-submit boundary so LoginRequired propagates before
            # the dispatch latch is consumed and before any click/Enter.
            await self._raise_if_explicitly_logged_out(page, req, prefix)
            if await self._captcha_visible(page):
                if not await self._try_pass_captcha(page, req, f"{prefix}_pre_dispatch"):
                    await self._raise_captcha(page, req, f"{prefix}_pre_dispatch", "captcha before dispatch")
                captcha_passed_count += 1
            return await arm_round_activity()

        try:
            remounted_sel = await common.human_replace(page, input_sel, question)
            if remounted_sel:
                input_sel = remounted_sel
        except Exception as exc:  # noqa: BLE001 SPA 可能在首次输入期间重挂载 composer
            _log.debug(
                "composer changed during initial input",
                extra={
                    "fields": {
                        "round": round_no,
                        "reason": common.composer_input_failure_reason(exc),
                    }
                },
            )
        await asyncio.sleep(0.4)

        input_clears = _input_clears_for_done(done)
        send_note = await _try_send_with_one_composer_recovery(
            page,
            input_sel=input_sel,
            input_selectors=rule.input_selectors,
            send_selectors=rule.send_selectors,
            question=question,
            input_clears=input_clears,
            send_strategy=done.send_strategy,
            before_actual_send=authorize_and_arm_round_activity,
            on_dispatch_started=self._mark_dispatch_started,
        )
        send_outcome = _sanitize_send_outcome(send_note)
        await self._snap(
            page,
            req,
            f"{prefix}_sent",
            f"send_outcome={send_outcome}",
            diagnostics={"send_outcome": send_outcome},
        )
        send_unconfirmed = not send_note.startswith("ok")
        if _is_unsent_fail_closed(send_note):
            # Composer actionability is revalidated at the single-submit
            # boundary.  If a visible captcha caused that guard to fail, keep
            # the existing pre-dispatch CAPTCHA classification; a generic
            # overlay remains the existing UNKNOWN terminal failure.
            if await self._captcha_visible(page):
                await self._raise_captcha(
                    page,
                    req,
                    f"{prefix}_pre_dispatch",
                    "captcha before dispatch",
                )
            raise UnknownError(f"发送失败: send_outcome={send_outcome}")
        if send_note.startswith("FAILED") and input_clears:
            raise UnknownError(f"发送失败: send_outcome={send_outcome}")

        api_answer = ""
        response_stable = False
        max_candidate_len = 0
        generation_seen = False
        stable_candidate_ids: set[str] = set()
        if api_cfg.enabled():
            body, passed = await self._wait_with_captcha(
                page, req, f"{prefix}_streaming",
                lambda remaining: common.wait_for_api_body(api_bodies, remaining, api_start),
                remaining_budget(),
            )
            captcha_passed_count += passed
            api_answer = common.parse_answer_from_api(body, api_cfg)
            await self._snap(
                page,
                req,
                f"{prefix}_streaming",
                f"api_answer_len={len(api_answer)} new_bodies={max(0, len(api_bodies)-api_start)}",
            )
            if api_cfg.render_via_reload:
                cur = await common.current_url(page)
                try:
                    await page.goto(
                        cur,
                        wait_until="load",
                        timeout=max(10.0, remaining_budget()) * 1000,
                    )
                except Exception:  # noqa: BLE001
                    pass
                await asyncio.sleep(2.0)
                reload_opts = common.WaitStableOpts(
                    selectors=stable_selectors,
                    timeout=min(60.0, remaining_budget()),
                    generating_js=done.generating_js,
                )
                await common.wait_content_stable(page, reload_opts)
                generation_seen = reload_opts.generation_seen
                await self._snap(page, req, f"{prefix}_reloaded", "dom rendered via reload")
        else:
            opts = common.WaitStableOpts(
                selectors=stable_selectors,
                timeout=remaining_budget(),
                baseline=stable_baseline,
                require_new_content=True,
                activity_token=activity_token,
                activity_group="stable",
            )
            if done.stable_for_ms > 0:
                opts.stable_for = done.stable_for_ms / 1000.0
            if done.interval_ms > 0:
                opts.interval = done.interval_ms / 1000.0
            if done.min_length > 0:
                opts.min_length = done.min_length
            if done.mode == "extra_js":
                opts.extra_stable_js = done.extra_js
                opts.min_length = 999_999_999
            elif done.mode != "content_stable":
                opts.extra_stable_js = done.extra_js
            opts.generating_js = done.generating_js
            opts.require_generation_stopped = done.require_stable_response
            if done.hard_stable_for_ms > 0:
                opts.hard_stable_for = done.hard_stable_for_ms / 1000.0
            async def await_stable(remaining):
                opts.timeout = remaining
                return await common.wait_content_stable(page, opts)

            stable_result, passed = await self._wait_with_captcha(
                page, req, f"{prefix}_streaming",
                await_stable,
                remaining_budget(),
            )
            response_stable, max_candidate_len = stable_result
            captcha_passed_count += passed
            generation_seen = opts.generation_seen
            stable_candidate_ids = set(opts.proven_candidate_ids)
            note = f"stable={response_stable} length={max_candidate_len}"
            if not response_stable:
                note += " timed_out"
            await self._snap(page, req, f"{prefix}_streaming", note)

        if await self._captcha_visible(page):
            if await self._try_pass_captcha(page, req, f"{prefix}_streaming"):
                captcha_passed_count += 1
            else:
                await self._raise_captcha(
                    page, req, f"{prefix}_streaming", "captcha during streaming"
                )

        generation_settled = True
        try:
            async def await_settle(remaining):
                return await asyncio.wait_for(
                    common.settle_generation(
                        page, done.generating_js, done.interval_ms,
                        strict=done.require_stable_response,
                    ),
                    timeout=remaining,
                )

            settled_result, passed = await self._wait_with_captcha(
                page, req, f"{prefix}_settle", await_settle, 90.0,
            )
            captcha_passed_count += passed
            # 兼容测试/旧扩展 monkeypatch 的 None；真实实现明确返回 bool。
            generation_settled = settled_result is not False
        except asyncio.TimeoutError:
            generation_settled = False

        # Observer 的活动集合跨越整段流式生成:即使同一容器最终恢复成首轮相同文本/URL,
        # 本轮归属仍保留。此刻生成已 settle,原子停表后供正文/引用抽取共同复用。
        round_activity = await common.stop_round_activity_tracker(page, activity_token)
        response_activity = round_activity.get("response", set())
        citation_activity = round_activity.get("citation", set())

        try:
            text = await asyncio.wait_for(
                common.extract_clean_text_since(
                    page,
                    response_selectors,
                    response_baseline,
                    response_activity,
                    stable_candidate_ids if done.require_stable_response else None,
                ),
                timeout=90.0,
            )
        except Exception:  # noqa: BLE001
            text = ""
        if not text.strip():
            try:
                text = await asyncio.wait_for(
                    common.read_last_text_since(
                        page,
                        response_selectors,
                        response_baseline,
                        response_activity,
                        stable_candidate_ids if done.require_stable_response else None,
                    ),
                    timeout=90.0,
                )
            except Exception:  # noqa: BLE001
                text = ""
        text = common.post_process_text(text)
        if api_answer.strip():
            text = api_answer.strip()

        if common.is_rate_limit_text(text):
            await self._snap(
                page,
                req,
                f"{prefix}_error",
                f"rate_limited response_len={len(text)}",
            )
            raise RateLimitError(f"平台限流 response_len={len(text)}")
        network_evidence = " ".join(
            (
                _capture_activity_evidence(
                    "answer_api",
                    enabled=api_cfg.enabled(),
                    bodies=api_bodies,
                    start_index=api_start,
                ),
                _capture_activity_evidence(
                    "citation_api",
                    enabled=cite_cfg.enabled(),
                    bodies=cite_bodies,
                    start_index=cite_start,
                ),
            )
        )
        if not _required_response_is_complete(
            done,
            stable=response_stable,
            generation_settled=generation_settled,
            candidate_proven=bool(stable_candidate_ids),
            response_text=text,
            api_answer=api_answer,
        ):
            completion_diagnostics = {
                "send_outcome": send_outcome,
                "max_candidate_len": max_candidate_len,
                "generation_seen": generation_seen,
            }
            completion_evidence = (
                f"send_outcome={completion_diagnostics['send_outcome']} "
                f"max_candidate_len={completion_diagnostics['max_candidate_len']} "
                f"generation_seen={completion_diagnostics['generation_seen']}"
            )
            await self._snap(
                page,
                req,
                f"{prefix}_error",
                "DOM response did not reach stable completion: "
                f"stable={response_stable} generation_settled={generation_settled} "
                f"response_len={len(text)} {completion_evidence} {network_evidence}",
                diagnostics=completion_diagnostics,
            )
            raise UnknownError(
                "回答未在轮次预算内稳定完成: "
                f"stable={response_stable} generation_settled={generation_settled} "
                f"response_len={len(text)} {completion_evidence} {network_evidence}"
            )
        if send_unconfirmed and not _unconfirmed_send_has_response_evidence(
            text,
            stable=response_stable,
            min_length=done.min_length,
            api_answer=api_answer,
        ):
            unconfirmed_diagnostics = {
                "send_outcome": send_outcome,
                "max_candidate_len": max_candidate_len,
                "generation_seen": generation_seen,
            }
            unconfirmed_evidence = (
                f"send_outcome={unconfirmed_diagnostics['send_outcome']} "
                f"max_candidate_len={unconfirmed_diagnostics['max_candidate_len']} "
                f"generation_seen={unconfirmed_diagnostics['generation_seen']}"
            )
            await self._snap(
                page,
                req,
                f"{prefix}_error",
                "send unconfirmed + no completed response evidence: "
                f"stable={response_stable} response_len={len(text)} "
                f"{unconfirmed_evidence} {network_evidence}",
                diagnostics=unconfirmed_diagnostics,
            )
            raise UnknownError(
                "发送未确认且无完整新回复: "
                f"stable={response_stable} response_len={len(text)} "
                f"{unconfirmed_evidence} {network_evidence}"
            )

        citations: list[Citation] = []
        if rule.citation_selectors:
            raw = await common.extract_citations_since(
                page, rule.citation_selectors, citation_baseline, citation_activity
            )
            citations = [Citation(title=c.get("title", ""), url=c.get("link", "")) for c in raw]
        if cite_cfg.enabled() and not citations:
            body = await common.wait_for_api_body(cite_bodies, 15.0, cite_start)
            raw = common.parse_citations_from_api(body, cite_cfg)
            citations = [Citation(title=c.get("title", ""), url=c.get("link", "")) for c in raw]

        mentioned, mention_rank = False, 0
        if req.brand_names:
            mentioned, mention_rank = common.analyze_brand_mention(text, req.brand_names)
        result = AskRoundResult(
            question=question,
            response_text=text,
            duration_ms=int((time.monotonic() - started) * 1000),
            mentioned_brand=mentioned,
            mention_rank=mention_rank,
            citations=citations,
        )
        note = f"response_len={len(text)}" + (" EMPTY" if not text.strip() else "")
        await self._snap(page, req, f"{prefix}_done", note)
        return result, captcha_passed_count

    async def _capture_final_artifacts(
        self, page, req: AskRequest, prefix: str
    ) -> tuple[str, str, str]:
        """自然结果的公共截图/分享收尾;引导快照不调用。"""
        deadline = time.monotonic() + 90.0

        def budget() -> float:
            return max(1.0, deadline - time.monotonic())

        shot_bytes = None
        try:
            shot_bytes = await asyncio.wait_for(
                common.capture(page, self.rule.screenshot_config), timeout=budget()
            )
        except Exception:  # noqa: BLE001
            shot_bytes = None

        screenshot_path = ""
        screenshot_b64 = ""
        if shot_bytes:
            screenshot_b64 = base64.b64encode(shot_bytes).decode("ascii")
            if req.screenshot_dir.startswith("/") and req.query_id > 0:
                try:
                    os.makedirs(req.screenshot_dir, exist_ok=True)
                    path = os.path.join(req.screenshot_dir, f"{req.query_id}.png")
                    with open(path, "wb") as handle:
                        handle.write(shot_bytes)
                    screenshot_path = path
                except Exception:  # noqa: BLE001
                    screenshot_path = ""

        share_url = ""
        if self.rule.share_config.enabled:
            try:
                share_url = await asyncio.wait_for(
                    common.create_share_link(page, self.rule.share_config), timeout=budget()
                )
            except Exception:  # noqa: BLE001
                share_url = ""
            await self._snap(page, req, f"{prefix}_share", "share_url_captured")
        return screenshot_path, screenshot_b64, share_url

    @staticmethod
    def _build_result(
        final_round: AskRoundResult,
        *,
        total_started: float,
        captcha_passed_count: int,
        screenshot_path: str = "",
        screenshot_b64: str = "",
        share_url: str = "",
        result_mode: str = "natural",
        first_round: AskRoundResult | None = None,
        guided_round: AskRoundResult | None = None,
        guided_status: str = "not_needed",
    ) -> AskResult:
        first_round = first_round or final_round
        return AskResult(
            screenshot_path=screenshot_path,
            screenshot_b64=screenshot_b64,
            share_url=share_url,
            response_text=final_round.response_text,
            duration_ms=int((time.monotonic() - total_started) * 1000),
            captcha_passed_count=captcha_passed_count,
            mentioned_brand=final_round.mentioned_brand,
            mention_rank=final_round.mention_rank,
            citations=final_round.citations,
            result_mode=result_mode,
            first_round=first_round,
            guided_round=guided_round,
            guided_status=guided_status,
        )
