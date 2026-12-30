import os
from unittest.mock import AsyncMock, MagicMock

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import (
    ContentRejectedError, FormatRepairExhaustedError, LoginRequiredError, PlatformDownError, UnknownError,
)
from app.publish_protocol import SUBMIT_STATE_FINAL_STARTED
from app.publishers import tonghuashun as ths
from app.schemas import Account, Article, PublishOpts


ACCOUNT = Account(id=1, platform_code="tonghuashun")
ARTICLE = Article(title="财经观察", content="**市场数据**" + "正文" * 30)
HTML = "<p><strong>市场数据</strong>" + "正文" * 30 + "</p>"
DIRECT = "https://t.10jqka.com.cn/pid_123456789.shtml"
SHARE = "https://t.10jqka.com.cn/m/post/articleShare/articleshare.html?pid=123456789"


def control(count=1, text=""):
    element = MagicMock()
    element.filter.return_value = element
    element.count = AsyncMock(return_value=count)
    element.inner_text = AsyncMock(return_value=text)
    element.click = AsyncMock()
    return element


@pytest.fixture
def page(monkeypatch):
    browser = MagicMock(url=ths._HOME, _geo_desktop_editor_prepared=False)
    browser.goto = AsyncMock()
    browser.wait_for_load_state = AsyncMock()
    browser.login = control(0)
    browser.title = control()
    browser.title.fill = AsyncMock()
    browser.title.input_value = AsyncMock(return_value=ARTICLE.title)
    browser.editor = control()
    browser.editor.press = AsyncMock()
    browser.editor.evaluate = AsyncMock(return_value=True)
    browser.editor.inner_html = AsyncMock(return_value=HTML)
    browser.editor.locator.return_value = control(0)
    browser.submit = control(text="发布")
    browser.submit.is_enabled = AsyncMock(return_value=True)
    browser.links = control()
    browser.links.all = AsyncMock(return_value=[])
    browser.controls = {
        ths._LOGIN: browser.login,
        ",".join(ths._TITLE): browser.title,
        ",".join(ths._BODY): browser.editor,
        ths._BODY[0]: browser.editor,
        ",".join(ths._FINAL): browser.submit,
        "a[href*='pid_'], a[href*='pid=']": browser.links,
    }
    browser.locator.side_effect = browser.controls.__getitem__
    monkeypatch.setattr(ths, "render_publish_body_html", AsyncMock(return_value=HTML))
    return browser


