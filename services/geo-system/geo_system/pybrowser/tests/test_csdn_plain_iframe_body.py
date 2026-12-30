from __future__ import annotations

import asyncio
import re
from unittest.mock import ANY, AsyncMock, call

import pytest

from app.api.publish import _FinalSubmitLatch, _checkpoint_unknown_result
from app.desktop_agents import _content_fingerprint
from app.errors import (
    ErrorCode,
    FormatRepairExhaustedError,
    PlatformDownError,
    UnknownError,
    code_of,
)
from app.publishers import csdn
from app.publishers.csdn import CsdnPublisher
from app.publishers import browserkit as bk
from app.schemas import Account, Article, PublishOpts


class _BodyLocator:
    def __init__(self, frame: "_Frame") -> None:
        self.frame = frame
        self.first = self

    async def count(self) -> int:
        return 1

    async def evaluate(self, _script: str) -> str:
        return "body"

    async def inner_text(self, timeout: int = 0) -> str:
        del timeout
        return self.frame.text

    async def inner_html(self, timeout: int = 0) -> str:
        del timeout
        return self.frame.html


class _Frame:
    def __init__(self) -> None:
        self.html = ""
        self.text = ""

    async def evaluate(self, script: str, arg: object = None) -> object:
        if "document.querySelector(args[0])" in script:
            self.html = str(arg[1] if isinstance(arg, list) else "")
            self.text = "CSDN iframe 正文回读内容"
            return True
        return None

    def locator(self, selector: str) -> _BodyLocator:
        assert selector in {'[data-geo-csdn-body="1"]', "body"}
        return _BodyLocator(self)


def _editor(frame: _Frame, *, priority: str = "dedicated") -> csdn.fk.DetectedEditor:
    selector = '[data-geo-csdn-body="1"]'
    return csdn.fk.DetectedEditor(
        kind="ckeditor",
        selector=selector,
        priority=priority,
        frame_scope="iframe",
        tag_name="body",
        locator=frame.locator(selector),
        root=frame,
    )


class _IframeHandle:
    def __init__(self, frame: _Frame) -> None:
        self.frame = frame

    async def content_frame(self) -> _Frame:
        return self.frame


class _TitleLocator:
    first: "_TitleLocator"

    def __init__(self) -> None:
        self.first = self

    async def count(self) -> int:
        return 1

    async def evaluate(self, _script: str) -> str:
        return "textarea"

    async def input_value(self, timeout: int = 0) -> str:
        del timeout
        return "CSDN 安全测试标题"


class _Page:
    def __init__(self) -> None:
        self.frame = _Frame()

    async def wait_for_selector(self, selector: str, **_kwargs: object) -> _IframeHandle:
        assert selector == "iframe.cke_wysiwyg_frame"
        return _IframeHandle(self.frame)

    async def evaluate(self, script: str, *args: object) -> object:
        # Force CSDN's supported iframe-body fallback instead of CKEDITOR.setData.
        if "window.CKEDITOR" in script:
            return False
        if "data-geo-content-state" in script:
            return []
        if "document.querySelectorAll('img,[role=\"img\"]" in script:
            return []
        return None

    def locator(self, selector: str) -> _TitleLocator:
        assert selector == "#txtTitle"
        return _TitleLocator()

    def frame_locator(self, selector: str) -> _Frame:
        assert selector == "iframe.cke_wysiwyg_frame"
        return self.frame

    async def reload(self, **kwargs: object) -> None:
        assert kwargs == {"wait_until": "commit", "timeout": 30000}


@pytest.mark.asyncio
async def test_csdn_writes_and_fingerprints_plain_iframe_body_without_legacy_class(
    monkeypatch,
) -> None:
    page = _Page()
    publisher = CsdnPublisher()
    monkeypatch.setattr(
        publisher, "_resolve_body_editor", AsyncMock(return_value=_editor(page.frame))
    )
    article = Article(
        id=18,
        title="CSDN 安全测试标题",
        content="## CSDN iframe 正文回读内容\n\n这是无需 cke_editable class 的正文。",
    )

    await publisher._fill_body(page, article)  # noqa: SLF001 focused contract test

    assert "CSDN iframe 正文回读内容" in page.frame.html
    assert 'class="cke_editable"' not in page.frame.html
    digest = await _content_fingerprint(page, "csdn", article.id)
    assert len(digest) == 64


