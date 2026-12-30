"""账号发布参数的只读动态选项发现接口。"""

from __future__ import annotations

import asyncio

from fastapi import APIRouter, Depends, Request
from pydantic import BaseModel, Field

from ..auth import require_token
from ..errors import ErrorCode, PyBrowserError
from ..logging import get_logger
from ..pool import PoolUnavailableError
from ..publishers.lieju_options import discover_lieju_options
from ..publishers.taojianghu_options import discover_taojianghu_options
from ..publishers.topnews_options import discover_topnews_options
from ..schemas import Account
from .publish import _allow_page_init_scripts, _cookies_to_playwright, _storage_init_script

router = APIRouter()
_log = get_logger("api.config_options")


class ConfigOption(BaseModel):
    label: str
    value: str


class ConfigOptionsRequest(BaseModel):
    platform_code: str
    proxy_url: str = ""
    account: Account
    field: str
    city_code: str = ""
    category_code: str = ""
    zone_id: str = ""
    topic_id: str = ""


class ConfigOptionsResponse(BaseModel):
    field: str = ""
    options: list[ConfigOption] = Field(default_factory=list)
    applicable: bool = True
    required: bool = False
    error_code: str = ""
    error_detail: str = ""


def _error(field: str, code: ErrorCode, detail: str) -> ConfigOptionsResponse:
    return ConfigOptionsResponse(field=field, error_code=code.value, error_detail=detail)


@router.post(
    "/v1/selfmedia/config-options",
    response_model=ConfigOptionsResponse,
    dependencies=[Depends(require_token)],
)
async def config_options(req: ConfigOptionsRequest, request: Request) -> ConfigOptionsResponse:
    """只读发现平台下拉选项；响应永远不含 Cookie、Storage、敏感配置或页面 HTML。"""
    field = (req.field or "").strip()
    platform_code = (req.platform_code or "").strip().lower()
    if platform_code not in ("lieju", "taojianghu", "topnews") or req.account.platform_code.strip().lower() != platform_code:
        return _error(field, ErrorCode.UNSUPPORTED, "该平台暂不支持动态发布参数发现")

    # 只使用账号 id 和 CookieBundle。即使调用方误传 sensitive_config，也绝不读取或转交。
    if not req.account.cookies.cookies and not req.account.cookies.localStorage and not req.account.cookies.sessionStorage:
        return _error(field, ErrorCode.LOGIN_REQUIRED, "账号未保存可用登录态")

    pool = request.app.state.pool
    allow_init_scripts = _allow_page_init_scripts(platform_code)
    try:
        lease = await pool.acquire(
            req.account.id,
            req.proxy_url,
            no_init_scripts=not allow_init_scripts,
        )
    except PoolUnavailableError:
        return _error(field, ErrorCode.PLATFORM_DOWN, "浏览器环境不可用")

    page = None
    try:
        try:
            await lease.context.apply_cookies(_cookies_to_playwright(req.account))
        except Exception:  # noqa: BLE001 不把 Cookie/代理异常细节带回或写日志
            return _error(field, ErrorCode.LOGIN_REQUIRED, "恢复账号登录态失败")
        page = await lease.context.new_page()
        init_js = _storage_init_script(req.account)
        if init_js and allow_init_scripts:
            try:
                await page.add_init_script(init_js)
            except Exception:  # noqa: BLE001 Cookie 仍可能足够，交给发现器判定登录态
                pass
        if platform_code == "lieju":
            discover = discover_lieju_options(
                page,
                req.account.cookies,
                field=field,
                city_code=req.city_code,
                category_code=req.category_code,
                zone_id=req.zone_id,
            )
        elif platform_code == "taojianghu":
            discover = discover_taojianghu_options(
                page,
                req.account,
                field=field,
                topic_id=req.topic_id,
            )
        else:
            discover = discover_topnews_options(page, field=field)
        result = await asyncio.wait_for(discover, timeout=60.0)
        return ConfigOptionsResponse(
            field=field,
            options=[ConfigOption(**item) for item in result.options],
            applicable=result.applicable,
            required=result.required,
        )
    except PyBrowserError as exc:
        # 只返回固定业务文案；禁止把底层 DOM/HTML、代理或账号状态细节带出执行器。
        _log.info(
            "config options discovery rejected",
            extra={
                "fields": {
                    "platform": platform_code,
                    "field": field,
                    "error_code": exc.code.value,
                    # PyBrowserError.message 只包含发布器定义的固定业务文案；记录它能区分
                    # 「目标页打不开」「找不到下拉」等真站漂移，同时不落 Cookie/DOM。
                    "error_message": (exc.message or "")[:200],
                }
            },
        )
        return _error(field, exc.code, exc.message or "发现发布参数失败")
    except (asyncio.TimeoutError, TimeoutError):
        return _error(field, ErrorCode.PLATFORM_DOWN, "发现发布参数超时")
    except Exception as exc:  # noqa: BLE001
        _log.warning(
            "config options discovery failed",
            extra={"fields": {"platform": platform_code, "field": field, "error_type": type(exc).__name__}},
        )
        return _error(field, ErrorCode.UNKNOWN, "发现发布参数失败")
    finally:
        if page is not None:
            try:
                await page.close()
            except Exception:  # noqa: BLE001
                pass
        await pool.release(lease)
