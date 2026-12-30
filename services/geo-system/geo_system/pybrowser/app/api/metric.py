"""测评询问端点 /v1/metric/ask。

纯执行器:pool.acquire(account.id, proxy_url) → ctx.apply_cookies → page=ctx.new_page()
→ RuleProber(rule).ask(page, req) → release。
失败一律归一为 8 个 ErrorCode 之一回 AskResult(HTTP 200,error_code 非空);
池不可用(PoolUnavailableError)→ platform_down。无 DB、无计费,业务不变量全在 Go。
"""

from __future__ import annotations

import asyncio
import hashlib
import hmac
import json
import secrets
import uuid

from datetime import datetime, timezone

from fastapi import APIRouter, Depends, Request
from pydantic import BaseModel

from ..auth import require_token
from ..errors import ErrorCode, PyBrowserError, code_of
from ..logging import get_logger
from ..login_service import _collect_bundle
from ..pool import PoolUnavailableError
from ..pool import fingerprint as fp
from ..prober import RuleProber, parse_rule
from ..prober.failure_debug import FailureRecorder
from ..schemas import AskRequest, AskResult, CookieBundle

router = APIRouter()
_log = get_logger("api.metric")

# Process-local keying prevents a leaked context-key digest from becoming a
# reusable offline oracle for low-entropy cookie/storage values.  A restart
# intentionally invalidates all such reuse identities together with the pool.
_CREDENTIAL_FINGERPRINT_KEY = secrets.token_bytes(32)


class MetricQueryActivity:
    """Process-local count of requests that may still hold an account page.

    The record is removed only after the ask handler releases its pool lease.
    A missing record is meaningful only while this same PyBrowser process is
    reachable; callers must fail closed when the endpoint is unavailable.
    """

    def __init__(self) -> None:
        self.instance_id = uuid.uuid4().hex
        self._counts: dict[int, int] = {}
        self._uncertain: set[int] = set()
        # Keep tombstones for this process lifetime. A delayed HTTP Ask may
        # arrive after its Go caller timed out; expiring one could resend it.
        self._quiesced: set[tuple[int, str]] = set()

    def begin(self, query_id: int, dispatch_owner: str = "") -> bool:
        # This check and the increment have no await, so they are atomic with
        # quiesce() on the single asyncio event loop.
        if query_id > 0 and (query_id, dispatch_owner) in self._quiesced:
            return False
        if query_id > 0:
            self._counts[query_id] = self._counts.get(query_id, 0) + 1
        return True

    def quiesce(self, query_id: int, dispatch_owner: str) -> bool:
        self._quiesced.add((query_id, dispatch_owner))
        return self.active(query_id)

    def end(self, query_id: int) -> None:
        if query_id <= 0:
            return
        count = self._counts.get(query_id, 0)
        if count <= 1:
            self._counts.pop(query_id, None)
        else:
            self._counts[query_id] = count - 1

    def mark_uncertain(self, query_id: int) -> None:
        if query_id > 0:
            self._uncertain.add(query_id)

    def active(self, query_id: int) -> bool:
        return query_id > 0 and (
            self._counts.get(query_id, 0) > 0 or query_id in self._uncertain
        )


def _public_error_detail(code: ErrorCode) -> str:
    """Return content-free, stable text for the HTTP boundary."""

    return {
        ErrorCode.LOGIN_REQUIRED: "登录态已失效，请重新登录",
        ErrorCode.CAPTCHA: "平台要求完成人机验证",
        ErrorCode.RATE_LIMIT: "平台当前限流，请稍后重试",
        ErrorCode.CONTENT_REJECTED: "请求内容未被平台接受",
        ErrorCode.ACCOUNT_BANNED: "账号当前不可用",
        ErrorCode.PLATFORM_DOWN: "浏览器或平台当前不可用",
        ErrorCode.UNSUPPORTED: "当前测评能力不受支持",
        ErrorCode.FORMAT_REPAIR_EXHAUSTED: "页面内容格式处理失败",
        ErrorCode.UNKNOWN: "测评失败，原因未分类",
    }.get(code, "测评失败")


def _cookies_to_cdp(account) -> list[dict]:
    """CookieBundle.cookies → Playwright/CDP add_cookies 入参(dict={name,value,domain,path,secure,httpOnly})。"""
    out: list[dict] = []
    for c in account.cookies.cookies:
        item: dict = {"name": c.name, "value": c.value, "secure": c.secure, "httpOnly": c.httpOnly}
        if c.domain:
            item["domain"] = c.domain
            item["path"] = c.path or "/"
        else:
            # 无 domain 时 Playwright 要求给 url(由 home_url 兜底,见 metric_ask)
            item["path"] = c.path or "/"
        out.append(item)
    return out