@pytest.mark.asyncio
async def test_csdn_reuses_uploaded_images_after_first_clear_fails(monkeypatch) -> None:
    page = _Page()
    publisher = CsdnPublisher()
    monkeypatch.setattr(
        publisher, "_resolve_body_editor", AsyncMock(return_value=_editor(page.frame))
    )
    upload = AsyncMock(return_value='<p>正文</p><img src="https://img.csdnimg.cn/a.png" />')
    monkeypatch.setattr(publisher, "_upload_and_rewrite_images", upload)
    clears = 0

    async def evaluate(_page, _selector, *, default, _func, _arg):
        nonlocal clears
        if _func == csdn._SET_DATA_JS and _arg == "":
            clears += 1
            if clears == 1:
                raise TimeoutError("clear response lost")
            return True
        if _func == csdn._SET_MODEL_HTML_JS:
            return True
        if "window.CKEDITOR" in _func:
            return True
        return default

    monkeypatch.setattr(csdn.bk, "eval_script", evaluate)
    await publisher._fill_body(page, Article(title="标题", content="## 正文\n\n内容"))

    assert upload.await_count == 1
    assert clears == 2
    assert publisher._body_write_result.dispatched is True
    assert publisher._body_write_result.strategy == "iframe_model_html"


@pytest.mark.asyncio
async def test_csdn_uncertain_model_write_never_writes_iframe_again(monkeypatch) -> None:
    page = _Page()
    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_resolve_body_editor", AsyncMock(return_value=_editor(page.frame)))
    monkeypatch.setattr(csdn, "render_publish_body_html", AsyncMock(return_value="<p>正文内容</p>"))
    monkeypatch.setattr(publisher, "_upload_and_rewrite_images", AsyncMock(return_value="<p>正文内容</p>"))
    iframe_write = AsyncMock(side_effect=AssertionError("second write after uncertain model result"))
    monkeypatch.setattr(csdn, "_frame_eval", iframe_write)

    model_calls = 0

    async def evaluate(_page, _selector, *, default, _func, _arg):
        nonlocal model_calls
        if _func == csdn._SET_DATA_JS and _arg == "":
            return True
        if _func == csdn._SET_MODEL_HTML_JS:
            model_calls += 1
            return False  # setHtml may have succeeded before change notification failed
        if "typeof e.setData" in _func:
            return False
        if "typeof editable.setHtml" in _func:
            return True
        return default

    monkeypatch.setattr(csdn.bk, "eval_script", evaluate)
    with pytest.raises(FormatRepairExhaustedError, match="正文写入未确认"):
        await publisher._fill_body(page, Article(title="标题", content="## 正文\n\n内容"))
    assert model_calls == 1
    iframe_write.assert_not_awaited()


@pytest.mark.asyncio
async def test_csdn_missing_model_preselects_one_iframe_body_write(monkeypatch) -> None:
    page = _Page()
    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_resolve_body_editor", AsyncMock(return_value=_editor(page.frame)))
    monkeypatch.setattr(csdn, "render_publish_body_html", AsyncMock(return_value="<p>正文内容</p>"))
    monkeypatch.setattr(publisher, "_upload_and_rewrite_images", AsyncMock(return_value="<p>正文内容</p>"))
    model_write = AsyncMock(side_effect=AssertionError("unavailable model writer selected"))

    async def evaluate(_page, _selector, *, default, _func, _arg):
        if _func == csdn._SET_MODEL_HTML_JS:
            await model_write()
        if "window.CKEDITOR" in _func:
            return False
        return default

    monkeypatch.setattr(csdn.bk, "eval_script", evaluate)
    await publisher._fill_body(page, Article(title="标题", content="## 正文\n\n内容"))
    assert publisher._body_write_result.strategy == "iframe_body_html"
    assert "正文内容" in page.frame.html
    model_write.assert_not_awaited()


