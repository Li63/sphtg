"""Offline desktop-editor contracts for the seven media publishing codes.

No browser, account or service is contacted. A URL bootstrap is deliberately
distinguished from a verified editor, especially for Weixin and SMZDM.
"""

from __future__ import annotations

from pathlib import Path
from urllib.parse import urlsplit

import pytest

from app.errors import PlatformDownError
from app.publishers import douyin, qiehao, smzdm, weixin_mp, xiaohongshu, zhihu
from app.schemas import Account, Article
from app.schemas import PublishOpts


_CASES = (
    ("zhihu", zhihu, zhihu.ZhihuPublisher),
    ("weixin_mp", weixin_mp, weixin_mp.WeixinMpPublisher),
    ("xiaohongshu", xiaohongshu, xiaohongshu.XiaohongshuPublisher),
    ("smzdm", smzdm, smzdm.SmzdmPublisher),
    ("qiehao", qiehao, qiehao.QiehaoPublisher),
    ("douyin", douyin, lambda: douyin.DouyinPublisher("imagetext")),
    ("douyin_article", douyin, lambda: douyin.DouyinPublisher("article")),
)


def _rule(module, code: str) -> dict:
    raw = module.DESKTOP_EDITOR_RULE
    return raw[code] if code in {"douyin", "douyin_article"} else raw


@pytest.mark.parametrize("code,module,factory", _CASES)
def test_desktop_rules_are_explicit_and_platform_bound(code, module, factory) -> None:
    publisher = factory()
    rule = _rule(module, code)
    entry = urlsplit(publisher.desktop_editor_url(Account(id=1, platform_code=code)))
    assert publisher.code == code
    assert entry.scheme == "https" and entry.hostname in rule["hosts"]
    assert rule["paths"] and all(path.startswith("/") for path in rule["paths"])
    for key in ("title", "body", "final"):
        assert isinstance(rule[key], tuple) and rule[key]
        assert all(isinstance(selector, str) and selector.strip() for selector in rule[key])
    if code == "xiaohongshu":
        assert rule["final_attributes"] == {"submit-text": "发布"}
        assert rule["final_labels"] == ()
        assert rule["entry"]
    else:
        assert rule["final_labels"]
    if code == "douyin":
        assert rule["entry"]
    if code not in {"weixin_mp", "smzdm", "douyin", "douyin_article"}:
        assert any(entry.path.startswith(path) for path in rule["paths"])


def test_douyin_mode_urls_and_body_rules_do_not_cross() -> None:
    account = Account(id=1, platform_code="douyin")
    image = douyin.DouyinPublisher("imagetext")
    article = douyin.DouyinPublisher("article")
    assert "default-tab=3" in image.desktop_editor_url(account)
    assert "default-tab=5" in article.desktop_editor_url(account)
    assert douyin.DESKTOP_EDITOR_RULE["douyin"]["paths"] != (
        douyin.DESKTOP_EDITOR_RULE["douyin_article"]["paths"]
    )
    assert "entry" in douyin.DESKTOP_EDITOR_RULE["douyin"]
    assert "entry" not in douyin.DESKTOP_EDITOR_RULE["douyin_article"]


def test_mass_send_and_note_menu_are_intercept_only() -> None:
    weixin_rule = weixin_mp.DESKTOP_EDITOR_RULE
    assert "发表" in weixin_rule["final_labels"]
    assert "群发" not in weixin_rule["final_labels"]
    assert "群发" in weixin_rule["blocked_final_labels"]
    assert weixin_rule["blocked_final"]

    xhs_rule = xiaohongshu.DESKTOP_EDITOR_RULE
    assert xhs_rule["final"] == ("xhs-publish-btn[submit-text='发布']",)
    assert "发布笔记" in xhs_rule["blocked_final_labels"]
    assert "xhs-publish-btn[submit-text='发布']" in xhs_rule["blocked_final"]
    assert xhs_rule["final_attributes"] == {"submit-text": "发布"}


