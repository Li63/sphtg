from __future__ import annotations

import asyncio
from datetime import UTC, datetime, timedelta
from types import SimpleNamespace

from app.api import verify_unknown as api
from app.errors import LoginRequiredError
from app.main import create_app
from app.schemas import (
    Account,
    Cookie,
    CookieBundle,
    UnknownVerifyCandidate,
    UnknownVerifyRequest,
    UnknownVerifyResult,
)


def _request() -> UnknownVerifyRequest:
    checkpoint = datetime(2026, 10, 11, 9, 0, tzinfo=UTC)
    return UnknownVerifyRequest(
        platform_code="csdn",
        account=Account(
            id=7,
            platform_code="csdn",
            account_name="request-account-label-must-not-cross",
            login_name="request-login-label-must-not-cross",
            cookies=CookieBundle(cookies=[Cookie(name="sid", value="secret")]),
            sensitive_config={"contact_phone": "secret-phone"},
            extra_config={
                "safe_setting": "must-not-cross-either",
                "platform_uid": "uid-must-not-cross",
                "author_id": "author-must-not-cross",
            },
        ),
        title="唯一标题",
        window_start=checkpoint - timedelta(minutes=5),
        window_end=checkpoint + timedelta(hours=2),
        checkpoint_at=checkpoint,
    )


def test_verify_unknown_route_registered_and_unsupported_is_browser_free() -> None:
    assert "/v1/selfmedia/verify-unknown" in {route.path for route in create_app().routes}

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            raise AssertionError("unsupported platform must not acquire browser")

    result = asyncio.run(api.verify_unknown(_request(), SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=Pool())))))
    assert result.supported is False
    assert result.complete is False
    assert result.candidates == []


def test_platform_subject_hash_matches_server_scope_and_never_returns_raw_id() -> None:
    hashed = api.hash_platform_subject(" CSDN ", " user-123 ")
    assert len(hashed) == 64
    assert hashed == api.hash_platform_subject("csdn", "user-123")
    assert hashed != api.hash_platform_subject("toutiao", "user-123")
    assert "user-123" not in hashed
    assert api.hash_platform_subject("csdn", "  ") == ""


def test_verify_unknown_adapter_is_read_only_scoped_and_scrubs_sensitive_config(monkeypatch) -> None:
    seen = {}

    class Page:
        async def add_init_script(self, _script):
            pass

        async def close(self):
            seen["closed"] = True

    class Context:
        async def apply_cookies(self, _cookies):
            pass

        async def new_page(self):
            return Page()

    class Pool:
        async def acquire(self, account_id, _proxy, **kwargs):
            seen["account_id"] = account_id
            seen["ephemeral"] = kwargs.get("ephemeral")
            return SimpleNamespace(context=Context())

        async def release(self, _lease):
            seen["released"] = True

    async def adapter(_page, request):
        seen["sensitive"] = dict(request.account.sensitive_config)
        seen["extra"] = dict(request.account.extra_config)
        seen["identity_labels"] = (request.account.account_name, request.account.login_name)
        assert not hasattr(request, "content")
        assert not hasattr(request, "expected_account_subject_hash")
        return UnknownVerifyResult(
            supported=True,
            complete=True,
            covered_start=request.window_start,
            covered_end=request.window_end,
            pages_scanned=2,
            candidates=[UnknownVerifyCandidate(
                platform_code="csdn",
                account_id=7,
                account_subject_hash="a" * 64,
                title=request.title,
                platform_post_id="post-1",
                published_url="https://blog.csdn.net/example/article/details/1",
                platform_published_at=request.checkpoint_at,
                listing_state="accepted",
            )],
        )

    monkeypatch.setitem(api.READ_ONLY_UNKNOWN_VERIFIERS, "csdn", adapter)
    result = asyncio.run(api.verify_unknown(_request(), SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=Pool())))))
    assert result.supported and result.complete and result.pages_scanned == 2
    assert seen == {
        "account_id": 7,
        "ephemeral": True,
        "sensitive": {},
        "extra": {},
        "identity_labels": ("", ""),
        "closed": True,
        "released": True,
    }


def test_verify_unknown_business_error_never_echoes_exception_canary(monkeypatch) -> None:
    canary = "PRIVATE MULTI WORD TITLE COOKIE BODY CANARY"

    class Page:
        async def add_init_script(self, _script):
            pass

        async def close(self):
            pass

    class Context:
        async def apply_cookies(self, _cookies):
            pass

        async def new_page(self):
            return Page()

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return SimpleNamespace(context=Context())

        async def release(self, _lease):
            pass

    async def adapter(_page, _request):
        raise LoginRequiredError(canary)

    monkeypatch.setitem(api.READ_ONLY_UNKNOWN_VERIFIERS, "csdn", adapter)
    result = asyncio.run(
        api.verify_unknown(
            _request(),
            SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=Pool()))),
        )
    )

    assert result.error_code == "login_required"
    assert result.error_detail == "账号登录态不可用"
    assert canary not in repr(result)


def test_verify_unknown_unexpected_error_uses_fixed_public_message(monkeypatch) -> None:
    class Page:
        async def add_init_script(self, _script):
            pass

        async def close(self):
            pass

    class Context:
        async def apply_cookies(self, _cookies):
            pass

        async def new_page(self):
            return Page()

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return SimpleNamespace(context=Context())

        async def release(self, _lease):
            pass

    async def adapter(_page, _request):
        raise ValueError("PRIVATE MULTI WORD TITLE COOKIE BODY CANARY")

    monkeypatch.setitem(api.READ_ONLY_UNKNOWN_VERIFIERS, "csdn", adapter)
    result = asyncio.run(
        api.verify_unknown(
            _request(),
            SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=Pool()))),
        )
    )

    assert result.error_code == "unknown"
    assert result.error_detail == "平台只读核验异常"
    assert "ValueError" not in repr(result)
    assert "CANARY" not in repr(result)


def test_verify_unknown_timeout_sets_verification_timeout_substage(monkeypatch) -> None:
    class Page:
        async def add_init_script(self, _script):
            pass

        async def close(self):
            pass

    class Context:
        async def apply_cookies(self, _cookies):
            pass

        async def new_page(self):
            return Page()

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return SimpleNamespace(context=Context())

        async def release(self, _lease):
            pass

    async def slow_adapter(_page, _request):
        raise asyncio.TimeoutError()

    monkeypatch.setitem(api.READ_ONLY_UNKNOWN_VERIFIERS, "csdn", slow_adapter)
    result = asyncio.run(
        api.verify_unknown(
            _request(),
            SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=Pool()))),
        )
    )
    assert result.error_code == "platform_down"
    assert result.error_detail == "平台只读核验超时"
    assert result.failure_substage == "verification_timeout"