@pytest.mark.asyncio
async def test_csdn_unavailable_model_is_skipped_after_prewrite_clear_failure(monkeypatch) -> None:
    page = _Page()
    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_resolve_body_editor", AsyncMock(return_value=_editor(page.frame)))
    monkeypatch.setattr(csdn, "render_publish_body_html", AsyncMock(return_value="<p>正文内容</p>"))
    monkeypatch.setattr(publisher, "_upload_and_rewrite_images", AsyncMock(return_value="<p>正文内容</p>"))
    clear_count = 0
    model_write = AsyncMock(side_effect=AssertionError("unavailable model writer selected"))

    async def evaluate(_page, _selector, *, default, _func, _arg):
        nonlocal clear_count
        if _func == csdn._SET_DATA_JS and _arg == "":
            clear_count += 1
            if clear_count == 1:
                raise TimeoutError("clear result uncertain before body write")
            return True
        if _func == csdn._SET_MODEL_HTML_JS:
            await model_write()
        if "typeof e.setData" in _func:
            return True
        if "typeof editable.setHtml" in _func:
            return False
        return default

    monkeypatch.setattr(csdn.bk, "eval_script", evaluate)
    await publisher._fill_body(page, Article(title="标题", content="## 正文\n\n内容"))
    assert clear_count == 2
    assert publisher._body_write_result.strategy == "iframe_body_html"
    model_write.assert_not_awaited()


@pytest.mark.asyncio
async def test_csdn_missing_or_failed_image_stops_before_body_write(monkeypatch) -> None:
    publisher = CsdnPublisher()
    upload = AsyncMock(return_value="")
    monkeypatch.setattr(publisher, "_upload_inline_image", upload)

    with pytest.raises(PlatformDownError, match="缺少可上传的本地文件"):
        await publisher._upload_and_rewrite_images(
            object(), '<p>正文</p><img src="asset://missing.png" />', {}
        )
    upload.assert_not_awaited()

    with pytest.raises(PlatformDownError, match="上传结果不确定"):
        await publisher._upload_and_rewrite_images(
            object(), '<p>正文</p><img src="asset://missing.png" />',
            {"asset://missing.png": "/tmp/image.png"},
        )
    upload.assert_awaited_once()


@pytest.mark.asyncio
async def test_csdn_desktop_rewritten_image_path_uses_downloaded_asset(monkeypatch, tmp_path) -> None:
    publisher = CsdnPublisher()
    local = tmp_path / "asset-9.png"
    local.write_bytes(b"test image")
    source_ref = "https://assets.example.com/original-image.png"
    cdn = "https://img-blog.csdnimg.cn/uploaded-image.png"
    upload = AsyncMock(return_value=cdn)
    monkeypatch.setattr(publisher, "_upload_inline_image", upload)

    # The desktop coordinator replaces the source_ref in article.content,
    # but leaves inline_images keyed by the original source_ref.
    html = f'<p>正文</p><img src="{local}" />'
    result = await publisher._upload_and_rewrite_images(
        object(), html, {source_ref: str(local)}
    )

    upload.assert_awaited_once_with(ANY, str(local))
    assert f'src="{cdn}"' in result
    assert str(local) not in result

    upload.reset_mock()
    with pytest.raises(PlatformDownError, match="缺少可上传的本地文件"):
        await publisher._upload_and_rewrite_images(
            object(), '<img src="/tmp/unlisted-asset.png" />',
            {source_ref: str(local)},
        )
    upload.assert_not_awaited()


@pytest.mark.asyncio
async def test_csdn_ambiguous_paste_never_reuploads(monkeypatch, tmp_path) -> None:
    publisher = CsdnPublisher()
    image = tmp_path / "image.png"
    image.write_bytes(b"image")
    dispatched = 0

    async def frame_eval(_frame, js, _arg):
        nonlocal dispatched
        if js == csdn._MARK_SEEN_JS:
            return True
        if js == csdn._PASTE_JS:
            dispatched += 1
            return None
        raise AssertionError("unexpected image read")

    monkeypatch.setattr(csdn, "_frame_eval", frame_eval)
    assert await publisher._upload_inline_image(object(), str(image)) == ""
    assert dispatched == 1


