"""Exercise the candidate upload against two independent page upload areas."""

from __future__ import annotations

import base64
from io import BytesIO
import time
from unittest.mock import AsyncMock

import pytest
from PIL import Image

from app.errors import PlatformDownError
from app.publishers import toutiao as toutiao_mod
from app.publishers.page_rules import load_toutiao_page_rules
from app.publishers.toutiao import ToutiaoPublisher, _same_rendered_image
from app.publishers.toutiao_candidate_upload import CandidateUploadSurface


_IMAGE = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/lFoAAAAASUVORK5CYII="
)
_SOURCE = "https://p3-sign.toutiaoimg.com/candidate.png"
_OTHER = "https://p3-sign.toutiaoimg.com/other.png"
_TRANSFORMED = "https://p3-sign.toutiaoimg.com/transformed.png"
_other_buffer = BytesIO()
Image.new("RGB", (1, 1), (255, 0, 0)).save(_other_buffer, format="PNG")
_OTHER_IMAGE = _other_buffer.getvalue()


def _modal_surface_rules() -> dict[str, str]:
    """Keep generic modal safety cases separate from the surveyed drawer layout."""
    return {
        "overlay_locator": ".byte-modal:visible, .byte-dialog:visible, [role='dialog']:visible",
        "file_input_locator": (
            ".byte-modal:visible input[type='file'][accept*='image'], "
            ".byte-dialog:visible input[type='file'][accept*='image'], "
            "[role='dialog']:visible input[type='file'][accept*='image']"
        ),
    }


def test_candidate_cover_uniform_sample_allows_ui_dimming_but_rejects_wrong_image() -> None:
    def screenshot(rgb: tuple[int, int, int]) -> bytes:
        output = BytesIO()
        Image.new("RGB", (160, 90), rgb).save(output, format="PNG")
        return output.getvalue()

    preview = screenshot((232, 237, 242))
    assert _same_rendered_image(preview, screenshot((206, 214, 224)), preview)
    assert not _same_rendered_image(preview, screenshot((255, 0, 0)), preview)


