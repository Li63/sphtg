"""FastAPI adapter for the transport-independent login service."""

from __future__ import annotations

from fastapi import APIRouter, Depends, HTTPException, Request
from pydantic import BaseModel, Field

from ..auth import require_token
from ..login_service import (
    CollectResult,
    LoginOpenParams,
    LoginPhase,
    LoginService,
    LoginServiceError,
    LoginSession,
    LoginStatus,
    LoginStatusResult,
    _collect_bundle,
    _detect_logged_in,
    _missing_cookies,
    _pseudo_account_id,
    _release,
    _run_opener,
    _status_of,
    _ttl_guard,
)
from ..schemas import CookieBundle

__all__ = [
    "LoginOpenRequest",
    "LoginSession",
    "LoginStatus",
    "LoginPhase",
    "_collect_bundle",
    "_detect_logged_in",
    "_missing_cookies",
    "_pseudo_account_id",
    "_release",
    "_run_opener",
    "_status_of",
    "_ttl_guard",
    "router",
]

router = APIRouter(prefix="/v1/login/sessions", dependencies=[Depends(require_token)])


class LoginOpenRequest(BaseModel):
    session_id: str = ""
    platform_code: str
    login_url: str
    home_url: str = ""
    auth_cookie_names: list[str] = Field(default_factory=list)
    auth_cookie_groups: list[list[str]] = Field(default_factory=list)
    required_cookie_names: list[str] = Field(default_factory=list)
    proxy_url: str = ""
    account_id: int = 0
    rule: dict = Field(default_factory=dict)
    probe_question: str = ""
    fingerprint_seed: int = 0
    allowed_origins: list[str] = Field(default_factory=list)
    bundle_schema_version: int = 2
    rule_version: str = ""
    collect_platform_subject: bool = False
    allowed_origins: list[str] = Field(default_factory=list)
    initial_bundle: CookieBundle | None = None


class LoginStatusResponse(BaseModel):
    session_id: str
    status: LoginStatus
    phase: LoginPhase
    logged_in: bool = False
    manual_confirm: bool = False
    page_ready: bool = False
    note: str = ""
    authenticated_open: bool = False


class CollectResponse(BaseModel):
    session_id: str
    complete: bool
    missing: list[str] = Field(default_factory=list)
    bundle: CookieBundle = Field(default_factory=CookieBundle)
    account_name: str = ""
    platform_subject: str = ""


async def _api_collect_bundle(page, domain):
    # 间接取模块符号，保留已有测试/诊断 monkeypatch seam。
    return await _collect_bundle(page, domain)


_SERVICE = LoginService(bundle_collector=_api_collect_bundle)
# 兼容已有同进程测试/诊断代码；真实状态仍由 LoginService 持有。
_SESSIONS = _SERVICE.sessions


def _raise_http(exc: LoginServiceError) -> None:
    raise HTTPException(status_code=exc.status_code, detail=exc.detail) from exc


def _status_response(result: LoginStatusResult) -> LoginStatusResponse:
    return LoginStatusResponse(
        session_id=result.session_id,
        status=result.status,
        phase=result.phase,
        logged_in=result.logged_in,
        manual_confirm=result.manual_confirm,
        page_ready=result.page_ready,
        note=result.note,
        authenticated_open=result.authenticated_open,
    )


def _collect_response(result: CollectResult) -> CollectResponse:
    return CollectResponse(
        session_id=result.session_id,
        complete=result.complete,
        missing=result.missing,
        bundle=result.bundle,
        account_name=result.account_name,
        platform_subject=result.platform_subject,
    )


@router.post("", response_model=LoginStatusResponse)
async def open_session(body: LoginOpenRequest, request: Request) -> LoginStatusResponse:
    _SERVICE.pool = request.app.state.pool
    try:
        result = await _SERVICE.open(LoginOpenParams(**body.model_dump()))
    except LoginServiceError as exc:
        _raise_http(exc)
    return _status_response(result)


@router.get("/{session_id}", response_model=LoginStatusResponse)
async def session_status(session_id: str) -> LoginStatusResponse:
    try:
        result = await _SERVICE.status(session_id)
    except LoginServiceError as exc:
        _raise_http(exc)
    return _status_response(result)


@router.post("/{session_id}/confirm", response_model=LoginStatusResponse)
async def confirm(session_id: str) -> LoginStatusResponse:
    try:
        result = await _SERVICE.confirm(session_id)
    except LoginServiceError as exc:
        _raise_http(exc)
    return _status_response(result)


@router.post("/{session_id}/captcha-solved", response_model=LoginStatusResponse)
async def captcha_solved(session_id: str) -> LoginStatusResponse:
    try:
        result = await _SERVICE.captcha_solved(session_id)
    except LoginServiceError as exc:
        _raise_http(exc)
    return _status_response(result)


@router.post("/{session_id}/collect", response_model=CollectResponse)
async def collect(session_id: str) -> CollectResponse:
    try:
        result = await _SERVICE.collect(session_id)
    except LoginServiceError as exc:
        _raise_http(exc)
    return _collect_response(result)


@router.delete("/{session_id}")
async def close_session(session_id: str) -> dict[str, bool]:
    return await _SERVICE.close(session_id)
