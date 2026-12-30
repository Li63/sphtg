"""A changed cover may settle, but only persistent matching evidence can advance."""

from __future__ import annotations

from unittest.mock import AsyncMock

import pytest

from app.publishers import toutiao as module
from app.publishers.page_rules import load_toutiao_page_rules
from app.publishers.toutiao import ToutiaoPublisher

_EXPECTED = "https://cdn.invalid/expected"
_OTHER = "https://cdn.invalid/other"


class Image:
    def __init__(self, source: str) -> None:
        self.source = source

    async def is_visible(self) -> bool:
        return True

    async def evaluate(self, _script: str) -> str:
        return self.source

    async def screenshot(self, **_kwargs: object) -> bytes:
        return b"different-image"


class Locator:
    def __init__(self, sources: list[str]) -> None:
        self.sources = sources

    async def count(self) -> int:
        return len(self.sources)

    def nth(self, index: int) -> Image:
        return Image(self.sources[index])


class Page:
    def __init__(self, frames: list[list[str]]) -> None:
        self.frames = frames
        self.reads = 0

    def locator(self, _selector: str) -> Locator:
        frame = self.frames[min(self.reads, len(self.frames) - 1)]
        self.reads += 1
        return Locator(frame)


def publisher() -> ToutiaoPublisher:
    value = ToutiaoPublisher()
    value._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
    return value


@pytest.mark.asyncio
async def test_cover_mismatch_then_two_matching_reads_recovers(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(module, "_same_rendered_image", lambda *_args: False)
    monkeypatch.setattr(module.asyncio, "sleep", AsyncMock())
    page = Page([[_OTHER], [_EXPECTED], [_EXPECTED]])
    assert await publisher()._candidate_cover_thumbnail_state(  # noqa: SLF001
        page, _EXPECTED, b"preview", b"original",
    ) == "matched"
    assert page.reads == 3


@pytest.mark.asyncio
@pytest.mark.parametrize(("frames", "expected"), [
    ([[_OTHER], [_OTHER]], "mismatch"),
    ([[_OTHER], []], "unstable"),
    ([[], []], "missing"),
    ([[_EXPECTED], []], "unstable"),
])
async def test_cover_never_advances_without_persistent_identity(
    monkeypatch: pytest.MonkeyPatch, frames: list[list[str]], expected: str,
) -> None:
    monkeypatch.setattr(module, "_same_rendered_image", lambda *_args: False)
    monkeypatch.setattr(module.asyncio, "sleep", AsyncMock())
    ticks = iter((0.0, 0.0, 15.0))
    monkeypatch.setattr(module, "_loop_now", lambda: next(ticks))
    assert await publisher()._candidate_cover_thumbnail_state(  # noqa: SLF001
        Page(frames), _EXPECTED, b"preview", b"original",
    ) == expected


@pytest.mark.asyncio
async def test_matching_rendered_images_need_same_persistent_source(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(module, "_same_rendered_image", lambda *_args: True)
    monkeypatch.setattr(module.asyncio, "sleep", AsyncMock())
    ticks = iter((0.0, 0.0, 15.0))
    monkeypatch.setattr(module, "_loop_now", lambda: next(ticks))
    page = Page([["https://cdn.invalid/crop-one"], ["https://cdn.invalid/crop-two"]])
    assert await publisher()._candidate_cover_thumbnail_state(  # noqa: SLF001
        page, _EXPECTED, b"preview", b"original",
    ) == "unstable"
    assert page.reads == 2