@pytest.mark.asyncio
async def test_csdn_resolver_prefers_dedicated_ckeditor_frame(monkeypatch) -> None:
    publisher = CsdnPublisher()
    page = _Page()
    dedicated = _editor(page.frame)

    resolver = AsyncMock(return_value=dedicated)
    monkeypatch.setattr(csdn.fk, "resolve_body_editor", resolver)

    resolved = await publisher._resolve_body_editor(page, timeout=3.0)  # noqa: SLF001

    assert resolved is dedicated
    resolver.assert_awaited_once_with(
        page,
        ("body.cke_editable", "body"),
        timeout=0,
        marker="data-geo-csdn-body",
    )


@pytest.mark.asyncio
async def test_csdn_resolver_falls_back_to_detected_child_frame(monkeypatch) -> None:
    publisher = CsdnPublisher()
    frame = _Frame()
    fallback = _editor(frame, priority="framework")

    class Page:
        async def wait_for_selector(self, *_args, **_kwargs):
            raise TimeoutError("dedicated iframe absent")

    resolver = AsyncMock(return_value=fallback)
    monkeypatch.setattr(csdn.fk, "resolve_body_editor", resolver)

    resolved = await publisher._resolve_body_editor(Page(), timeout=2.0)  # noqa: SLF001

    assert resolved is fallback
    resolver.assert_awaited_once_with(
        ANY, (), timeout=2.0, marker="data-geo-csdn-body"
    )


@pytest.mark.asyncio
@pytest.mark.parametrize("candidate_kind", ("unsafe_main", "none"))
async def test_csdn_rejects_title_comment_or_missing_candidate_before_body_write(
    monkeypatch,
    candidate_kind: str,
) -> None:
    publisher = CsdnPublisher()
    root = _Frame()
    unsafe = csdn.fk.DetectedEditor(
        kind="contenteditable",
        selector='[data-geo-csdn-body="1"]',
        priority="accessible_semantics",
        frame_scope="main",
        tag_name="div",
        locator=root.locator("body"),
        root=root,
    )

    class Page:
        async def wait_for_selector(self, *_args, **_kwargs):
            raise TimeoutError("dedicated iframe absent")

    candidate = unsafe if candidate_kind == "unsafe_main" else None
    monkeypatch.setattr(
        csdn.fk, "resolve_body_editor", AsyncMock(return_value=candidate)
    )
    execute = AsyncMock(side_effect=AssertionError("body write started"))
    monkeypatch.setattr(csdn.bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="未出现或不安全"):
        await publisher._fill_body(
            Page(), Article(title="安全拒绝候选", content="这是足够长的正文内容。" * 8)
        )

    execute.assert_not_awaited()






@pytest.mark.asyncio
async def test_csdn_body_repair_exhaustion_has_structure_only_diagnostics(
    monkeypatch,
) -> None:
    publisher = CsdnPublisher()

    async def resolve(*_args: object, **_kwargs: object) -> csdn.fk.DetectedEditor:
        return _editor(_Frame())

    async def exhausted(**_kwargs: object) -> bk.BodyWriteResult:
        return bk.BodyWriteResult(
            strategy="insert_html",
            capability="rich",
            expected_structure=bk.StructureSummary(text_length=120, heading=1, bold=1),
            actual_structure=bk.StructureSummary(text_length=80),
            text_coverage=2 / 3,
            format_preserved=False,
            draft_reloaded=False,
            reason="format_repair_exhausted",
        )

    monkeypatch.setattr(publisher, "_resolve_body_editor", resolve)
    monkeypatch.setattr(csdn.bk, "execute_body_write_repair", exhausted)

    with pytest.raises(FormatRepairExhaustedError) as caught:
        await publisher._fill_body(
            object(),
            Article(
                title="CSDN 格式修复耗尽",
                content="## 标题\n\n这是足够长的 **正文**，用于验证格式修复耗尽诊断。",
            ),
        )

    validation = caught.value.format_validation
    assert validation["strategy"] == "insert_html"
    assert validation["expected_structure"].heading == 1
    assert validation["actual_structure"].heading == 0
    assert validation["format_preserved"] is False
    assert validation["draft_reloaded"] is False
    assert "正文" not in caught.value.detail




