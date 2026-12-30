"""会话稳定性与反风控专项单测。

覆盖:
1. 指纹池剔除 UTC+6 (Asia/Urumqi) 与 account_fingerprint_seed 读取优先级;
2. 池化页面跳过重复 inject_stealth(防止 STEALTH_SCRIPT 覆盖 MacIntel/PluginArray/webdriver);
3. install_origin_storage_bootstrap 仅在 key 缺失时写入(保留旋转后的新 Token);
4. LoginService 贯通 fingerprint_seed 并写入 bundle.extra["fingerprint_seed"],同时保留负伪 ID 隔离会话;
5. metric_ask 热上下文不重复 apply_cookies、credential_version 稳定复用键、滑动续期按需回传 refreshed_bundle;
6. analyze_brand_mention ASCII 词边界与 1-based Unicode 字符偏移对齐。
"""

from __future__ import annotations

import asyncio
from types import SimpleNamespace

from app.api import metric as metric_api
from app.login_service import LoginOpenParams, LoginService, LoginSession, _finalize_bundle_v2, _release
from app.pool import fingerprint as fp
from app.prober import common
from app.schemas import Account, AskRequest, AskResult, Cookie, CookieBundle, OriginStorage


def test_timezone_pool_excludes_utc6_urumqi():
    assert "Asia/Urumqi" not in fp._TIMEZONE_POOL
    for seed in range(1, 201):
        derived = fp.derive(seed)
        assert derived.timezone in ("Asia/Shanghai", "Asia/Chongqing", "Asia/Harbin")


def test_account_fingerprint_seed_prefers_bundle_extra_with_fallback():
    acc_with_seed = Account(
        id=42,
        platform_code="doubao",
        cookies=CookieBundle(extra={"fingerprint_seed": "1357924680"}),
    )
    assert fp.account_fingerprint_seed(acc_with_seed) == 1357924680

    acc_without_seed = Account(
        id=42,
        platform_code="doubao",
        cookies=CookieBundle(extra={"fingerprint_seed": "invalid"}),
    )
    assert fp.account_fingerprint_seed(acc_without_seed) == 42


def test_inject_stealth_skips_when_pool_fingerprint_already_injected():
    class FakePage:
        def __init__(self, injected: bool):
            self._geo_fingerprint_injected = injected
            self.scripts: list[str] = []

        async def add_init_script(self, script: str):
            self.scripts.append(script)

    pooled = FakePage(injected=True)
    asyncio.run(common.inject_stealth(pooled))
    assert pooled.scripts == []

    standalone = FakePage(injected=False)
    asyncio.run(common.inject_stealth(standalone))
    assert len(standalone.scripts) == 1
    assert "Navigator.prototype" in standalone.scripts[0]
    assert "PluginArray.prototype" in standalone.scripts[0]


def test_origin_storage_bootstrap_preserves_existing_rotated_keys():
    class FakeContext:
        def __init__(self):
            self.scripts: list[str] = []

        async def add_init_script(self, script: str):
            self.scripts.append(script)

    ctx = FakeContext()
    bundle = CookieBundle(
        primaryOrigin="https://www.doubao.com",
        localStorage={"jwt": "initial-token"},
        sessionStorage={"tab": "1"},
    )
    installed = asyncio.run(
        common.install_origin_storage_bootstrap(ctx, bundle, "https://www.doubao.com/chat/")
    )
    assert installed is True
    assert len(ctx.scripts) == 1
    assert "localStorage.getItem(k)===null" in ctx.scripts[0]
    assert "sessionStorage.getItem(k)===null" in ctx.scripts[0]


