"""The uploaded Toutiao cover must be identifiable without blocking body entry."""

from __future__ import annotations

from io import BytesIO
from pathlib import Path
from unittest.mock import AsyncMock

import pytest
from PIL import Image, ImageDraw, ImageOps

from app.errors import PlatformDownError
from app.publishers.toutiao import ToutiaoPublisher, _same_rendered_image


def _png(image: Image.Image) -> bytes:
    output = BytesIO()
    image.save(output, format="PNG")
    return output.getvalue()


def _cover(*, alternate: bool = False) -> Image.Image:
    image = Image.new("RGB", (1200, 675))
    pixels = image.load()
    for y in range(675):
        for x in range(1200):
            pixels[x, y] = (
                (45 + x // 12, 95 + y // 7, 145 + (x + y) // 18)
                if not alternate else
                (170 - x // 12, 125 - y // 10, 60 + x // 25)
            )
    ImageDraw.Draw(image).polygon(
        [(540, 675), (1200, 155), (1200, 265), (660, 675)],
        fill=(235, 240, 10) if not alternate else (20, 80, 190),
    )
    return image


def test_center_cropped_cover_matches_despite_bottom_left_edit_overlay() -> None:
    original = _cover()
    thumbnail = ImageOps.fit(original, (152, 118), Image.Resampling.BICUBIC)
    ImageDraw.Draw(thumbnail).rounded_rectangle(
        (20, 75, 132, 117), radius=4, fill=(72, 88, 104),
    )
    source = _png(original)

    assert _same_rendered_image(source, _png(thumbnail), source)
    assert not _same_rendered_image(
        source, _png(thumbnail), _png(_cover(alternate=True)),
    )


def test_center_cropped_cover_matches_with_full_width_bottom_bar_and_top_badges() -> None:
    original = _cover()
    thumbnail = ImageOps.fit(original, (152, 118), Image.Resampling.BICUBIC)
    draw = ImageDraw.Draw(thumbnail)
    # Full-width bottom edit/replace action bar + top-right delete badge + white corner chrome.
    draw.rectangle((0, 74, 151, 117), fill=(36, 40, 48))
    draw.rectangle((124, 0, 151, 26), fill=(36, 40, 48))
    draw.rectangle((0, 0, 10, 10), fill=(255, 255, 255))
    draw.rectangle((141, 0, 151, 10), fill=(255, 255, 255))
    source = _png(original)

    assert _same_rendered_image(source, _png(thumbnail), source)
    assert not _same_rendered_image(
        source, _png(thumbnail), _png(_cover(alternate=True)),
    )
    blank = _png(Image.new("RGB", (152, 118), (255, 255, 255)))
    assert not _same_rendered_image(source, blank, source)


@pytest.mark.asyncio
async def test_deferred_cover_recheck_stops_before_submit_with_fixed_reason(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers import toutiao as module

    publisher = ToutiaoPublisher()
    publisher._deferred_cover_readback = ("https://example.invalid/preview", b"p", b"o")
    monkeypatch.setattr(publisher, "_cover_drawer_visible", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_candidate_identity_current", AsyncMock(return_value=True))
    monkeypatch.setattr(
        publisher, "_candidate_cover_thumbnail_state",
        AsyncMock(return_value="missing"),
    )
    monkeypatch.setattr(
        publisher, "_cover_account_signal", AsyncMock(return_value="no_strong_signal"),
    )
    marked: list[str] = []
    monkeypatch.setattr(module.bk, "mark_failure_substage", marked.append)

    with pytest.raises(PlatformDownError):
        await publisher._recheck_deferred_cover(object())

    assert marked == ["toutiao_cover_thumbnail_missing"]
    assert publisher._deferred_cover_readback is not None


@pytest.mark.asyncio
async def test_deferred_cover_recheck_requires_same_account_and_clears_on_match(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._deferred_cover_readback = ("https://example.invalid/preview", b"p", b"o")
    monkeypatch.setattr(publisher, "_cover_drawer_visible", AsyncMock(return_value=False))
    identity = AsyncMock(return_value=False)
    readback = AsyncMock(return_value="matched")
    monkeypatch.setattr(publisher, "_candidate_identity_current", identity)
    monkeypatch.setattr(publisher, "_candidate_cover_thumbnail_state", readback)

    with pytest.raises(PlatformDownError):
        await publisher._recheck_deferred_cover(object())
    readback.assert_not_awaited()

    identity.return_value = True
    await publisher._recheck_deferred_cover(object())
    assert publisher._deferred_cover_readback is None
    readback.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize(("sources", "expected_state"), [
    (["https://cdn.invalid/one", "https://cdn.invalid/two"], "ambiguous"),
    (["https://cdn.invalid/one"], "mismatch"),
])
async def test_cover_readback_classifies_ambiguous_and_different_image(
    monkeypatch: pytest.MonkeyPatch, sources: list[str], expected_state: str,
) -> None:
    publisher = ToutiaoPublisher()

    class ImageNode:
        def __init__(self, source: str) -> None:
            self.source = source

        async def is_visible(self) -> bool:
            return True

        async def evaluate(self, _script: str) -> str:
            return self.source

        async def screenshot(self, **_kwargs) -> bytes:
            return b"different-image"

    class Locator:
        async def count(self) -> int:
            return len(sources)

        def nth(self, index: int) -> ImageNode:
            return ImageNode(sources[index])

    class Page:
        def locator(self, _selector: str) -> Locator:
            return Locator()

    monkeypatch.setattr(
        "app.publishers.toutiao._same_rendered_image",
        lambda *_args: False,
    )
    assert await publisher._candidate_cover_thumbnail_state(
        Page(), "https://cdn.invalid/preview", b"preview", b"original",
    ) == expected_state


@pytest.mark.asyncio
async def test_cover_readback_classifies_missing_image(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()

    class Locator:
        async def count(self) -> int:
            return 0

    class Page:
        def locator(self, _selector: str) -> Locator:
            return Locator()

    ticks = iter((0.0, 0.0, 16.0))
    monkeypatch.setattr("app.publishers.toutiao._loop_now", lambda: next(ticks))
    monkeypatch.setattr("app.publishers.toutiao.asyncio.sleep", AsyncMock())
    assert await publisher._candidate_cover_thumbnail_state(
        Page(), "https://cdn.invalid/preview", b"preview", b"original",
    ) == "missing"


@pytest.mark.asyncio
@pytest.mark.parametrize("identity_current", [True, False])
async def test_closed_cover_drawer_defers_only_with_same_editor_identity(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, identity_current: bool,
) -> None:
    from app.publishers import toutiao as module

    publisher = ToutiaoPublisher()
    publisher._online_rules_enabled = True
    publisher._candidate_page_rules = {
        "fields": {"cover": {
            "overlay_locator": ".cover-drawer",
            "file_input_locator": ".cover-drawer input[type=file]",
            "visible_labels": ["单图", "多图", "无封面"],
        }}
    }
    path = tmp_path / "cover.png"
    path.write_bytes(b"sample-image")
    monkeypatch.setattr(publisher, "_cover_thumbnail_present", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=True))
    monkeypatch.setattr(
        publisher, "_candidate_cover_thumbnail_state",
        AsyncMock(return_value="mismatch"),
    )
    monkeypatch.setattr(publisher, "_cover_drawer_visible", AsyncMock(return_value=False))
    monkeypatch.setattr(
        publisher, "_candidate_identity_current",
        AsyncMock(return_value=identity_current),
    )
    emitted = AsyncMock()
    monkeypatch.setattr(publisher, "_emit", emitted)

    class Add:
        async def count(self) -> int:
            return 1

        async def click(self) -> None:
            return None

    class Page:
        def locator(self, _selector: str) -> Add:
            return Add()

    surface = AsyncMock()
    surface.wait_preview.return_value = "https://cdn.invalid/preview"
    surface.capture_preview_image.return_value = b"preview"
    monkeypatch.setattr(module, "CandidateUploadSurface", lambda *_args, **_kwargs: surface)

    if identity_current:
        assert await publisher._upload_cover_candidate(Page(), str(path), None)
        assert publisher._deferred_cover_readback == (
            "https://cdn.invalid/preview", b"preview", b"sample-image",
        )
        emitted.assert_any_await(None, "封面复核", "deferred")
    else:
        with pytest.raises(PlatformDownError):
            await publisher._upload_cover_candidate(Page(), str(path), None)
        assert publisher._deferred_cover_readback is None
    surface.confirm_once.assert_awaited_once()


def _rich_cover(variant: int = 0) -> Image.Image:
    image = Image.new("RGB", (1200, 675), (24, 52, 96) if variant != 2 else (140, 75, 25))
    draw = ImageDraw.Draw(image)
    if variant in (0, 2):
        draw.rectangle(
            (80, 90, 1120, 210),
            fill=(245, 248, 255) if variant == 0 else (255, 220, 180),
        )
        for index in range(6):
            draw.rectangle(
                (110 + index * 165, 260, 230 + index * 165, 590),
                fill=(
                    (50 + index * 30, 180 - index * 18, 220)
                    if variant == 0 else
                    (220, 120 + index * 15, 40)
                ),
            )
        draw.ellipse(
            (760, 130, 1080, 450),
            fill=(250, 190, 30) if variant == 0 else (40, 90, 210),
        )
    else:
        draw.ellipse((120, 100, 520, 560), fill=(240, 90, 70))
        draw.polygon([(620, 580), (880, 110), (1120, 580)], fill=(90, 220, 140))
        draw.rectangle((580, 320, 1100, 410), fill=(250, 250, 250))
    return image


def test_textured_cover_matches_across_crop_shift_aspect_stretch_scrim_and_jpeg() -> None:
    original = _rich_cover(0)
    source = _png(original)

    # 88% cropper zoom + top bias + 3:2 drawer crop + 4:3 CSS stretch + 28% dark scrim
    # + full-width bottom action bar + top-right delete icon + JPEG q=55 recompression.
    zoomed = original.crop((70, 25, 1130, 610))
    thumb = ImageOps.fit(
        zoomed, (300, 200), method=Image.Resampling.BICUBIC, centering=(0.5, 0.4),
    ).resize((152, 118), Image.Resampling.BICUBIC)
    jpeg_buf = BytesIO()
    thumb.save(jpeg_buf, format="JPEG", quality=55)
    thumb = Image.open(BytesIO(jpeg_buf.getvalue())).convert("RGB")
    thumb = Image.blend(thumb, Image.new("RGB", thumb.size, (30, 34, 40)), 0.28)
    draw = ImageDraw.Draw(thumb)
    draw.rectangle((0, 76, 151, 117), fill=(32, 36, 42))
    draw.rectangle((124, 0, 151, 26), fill=(32, 36, 42))
    assert _same_rendered_image(source, _png(thumb), source)

    # 1:1 square upload cropped to 16:9 in drawer then fitted into 152x102 thumbnail.
    square = original.crop((260, 0, 935, 675)).resize((1024, 1024))
    square_bytes = _png(square)
    square_thumb = ImageOps.fit(
        ImageOps.fit(square, (640, 360), method=Image.Resampling.BICUBIC),
        (152, 102),
        method=Image.Resampling.BICUBIC,
    )
    assert _same_rendered_image(square_bytes, _png(square_thumb), square_bytes)

    # Transparent RGBA upload rendered over white background in Chromium.
    rgba = Image.new("RGBA", (600, 400), (0, 0, 0, 0))
    rgba_draw = ImageDraw.Draw(rgba)
    rgba_draw.rectangle((60, 60, 540, 340), fill=(30, 110, 210, 255))
    rgba_draw.ellipse((180, 100, 420, 300), fill=(250, 180, 40, 255))
    white_rendered = Image.new("RGBA", (600, 400), (255, 255, 255, 255))
    white_rendered.alpha_composite(rgba)
    rgba_thumb = ImageOps.fit(white_rendered.convert("RGB"), (152, 102))
    rgba_bytes = _png(rgba)
    assert _same_rendered_image(rgba_bytes, _png(rgba_thumb), rgba_bytes)

    # Strict negative cases: same palette different subject, swapped colors, blank, icon placeholder.
    assert not _same_rendered_image(
        source, _png(ImageOps.fit(_rich_cover(1), (152, 118))), source,
    )
    assert not _same_rendered_image(
        source, _png(ImageOps.fit(_rich_cover(2), (152, 118))), source,
    )
    assert not _same_rendered_image(
        source, _png(Image.new("RGB", (152, 118), (235, 238, 242))), source,
    )
    placeholder = Image.new("RGB", (152, 118), (242, 244, 247))
    ImageDraw.Draw(placeholder).rectangle(
        (56, 39, 96, 79), outline=(180, 186, 194), width=3,
    )
    assert not _same_rendered_image(source, _png(placeholder), source)


def _portrait_cover(variant: int = 0) -> Image.Image:
    small = Image.new("RGB", (189, 259))
    pixels = small.load()
    for y in range(259):
        for x in range(189):
            if variant == 0:
                pixels[x, y] = (
                    30 + (x * 7 + y * 3) % 190,
                    25 + (x * 2 + y * 11) % 200,
                    35 + (x * 13 + y * 5) % 180,
                )
            else:
                pixels[x, y] = (
                    35 + (x * 3 + y * 17) % 180,
                    30 + (x * 19 + y * 2) % 190,
                    25 + (x * 5 + y * 13) % 200,
                )
    image = small.resize((567, 777), Image.Resampling.BICUBIC).crop((0, 0, 567, 776))
    draw = ImageDraw.Draw(image)
    if variant == 0:
        draw.ellipse((42, 38, 270, 248), outline=(250, 235, 45), width=24)
        draw.polygon([(310, 40), (530, 190), (330, 300)], fill=(35, 205, 235))
        draw.rectangle((35, 350, 530, 420), fill=(245, 90, 55))
        draw.ellipse((72, 500, 310, 742), fill=(75, 225, 125))
        draw.polygon([(320, 730), (430, 470), (550, 735)], fill=(245, 210, 50))
    else:
        draw.rectangle((35, 45, 530, 190), fill=(220, 65, 160))
        draw.ellipse((110, 230, 470, 560), fill=(40, 210, 180))
        draw.rectangle((45, 610, 520, 745), fill=(245, 150, 35))
    return image


def _drawer_thumbnail(
    original: Image.Image, *, ratio: float, cy: float, size: tuple[int, int],
    scrim: bool = True,
) -> Image.Image:
    drawer_width = 480
    drawer = ImageOps.fit(
        original,
        (drawer_width, round(drawer_width / ratio)),
        method=Image.Resampling.BICUBIC,
        centering=(0.5, cy),
    )
    thumbnail = drawer.resize(size, Image.Resampling.BICUBIC)
    if scrim:
        thumbnail = Image.blend(
            thumbnail, Image.new("RGB", size, (24, 24, 24)), 0.18,
        )
    ImageDraw.Draw(thumbnail).rectangle(
        (0, int(size[1] * 0.76), size[0] - 1, size[1] - 1),
        fill=(34, 38, 44),
    )
    return thumbnail


def _thin_certificate(*, unrelated: bool = False) -> Image.Image:
    image = Image.new("RGB", (567, 776), "#e2effa")
    draw = ImageDraw.Draw(image)
    draw.rounded_rectangle(
        (24, 22, 542, 752), radius=12, outline="#7397b8", width=3,
    )
    if unrelated:
        lines = (
            (82, 92, 350), (130, 176, 510), (184, 62, 270),
            (286, 108, 485), (338, 52, 390), (446, 170, 520),
            (510, 74, 310), (618, 128, 500),
        )
        seal_box = (64, 558, 166, 660)
    else:
        lines = (
            (70, 148, 420), (112, 72, 500), (151, 104, 468),
            (238, 58, 360), (276, 58, 510), (314, 58, 438),
            (404, 88, 502), (442, 88, 390), (480, 88, 474),
            (594, 72, 338), (632, 72, 286),
        )
        seal_box = (390, 552, 510, 672)
    for y, left, right in lines:
        draw.line((left, y, right, y), fill="#315f87", width=4)
        draw.line((left, y + 7, max(left + 12, right - 34), y + 7),
                  fill="#89a9c5", width=2)
    draw.ellipse(seal_box, outline="#b44550", width=7)
    inset = 18
    draw.ellipse(
        (seal_box[0] + inset, seal_box[1] + inset,
         seal_box[2] - inset, seal_box[3] - inset),
        outline="#b44550", width=3,
    )
    return image


@pytest.mark.parametrize("ratio", (16 / 9, 3 / 2, 4 / 3))
@pytest.mark.parametrize("cy", (0.0, 0.25, 0.5, 0.75, 1.0))
@pytest.mark.parametrize("size", ((152, 102), (152, 118)))
def test_thin_certificate_matches_every_drawer_crop_center_and_thumbnail_size(
    ratio: float, cy: float, size: tuple[int, int],
) -> None:
    original = _thin_certificate()
    source = _png(original)
    thumbnail = _drawer_thumbnail(
        original, ratio=ratio, cy=cy, size=size,
    )

    assert _same_rendered_image(source, _png(thumbnail), source)


def test_thin_certificate_rejects_unrelated_blank_solid_and_icon_placeholder() -> None:
    original = _thin_certificate()
    source = _png(original)
    unrelated = _drawer_thumbnail(
        _thin_certificate(unrelated=True),
        ratio=16 / 9,
        cy=0.25,
        size=(152, 102),
    )
    blank = Image.new("RGB", (152, 102), "#e2effa")
    solid = Image.new("RGB", (152, 102), "#315f87")
    placeholder = blank.copy()
    placeholder_draw = ImageDraw.Draw(placeholder)
    placeholder_draw.rectangle(
        (55, 28, 97, 70), outline="#7894ad", width=3,
    )
    placeholder_draw.polygon(
        [(60, 65), (72, 50), (82, 60), (90, 45), (94, 65)],
        fill="#7894ad",
    )

    assert not _same_rendered_image(source, _png(unrelated), source)
    assert not _same_rendered_image(source, _png(blank), source)
    assert not _same_rendered_image(source, _png(solid), source)
    assert not _same_rendered_image(source, _png(placeholder), source)


@pytest.mark.parametrize(("ratio", "cy", "size"), [
    (16 / 9, 0.0, (152, 102)),
    (3 / 2, 0.0, (152, 118)),
    (16 / 9, 1.0, (152, 102)),
    (3 / 2, 1.0, (152, 118)),
])
def test_portrait_cover_matches_top_and_bottom_aligned_drawer_crops(
    ratio: float, cy: float, size: tuple[int, int],
) -> None:
    original = _portrait_cover()
    source = _png(original)
    thumbnail = _drawer_thumbnail(
        original, ratio=ratio, cy=cy, size=size,
    )

    assert _same_rendered_image(source, _png(thumbnail), source)


def test_square_cover_matches_top_aligned_16_by_9_crop_with_action_bar() -> None:
    square = _portrait_cover().resize((2048, 2048), Image.Resampling.BICUBIC)
    source = _png(square)
    thumbnail = _drawer_thumbnail(
        square, ratio=16 / 9, cy=0.0, size=(152, 102), scrim=False,
    )

    assert _same_rendered_image(source, _png(thumbnail), source)


def test_portrait_cover_strictly_rejects_unrelated_swapped_blank_and_icon() -> None:
    original = _portrait_cover()
    source = _png(original)
    unrelated = _drawer_thumbnail(
        _portrait_cover(variant=1), ratio=16 / 9, cy=0.0, size=(152, 102),
    )
    red, green, blue = original.split()
    swapped = Image.merge("RGB", (blue, red, green))
    swapped_thumb = _drawer_thumbnail(
        swapped, ratio=16 / 9, cy=0.0, size=(152, 102),
    )
    blank = Image.new("RGB", (152, 102), (241, 243, 246))
    placeholder = blank.copy()
    placeholder_draw = ImageDraw.Draw(placeholder)
    placeholder_draw.rectangle(
        (55, 30, 97, 72), outline=(168, 176, 188), width=3,
    )
    placeholder_draw.polygon(
        [(60, 67), (72, 52), (82, 62), (90, 47), (94, 67)],
        fill=(168, 176, 188),
    )

    assert not _same_rendered_image(source, _png(unrelated), source)
    assert not _same_rendered_image(source, _png(swapped_thumb), source)
    assert not _same_rendered_image(source, _png(blank), source)
    assert not _same_rendered_image(source, _png(placeholder), source)


def _candidate_cover_click_subject(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path,
) -> tuple[ToutiaoPublisher, Path, AsyncMock]:
    from app.publishers import toutiao as module

    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {
        "fields": {"cover": {
            "overlay_locator": ".cover-drawer",
            "file_input_locator": ".cover-drawer input[type=file]",
            "visible_labels": ["单图", "多图", "无封面"],
        }}
    }
    cover_file = tmp_path / "cover.png"
    cover_file.write_bytes(b"candidate-cover")
    monkeypatch.setattr(publisher, "_cover_thumbnail_present", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=True))
    monkeypatch.setattr(
        publisher,
        "_candidate_cover_thumbnail_state",
        AsyncMock(return_value="matched"),
    )
    surface = AsyncMock()
    surface.wait_preview.return_value = "https://cdn.invalid/preview.png"
    surface.capture_preview_image.return_value = b"preview"
    monkeypatch.setattr(module, "CandidateUploadSurface", lambda *_args, **_kwargs: surface)
    return publisher, cover_file, surface


@pytest.mark.asyncio
@pytest.mark.parametrize("with_close_icon", [True, False], ids=["close-icon", "mask"])
async def test_candidate_cover_dismisses_fullscreen_ai_assistant_with_real_clicks(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, with_close_icon: bool,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    publisher, cover_file, surface = _candidate_cover_click_subject(
        monkeypatch, tmp_path,
    )
    close_icon = (
        '<span class="byte-drawer-close-icon">×</span>'
        if with_close_icon else ""
    )

    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 720})
            await page.set_content(f"""<!doctype html>
                <html><head><style>
                  .byte-drawer {{
                    position:absolute;right:0;top:0;width:280px;height:720px;
                    background:white;z-index:1;
                  }}
                  .byte-drawer-close-icon {{
                    display:block;width:40px;height:40px;font-size:30px;
                  }}
                </style></head><body style="margin:0">
                  <button class="article-cover-add"
                          style="position:absolute;left:395px;top:300px;
                                 width:154px;height:120px">
                    添加封面
                  </button>
                  <div class="cover-drawer"
                       style="display:none;position:fixed;top:8px">封面抽屉</div>
                  <div class="byte-drawer-wrapper ai-assistant-drawer"
                       style="position:fixed;inset:0;z-index:1002">
                    <div class="byte-drawer-mask"
                         style="position:absolute;inset:0"></div>
                    <div class="byte-drawer">{close_icon}<p>AI 助手</p></div>
                  </div>
                  <script>
                    const wrapper = document.querySelector('.ai-assistant-drawer');
                    const dismiss = name => event => {{
                      if (!event.isTrusted) return;
                      document.body.dataset[name] = 'trusted';
                      wrapper.remove();
                    }};
                    const close = document.querySelector('.byte-drawer-close-icon');
                    if (close) close.addEventListener('click', dismiss('closeClick'));
                    document.querySelector('.byte-drawer-mask').addEventListener(
                      'click', dismiss('maskClick'),
                    );
                    document.querySelector('.article-cover-add').addEventListener(
                      'click', event => {{
                        if (!event.isTrusted) return;
                        document.body.dataset.addClick = 'trusted';
                        document.querySelector('.cover-drawer').style.display = 'block';
                      }},
                    );
                  </script>
                </body></html>
            """)

            assert await publisher._upload_cover_candidate(
                page, str(cover_file), None,
            )
            assert await page.locator(".ai-assistant-drawer").count() == 0
            assert await page.locator(".cover-drawer").is_visible()
            assert await page.locator("body").get_attribute("data-add-click") == "trusted"
            click_attribute = "data-close-click" if with_close_icon else "data-mask-click"
            assert await page.locator("body").get_attribute(click_attribute) == "trusted"
            surface.capture.assert_awaited_once()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_dismiss_ai_assistant_drawer_skips_drawer_without_fullscreen_mask() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    publisher = ToutiaoPublisher()

    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch()
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 720})
            await page.set_content("""
                <!doctype html><html><body>
                  <div class="byte-drawer-wrapper ai-assistant-drawer"
                       style="position:fixed;inset:0;width:1280px;height:720px;">
                    <button class="byte-drawer-close-icon" type="button">关闭</button>
                  </div>
                  <script>
                    document.querySelector('.byte-drawer-close-icon').addEventListener(
                      'click', () => { document.body.dataset.closed = '1'; },
                    );
                  </script>
                </body></html>
            """)
            assert await publisher._dismiss_ai_assistant_drawer(page) is False
            assert await page.locator("body").get_attribute("data-closed") is None
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_add_click_uses_clear_interior_above_fixed_footer(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    publisher, cover_file, surface = _candidate_cover_click_subject(
        monkeypatch, tmp_path,
    )

    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 720})
            await page.set_content("""<!doctype html>
                <html><body style="margin:0">
                  <div style="height:1000px">正文区</div>
                  <button class="article-cover-add"
                          style="display:block;width:240px;height:100px">
                    添加封面
                  </button>
                  <div class="cover-drawer"
                       style="display:none;position:fixed;top:8px">封面抽屉</div>
                  <div class="publish-footer"
                       style="position:fixed;left:0;right:0;bottom:0;height:72px;
                              background:#fff;z-index:1000">
                    发布工具栏
                  </div>
                  <script>
                    document.querySelector('.article-cover-add').addEventListener(
                      'click', () => {
                        document.querySelector('.cover-drawer').style.display = 'block';
                      },
                    );
                  </script>
                </body></html>
            """)

            assert await publisher._upload_cover_candidate(
                page, str(cover_file), None,
            )
            assert await page.locator(".cover-drawer").is_visible()
            assert await page.evaluate(
                "() => scrollY === document.scrollingElement.scrollHeight - innerHeight"
            )
            surface.capture.assert_awaited_once()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_add_click_fails_closed_under_full_fixed_overlay(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    publisher, cover_file, surface = _candidate_cover_click_subject(
        monkeypatch, tmp_path,
    )

    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 720})
            await page.set_content("""<!doctype html>
                <html><body style="margin:0">
                  <div style="height:900px">正文区</div>
                  <button class="article-cover-add"
                          style="display:block;width:240px;height:100px">
                    添加封面
                  </button>
                  <div style="height:900px"></div>
                  <div class="cover-drawer"
                       style="display:none;position:fixed;top:8px">封面抽屉</div>
                  <div class="blocking-overlay"
                       style="position:fixed;inset:0;background:rgba(0,0,0,.2);
                              z-index:1000"></div>
                  <script>
                    document.querySelector('.article-cover-add').addEventListener(
                      'click', () => {
                        document.querySelector('.cover-drawer').style.display = 'block';
                      },
                    );
                  </script>
                </body></html>
            """)

            with pytest.raises(PlatformDownError):
                await publisher._upload_cover_candidate(page, str(cover_file), None)
            assert not await page.locator(".cover-drawer").is_visible()
            surface.capture.assert_not_awaited()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_add_click_scrolls_clear_of_sticky_top_toolbar(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    publisher, cover_file, surface = _candidate_cover_click_subject(
        monkeypatch, tmp_path,
    )

    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 720})
            await page.set_content("""<!doctype html>
                <html><body style="margin:0">
                  <div class="sticky-toolbar"
                       style="position:sticky;top:0;height:400px;background:#fff;
                              z-index:1000">
                    顶部工具栏
                  </div>
                  <div style="height:1000px">正文区</div>
                  <button class="article-cover-add"
                          style="display:block;width:240px;height:100px">
                    添加封面
                  </button>
                  <div style="height:1000px"></div>
                  <div class="cover-drawer"
                       style="display:none;position:fixed;top:408px">封面抽屉</div>
                  <script>
                    document.querySelector('.article-cover-add').addEventListener(
                      'click', () => {
                        document.querySelector('.cover-drawer').style.display = 'block';
                      },
                    );
                  </script>
                </body></html>
            """)

            assert await publisher._upload_cover_candidate(
                page, str(cover_file), None,
            )
            assert await page.locator(".cover-drawer").is_visible()
            assert await page.evaluate("""() => {
              const add = document.querySelector('.article-cover-add').getBoundingClientRect();
              const toolbar = document.querySelector('.sticky-toolbar').getBoundingClientRect();
              return add.top + add.height * 0.5 > toolbar.bottom;
            }""")
            surface.capture.assert_awaited_once()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_cover_thumbnail_readback_center_scrolls_away_from_fixed_footer_in_chromium() -> None:
    import base64
    from app.publishers.page_rules import load_toutiao_page_rules

    playwright = pytest.importorskip("playwright.async_api")
    original = _rich_cover(0)
    original_bytes = _png(original)
    cropped_bytes = _png(
        ImageOps.fit(original, (300, 200), method=Image.Resampling.BICUBIC)
    )
    data_uri = "data:image/png;base64," + base64.b64encode(cropped_bytes).decode()

    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 600})
            await page.route(
                "https://p3-sign.toutiaoimg.com/cropped-cover.png",
                lambda route: route.fulfill(
                    status=200, content_type="image/png", body=cropped_bytes,
                ),
            )
            await page.set_content(f"""<!doctype html>
                <html><body style="margin:0">
                  <div style="height:505px;background:#f8f8f8">正文区</div>
                  <div class="article-cover-images" style="padding:0">
                    <img src="https://p3-sign.toutiaoimg.com/cropped-cover.png"
                         style="display:block;width:152px;height:118px;object-fit:cover">
                  </div>
                  <div style="height:900px">下方留白</div>
                  <div class="publish-footer"
                       style="position:fixed;left:0;right:0;bottom:0;height:88px;background:#ffffff;z-index:9999">
                    底部固定工具栏
                  </div>
                </body></html>
            """)
            await page.wait_for_function(
                "() => document.querySelector('.article-cover-images img')?.complete"
            )
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")
            state = await publisher._candidate_cover_thumbnail_state(
                page,
                "https://p3-sign.toutiaoimg.com/original-preview.png",
                original_bytes,
                original_bytes,
            )
            assert state == "matched"
            assert data_uri  # keep local bytes unused in URL
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_drawer_open_timeout_wraps_in_platform_down_error(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path,
) -> None:
    from app.publishers import toutiao as module
    from app.publishers.page_rules import load_toutiao_page_rules

    playwright = pytest.importorskip("playwright.async_api")
    pw_timeout = playwright.TimeoutError("Timeout 8000ms exceeded.")
    assert not isinstance(pw_timeout, TimeoutError)

    publisher = ToutiaoPublisher()
    publisher._online_rules_enabled = True
    publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")
    cover_file = tmp_path / "cover.png"
    cover_file.write_bytes(_png(_rich_cover(0)))

    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())
    monkeypatch.setattr(publisher, "_cover_thumbnail_present", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=True))
    monkeypatch.setattr(
        publisher, "_cover_account_state", AsyncMock(return_value=("no_strong_signal", None)),
    )
    surface = AsyncMock()
    monkeypatch.setattr(module, "CandidateUploadSurface", lambda *_args, **_kwargs: surface)
    marked: list[str] = []
    monkeypatch.setattr(module.bk, "mark_failure_substage", marked.append)

    scrolled = False
    observed_timeout: int | None = None

    class Add:
        async def count(self) -> int:
            return 1

        async def evaluate(self, script: str) -> str:
            nonlocal scrolled
            if "scrollIntoView" in script:
                scrolled = True
            return ""

        async def click(self, *, timeout: int | None = None) -> None:
            nonlocal observed_timeout
            observed_timeout = timeout
            raise pw_timeout

    class Page:
        def locator(self, _selector: str) -> Add:
            return Add()

    with pytest.raises(PlatformDownError):
        await publisher._setup_cover(Page(), str(cover_file), None)

    assert scrolled is True
    assert observed_timeout == 8000
    assert marked == ["toutiao_cover_drawer_open"]


@pytest.mark.parametrize("line_width", [1, 2, 3, 4])
def test_pale_sparse_certificate_rejects_same_background_blank_thumbnail(
    line_width: int,
) -> None:
    from PIL import Image, ImageDraw
    from app.publishers.toutiao import _same_rendered_image

    def encode(image: Image.Image) -> bytes:
        buf = BytesIO()
        image.save(buf, format="PNG")
        return buf.getvalue()

    bg = (226, 239, 250)
    blank = encode(Image.new("RGB", (152, 102), bg))
    cert = Image.new("RGB", (567, 776), bg)
    draw = ImageDraw.Draw(cert)
    draw.rectangle((24, 22, 542, 752), outline=(180, 200, 218), width=line_width)
    for y in (150, 300, 450, 600):
        draw.line((100, y, 470, y), fill=(160, 185, 207), width=line_width)
    src = encode(cert)
    assert _same_rendered_image(src, blank, src) is False