@pytest.mark.asyncio
@pytest.mark.parametrize("url", ["https://upass.10jqka.com.cn/", ths._ORIGIN + "/login", ths._HOME])
async def test_login_redirect_or_visible_dialog_stops_before_writing(page, url):
    page.url = url
    page.login.count.return_value = int(url == ths._HOME)
    with pytest.raises(LoginRequiredError):
        await ths.TonghuashunPublisher().publish(page, ACCOUNT, ARTICLE, PublishOpts())
    page.goto.assert_awaited_once_with(ths._HOME, wait_until="commit", timeout=30000)
    page.title.fill.assert_not_awaited()
    page.submit.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_creator_home_enters_editor_and_dry_run_stops_before_checkpoint(page):
    entry = control()
    page.get_by_text.return_value = entry
    page.title.count.side_effect = [0, 1, 1]
    progress = AsyncMock()
    result = await ths.TonghuashunPublisher().publish(page, ACCOUNT, ARTICLE, PublishOpts(dry_run=True), progress)
    assert result.platform_post_id == "dry-run"
    entry.click.assert_awaited_once()
    page.title.fill.assert_awaited_once_with(ARTICLE.title)
    ths.render_publish_body_html.assert_awaited_once_with(page, ARTICLE.content)
    assert page.editor.evaluate.await_args.args[1] == HTML
    assert all(not event.args[1] for event in progress.await_args_list)
    page.submit.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_desktop_prepared_editor_uses_native_paste_without_navigation(page):
    page._geo_desktop_editor_prepared = True
    page.context.grant_permissions = AsyncMock()
    page.evaluate = AsyncMock()
    opts = PublishOpts(dry_run=True, desktop_execution=True)
    await ths.TonghuashunPublisher().publish(page, ACCOUNT, ARTICLE, opts)
    page.goto.assert_not_awaited()
    page.editor.press.assert_any_await("ControlOrMeta+v")
    page.submit.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_generic_editor_dom_range_and_ai_option(page, monkeypatch):
    page.controls[ths._BODY[0]] = control(0)
    page.controls[ths._BODY[1]] = control(0)
    page.controls[ths._BODY[2]] = page.editor
    page.editor.evaluate.side_effect = [False, True]
    declare = AsyncMock(return_value="clicked")
    monkeypatch.setattr(ths.bk, "try_declare_ai_generated", declare)
    publisher = ths.TonghuashunPublisher()
    opts = PublishOpts(dry_run=True, declare_ai_generated=True)
    await publisher.publish(page, ACCOUNT, ARTICLE, opts)
    assert publisher._body_write_result.strategy == "dom_range"
    assert page.editor.evaluate.await_args.args[1] == HTML
    declare.assert_awaited_once_with(page)
    page.submit.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_scheduled_article_cannot_be_submitted_immediately(page):
    with pytest.raises(ContentRejectedError, match="预约"):
        await ths.TonghuashunPublisher().do_publish(page, ACCOUNT, ARTICLE, PublishOpts(schedule_at="2030-01-01"))
    page.title.fill.assert_not_awaited()
    page.submit.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_unresolved_images_rejected_before_writing(page):
    article = Article(title=ARTICLE.title, content="![插图](inline://1)")
    with pytest.raises(ContentRejectedError):
        await ths.TonghuashunPublisher().do_publish(page, ACCOUNT, article, PublishOpts())
    page.title.fill.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("field", ["title", "body", "submit"])
async def test_failed_readback_or_ambiguous_button_blocks_submission(page, field):
    if field == "title":
        page.title.input_value.return_value = "旧标题"
    elif field == "body":
        page.editor.inner_html.return_value = "<p>旧内容</p>"
    else:
        page.submit.count.return_value = 2
    with pytest.raises((FormatRepairExhaustedError, PlatformDownError)):
        await ths.TonghuashunPublisher().publish(page, ACCOUNT, ARTICLE, PublishOpts(), AsyncMock())
    page.submit.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_optional_inline_and_cover_uploads(page, monkeypatch):
    article = ARTICLE.model_copy(update={
        "content": ARTICLE.content + "\n![插图](https://example.org/chart.png)",
        "inline_images": {"https://example.org/chart.png": "chart.png"}, "cover_local_path": "cover.png",
    })
    upload = AsyncMock()
    monkeypatch.setattr(ths.fk, "upload_files", upload)
    monkeypatch.setattr(ths.bk, "wait_image_preview", AsyncMock())
    page.editor.locator.return_value.nth.return_value.wait_for = AsyncMock()
    page.editor.inner_html.side_effect = [HTML, HTML + '<img src="https://example.org/chart.png">']
    await ths.TonghuashunPublisher().publish(page, ACCOUNT, article, PublishOpts(dry_run=True))
    assert [event.args[2] for event in upload.await_args_list] == [["chart.png"], ["cover.png"]]
    assert "chart.png" not in ths.render_publish_body_html.await_args.args[1]
    page.submit.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_write_readback_and_durable_checkpoint_precede_only_click(page, monkeypatch):
    events = []

    async def on_step(step, detail):
        if detail:
            page.title.input_value.assert_awaited_once()
            assert page.editor.inner_html.await_count == 2
            events.append(detail)

    async def click(**kwargs):
        events.append("click")
        page.url = DIRECT

    monkeypatch.setattr(ths.bk, "note_final_publish_click", lambda target: events.append("mark"))
    page.submit.click.side_effect = click
    result = await ths.TonghuashunPublisher().publish(page, ACCOUNT, ARTICLE, PublishOpts(), on_step)
    assert events == [SUBMIT_STATE_FINAL_STARTED, "mark", "click"]
    assert (result.platform_post_id, result.url) == ("123456789", DIRECT)


