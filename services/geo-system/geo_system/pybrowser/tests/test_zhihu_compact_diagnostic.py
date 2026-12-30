"""Fail-closed, content-free checks for Zhihu's compact Draft.js diagnostic."""

from __future__ import annotations

import asyncio
from types import SimpleNamespace

from app.publishers import formkit as fk
from app.publishers import zhihu


class Candidate:
    def __init__(self, height: int) -> None:
        self.height = height
        self.calls: list[str] = []

    async def is_visible(self) -> bool:
        self.calls.append("visible")
        return True

    async def evaluate(self, script: str, options=None):
        if script == fk._INSPECT_EDITOR_JS:
            self.calls.append("inspect")
            assert options == {"tier": "dedicated_compact", "child_frame": False}
            return {"eligible": self.height >= 8}
        assert script == zhihu._BODY_INSPECT_REJECTION_JS
        self.calls.append("reject")
        assert "rect.width < 100 || rect.height < 8" in script
        return "undersized"


class Frame:
    def __init__(self, candidate: Candidate | None) -> None:
        self.candidate = candidate
        self.marker_checks = 0

    def locator(self, selector: str):
        if selector == zhihu._BODY_EDITOR_SELECTOR:
            async def count() -> int:
                return 1 if self.candidate else 0
            return SimpleNamespace(count=count, first=self.candidate)
        assert selector == f'[{zhihu._BODY_EDITOR_MARKER}="1"]'
        self.marker_checks += 1

        async def count() -> int:
            return 0
        return SimpleNamespace(count=count)


def inspect(frame: Frame):
    async def run():
        deadline = asyncio.get_running_loop().time() + 1
        return await zhihu._body_resolution_state(frame, 0, deadline)
    return asyncio.run(run())


def test_visible_26px_draft_editor_is_eligible_for_compact_diagnostic():
    candidate = Candidate(26)
    frame = Frame(candidate)
    assert inspect(frame) == ("inspector_eligible_after_failure", 0)
    assert candidate.calls == ["visible", "inspect"]
    assert frame.marker_checks == 1


def test_truly_undersized_draft_editor_remains_rejected_before_submit():
    candidate = Candidate(6)
    frame = Frame(candidate)
    assert inspect(frame) == ("inspector_rejected_undersized", None)
    assert candidate.calls == ["visible", "inspect", "reject"]
    assert frame.marker_checks == 0


def test_missing_draft_editor_stops_without_inspecting_or_marking():
    frame = Frame(None)
    assert inspect(frame) == ("raw_nonunique", None)
    assert frame.marker_checks == 0


def test_compact_diagnostic_on_local_draftjs_layout():
    """Exercise the actual selector JavaScript against synthetic 26px/6px DOM."""
    playwright = __import__("pytest").importorskip("playwright.async_api")

    async def run():
        async with playwright.async_playwright() as runtime:
            browser = await runtime.chromium.launch(headless=True)
            try:
                page = await browser.new_page(viewport={"width": 1470, "height": 746})
                for height, expected in (
                    (26, ("inspector_eligible_after_failure", 0)),
                    (6, ("inspector_rejected_undersized", None)),
                ):
                    await page.set_content(
                        '<div class="public-DraftEditor-content" '
                        'contenteditable="true" role="textbox" '
                        f'style="width:660px;height:{height}px"></div>'
                    )
                    deadline = asyncio.get_running_loop().time() + 2
                    assert await zhihu._body_resolution_state(page, 0, deadline) == expected
                await page.set_content("<main></main>")
                deadline = asyncio.get_running_loop().time() + 2
                assert await zhihu._body_resolution_state(page, 0, deadline) == (
                    "raw_nonunique", None
                )
            finally:
                await browser.close()

    asyncio.run(run())
