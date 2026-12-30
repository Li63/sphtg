"""Visible image challenge fixtures; no live account or submit is used."""

import struct
from types import SimpleNamespace

import pytest

from app.prober import metric_captcha
from app.prober.rule import CaptchaConfig, CaptchaStrategy


PNG = b"\x89PNG\r\n\x1a\n" + b"\x00\x00\x00\rIHDR" + struct.pack(">II", 200, 100)


class Element:
    def __init__(self, box=None, visible=True):
        self.box = box or {"x": 10, "y": 20, "width": 200, "height": 100}
        self.shown = visible
        self.filled = ""
        self.clicked = 0

    async def is_visible(self):
        return self.shown

    async def bounding_box(self):
        return self.box

    async def screenshot(self, **_kwargs):
        return PNG

    async def fill(self, value):
        self.filled = value

    async def click(self):
        self.clicked += 1
        self.shown = False

    async def inner_text(self):
        return "依次点击运动器械"


class Page:
    def __init__(self, elements):
        self.elements = elements
        self.frames = []
        self.mouse = SimpleNamespace(click=self.click)
        self.clicks = []

    async def query_selector(self, selector):
        return self.elements.get(selector)

    async def click(self, x, y):
        self.clicks.append((x, y))


@pytest.mark.asyncio
async def test_hidden_and_unknown_challenges(monkeypatch):
    async def no_grid(_page):
        return False

    async def no_generic(_page, _config):
        return False

    monkeypatch.setattr(metric_captcha, "_known_grid_visible", no_grid)
    monkeypatch.setattr(metric_captcha.common, "detect_captcha", no_generic)
    profile = CaptchaStrategy(kind="click", image_selector=".image", prompt_selector=".prompt")
    page = Page({".image": Element(visible=False)})
    config = CaptchaConfig(strategies=[profile])
    assert not await metric_captcha.visible(page, config)
    assert (await metric_captcha.try_pass(page, config, None, None)).reason == "captcha_unsupported"


@pytest.mark.asyncio
async def test_grid_routes_three_cells_to_vision(monkeypatch):
    calls = []

    async def has_grid(_page):
        return True

    async def grid_pass(_page, *, solve, captcha_cfg, trace):
        calls.append(await solve(PNG, "运动器械", cell_count=9))
        trace.update(kind="grid_drag", phase="verify", reason="")
        return True

    async def vision(_image, _description, *, cell_count):
        assert cell_count == 9
        return [1, 4, 7]

    monkeypatch.setattr(metric_captcha, "_known_grid_visible", has_grid)
    monkeypatch.setattr(metric_captcha.captcha_vision, "try_pass_grid_captcha", grid_pass)
    attempt = await metric_captcha.try_pass(Page({}), CaptchaConfig(), vision, None)
    assert attempt.passed and calls == [[1, 4, 7]]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "kind,result,expected",
    [
        ("slider", {"distance": 80}, 80),
        ("rotate", {"angle": 180}, 80),
    ],
)
async def test_drag_challenges_use_vendor_and_verify_disappearance(monkeypatch, kind, result, expected):
    image = Element()
    handle = Element({"x": 10, "y": 140, "width": 40, "height": 20})
    track = Element({"x": 10, "y": 140, "width": 200, "height": 20})
    page = Page({".image": image, ".handle": handle, ".track": track})
    profile = CaptchaStrategy(kind=kind, image_selector=".image", handle_selector=".handle", track_selector=".track")
    drags = []

    async def drag(_page, sx, sy, dx, dy):
        drags.append(dx - sx)
        image.shown = False

    async def no_generic(_page, _config):
        return False

    async def no_grid(_page):
        return False

    async def vendor(_image, _kind, **_kwargs):
        return result

    async def fast_sleep(_delay):
        return None

    monkeypatch.setattr(metric_captcha.captcha_vision, "_human_drag", drag)
    monkeypatch.setattr(metric_captcha.common, "detect_captcha", no_generic)
    monkeypatch.setattr(metric_captcha, "_known_grid_visible", no_grid)
    monkeypatch.setattr(metric_captcha.asyncio, "sleep", fast_sleep)
    attempt = await metric_captcha.try_pass(page, CaptchaConfig(strategies=[profile]), None, vendor)
    assert attempt.passed and drags == [expected]


@pytest.mark.asyncio
async def test_click_coordinates_scale_width_and_height_separately(monkeypatch):
    image = Element({"x": 10, "y": 20, "width": 100, "height": 200})
    submit = image
    page = Page({".image": image, ".prompt": Element(), ".submit": submit})
    profile = CaptchaStrategy(kind="click", image_selector=".image", prompt_selector=".prompt", submit_selector=".submit")

    async def vendor(_image, _kind, **_kwargs):
        return {"points": [{"x": 100, "y": 50}]}

    async def no_generic(_page, _config):
        return False

    async def no_grid(_page):
        return False

    async def fast_sleep(_delay):
        return None

    monkeypatch.setattr(metric_captcha.common, "detect_captcha", no_generic)
    monkeypatch.setattr(metric_captcha, "_known_grid_visible", no_grid)
    monkeypatch.setattr(metric_captcha.asyncio, "sleep", fast_sleep)
    attempt = await metric_captcha.try_pass(page, CaptchaConfig(strategies=[profile]), None, vendor)
    assert attempt.passed and page.clicks == [(60, 120)] and submit.clicked == 1
