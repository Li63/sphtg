"""Body-image commit failures retain fixed stages without changing submit behavior."""

from __future__ import annotations

from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers import toutiao as module
from app.publishers.toutiao import ToutiaoPublisher


@pytest.mark.asyncio
@pytest.mark.parametrize(("failed_at", "expected"), [
    ("confirm", "toutiao_image_commit_confirm"),
    ("overlay", "toutiao_image_commit_overlay"),
    ("node", "toutiao_image_commit_node"),
    ("identity", "toutiao_image_commit_identity"),
])
async def test_candidate_image_commit_has_fixed_failure_substage(
    monkeypatch: pytest.MonkeyPatch, failed_at: str, expected: str,
) -> None:
    publisher = ToutiaoPublisher()
    marked: list[str] = []
    monkeypatch.setattr(module.bk, "mark_failure_substage", marked.append)
    publisher._prosemirror_img_count = AsyncMock(return_value=0)  # noqa: SLF001
    publisher._wait_img_count_grew = AsyncMock(return_value=failed_at != "node")  # noqa: SLF001
    publisher._wait_new_editor_image_source = AsyncMock(  # noqa: SLF001
        side_effect=PlatformDownError("fixture") if failed_at == "identity"
        else None,
        return_value="https://example.invalid/image.png",
    )

    class Surface:
        confirm_once = AsyncMock(
            side_effect=PlatformDownError("fixture") if failed_at == "confirm" else None
        )
        wait_closed = AsyncMock(
            side_effect=PlatformDownError("fixture") if failed_at == "overlay" else None
        )

    surface = Surface()
    with pytest.raises(PlatformDownError) as caught:
        await publisher._commit_inline_image(  # noqa: SLF001
            object(), [], surface, "https://example.invalid/image.png"
        )
    assert caught.value.body_write_substage == "image_commit"
    assert marked[-1:] == [expected]
    surface.confirm_once.assert_awaited_once()
    if failed_at == "confirm":
        surface.wait_closed.assert_not_awaited()
    else:
        surface.wait_closed.assert_awaited_once()
    if failed_at in {"confirm", "overlay"}:
        publisher._wait_img_count_grew.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_candidate_image_identity_mismatch_stops_with_fixed_substage(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    marked: list[str] = []
    monkeypatch.setattr(module.bk, "mark_failure_substage", marked.append)
    publisher._prosemirror_img_count = AsyncMock(return_value=0)  # noqa: SLF001
    publisher._wait_img_count_grew = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._wait_new_editor_image_source = AsyncMock(  # noqa: SLF001
        return_value="https://example.invalid/other.png"
    )

    class Surface:
        confirm_once = AsyncMock()
        wait_closed = AsyncMock()

    with pytest.raises(PlatformDownError):
        await publisher._commit_inline_image(  # noqa: SLF001
            object(), [], Surface(), "https://example.invalid/image.png"
        )
    assert marked == ["toutiao_image_commit_identity"]


@pytest.mark.asyncio
async def test_candidate_image_commit_success_has_no_failure_substage(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    marked: list[str] = []
    monkeypatch.setattr(module.bk, "mark_failure_substage", marked.append)
    publisher._prosemirror_img_count = AsyncMock(return_value=0)  # noqa: SLF001
    publisher._wait_img_count_grew = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._wait_new_editor_image_source = AsyncMock(  # noqa: SLF001
        return_value="https://example.invalid/image.png"
    )

    class Surface:
        confirm_once = AsyncMock()
        wait_closed = AsyncMock()

    assert await publisher._commit_inline_image(  # noqa: SLF001
        object(), [], Surface(), "https://example.invalid/image.png"
    ) == "https://example.invalid/image.png"
    assert marked == []