def _credential_fingerprint(account) -> str:
    """Return a process-local reuse identity for the current credential generation.

    When Go supplies a positive ``credential_version``, passive sliding cookie
    writebacks preserve that version so warm BrowserContexts stay reusable, while
    interactive re-logins increment ``credential_version`` and immediately miss
    any older context.  Legacy/test callers with ``credential_version == 0``
    fall back to hashing the full CookieBundle.
    """
    cred_ver = int(getattr(account, "credential_version", 0) or 0)
    if cred_ver > 0:
        payload: object = {
            "id": int(account.id),
            "credential_version": cred_ver,
        }
    else:
        payload = account.cookies.model_dump(mode="json")
    canonical = json.dumps(
        payload,
        ensure_ascii=False,
        sort_keys=True,
        separators=(",", ":"),
    ).encode("utf-8")
    return hmac.new(
        _CREDENTIAL_FINGERPRINT_KEY,
        canonical,
        hashlib.sha256,
    ).hexdigest()


def _material_cookie_state(bundle: CookieBundle) -> dict[tuple[str, str, str, str], tuple]:
    state: dict[tuple[str, str, str, str], tuple] = {}
    for c in bundle.cookies or []:
        name = (c.name or "").strip()
        if not name:
            continue
        dom = (c.domain or "").strip().lower().lstrip(".")
        path = (c.path or "/").strip() or "/"
        partition = json.dumps(c.partitionKey, sort_keys=True, separators=(",", ":"))
        state[(name, dom, path, partition)] = (
            c.value or "", c.expires, c.secure, c.httpOnly, c.sameSite,
        )
    return state


def _material_storage_state(bundle: CookieBundle) -> tuple:
    origins = tuple(sorted(
        (o.origin, tuple(sorted(o.localStorage.items())), tuple(sorted(o.sessionStorage.items())))
        for o in (bundle.origins or [])
    ))
    return (
        tuple(sorted((bundle.localStorage or {}).items())),
        tuple(sorted((bundle.sessionStorage or {}).items())),
        origins,
    )


async def _collect_refreshed_bundle_if_changed(
    page, account, home_url: str
) -> CookieBundle | None:
    """采集问询后浏览器内最新 Cookie/Storage；仅在发生实际续期/变更时返回。"""
    try:
        domain = (account.cookies.domain or home_url or "").strip()
        fresh = await asyncio.wait_for(_collect_bundle(page, domain), timeout=6.0)
        if not fresh.cookies and account.cookies.cookies:
            return None
        # A cross-origin frame may be temporarily inaccessible. Preserve its
        # previously captured storage instead of interpreting omission as deletion.
        captured = {item.origin for item in fresh.origins}
        fresh.origins.extend(item for item in account.cookies.origins if item.origin not in captured)
        old_cookies = _material_cookie_state(account.cookies)
        new_cookies = _material_cookie_state(fresh)
        if new_cookies == old_cookies and _material_storage_state(fresh) == _material_storage_state(account.cookies):
            return None
        fresh.schemaVersion = max(2, int(account.cookies.schemaVersion or 2))
        fresh.ruleVersion = account.cookies.ruleVersion or ""
        fresh.extra = dict(account.cookies.extra or {})
        fresh.expiresAt = account.cookies.expiresAt or ""
        if not fresh.primaryOrigin and account.cookies.primaryOrigin:
            fresh.primaryOrigin = account.cookies.primaryOrigin
        fresh.capturedAt = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
        return fresh
    except Exception:  # noqa: BLE001 续期采集属旁路优化,失败绝不影响主结果
        return None


@router.get("/v1/metric/queries/{query_id}/active", dependencies=[Depends(require_token)])
async def metric_query_active(query_id: int, request: Request) -> dict[str, int | bool | str]:
    activity = request.app.state.metric_query_activity
    return {"query_id": query_id, "active": activity.active(query_id), "instance_id": activity.instance_id}


@router.get("/v1/metric/instance", dependencies=[Depends(require_token)])
async def metric_instance(request: Request) -> dict[str, str]:
    return {"instance_id": request.app.state.metric_query_activity.instance_id}


class MetricQueryQuiesceRequest(BaseModel):
    dispatch_owner: str
    expected_instance_id: str