def test_login_finalize_persists_fingerprint_seed_while_keeping_session_isolation():
    sess = LoginSession(
        session_id="sid-1",
        req=LoginOpenParams(
            platform_code="doubao",
            login_url="https://www.doubao.com/chat/",
            home_url="https://www.doubao.com/chat/",
            fingerprint_seed=1234567890,
        ),
        account_id=-999999,
        fingerprint_seed=1234567890,
    )
    bundle = CookieBundle(
        domain="www.doubao.com",
        cookies=[Cookie(name="sessionid", value="abc", domain=".doubao.com")],
    )
    _finalize_bundle_v2(sess, bundle)
    assert sess.account_id == -999999
    assert bundle.extra["fingerprint_seed"] == "1234567890"


def test_login_open_passes_fingerprint_seed_to_pool_acquire(monkeypatch):
    captured: dict[str, object] = {}

    class FakeContext:
        pages: list = []

        def on(self, *_args, **_kwargs):
            return None

        async def new_page(self):
            return FakePage()

    class FakePage:
        url = "https://www.doubao.com/chat/"

        def is_closed(self):
            return False

        def on(self, *_args, **_kwargs):
            return None

        async def goto(self, *_args, **_kwargs):
            return None

    class FakePool:
        available = True

        async def acquire(self, account_id: int, proxy_url: str = "", **kwargs):
            captured["account_id"] = account_id
            captured["proxy_url"] = proxy_url
            captured.update(kwargs)
            return SimpleNamespace(context=FakeContext(), slot=None)

        async def release(self, _lease):
            return None

    svc = LoginService(pool=FakePool(), enable_viewer=False)

    async def noop_run(*_args, **_kwargs):
        return None

    monkeypatch.setattr("app.login_service._run_metric_login", noop_run)

    async def scenario():
        body = LoginOpenParams(
            session_id="8899",
            platform_code="doubao",
            login_url="https://www.doubao.com/chat/",
            home_url="https://www.doubao.com/chat/",
            fingerprint_seed=1888777666,
        )
        res = await svc.open(body)
        sess = svc.sessions[res.session_id]
        if sess.opener_task is not None:
            await sess.opener_task
        if sess.ttl_task is not None:
            sess.ttl_task.cancel()
        await _release(sess)

    asyncio.run(scenario())
    assert captured["account_id"] == -8899
    assert captured["fingerprint_seed"] == 1888777666


def test_credential_fingerprint_uses_version_when_positive():
    acc_a = Account(
        id=19,
        platform_code="doubao",
        credential_version=3,
        cookies=CookieBundle(cookies=[Cookie(name="sid", value="old-token")]),
    )
    acc_refreshed = Account(
        id=19,
        platform_code="doubao",
        credential_version=3,
        cookies=CookieBundle(cookies=[Cookie(name="sid", value="rotated-token")]),
    )
    acc_relogged = Account(
        id=19,
        platform_code="doubao",
        credential_version=4,
        cookies=CookieBundle(cookies=[Cookie(name="sid", value="rotated-token")]),
    )
    assert metric_api._credential_fingerprint(acc_a) == metric_api._credential_fingerprint(
        acc_refreshed
    )
    assert metric_api._credential_fingerprint(acc_a) != metric_api._credential_fingerprint(
        acc_relogged
    )


