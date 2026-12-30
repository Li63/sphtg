"""Read-only reconciliation for publication outcomes that cannot be retried safely.

Adapters registered here may only enumerate a platform's content-management
listing/API.  They receive no article body and have no publisher object, submit
callback or editor helper.  Until a platform has captured evidence proving
stable identity, timestamps and exhaustive pagination, it remains unsupported.
"""

from __future__ import annotations

import asyncio
import hashlib
from collections.abc import Awaitable, Callable

from fastapi import APIRouter, Depends, Request

from ..auth import require_token
from ..errors import ErrorCode, PyBrowserError
from ..pool import PoolUnavailableError
from ..schemas import UnknownVerifyRequest, UnknownVerifyResult
from ..unknown_toutiao import verify_toutiao_unknown
from .publish import _allow_page_init_scripts, _cookies_to_playwright, _storage_init_script

router = APIRouter()

ReadOnlyVerifier = Callable[[object, UnknownVerifyRequest], Awaitable[UnknownVerifyResult]]

# Deliberately empty by default. Adding an entry is a security-sensitive,
# platform-specific change and must be backed by captured management-list
# fixtures proving account identity, publication epoch and complete pagination.
READ_ONLY_UNKNOWN_VERIFIERS: dict[str, ReadOnlyVerifier] = {
    "toutiao": verify_toutiao_unknown,
}


def hash_platform_subject(platform_code: str, raw_subject: str) -> str:
    """Match geo-server's scoped one-way subject binding without exporting the ID."""

    subject = (raw_subject or "").strip()
    if not subject:
        return ""
    scoped = f"{(platform_code or '').strip().lower()}\0{subject}".encode()
    return hashlib.sha256(scoped).hexdigest()


def _error(
    code: ErrorCode,
    detail: str,
    *,
    supported: bool,
    failure_substage: str = "",
) -> UnknownVerifyResult:
    return UnknownVerifyResult(
        supported=supported,
        error_code=code.value,
        error_detail=detail,
        failure_substage=failure_substage,
    )


def _public_error_detail(code: ErrorCode) -> str:
    """Return stable content-free text for verifier business failures."""

    return {
        ErrorCode.LOGIN_REQUIRED: "账号登录态不可用",
        ErrorCode.CAPTCHA: "平台要求完成人机验证",
        ErrorCode.RATE_LIMIT: "平台当前限流，请稍后核验",
        ErrorCode.CONTENT_REJECTED: "只读核验请求未被平台接受",
        ErrorCode.ACCOUNT_BANNED: "账号当前不可用",
        ErrorCode.PLATFORM_DOWN: "平台只读核验服务不可用",
        ErrorCode.UNSUPPORTED: "平台只读核验能力不受支持",
        ErrorCode.FORMAT_REPAIR_EXHAUSTED: "平台返回内容格式无法核验",
        ErrorCode.UNKNOWN: "平台只读核验失败",
    }.get(code, "平台只读核验失败")


@router.post(
    "/v1/selfmedia/verify-unknown",
    response_model=UnknownVerifyResult,
    dependencies=[Depends(require_token)],
)
async def verify_unknown(req: UnknownVerifyRequest, request: Request) -> UnknownVerifyResult:
    """Enumerate publication candidates without opening an editor or mutating state."""

    code = (req.platform_code or "").strip().lower()
    adapter = READ_ONLY_UNKNOWN_VERIFIERS.get(code)
    if adapter is None:
        return _error(ErrorCode.UNSUPPORTED, "该平台尚未通过只读发布核验验收", supported=False)
    if req.account.platform_code.strip().lower() != code:
        return _error(ErrorCode.UNSUPPORTED, "账号与核验平台不匹配", supported=True)
    if req.window_end <= req.window_start or not (
        req.window_start <= req.checkpoint_at <= req.window_end
    ):
        return _error(ErrorCode.CONTENT_REJECTED, "只读核验时间窗口无效", supported=True)
    if not req.account.cookies.cookies and not req.account.cookies.localStorage and not req.account.cookies.sessionStorage:
        return _error(ErrorCode.LOGIN_REQUIRED, "账号未保存可用登录态", supported=True)

    # Sensitive publishing fields are irrelevant to a read-only listing and
    # must not cross into a platform adapter even if an older caller sends them.
    safe_req = req.model_copy(deep=True)
    safe_req.account.account_name = ""
    safe_req.account.login_name = ""
    safe_req.account.sensitive_config = {}
    # Extension keys are intentionally open-ended and historical records may
    # contain platform UIDs/author aliases. A read-only management-list adapter
    # must observe identity itself, never receive caller-supplied identity hints.
    safe_req.account.extra_config = {}
    allow_init_scripts = _allow_page_init_scripts(code)
    pool = request.app.state.pool
    try:
        lease = await pool.acquire(
            safe_req.account.id,
            safe_req.proxy_url,
            no_init_scripts=not allow_init_scripts,
            ephemeral=True,
        )
    except PoolUnavailableError:
        return _error(ErrorCode.PLATFORM_DOWN, "浏览器环境不可用", supported=True)

    page = None
    try:
        try:
            await lease.context.apply_cookies(_cookies_to_playwright(safe_req.account))
        except Exception:  # noqa: BLE001 credential details must never escape
            return _error(ErrorCode.LOGIN_REQUIRED, "恢复账号登录态失败", supported=True)
        page = await lease.context.new_page()
        init_js = _storage_init_script(safe_req.account)
        if init_js and allow_init_scripts:
            try:
                await page.add_init_script(init_js)
            except Exception:  # noqa: BLE001 adapter performs the final login check
                pass
        result = await asyncio.wait_for(adapter(page, safe_req), timeout=120.0)
        # The adapter cannot make an unsupported response look complete.
        if not result.supported:
            result.complete = False
            result.listing_exhaustive = False
            result.current_account_verified = False
            result.candidates = []
            result.pages_scanned = 0
            result.covered_start = None
            result.covered_end = None
        return result
    except PyBrowserError as exc:
        return _error(exc.code, _public_error_detail(exc.code), supported=True)
    except (asyncio.TimeoutError, TimeoutError):
        return _error(
            ErrorCode.PLATFORM_DOWN,
            "平台只读核验超时",
            supported=True,
            failure_substage="verification_timeout",
        )
    except Exception:  # noqa: BLE001 implementation details must never escape
        return _error(ErrorCode.UNKNOWN, "平台只读核验异常", supported=True)
    finally:
        if page is not None:
            try:
                await page.close()
            except Exception:  # noqa: BLE001 best-effort cleanup
                pass
        await pool.release(lease)
