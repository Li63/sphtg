import asyncio
import os
from types import SimpleNamespace

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.api import config_options as config_api  # noqa: E402
from app.api.config_options import ConfigOptionsRequest  # noqa: E402
from app.errors import ContentRejectedError, ErrorCode  # noqa: E402
from app.main import create_app  # noqa: E402
from app.publishers.lieju_options import (  # noqa: E402
    _candidate_urls,
    _navigate,
    clean_options,
    discover_lieju_options,
    normalize_legacy_label,
    validate_discovery_codes,
)
from app.publishers.config_option_result import OptionDiscoveryResult  # noqa: E402
from app.schemas import Account, Cookie, CookieBundle  # noqa: E402


def test_lieju_config_options_route_is_registered():
    paths = {route.path for route in create_app().routes}
    assert "/v1/selfmedia/config-options" in paths


def test_validate_lieju_option_dependencies_and_numeric_codes():
    assert validate_discovery_codes("city_code") == ("city_code", "", "", "")
    assert validate_discovery_codes("category_code", city_code="108") == (
        "category_code",
        "108",
        "",
        "",
    )
    with pytest.raises(ContentRejectedError, match="city_code"):
        validate_discovery_codes("category_code")
    with pytest.raises(ContentRejectedError, match="数字代码"):
        validate_discovery_codes("zone_id", city_code="../108", category_code="103")
    with pytest.raises(ContentRejectedError, match="zone_id"):
        validate_discovery_codes("street_id", city_code="108", category_code="103")


def test_clean_options_preserves_gb18030_labels_and_only_returns_label_value():
    mojibake = "保定".encode("gb18030").decode("latin1")
    assert normalize_legacy_label(mojibake) == "保定"
    rows = [
        {"label": mojibake, "value": "108", "outerHTML": "<input value='secret'>"},
        {"label": "重复城市", "value": "108"},
        {"label": "请选择", "value": "0"},
        {"label": "恶意", "value": "../login"},
    ]
    assert clean_options(rows, numeric=True) == [{"label": "保定", "value": "108"}]


def test_city_and_category_candidates_follow_current_lieju_routes():
    city_urls = _candidate_urls("city_code", "", "")
    assert city_urls[0] == "https://www.lieju.com/city.php?post=245"
    category_urls = _candidate_urls("category_code", "108", "")
    assert category_urls[:2] == (
        "https://post.lieju.com/",
        "https://post.lieju.com/108/",
    )


def test_lieju_category_without_leibie_returns_empty_options(monkeypatch):
    async def fake_navigate(_page, _url, _bundle, _origins):
        return None

    async def fake_first_locator(_page, _selectors, **_kwargs):
        return object()  # 登录态安全退出信号存在

    async def fake_extract(_page, field, _city):
        assert field == "leibie"
        return [], False

    monkeypatch.setattr("app.publishers.lieju_options._navigate", fake_navigate)
    monkeypatch.setattr("app.publishers.lieju_options.fk.first_locator", fake_first_locator)
    monkeypatch.setattr("app.publishers.lieju_options._extract_dom_state", fake_extract)
    monkeypatch.setattr("app.publishers.lieju_options._wait_for_control", lambda *_args, **_kwargs: _async_value(False))

    result = asyncio.run(
        discover_lieju_options(
            object(),
            CookieBundle(),
            field="leibie",
            city_code="1",
            category_code="239",
        )
    )
    assert result.options == []
    assert result.applicable is False
    assert result.required is False


def test_lieju_navigation_only_requires_document_commit():
    class Page:
        url = "https://post.lieju.com/1/74/"

        def __init__(self):
            self.goto_kwargs = None

        async def goto(self, _url, **kwargs):
            self.goto_kwargs = kwargs

        async def wait_for_load_state(self, _state, **_kwargs):
            raise TimeoutError("third-party resource pending")

    page = Page()
    asyncio.run(_navigate(page, page.url, CookieBundle(), set()))
    assert page.goto_kwargs["wait_until"] == "commit"


def test_config_options_uses_no_init_cookie_bundle_and_ignores_sensitive_config(monkeypatch):
    class Page:
        closed = False

        async def close(self):
            self.closed = True

    class Context:
        def __init__(self):
            self.applied = []
            self.page = Page()

        async def apply_cookies(self, cookies):
            self.applied = cookies

        async def new_page(self):
            return self.page

    class Pool:
        def __init__(self):
            self.context = Context()
            self.calls = []
            self.releases = []

        async def acquire(self, *args, **kwargs):
            self.calls.append((args, kwargs))
            return SimpleNamespace(context=self.context)

        async def release(self, lease):
            self.releases.append(lease)

    async def fake_discover(page, bundle, **kwargs):
        assert page is pool.context.page
        assert bundle.localStorage == {"member_state": "saved"}
        assert kwargs == {
            "field": "zone_id",
            "city_code": "108",
            "category_code": "103",
            "zone_id": "",
        }
        return OptionDiscoveryResult(
            options=[{"label": "莲池区", "value": "925"}],
            applicable=True,
            required=True,
        )

    monkeypatch.setattr(config_api, "discover_lieju_options", fake_discover)
    pool = Pool()
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
    req = ConfigOptionsRequest(
        platform_code="lieju",
        proxy_url="http://proxy:7890",
        account=Account(
            id=7,
            platform_code="lieju",
            cookies=CookieBundle(
                domain="lieju.com",
                cookies=[Cookie(name="session", value="stored", domain=".lieju.com")],
                localStorage={"member_state": "saved"},
            ),
            sensitive_config={
                "contact_phone": "must-not-be-used",
                "business_address": "must-not-be-used",
            },
        ),
        field="zone_id",
        city_code="108",
        category_code="103",
    )

    result = asyncio.run(config_api.config_options(req, request))

    assert pool.calls == [((7, "http://proxy:7890"), {"no_init_scripts": True})]
    assert pool.context.applied[0]["name"] == "session"
    assert result.model_dump() == {
        "field": "zone_id",
        "options": [{"label": "莲池区", "value": "925"}],
        "applicable": True,
        "required": True,
        "error_code": "",
        "error_detail": "",
    }
    assert pool.context.page.closed
    assert len(pool.releases) == 1


def test_config_options_redacts_unexpected_failure(monkeypatch):
    class Context:
        async def apply_cookies(self, _cookies):
            return None

        async def new_page(self):
            return SimpleNamespace(close=lambda: None)

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return SimpleNamespace(context=Context())

        async def release(self, _lease):
            return None

    async def fail_discover(*_args, **_kwargs):
        raise RuntimeError("raw html phone=13800138000 address=secret")

    async def close_page():
        return None

    page = SimpleNamespace(close=close_page)

    async def new_page():
        return page

    context = Context()
    context.new_page = new_page
    pool = Pool()
    pool.acquire = lambda *_args, **_kwargs: _async_value(SimpleNamespace(context=context))
    monkeypatch.setattr(config_api, "discover_lieju_options", fail_discover)
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
    req = ConfigOptionsRequest(
        platform_code="lieju",
        account=Account(
            id=8,
            platform_code="lieju",
            cookies=CookieBundle(cookies=[Cookie(name="session", value="stored", domain=".lieju.com")]),
        ),
        field="city_code",
    )

    result = asyncio.run(config_api.config_options(req, request))

    assert result.error_code == ErrorCode.UNKNOWN.value
    assert result.error_detail == "发现发布参数失败"
    assert "13800138000" not in result.model_dump_json()
    assert "address" not in result.model_dump_json()


async def _async_value(value):
    return value