@pytest.mark.asyncio
async def test_isolated_chrome_fixture_selects_blocked_variants() -> None:
    """Only fixture DOM is used; no platform URL or submit is requested."""
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as driver:
        mac_chrome = Path("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
        browser = await driver.chromium.launch(
            **({"executable_path": str(mac_chrome)} if mac_chrome.is_file() else {}),
            headless=True,
        )
        try:
            page = await browser.new_page()
            await page.set_content(
                "<button class='weui-desktop-btn'>发表</button>"
                "<button class='weui-desktop-btn' aria-label='群发'>群发</button>"
                "<button>发布笔记</button>"
                "<xhs-publish-btn submit-text='发布'></xhs-publish-btn>"
                "<script>const shadow=document.querySelector('xhs-publish-btn')"
                ".attachShadow({mode:'closed'});"
                "shadow.innerHTML='<button>发布</button>';"
                "window.__fixtureButton=shadow.querySelector('button');"
                "document.addEventListener('click',e=>window.__retargeted=e.target.tagName);"
                "</script>"
            )
            wx = weixin_mp.DESKTOP_EDITOR_RULE
            xhs = xiaohongshu.DESKTOP_EDITOR_RULE
            assert await page.locator(wx["final"][0]).count() == 1
            assert await page.locator(wx["blocked_final"][0]).count() == 1
            assert await page.locator(xhs["final"][0]).count() == 1
            assert await page.locator(xhs["blocked_final"][2]).count() == 1
            assert await page.locator("xhs-publish-btn").get_attribute("submit-text") == "发布"
            await page.evaluate("window.__fixtureButton.click()")
            assert await page.evaluate("window.__retargeted") == "XHS-PUBLISH-BTN"
        finally:
            await browser.close()


class _Page:
    def __init__(self, url: str = "") -> None:
        self.url = url
        self.visited: list[str] = []
        self._geo_desktop_editor_prepared = False

    async def goto(self, url: str, **_kwargs):
        self.visited.append(url)
        self.url = url
        return None

    async def wait_for_load_state(self, *_args, **_kwargs) -> None:
        return None


@pytest.mark.asyncio
async def test_smzdm_bootstrap_stops_before_external_draft_link(monkeypatch) -> None:
    async def fake_eval(*_args, **_kwargs):
        return "https://attacker.example/edit/stolen"

    async def no_sleep(*_args) -> None:
        return None

    monkeypatch.setattr(smzdm.bk, "eval_script", fake_eval)
    monkeypatch.setattr(smzdm.asyncio, "sleep", no_sleep)
    page = _Page()
    with pytest.raises(PlatformDownError, match="桌面真实浏览器输入尚未完成"):
        await smzdm.SmzdmPublisher().desktop_prepare_editor(
            page, Account(id=1, platform_code="smzdm")
        )
    assert page.visited == []


@pytest.mark.asyncio
async def test_smzdm_bootstrap_stops_before_own_edit_path(monkeypatch) -> None:
    async def fake_eval(*_args, **_kwargs):
        return "https://post.smzdm.com/edit/draft123"

    async def no_sleep(*_args) -> None:
        return None

    monkeypatch.setattr(smzdm.bk, "eval_script", fake_eval)
    monkeypatch.setattr(smzdm.asyncio, "sleep", no_sleep)
    page = _Page()
    with pytest.raises(PlatformDownError, match="桌面真实浏览器输入尚未完成"):
        await smzdm.SmzdmPublisher().desktop_prepare_editor(
            page, Account(id=1, platform_code="smzdm")
        )
    assert page.visited == []


@pytest.mark.asyncio
async def test_weixin_bootstrap_stops_before_authenticated_token(monkeypatch) -> None:
    publisher = weixin_mp.WeixinMpPublisher()
    page = _Page()

    async def token(_page) -> str:
        return "12345"

    async def body(_page, _timeout: float) -> bool:
        return True

    monkeypatch.setattr(publisher, "_extract_token", token)
    monkeypatch.setattr(publisher, "_wait_for_editor_body", body)
    with pytest.raises(PlatformDownError, match="桌面真实浏览器输入尚未完成"):
        await publisher.desktop_prepare_editor(page, Account(id=1, platform_code="weixin_mp"))
    assert page.visited == []


@pytest.mark.asyncio
async def test_prepared_editor_is_not_navigated_again(monkeypatch) -> None:
    page = _Page("https://post.smzdm.com/edit/draft123")
    page._geo_desktop_editor_prepared = True
    await smzdm.SmzdmPublisher().open_editor(page, Account(id=1, platform_code="smzdm"), None)
    await xiaohongshu.XiaohongshuPublisher().open_editor(
        page,
        Account(id=1, platform_code="xiaohongshu"),
        Article(id=1, title="安全测试", content="安全测试正文"),
    )
    await douyin.DouyinPublisher("article").open_editor(
        page, Account(id=1, platform_code="douyin_article"), None
    )
    assert page.visited == []


@pytest.mark.asyncio
async def test_weixin_dry_run_stops_before_unmigrated_cover_flow(monkeypatch) -> None:
    publisher = weixin_mp.WeixinMpPublisher()

    async def noop(*_args, **_kwargs) -> None:
        return None

    async def no_publish_button(_page, texts) -> bool:
        assert texts == ("发表",)
        return False

    for name in (
        "_fill_title", "_fill_body", "maybe_declare_ai", "_reassert_title",
    ):
        monkeypatch.setattr(publisher, name, noop)
    monkeypatch.setattr(publisher, "_has_action_button", no_publish_button)
    with pytest.raises(PlatformDownError, match="原生迁移"):
        await publisher.do_publish(
            _Page(),
            Account(id=1, platform_code="weixin_mp"),
            Article(id=1, title="测试", content="正文"),
            PublishOpts(dry_run=True, desktop_execution=True),
            None,
        )


@pytest.mark.asyncio
async def test_xhs_desktop_stops_before_unmigrated_image_flow(monkeypatch) -> None:
    publisher = xiaohongshu.XiaohongshuPublisher()

    async def upload(*_args) -> None:
        return None

    async def missing(*_args) -> bool:
        return False

    monkeypatch.setattr(publisher, "_gather_images", lambda _article: ["cover.png"])
    monkeypatch.setattr(publisher, "_upload_images", upload)
    monkeypatch.setattr(xiaohongshu.bk, "has_element", missing)
    with pytest.raises(PlatformDownError, match="原生迁移"):
        await publisher.do_publish(
            _Page(),
            Account(id=1, platform_code="xiaohongshu"),
            Article(id=1, title="测试", content="正文"),
            PublishOpts(dry_run=True, desktop_execution=True),
            None,
        )


@pytest.mark.asyncio
async def test_douyin_image_entry_cannot_pass_without_title(monkeypatch) -> None:
    publisher = douyin.DouyinPublisher("imagetext")

    async def noop(*_args) -> None:
        return None

    async def missing(*_args) -> bool:
        return False

    monkeypatch.setattr(publisher, "_gather_images", lambda _article: ["cover.png"])
    monkeypatch.setattr(publisher, "_open_imagetext_editor", noop)
    monkeypatch.setattr(publisher, "_upload_imagetext_images", noop)
    monkeypatch.setattr(douyin.bk, "has_element", missing)
    with pytest.raises(PlatformDownError, match="标题控件"):
        await publisher.do_publish(
            _Page(),
            Account(id=1, platform_code="douyin"),
            Article(id=1, title="测试", content="正文"),
            PublishOpts(dry_run=True, desktop_execution=True),
            None,
        )