@router.post("/v1/metric/queries/{query_id}/quiesce", dependencies=[Depends(require_token)])
async def metric_query_quiesce(
    query_id: int, req: MetricQueryQuiesceRequest, request: Request
) -> dict[str, int | bool | str]:
    activity = request.app.state.metric_query_activity
    matched = (
        query_id > 0 and bool(req.dispatch_owner)
        and bool(req.expected_instance_id)
        and req.expected_instance_id == activity.instance_id
    )
    # A mismatched process must never create a tombstone that could be
    # mistaken for evidence about the original executor.
    active = activity.quiesce(query_id, req.dispatch_owner) if matched else True
    return {
        "query_id": query_id,
        "dispatch_owner": req.dispatch_owner,
        "instance_id": activity.instance_id,
        "matched": matched,
        "active": active,
    }


@router.post("/v1/metric/ask", response_model=AskResult, dependencies=[Depends(require_token)])
async def metric_ask(req: AskRequest, request: Request) -> AskResult:
    activity = getattr(request.app.state, "metric_query_activity", None)
    if activity is None:
        activity = MetricQueryActivity()
        request.app.state.metric_query_activity = activity
    if req.expected_executor_instance_id and req.expected_executor_instance_id != activity.instance_id:
        return AskResult(
            error_code=ErrorCode.PLATFORM_DOWN,
            error_detail=_public_error_detail(ErrorCode.PLATFORM_DOWN),
            failure_stage="browser_start",
            failure_reason="executor_instance_changed",
            dispatch_state="not_started",
        )
    if not activity.begin(req.query_id, req.dispatch_owner):
        return AskResult(
            error_code=ErrorCode.PLATFORM_DOWN,
            error_detail=_public_error_detail(ErrorCode.PLATFORM_DOWN),
            failure_stage="browser_start",
            failure_reason="executor_quiesced",
            dispatch_state="not_started",
        )
    try:
        return await _metric_ask_impl(req, request)
    finally:
        activity.end(req.query_id)