@pytest.mark.asyncio
@pytest.mark.parametrize("missing", [True, False])
async def test_missing_or_rejected_checkpoint_never_clicks(page, missing):
    callback = None if missing else AsyncMock(side_effect=RuntimeError("unavailable"))
    with pytest.raises(PlatformDownError, match="检查点"):
        await ths.TonghuashunPublisher()._submit_article_once(page, page.submit, ARTICLE, callback)
    page.submit.click.assert_not_awaited()


def article_link(url, text=ARTICLE.title):
    link = control(text=text)
    link.get_attribute = AsyncMock(return_value=url)
    link.locator.return_value = control(0)
    return link


@pytest.mark.asyncio
async def test_only_fresh_matching_article_link_counts(page):
    page.links.all.side_effect = [[], [article_link("/pid_123456789.shtml"), article_link("/pid_999.shtml", "其他")]]
    result = await ths.TonghuashunPublisher()._submit_article_once(page, page.submit, ARTICLE, AsyncMock(), timeout=0)
    assert (result.platform_post_id, result.url) == ("123456789", DIRECT)


@pytest.mark.asyncio
@pytest.mark.parametrize("scenario", ["missing", "stale", "ambiguous", "unrelated", "click_timeout"])
async def test_unknown_result_preserves_submit_state_and_never_retries(page, scenario):
    if scenario == "stale":
        page.links.all.return_value = [article_link(DIRECT)]
    elif scenario == "ambiguous":
        page.links.all.side_effect = [[], [article_link(DIRECT), article_link("/pid_999.shtml")]]
    elif scenario == "unrelated":
        page.links.all.side_effect = [[], [article_link(DIRECT, "查看原文")]]
    elif scenario == "click_timeout":
        page.submit.click.side_effect = TimeoutError()
    publisher = ths.TonghuashunPublisher()
    checkpoint = AsyncMock()
    for _ in range(2):
        with pytest.raises(UnknownError) as exc:
            await publisher._submit_article_once(page, page.submit, ARTICLE, checkpoint, timeout=0)
        assert exc.value.detail == SUBMIT_STATE_FINAL_STARTED
    page.submit.click.assert_awaited_once()
    checkpoint.assert_awaited_once()


@pytest.mark.parametrize("url", [DIRECT, DIRECT + "?from=share", SHARE, SHARE + "&source=web"])
def test_article_urls(url):
    assert ths._article_evidence(url) == ("123456789", url)


@pytest.mark.parametrize("url", [
    ths._HOME, ths._HOME + "?pid=123", DIRECT + ".fake", DIRECT.replace("123456789", "1"),
    DIRECT.replace("123456789", "1" * 41), DIRECT.replace("https:", "http:"),
    DIRECT.replace("t.10jqka", "upass.10jqka"), DIRECT.replace(".cn/", ".cn.example.org/"),
    SHARE + "&pid=888", SHARE + "abc", DIRECT + "?pid=999",
])
def test_invalid_article_urls(url):
    assert ths._article_evidence(url) == ("", "")


@pytest.mark.asyncio
async def test_link_appearing_during_checkpoint_is_not_treated_as_new_publish(page):
    async def checkpoint(*_args):
        page.links.all.return_value = [article_link(DIRECT)]

    pub = ths.TonghuashunPublisher()
    with pytest.raises(UnknownError) as exc:
        await pub._submit_article_once(page, page.submit, ARTICLE, checkpoint, timeout=0)
    assert exc.value.detail == SUBMIT_STATE_FINAL_STARTED
