import asyncio
import os
from types import SimpleNamespace

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.api import config_options as config_api  # noqa: E402
from app.api.config_options import ConfigOptionsRequest  # noqa: E402
from app.publishers import topnews_options  # noqa: E402
from app.publishers.config_option_result import OptionDiscoveryResult  # noqa: E402
from app.publishers.topnews_options import clean_topnews_categories  # noqa: E402
from app.schemas import Account, Cookie, CookieBundle  # noqa: E402


def test_topnews_category_rows_keep_readable_paths_and_safe_ids():
    rows = [
        {"label": "新闻 > 民生 > 本地资讯", "value": "1024"},
        {"label": "重复项", "value": "1024"},
        {"label": "财经 > 市场", "value": "finance.market"},
        {"label": "非法", "value": "../login"},
        {"label": "占位值", "value": "0"},
        {"label": "", "value": "9"},
    ]

    assert clean_topnews_categories(rows) == [
        {"label": "新闻 > 民生 > 本地资讯", "value": "1024"},
        {"label": "财经 > 市场", "value": "finance.market"},
    ]


def test_topnews_discovery_reads_leaf_category_tree_without_clicking(monkeypatch):
    class Page:
        goto_url = ""

        async def goto(self, url, **kwargs):
            self.goto_url = url
            assert kwargs["wait_until"] == "commit"

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

        async def evaluate(self, _script):
            return {
                "ready": True,
                "rows": [
                    {"label": "资讯 > 河南 > 郑州", "value": "3101"},
                    {"label": "财经 > 产业", "value": "4202"},
                ],
            }

    async def no_sleep(_seconds):
        return None

    async def classify(_page):
        return None

    async def title(_page, _selectors, *, timeout):
        assert timeout == 20.0
        return object()

    monkeypatch.setattr(topnews_options.asyncio, "sleep", no_sleep)
    monkeypatch.setattr(topnews_options.fk, "classify_page_block", classify)
    monkeypatch.setattr(topnews_options.fk, "first_locator", title)

    page = Page()
    result = asyncio.run(topnews_options.discover_topnews_options(page, field="channel_id"))

    assert page.goto_url == "https://mp.topnews.cn/#/scriptWrite"
    assert result.options == [
        {"label": "资讯 > 河南 > 郑州", "value": "3101"},
        {"label": "财经 > 产业", "value": "4202"},
    ]
    assert result.required is True


def test_config_options_routes_topnews_with_storage_and_normal_init_scripts(monkeypatch):
    class Page:
        def __init__(self):
            self.init_scripts = []
            self.closed = False

        async def add_init_script(self, script):
            self.init_scripts.append(script)

        async def close(self):
            self.closed = True

    class Context:
        def __init__(self):
            self.cookies = []
            self.page = Page()

        async def apply_cookies(self, cookies):
            self.cookies = cookies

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

    async def discover(page, *, field):
        assert page is pool.context.page
        assert field == "channel_id"
        return OptionDiscoveryResult(
            options=[{"label": "资讯 > 河南", "value": "3101"}],
            applicable=True,
            required=True,
        )

    monkeypatch.setattr(config_api, "discover_topnews_options", discover)
    pool = Pool()
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
    req = ConfigOptionsRequest(
        platform_code="topnews",
        proxy_url="http://proxy:7890",
        account=Account(
            id=9,
            platform_code="topnews",
            cookies=CookieBundle(
                domain="topnews.cn",
                cookies=[Cookie(name="session", value="stored", domain=".topnews.cn")],
                localStorage={"creator_state": "saved"},
            ),
        ),
        field="channel_id",
    )

    result = asyncio.run(config_api.config_options(req, request))

    assert pool.calls == [((9, "http://proxy:7890"), {"no_init_scripts": False})]
    assert pool.context.cookies[0]["name"] == "session"
    assert len(pool.context.page.init_scripts) == 1
    assert result.model_dump() == {
        "field": "channel_id",
        "options": [{"label": "资讯 > 河南", "value": "3101"}],
        "applicable": True,
        "required": True,
        "error_code": "",
        "error_detail": "",
    }
    assert pool.context.page.closed
    assert len(pool.releases) == 1