@pytest.mark.asyncio
async def test_candidate_focus_appends_after_image_without_replacing_it() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, f"""
                <div class='ProseMirror' contenteditable='true'>
                  <p>前文</p><p><img src='{_SOURCE}'></p>
                </div>
            """)
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules()  # noqa: SLF001
            publisher._desktop_execution = True  # noqa: SLF001
            await publisher._focus_editor(page)  # noqa: SLF001
            await page.keyboard.type("后续")
            assert await page.locator(".ProseMirror img").count() == 1
            assert "后续" in await page.locator(".ProseMirror").inner_text()
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("second_source,expected", [(_SOURCE, True), (_OTHER, False)])
async def test_candidate_readback_collapses_only_matching_editor_image_mask(
    second_source: str, expected: bool,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, f"""
                <div class='ProseMirror' contenteditable='true'>
                  <h1>标题</h1><p>前文</p>
                  <div><templ><img src='{_SOURCE}'></templ>
                    <mask><span>图片操作</span><p><img src='{second_source}'></p></mask>
                  </div>
                  <p>后文</p><p><br></p>
                </div>
            """)
            publisher = ToutiaoPublisher()
            html = await publisher._candidate_readback_html(page)  # noqa: SLF001
            if expected:
                assert isinstance(html, str)
                assert html.count("<img") == 1
                assert "<mask" not in html
                assert "后文" in html
                assert not html.endswith("<p><br></p>")
            else:
                assert html is None
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("extra", [
    "<templ>真实说明<img src='https://p3-sign.toutiaoimg.com/candidate.png'></templ>",
    "<templ><img src='https://p3-sign.toutiaoimg.com/candidate.png'></templ>",
])
async def test_candidate_readback_rejects_text_inside_image_template(
    extra: str,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            if "真实说明" not in extra:
                extra = extra.replace("<templ>", "<templ><span contenteditable='true'>说明</span>")
            page = await _page(browser, f"""
                <div class='ProseMirror' contenteditable='true'>
                      <div>{extra}<mask><img src='{_SOURCE}'></mask></div>
                </div>
            """)
            publisher = ToutiaoPublisher()
            assert await publisher._candidate_readback_html(page) is None  # noqa: SLF001
        finally:
            await browser.close()


async def _page(browser, html: str):
    page = await browser.new_page()

    async def serve(route):
        payload = _OTHER_IMAGE if route.request.url.endswith("/other.png") else _IMAGE
        await route.fulfill(status=200, content_type="image/png", body=payload)

    await page.route("**/candidate.png", serve)
    await page.route("**/other.png", serve)
    await page.route("**/transformed.png", serve)
    await page.set_content(html)
    return page


def _cover_html(*, final_source: str = _SOURCE, old_cover: bool = False,
                extra_input: bool = False, drag_input: bool = False,
                thumbnail_delay_ms: int = 0) -> str:
    prior = f"<img src='{_SOURCE}'>" if old_cover else ""
    extra = "<input type='file' accept='image/png'>" if extra_input else ""
    drag = "<div class='upload-handler-drag'><input id='drag-file' type='file' accept='image/png'></div>" if drag_input else ""
    return f"""
        <button class='article-cover-add' onclick="document.querySelector('#drawer').style.display='block'">+</button>
        <div class='article-cover-images'>{prior}</div>
        <div id='drawer' class='byte-drawer' style='display:none'>封面上传
          <div class='btn-upload-handle upload-handler'>
            <input id='cover-file' type='file' accept='image/png'
              onchange="document.querySelector('#preview').src='{_SOURCE}'">
            {extra}
          </div>
          {drag}
          <img id='preview'>
          <button onclick="document.querySelector('#drawer').style.display='none';
            setTimeout(()=>document.querySelector('.article-cover-images').innerHTML='&lt;img src=&quot;{final_source}&quot;&gt;', {thumbnail_delay_ms})">确定</button>
        </div>
    """


@pytest.mark.asyncio
@pytest.mark.parametrize("final_source,thumbnail_delay_ms", [
    (_SOURCE, 0), (_SOURCE, 350), (_TRANSFORMED, 0), (_OTHER, 0),
])
async def test_candidate_cover_requires_this_drawer_preview_and_thumbnail(
    tmp_path, monkeypatch: pytest.MonkeyPatch, final_source: str,
    thumbnail_delay_ms: int,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await _page(browser, _cover_html(
                final_source=final_source,
                thumbnail_delay_ms=thumbnail_delay_ms,
            ))
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules()  # noqa: SLF001
            monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=True))
            sample = tmp_path / "cover.png"
            sample.write_bytes(_IMAGE)
            if final_source != _OTHER:
                assert await publisher._upload_cover(page, str(sample))
            else:
                with pytest.raises(PlatformDownError, match="缩略图或账号身份未确认"):
                    await publisher._upload_cover(page, str(sample))
            assert await page.locator("#cover-file").evaluate("el => el.files.length") == 1
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("old_cover,extra_input", [(True, False), (False, True)])
async def test_candidate_cover_stops_before_wrong_or_duplicate_upload(
    tmp_path, monkeypatch: pytest.MonkeyPatch, old_cover: bool, extra_input: bool,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, _cover_html(old_cover=old_cover, extra_input=extra_input))
            if old_cover:
                await page.locator(".article-cover-images img").evaluate("el => el.decode()")
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules()  # noqa: SLF001
            monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=True))
            sample = tmp_path / "cover.png"
            sample.write_bytes(_IMAGE)
            with pytest.raises(PlatformDownError):
                await publisher._upload_cover(page, str(sample))
            assert await page.locator("#cover-file").evaluate("el => el.files.length") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_uses_reviewed_button_when_drawer_has_drag_input(
    tmp_path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, _cover_html(drag_input=True))
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules()  # noqa: SLF001
            monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=True))
            sample = tmp_path / "cover.png"
            sample.write_bytes(_IMAGE)
            assert await publisher._upload_cover(page, str(sample))
            assert await page.locator("#cover-file").evaluate("el => el.files.length") == 1
            assert await page.locator("#drag-file").evaluate("el => el.files.length") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_scoped_input_survives_desktop_browser_gate(tmp_path) -> None:
    from app.desktop_agents import GatedBrowserObject

    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, _cover_html(drag_input=True))

            class Gate:
                def __init__(self):
                    self.page = page
                    self.writes = []

                def set_expected_target(self, _selector):
                    return None

                async def before_write(self, name, _args, _target):
                    self.writes.append(name)

                async def after_write(self):
                    return None

            gate = Gate()
            guarded = GatedBrowserObject(page, gate)
            rules = load_toutiao_page_rules()["fields"]["cover"]
            surface = CandidateUploadSurface(
                guarded, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator(".article-cover-add").click()
            await surface.capture()
            sample = tmp_path / "cover.png"
            sample.write_bytes(_IMAGE)
            await surface.set_file(str(sample))
            assert await page.locator("#cover-file").evaluate("el => el.files.length") == 1
            assert await page.locator("#drag-file").evaluate("el => el.files.length") == 0
            assert "set_input_files" in gate.writes
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_body_surface_rejects_old_modal_and_other_area_preview(tmp_path) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, f"""
                <div class='byte-modal'>正文上传
                  <input id='body-file' type='file' accept='image/png'>
                  <button>确定</button></div>
                <div class='byte-drawer'>封面上传<img src='{_SOURCE}'></div>
            """)
            rules = _modal_surface_rules()
            surface = CandidateUploadSurface(
                page, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            with pytest.raises(PlatformDownError, match="已有弹层"):
                await surface.require_absent()
            await page.locator(".byte-modal").evaluate("el => el.style.display='none'")
            await surface.require_absent()
            await page.locator(".byte-modal").evaluate("el => el.style.display='block'")
            await surface.capture()
            sample = tmp_path / "body.png"
            sample.write_bytes(_IMAGE)
            await surface.set_file(str(sample))
            with pytest.raises(PlatformDownError, match="上传预览未确认"):
                await surface.wait_preview(0.4)
            assert await page.locator("#body-file").evaluate("el => el.files.length") == 1
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("commit_matches", [True, False])
async def test_candidate_body_upload_uses_one_new_modal_through_editor_commit(
    tmp_path, monkeypatch: pytest.MonkeyPatch, commit_matches: bool,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, f"""
                <div class='ProseMirror' contenteditable='true'></div>
                <div id='body-modal' class='byte-drawer' style='display:none'>正文上传
                  <div class='btn-upload-handle upload-handler'>
                    <input id='body-file' type='file' accept='image/png'
                      onchange="document.querySelector('#body-preview').src='{_SOURCE}'">
                  </div>
                  <div class='upload-handler-drag'>
                    <input id='drag-file' type='file' accept='image/png'>
                  </div>
                  <img id='body-preview'>
                  <button onclick="document.querySelector('.ProseMirror').innerHTML='<img src=&quot;{_SOURCE if commit_matches else _OTHER}&quot;>';
                    document.querySelector('#body-modal').style.display='none'">确定</button>
                </div>
                <div class='byte-drawer' style='display:none'>封面上传<input id='cover-file' type='file' accept='image/png'></div>
            """)
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules()  # noqa: SLF001
            monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
            monkeypatch.setattr(
                publisher, "_marked_body_editor_state", AsyncMock(return_value="present")
            )
            original_eval = publisher._body_eval  # noqa: SLF001

            async def eval_with_toolbar(current, script, arg=None, *, default=None):
                if script == toutiao_mod._NATIVE_IMAGE_TOOLBAR_JS:  # noqa: SLF001
                    if arg["mode"] == "click":
                        await current.locator("#body-modal").evaluate(
                            "el => el.style.display='block'"
                        )
                        return True
                    return "svg:1"
                return await original_eval(current, script, arg, default=default)

            monkeypatch.setattr(publisher, "_body_eval", eval_with_toolbar)
            sample = tmp_path / "body.png"
            sample.write_bytes(_IMAGE)
            if commit_matches:
                assert await publisher._upload_inline_image(page, str(sample)) == _SOURCE
            else:
                with pytest.raises(PlatformDownError, match="正文图片与本次上传预览不匹配"):
                    await publisher._upload_inline_image(page, str(sample))
            assert await page.locator("#body-file").evaluate("el => el.files.length") == 1
            assert await page.locator("#drag-file").evaluate("el => el.files.length") == 0
            assert await page.locator("#cover-file").evaluate("el => el.files.length") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_surface_stops_when_captured_modal_is_replaced() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, """
                <div id='target' class='byte-modal' style='display:none'>正文上传
                  <input type='file' accept='image/png'><button>确定</button></div>
            """)
            rules = _modal_surface_rules()
            surface = CandidateUploadSurface(
                page, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator("#target").evaluate("el => el.style.display='block'")
            await surface.capture()
            await page.locator("#target").evaluate("el => el.outerHTML = el.outerHTML")
            with pytest.raises(PlatformDownError, match="弹层已变化"):
                await surface.require_active()
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("redraw", ["replace", "move"])
async def test_candidate_surface_rejects_input_rebound_inside_same_modal(
    tmp_path, redraw: str,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, """
                <div id='target' class='byte-modal' style='display:none'>正文上传
                  <input id='body-file' type='file' accept='image/png'><button>确定</button></div>
            """)
            rules = _modal_surface_rules()
            surface = CandidateUploadSurface(
                page, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator("#target").evaluate("el => el.style.display='block'")
            await surface.capture()
            if redraw == "replace":
                await page.locator("#body-file").evaluate("el => el.outerHTML = el.outerHTML")
            else:
                await page.locator("#body-file").evaluate("el => document.body.appendChild(el)")
            sample = tmp_path / "body.png"
            sample.write_bytes(_IMAGE)
            with pytest.raises(PlatformDownError, match="输入已变化"):
                await surface.set_file(str(sample))
            assert await page.locator("#body-file").evaluate("el => el.files.length") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_surface_waits_for_input_in_same_new_modal() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, """
                <div id='target' class='byte-modal' style='display:none'>正文上传</div>
            """)
            rules = _modal_surface_rules()
            surface = CandidateUploadSurface(
                page, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator("#target").evaluate("""el => {
                el.style.display='block';
                setTimeout(() => el.insertAdjacentHTML('beforeend',
                    '<input type="file" accept="image/png">'), 200);
            }""")
            await surface.capture(timeout=2.0)
            assert surface.file_input is not None
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_surface_rejects_second_modal_after_capture() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, """
                <div id='target' class='byte-modal' style='display:none'>正文上传
                  <input type='file' accept='image/png'><button>确定</button></div>
            """)
            rules = _modal_surface_rules()
            surface = CandidateUploadSurface(
                page, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator("#target").evaluate("el => el.style.display='block'")
            await surface.capture()
            await page.locator("body").evaluate(
                "el => el.insertAdjacentHTML('beforeend', "
                "'<div class=\"byte-dialog\">其它弹层</div>')"
            )
            with pytest.raises(PlatformDownError, match="弹层出现歧义"):
                await surface.require_active()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_surface_rejects_two_confirm_buttons_without_click() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, """
                <div id='target' class='byte-modal' style='display:none'>正文上传
                  <input type='file' accept='image/png'>
                  <button onclick='window.confirmClicks=(window.confirmClicks||0)+1'>确定</button>
                  <button onclick='window.confirmClicks=(window.confirmClicks||0)+1'>确认</button>
                </div>
            """)
            rules = _modal_surface_rules()
            surface = CandidateUploadSurface(
                page, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator("#target").evaluate("el => el.style.display='block'")
            await surface.capture()
            await page.locator("#target").evaluate(
                "(el,src) => el.insertAdjacentHTML('beforeend', "
                "'<img src=\"' + src + '\">')", _SOURCE
            )
            await page.locator("#target img").evaluate("el => el.decode()")
            preview = await surface.wait_preview(2.0)
            with pytest.raises(PlatformDownError, match="确认按钮不唯一"):
                await surface.confirm_once(preview)
            assert surface.failure_category == "button_ambiguous"
            assert await page.evaluate("window.confirmClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_surface_works_through_desktop_browser_proxy(tmp_path) -> None:
    from app.desktop_agents import GatedBrowserObject

    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await _page(browser, f"""
                <div id='target' class='byte-modal' style='display:none'>正文上传
                  <input type='file' accept='image/png'
                    onchange="document.querySelector('#preview').src='{_SOURCE}'">
                  <img id='preview'>
                  <button onclick="document.querySelector('#target').style.display='none'">确定</button>
                </div>
            """)

            class Gate:
                def __init__(self):
                    self.page = page
                    self.writes = []

                def set_expected_target(self, _selector):
                    return None

                async def before_write(self, name, _args, _target):
                    self.writes.append(name)

                async def after_write(self):
                    return None

            gate = Gate()
            guarded = GatedBrowserObject(page, gate)
            rules = _modal_surface_rules()
            surface = CandidateUploadSurface(
                guarded, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator("#target").evaluate("el => el.style.display='block'")
            await surface.capture()
            sample = tmp_path / "body.png"
            sample.write_bytes(_IMAGE)
            await surface.set_file(str(sample))
            preview = await surface.wait_preview(2.0)
            await surface.confirm_once(preview)
            await surface.wait_closed(2.0)
            assert surface.failure_category == ""
            assert "set_input_files" in gate.writes
            assert "click" in gate.writes
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_isolates_persistent_non_upload_drawer_under_2026_12_06_2(
    tmp_path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await _page(
                browser,
                """
                <div id='assistant-drawer' class='byte-drawer'>
                  <h3>创作助手</h3>
                  <p>热点灵感推荐</p>
                  <button type='button'>收起</button>
                </div>
                """
                + _cover_html(),
            )
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
            monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=True))
            sample = tmp_path / "cover.png"
            sample.write_bytes(_IMAGE)
            assert await publisher._upload_cover(page, str(sample))
            assert await page.locator("#cover-file").evaluate("el => el.files.length") == 1
            assert await page.locator("#assistant-drawer").is_visible()
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("bad_drawer_html", [
    "<div class='byte-drawer'>上传图片</div>",
    "<div class='byte-drawer'><input type='file'></div>",
    "<div class='byte-drawer'><button>确定</button></div>",
])
async def test_candidate_surface_still_rejects_preexisting_upload_or_confirm_drawer(
    bad_drawer_html: str,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await _page(browser, bad_drawer_html + _cover_html())
            rules = load_toutiao_page_rules(version="2026-12-06.2")["fields"]["cover"]
            surface = CandidateUploadSurface(
                page, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            with pytest.raises(PlatformDownError, match="已有弹层"):
                await surface.require_absent()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_surface_with_baseline_drawer_rejects_second_new_drawer_or_mutation() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await _page(
                browser,
                """
                <div id='assistant-drawer' class='byte-drawer'>创作助手<button>收起</button></div>
                <div id='extra-drawer' class='byte-drawer' style='display:none'>第二弹层</div>
                """
                + _cover_html(),
            )
            rules = load_toutiao_page_rules(version="2026-12-06.2")["fields"]["cover"]
            surface = CandidateUploadSurface(
                page, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator(".article-cover-add").click()
            await surface.capture()
            await page.locator("#extra-drawer").evaluate("el => el.style.display='block'")
            with pytest.raises(PlatformDownError, match="弹层出现歧义"):
                await surface.require_active()
            await page.locator("#extra-drawer").evaluate("el => el.style.display='none'")
            await surface.require_active()
            await page.locator("#assistant-drawer").evaluate(
                "el => el.insertAdjacentHTML('beforeend', '<button>确定</button>')"
            )
            with pytest.raises(PlatformDownError, match="弹层已变化"):
                await surface.require_active()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_body_upload_and_desktop_gate_ignore_persistent_non_upload_drawer(
    tmp_path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.desktop_agents import GatedBrowserObject

    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await _page(
                browser,
                f"""
                <div id='assistant-drawer' class='byte-drawer'>创作助手<button>收起</button></div>
                <div class='ProseMirror' contenteditable='true'></div>
                <div id='body-modal' class='byte-drawer' style='display:none'>正文上传
                  <div class='btn-upload-handle upload-handler'>
                    <input id='body-file' type='file' accept='image/png'
                      onchange="document.querySelector('#body-preview').src='{_SOURCE}'">
                  </div>
                  <img id='body-preview'>
                  <button onclick="document.querySelector('.ProseMirror').innerHTML='<img src=&quot;{_SOURCE}&quot;>';
                    document.querySelector('#body-modal').style.display='none'">确定</button>
                </div>
                """,
            )
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
            monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
            monkeypatch.setattr(
                publisher, "_marked_body_editor_state", AsyncMock(return_value="present")
            )
            original_eval = publisher._body_eval  # noqa: SLF001

            async def eval_with_toolbar(current, script, arg=None, *, default=None):
                if script == toutiao_mod._NATIVE_IMAGE_TOOLBAR_JS:  # noqa: SLF001
                    if arg["mode"] == "click":
                        await current.locator("#body-modal").evaluate(
                            "el => el.style.display='block'"
                        )
                        return True
                    return "svg:1"
                return await original_eval(current, script, arg, default=default)

            monkeypatch.setattr(publisher, "_body_eval", eval_with_toolbar)
            sample = tmp_path / "body.png"
            sample.write_bytes(_IMAGE)
            assert await publisher._upload_inline_image(page, str(sample)) == _SOURCE

            # Also verify CandidateUploadSurface baseline isolation works through GatedBrowserObject.
            class Gate:
                def __init__(self):
                    self.page = page
                    self.writes = []

                def set_expected_target(self, _selector):
                    return None

                async def before_write(self, name, _args, _target):
                    self.writes.append(name)

                async def after_write(self):
                    return None

            await page.locator("#body-file").evaluate("el => { el.value = ''; }")
            await page.locator("#body-preview").evaluate("el => el.removeAttribute('src')")
            gate = Gate()
            guarded = GatedBrowserObject(page, gate)
            rules = load_toutiao_page_rules(version="2026-12-06.2")["fields"]["image_toolbar"]
            surface = CandidateUploadSurface(
                guarded, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator("#body-modal").evaluate("el => el.style.display='block'")
            await surface.capture()
            await surface.set_file(str(sample))
            preview = await surface.wait_preview(2.0)
            await surface.confirm_once(preview)
            await surface.wait_closed(2.0)
            assert await page.locator("#assistant-drawer").is_visible()
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("with_baseline", [False, True])
@pytest.mark.parametrize("race_direction", ["visible_then_closed", "count_then_closed"])
async def test_wait_closed_handles_both_toctou_race_windows(
    with_baseline: bool, race_direction: str,
) -> None:
    class FakeOverlay:
        def __init__(self, visible_seq: list[bool]) -> None:
            self._visible_seq = list(visible_seq)

        async def is_visible(self) -> bool:
            return self._visible_seq.pop(0)

        async def evaluate(self, *_args, **_kwargs):
            raise AssertionError("wait_closed must not call overlay.evaluate")

    class FakeLocator:
        def __init__(self, count_seq: list[int]) -> None:
            self._count_seq = list(count_seq)

        async def count(self) -> int:
            return self._count_seq.pop(0)

        async def element_handles(self) -> list[object]:
            return [object() for _ in range(self._count_seq.pop(0))]

    class FakePage:
        def __init__(self, count_seq: list[int]) -> None:
            self._locator = FakeLocator(count_seq)

        def locator(self, _selector: str) -> FakeLocator:
            return self._locator

        async def evaluate(self, *_args, **_kwargs):
            raise AssertionError("wait_closed must not call page.evaluate")

    if race_direction == "visible_then_closed":
        visible_seq = [True, False]
        count_seq = [0, 0]
    else:
        visible_seq = [False, False]
        count_seq = [1, 0]

    page = FakePage(count_seq)
    surface = CandidateUploadSurface(
        page, overlay_selector=".byte-drawer:visible",
        input_selector=".byte-drawer:visible input[type='file']",
    )
    surface.overlay = FakeOverlay(visible_seq)
    if with_baseline:
        surface._baseline_token = "baseline-token"  # noqa: SLF001

        async def fake_non_baseline() -> list[object]:
            return await page.locator(surface.overlay_selector).element_handles()

        surface._non_baseline_overlays = fake_non_baseline  # type: ignore[method-assign]  # noqa: SLF001

    await surface.wait_closed(1.0)
    assert surface.failure_category == ""


@pytest.mark.asyncio
async def test_wait_closed_recheck_still_rejects_persistent_mismatch_and_none_overlay() -> None:
    class StaticOverlay:
        async def is_visible(self) -> bool:
            return True

    class StaticLocator:
        def __init__(self, count_value: int) -> None:
            self._count_value = count_value

        async def count(self) -> int:
            return self._count_value

    class StaticPage:
        def __init__(self, count_value: int) -> None:
            self._locator = StaticLocator(count_value)

        def locator(self, _selector: str) -> StaticLocator:
            return self._locator

    surface_ambiguous = CandidateUploadSurface(
        StaticPage(0), overlay_selector=".byte-drawer:visible",
        input_selector=".byte-drawer:visible input[type='file']",
    )
    surface_ambiguous.overlay = StaticOverlay()
    with pytest.raises(PlatformDownError, match="弹层出现歧义"):
        await surface_ambiguous.wait_closed(1.0)
    assert surface_ambiguous.failure_category == "overlay_ambiguous"

    surface_replaced = CandidateUploadSurface(
        StaticPage(1), overlay_selector=".byte-drawer:visible",
        input_selector=".byte-drawer:visible input[type='file']",
    )
    surface_replaced.overlay = None
    with pytest.raises(PlatformDownError, match="弹层发生替换"):
        await surface_replaced.wait_closed(1.0)
    assert surface_replaced.failure_category == "overlay_replaced"

    surface_none_closed = CandidateUploadSurface(
        StaticPage(0), overlay_selector=".byte-drawer:visible",
        input_selector=".byte-drawer:visible input[type='file']",
    )
    surface_none_closed.overlay = None
    await surface_none_closed.wait_closed(1.0)
    assert surface_none_closed.failure_category == ""


@pytest.mark.asyncio
async def test_non_baseline_overlays_skips_detached_handle_only_when_not_visible() -> None:
    class DetachedHandle:
        def __init__(self, visible: bool) -> None:
            self._visible = visible

        async def evaluate(self, *_args, **_kwargs):
            raise RuntimeError("Element is not attached to the DOM")

        async def is_visible(self) -> bool:
            return self._visible

    class FakeLocator:
        def __init__(self, handles: list[DetachedHandle]) -> None:
            self._handles = handles

        async def element_handles(self) -> list[DetachedHandle]:
            return list(self._handles)

    class FakePage:
        def __init__(self, handles: list[DetachedHandle]) -> None:
            self._handles = handles

        def locator(self, _selector: str) -> FakeLocator:
            return FakeLocator(self._handles)

    surface_closed = CandidateUploadSurface(
        FakePage([DetachedHandle(visible=False)]),
        overlay_selector=".byte-drawer:visible",
        input_selector=".byte-drawer:visible input[type='file']",
    )
    surface_closed._baseline_token = "baseline-token"  # noqa: SLF001
    assert await surface_closed._non_baseline_overlays() == []  # noqa: SLF001

    surface_visible = CandidateUploadSurface(
        FakePage([DetachedHandle(visible=True)]),
        overlay_selector=".byte-drawer:visible",
        input_selector=".byte-drawer:visible input[type='file']",
    )
    surface_visible._baseline_token = "baseline-token"  # noqa: SLF001
    with pytest.raises(RuntimeError, match="not attached to the DOM"):
        await surface_visible._non_baseline_overlays()  # noqa: SLF001


@pytest.mark.asyncio
async def test_wait_closed_handles_async_dom_remove_with_persistent_baseline_drawer(
    tmp_path,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await _page(
                browser,
                f"""
                <div id='assistant-drawer' class='byte-drawer'>
                  <h3>创作助手</h3>
                  <p>热点灵感推荐</p>
                  <button type='button'>收起</button>
                </div>
                <button class='article-cover-add' onclick="document.querySelector('#drawer').style.display='block'">+</button>
                <div id='drawer' class='byte-drawer' style='display:none'>封面上传
                  <div class='btn-upload-handle upload-handler'>
                    <input id='cover-file' type='file' accept='image/png'
                      onchange="document.querySelector('#preview').src='{_SOURCE}'">
                  </div>
                  <img id='preview'>
                  <button onclick="setTimeout(() => document.querySelector('#drawer')?.remove(), 40)">确定</button>
                </div>
                """,
            )
            rules = load_toutiao_page_rules(version="2026-12-06.2")["fields"]["cover"]
            surface = CandidateUploadSurface(
                page, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface.require_absent()
            await page.locator(".article-cover-add").click()
            await surface.capture()
            sample = tmp_path / "cover.png"
            sample.write_bytes(_IMAGE)
            await surface.set_file(str(sample))
            preview = await surface.wait_preview(2.0)
            await surface.confirm_once(preview)
            started = time.monotonic()
            await surface.wait_closed(3.0)
            elapsed = time.monotonic() - started
            assert elapsed < 2.5
            assert surface.failure_category == ""
            assert await page.locator("#drawer").count() == 0
            assert await page.locator("#assistant-drawer").is_visible()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_wait_closed_fail_closed_categories_with_baseline_drawer() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            # 1. overlay_not_closed when upload drawer stays open past timeout
            page_open = await _page(
                browser,
                "<div id='assistant-drawer' class='byte-drawer'>创作助手<button>收起</button></div>"
                + _cover_html(),
            )
            rules = load_toutiao_page_rules(version="2026-12-06.2")["fields"]["cover"]
            surface_open = CandidateUploadSurface(
                page_open, overlay_selector=rules["overlay_locator"],
                input_selector=rules["file_input_locator"],
            )
            await surface_open.require_absent()
            await page_open.locator(".article-cover-add").click()
            await surface_open.capture()
            with pytest.raises(PlatformDownError, match="弹层未关闭"):
                await surface_open.wait_closed(0.35)
            assert surface_open.failure_category == "overlay_not_closed"

            # 2. overlay_replaced when captured drawer closes and another non-baseline drawer is visible
            await page_open.locator("body").evaluate(
                "el => el.insertAdjacentHTML('beforeend', "
                "'<div id=\"replacement-drawer\" class=\"byte-drawer\">新弹层</div>')"
            )
            await page_open.locator("#drawer").evaluate("el => el.style.display='none'")
            with pytest.raises(PlatformDownError, match="弹层发生替换"):
                await surface_open.wait_closed(1.0)
            assert surface_open.failure_category == "overlay_replaced"

            # 3. overlay_ambiguous when captured drawer and a second non-baseline drawer are both visible
            await page_open.locator("#drawer").evaluate("el => el.style.display='block'")
            with pytest.raises(PlatformDownError, match="弹层出现歧义"):
                await surface_open.wait_closed(1.0)
            assert surface_open.failure_category == "overlay_ambiguous"

            # 4. overlay_invalid when baseline drawer mutates into an upload/confirm drawer
            await page_open.locator("#replacement-drawer").evaluate("el => el.remove()")
            await page_open.locator("#assistant-drawer").evaluate(
                "el => el.insertAdjacentHTML('beforeend', '<button>确定</button>')"
            )
            with pytest.raises(PlatformDownError, match="弹层已变化"):
                await surface_open.wait_closed(1.0)
            assert surface_open.failure_category == "overlay_invalid"
        finally:
            await browser.close()