_CHROMIUM_RICH_MARKDOWN = """# 独立文章标题

## CSDN Chromium 小标题

这是用于真实 iframe 写入和草稿重载验证的 **加粗正文**。

- 列表一
- 列表二

> 这是引用内容

```python
print("csdn")
```
"""










@pytest.mark.asyncio
@pytest.mark.parametrize("failure", ("ambiguous_click", "result_timeout"))
async def test_csdn_post_checkpoint_ambiguous_outcome_is_unknown_without_second_submit(
    monkeypatch,
    failure: str,
) -> None:
    publisher = CsdnPublisher()
    button = AsyncMock()
    if failure == "ambiguous_click":
        async def click_after_trial(*_args: object, trial: bool = False, **_kwargs: object) -> None:
            if not trial:
                raise TimeoutError("click delivery unknown")

        button.click.side_effect = click_after_trial
    checkpoints: list[tuple[str, str]] = []

    async def sink(step: str, detail: str = "") -> None:
        checkpoints.append((step, detail))

    latch = _FinalSubmitLatch(sink)

    async def noop(*_args: object, **_kwargs: object) -> None:
        return None

    async def no_match(*_args: object, **_kwargs: object) -> bool:
        return False

    async def no_text(*_args: object, **_kwargs: object) -> str:
        return ""

    async def wait_forever(*_args: object, **_kwargs: object) -> object:
        await asyncio.Event().wait()

    async def eval_script(
        _page: object,
        script: str | None,
        *,
        default: object,
        _func: str | None = None,
        _arg: object = None,
    ) -> object:
        del default, _arg
        del _func
        if script == "location.href":
            return ""
        return False

    class Clock:
        def __init__(self) -> None:
            self.values = iter((0.0, 91.0))

        def time(self) -> float:
            return next(self.values)

    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=button))
    monkeypatch.setattr(publisher, "_dismiss_overlays", noop)
    monkeypatch.setattr(publisher, "_click_by_texts", no_match)
    monkeypatch.setattr(publisher, "_body_matches", no_match)
    monkeypatch.setattr(publisher, "_article_href_on_page", no_text)
    monkeypatch.setattr(publisher, "_extract_article_url", no_text)
    monkeypatch.setattr(publisher, "_publish_stuck_hint", no_text)
    monkeypatch.setattr(csdn.bk, "wait_response", wait_forever)
    monkeypatch.setattr(csdn.bk, "eval_script", eval_script)
    monkeypatch.setattr(csdn.asyncio, "sleep", noop)
    if failure == "result_timeout":
        monkeypatch.setattr(csdn.asyncio, "get_running_loop", Clock)

    try:
        with pytest.raises(UnknownError, match="禁止自动重试") as caught:
            await publisher._click_publish_and_extract(
                object(), "CSDN 结果未知测试", latch.emit
            )
    finally:
        # Ensure the pending local response fake is collected even if an
        # assertion changes the exercised branch.
        await asyncio.sleep(0)

    result = _checkpoint_unknown_result(latch, error_code=code_of(caught.value))
    assert result is not None
    assert result.error_code == ErrorCode.UNKNOWN
    assert "禁止自动重试" in result.error_detail
    assert button.click.await_args_list == [
        call(timeout=5000, trial=True), call(timeout=5000),
    ]
    assert checkpoints == [("提交 CSDN 最终发布", "final_submit_started")]