async def _metric_ask_impl(req: AskRequest, request: Request) -> AskResult:
    pool = request.app.state.pool
    rule = parse_rule(req.rule)
    prober: RuleProber | None = None

    fp_seed = fp.account_fingerprint_seed(req.account)
    acquire_kwargs: dict[str, object] = {
        "credential_fingerprint": _credential_fingerprint(req.account),
    }
    if fp_seed and fp_seed != req.account.id:
        acquire_kwargs["fingerprint_seed"] = fp_seed
    try:
        lease = await pool.acquire(
            req.account.id,
            req.proxy_url,
            **acquire_kwargs,
        )
    except PoolUnavailableError as exc:
        _log.warning(
            "pool unavailable",
            extra={"fields": {"exception_type": type(exc).__name__}},
        )
        return AskResult(
            error_code=ErrorCode.PLATFORM_DOWN,
            error_detail=_public_error_detail(ErrorCode.PLATFORM_DOWN),
            failure_stage="browser_start",
            failure_reason="pool_unavailable",
            dispatch_state="not_started",
        )

    try:
        # 仅在新建上下文首次使用时注入初始 Cookie:池内热复用的上下文可能已在前序问询中
        # 通过 Set-Cookie 旋转刷新了活跃 Token,再次倒灌 DB 旧快照会覆盖新 Token 触发重放掉线。
        if not bool(getattr(lease.context, "credentials_seeded", False)):
            cookies = _cookies_to_cdp(req.account)
            if rule.home_url:
                for ck in cookies:
                    if "domain" not in ck:
                        ck["url"] = rule.home_url
            try:
                await lease.context.apply_cookies(cookies)
                lease.context.credentials_seeded = True
            except Exception as exc:  # noqa: BLE001
                # Playwright validation errors can echo the rejected cookie object.
                # Preserve the existing best-effort fallback without logging payloads.
                _log.warning(
                    "apply_cookies 失败",
                    extra={"fields": {"error_type": type(exc).__name__}},
                )

        page = await lease.context.new_page()
        # 失败现场调试包:page 创建后立即 attach 监听(网络/console),失败时抓完整现场随 AskResult 回传。
        recorder = FailureRecorder(page)
        try:
            prober = RuleProber(rule)
            # 整体看门狗(对齐 publish.py 的 asyncio.wait_for):即便每个 page.evaluate 已有 30s 硬超时,
            # 仍兜住 goto/query_selector 等非 evaluate 的 await 永挂 —— 保证下面 finally 关 page、外层
            # finally release(lease) 必定执行,杜绝 LEASED context 永久泄漏(对齐 netease 挂死教训)。
            # timeout_ms/ask_timeout_sec 是「每轮」流式预算。开启条件引导时最多跑两轮,
            # 同一 page 的总看门狗必须按轮数放大,再留 150s 给导航/reload/自然结果收尾。
            per_round_timeout = req.timeout_ms / 1000.0 if req.timeout_ms > 0 else (rule.ask_timeout_sec or 240)
            max_rounds = (
                2
                if req.eval_kind == "unbranded"
                and req.guided_follow_up.enabled
                and req.guided_follow_up.prompt.strip()
                and req.brand_names
                else 1
            )
            ask_timeout = per_round_timeout * max_rounds + 150
            result = await asyncio.wait_for(prober.ask(page, req, recorder=recorder), timeout=ask_timeout)
            if result.error_code is not None:
                result.dispatch_state = "started" if prober.dispatch_started else "not_started"
                if not result.failure_stage:
                    result.failure_stage = "after_send" if prober.dispatch_started else "browser_execution"
                if not result.failure_reason:
                    result.failure_reason = "result_unknown" if prober.dispatch_started else "unclassified"
            else:
                result.refreshed_bundle = await _collect_refreshed_bundle_if_changed(
                    page, req.account, rule.home_url
                )
            return result
        except (asyncio.TimeoutError, TimeoutError):
            dispatch_started = bool(getattr(prober, "dispatch_started", False))
            timeout_code = (
                ErrorCode.UNKNOWN if dispatch_started else ErrorCode.PLATFORM_DOWN
            )
            timeout_detail = (
                "ask 整体超时,派发结果不明确"
                if dispatch_started
                else "ask 整体超时,浏览器引擎可能卡死"
            )
            _log.warning(
                "metric ask 整体超时(看门狗触发)",
                extra={
                    "fields": {
                        "platform": req.platform_code,
                        "timeout_s": ask_timeout,
                        "dispatch_started": dispatch_started,
                    }
                },
            )
            # 卡死也留现场(page 尚未 close);采集自身再套时间盒,防在已卡死的页面上二次挂死。
            zip_b64 = ""
            try:
                zip_b64 = await asyncio.wait_for(
                    recorder.build_bundle_b64(
                        platform_code=req.platform_code,
                        question=req.question,
                        error_code=timeout_code.value,
                        detail=timeout_detail,
                    ),
                    timeout=20,
                )
            except Exception:  # noqa: BLE001 留证失败不影响归一
                zip_b64 = ""
            guided_timeout = prober.watchdog_timeout_result(
                timeout_detail,
                debug_bundle_zip_b64=zip_b64,
            )
            if guided_timeout is not None:
                guided_timeout.failure_stage = "after_send" if dispatch_started else "browser_execution"
                guided_timeout.failure_reason = "watchdog_timeout"
                guided_timeout.dispatch_state = "started" if dispatch_started else "not_started"
                return guided_timeout
            return AskResult(
                error_code=timeout_code,
                error_detail=timeout_detail,
                debug_bundle_zip_b64=zip_b64,
                failure_stage="after_send" if dispatch_started else "browser_execution",
                failure_reason="watchdog_timeout",
                dispatch_state="started" if dispatch_started else "not_started",
            )
        finally:
            try:
                await page.close()
            except asyncio.CancelledError:
                request.app.state.metric_query_activity.mark_uncertain(req.query_id)
                raise
            except Exception:  # noqa: BLE001
                request.app.state.metric_query_activity.mark_uncertain(req.query_id)
    except PyBrowserError as exc:
        _log.info(
            "metric ask 业务失败",
            extra={"fields": {"code": exc.code.value, "platform": req.platform_code}},
        )
        # 失败时 rule_prober 已把现场调试包(base64 zip)挂在异常上,随 AskResult 回传给 Go 落盘。
        return AskResult(
            error_code=exc.code,
            error_detail=_public_error_detail(exc.code),
            debug_bundle_zip_b64=getattr(exc, "debug_bundle_zip_b64", ""),
            failure_stage=getattr(exc, "failure_stage", "") or (
                "after_send" if prober is not None and prober.dispatch_started else "browser_execution"
            ),
            failure_reason=getattr(exc, "failure_reason", "") or (
                "result_unknown" if prober is not None and prober.dispatch_started else "unclassified"
            ),
            dispatch_state=(
                "unknown" if prober is None else
                "started" if prober.dispatch_started else "not_started"
            ),
        )
    except Exception as exc:  # noqa: BLE001
        _log.warning(
            "metric ask 未知失败",
            extra={
                "fields": {
                    "platform": req.platform_code,
                    "exception_type": type(exc).__name__,
                }
            },
        )
        error_code = code_of(exc)
        return AskResult(
            error_code=error_code,
            error_detail=_public_error_detail(error_code),
            failure_stage="browser_execution",
            failure_reason="unclassified",
            dispatch_state="unknown",
        )
    finally:
        try:
            await pool.release(lease)
        except BaseException:
            # A failed or cancelled release cannot prove that the page stopped.
            # Keep the account blocked until this PyBrowser process is restarted.
            request.app.state.metric_query_activity.mark_uncertain(req.query_id)
            raise