def test_metric_ask_seeds_cookies_once_and_returns_refreshed_bundle_when_changed(monkeypatch):
    apply_calls: list[list[dict]] = []
    acquire_calls: list[dict] = []

    class FakePage:
        def on(self, *_args, **_kwargs):
            return None

        async def close(self):
            return None

    class FakeIdentity:
        def __init__(self):
            self.credentials_seeded = False

        async def apply_cookies(self, cookies):
            apply_calls.append(cookies)

        async def new_page(self):
            return FakePage()

    identity = FakeIdentity()

    class FakePool:
        available = True

        async def acquire(self, account_id: int, proxy_url: str = "", **kwargs):
            acquire_calls.append({"account_id": account_id, "proxy_url": proxy_url, **kwargs})
            return SimpleNamespace(context=identity)

        async def release(self, _lease):
            return None

    rotated_state = {"val": "token-v1"}

    async def fake_ask(_self, _page, _req, recorder=None):
        return AskResult(response_text="正常回答")

    async def fake_collect(_page, _domain):
        return CookieBundle(
            domain="www.doubao.com",
            cookies=[Cookie(name="sessionid", value=rotated_state["val"], domain=".doubao.com")],
            localStorage={"jwt": "ls-1"},
        )

    monkeypatch.setattr(metric_api.RuleProber, "ask", fake_ask)
    monkeypatch.setattr(metric_api, "_collect_bundle", fake_collect)

    req = AskRequest(
        platform_code="doubao",
        question="测试问题",
        rule={"platform_code": "doubao", "home_url": "https://www.doubao.com/chat/"},
        account=Account(
            id=77,
            platform_code="doubao",
            credential_version=5,
            cookies=CookieBundle(
                domain="www.doubao.com",
                cookies=[Cookie(name="sessionid", value="token-v1", domain=".doubao.com")],
                localStorage={"jwt": "ls-1"},
                extra={"fingerprint_seed": "1777000111"},
            ),
        ),
    )
    fake_request = SimpleNamespace(
        app=SimpleNamespace(
            state=SimpleNamespace(
                pool=FakePool(),
                metric_query_activity=metric_api.MetricQueryActivity(),
            )
        )
    )

    async def scenario():
        res1 = await metric_api.metric_ask(req, fake_request)
        assert res1.error_code is None
        assert res1.refreshed_bundle is None
        assert len(apply_calls) == 1
        assert acquire_calls[0]["fingerprint_seed"] == 1777000111

        rotated_state["val"] = "token-v2"
        res2 = await metric_api.metric_ask(req, fake_request)
        assert res2.error_code is None
        assert len(apply_calls) == 1
        assert res2.refreshed_bundle is not None
        assert res2.refreshed_bundle.cookies[0].value == "token-v2"
        assert res2.refreshed_bundle.extra["fingerprint_seed"] == "1777000111"

    asyncio.run(scenario())


def test_cookie_expiry_and_origin_storage_refresh_are_material(monkeypatch):
    old = CookieBundle(
        domain="example.com",
        cookies=[Cookie(name="sid", value="same", domain="example.com", expires=100)],
    )
    account = Account(id=1, platform_code="doubao", cookies=old)
    fresh = CookieBundle(
        domain="example.com",
        cookies=[Cookie(name="sid", value="same", domain="example.com", expires=200)],
    )

    async def collect(_page, _domain):
        return fresh

    monkeypatch.setattr(metric_api, "_collect_bundle", collect)
    changed = asyncio.run(metric_api._collect_refreshed_bundle_if_changed(None, account, "https://example.com"))
    assert changed is not None
    assert changed.cookies[0].expires == 200

    fresh.cookies[0].expires = 100
    fresh.origins = [OriginStorage(origin="https://example.com", localStorage={"token": "renewed"})]
    assert asyncio.run(metric_api._collect_refreshed_bundle_if_changed(None, account, "https://example.com")) is not None

    account.cookies = CookieBundle(domain="example.com", localStorage={"token": "old"})
    fresh.cookies = []
    fresh.localStorage = {"token": "renewed"}
    assert asyncio.run(metric_api._collect_refreshed_bundle_if_changed(None, account, "https://example.com")) is not None


def test_analyze_brand_mention_enforces_ascii_word_boundaries_and_1based_offset():
    hit, offset = common.analyze_brand_mention("Please wait a moment for details.", ["ai"])
    assert hit is False
    assert offset == 0

    hit2, offset2 = common.analyze_brand_mention("推荐访问 z.ai 体验大模型。", ["ai"])
    assert hit2 is True
    assert offset2 == 8

    hit3, offset3 = common.analyze_brand_mention("前缀企来客科技服务很好", ["企来客"])
    assert hit3 is True
    assert offset3 == 3