@pytest.mark.asyncio
async def test_csdn_blocked_button_stops_before_final_checkpoint(monkeypatch) -> None:
    publisher = CsdnPublisher()
    button = AsyncMock()
    button.click.side_effect = TimeoutError("button blocked")
    checkpoints: list[tuple[str, str]] = []

    async def sink(step: str, detail: str = "") -> None:
        checkpoints.append((step, detail))

    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=button))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock())
    listener = AsyncMock(side_effect=AssertionError("final request listener started"))
    monkeypatch.setattr(csdn, "_wait_final_publish_save_response", listener)

    with pytest.raises(PlatformDownError, match="发布按钮不可操作"):
        await publisher._click_publish_and_extract(object(), "", _FinalSubmitLatch(sink).emit)

    button.click.assert_awaited_once_with(timeout=5000, trial=True)
    listener.assert_not_awaited()
    assert checkpoints == []


@pytest.mark.asyncio
async def test_csdn_publish_dry_run_stops_at_control_without_body_readback(
    monkeypatch,
) -> None:
    """Public publish dry-run must stop before saveArticle listeners or any final click."""
    publisher = CsdnPublisher()
    events: list[str] = []
    expected_html = (
        "<h2>CSDN 结构标题</h2>"
        "<p><strong>完整正文回读内容</strong></p>"
        "<ul><li>列表一</li><li>列表二</li></ul>"
    )

    class Body:
        @property
        def first(self):
            return self

        async def inner_html(self, timeout: int = 0) -> str:
            assert timeout == 2000
            events.append("iframe-structure-readback")
            return expected_html

    class Frame:
        def locator(self, selector: str) -> Body:
            assert selector == '[data-geo-csdn-body="1"]'
            return Body()

    class Page:
        _geo_desktop_editor_prepared = True

    class PublishControl:
        async def click(self, **_kwargs: object) -> None:
            raise AssertionError("dry-run clicked the final publish control")

    async def dismiss(*_args, **_kwargs) -> None:
        events.append("dismiss")

    async def guard(*_args, **_kwargs) -> None:
        events.append("guard")

    async def fill_title(*_args, **_kwargs) -> None:
        events.append("title")

    async def fill_body(*_args, **_kwargs) -> None:
        events.append("body")
        publisher._expected_body_html = expected_html  # noqa: SLF001

    async def fill_tags(*_args, **_kwargs) -> None:
        events.append("tags")

    async def find_publish_control(*_args, **_kwargs) -> PublishControl:
        events.append("publish-control-validated")
        return PublishControl()

    async def forbidden_final_path(*_args, **_kwargs):
        raise AssertionError("dry-run entered the save/publish path")

    async def resolve_final(*_args, **_kwargs) -> csdn.fk.DetectedEditor:
        events.append("fresh-editor-resolved")
        return _editor(Frame())

    wait_response = AsyncMock(side_effect=AssertionError("saveArticle listener installed"))
    synthetic_click = AsyncMock(side_effect=AssertionError("synthetic final click attempted"))
    monkeypatch.setattr(publisher, "_dismiss_overlays", dismiss)
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", guard)
    monkeypatch.setattr(publisher, "_fill_title", fill_title)
    monkeypatch.setattr(publisher, "_fill_body", fill_body)
    monkeypatch.setattr(publisher, "_fill_tags", fill_tags)
    monkeypatch.setattr(publisher, "_find_publish_button", find_publish_control)
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolve_final)
    monkeypatch.setattr(publisher, "_click_publish_and_extract", forbidden_final_path)
    monkeypatch.setattr(csdn.bk, "wait_response", wait_response)
    # All reversible setup that normally evaluates page JS is stubbed above, so any
    # eval here would be CSDN's synthetic irreversible publish click.
    monkeypatch.setattr(csdn.bk, "eval_script", synthetic_click)

    result = await publisher.publish(
        Page(),
        Account(id=7, platform_code="csdn"),
        Article(
            title="CSDN dry-run 离线安全测试",
            content="这是一段足够长的 CSDN 离线 dry-run 测试正文，用于验证发布控件定位完成后安全返回，且不会产生任何网络保存动作。",
            keywords=["Python"],
        ),
        PublishOpts(dry_run=True),
    )

    assert result.platform_post_id == "dry-run"
    assert events == [
        "dismiss",
        "guard",
        "title",
        "body",
        "tags",
        "publish-control-validated",
    ]
    wait_response.assert_not_awaited()
    synthetic_click.assert_not_awaited()


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
