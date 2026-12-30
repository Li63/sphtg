"""Cover recheck failures retain a bounded cause without changing submit behavior."""

from __future__ import annotations

import asyncio

import pytest

from app.errors import PlatformDownError
from app.publishers import toutiao as module
from app.publishers.toutiao import ToutiaoPublisher


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("failure", "group_count", "group_visible"),
    [
        ("group_missing", 0, True),
        ("group_multiple", 2, True),
        ("group_hidden", 1, False),
        ("label", 1, True),
        ("click", 1, True),
        ("readback", 1, True),
    ],
)
async def test_candidate_no_cover_choice_classifies_failure(
    failure: str, group_count: int, group_visible: bool,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {  # noqa: SLF001
        "fields": {"cover": {
            "group_locator": ".cover-group",
            "visible_labels": ["单图", "三图", "无封面"],
        }},
    }

    class Label:
        async def count(self) -> int:
            return 0 if failure == "label" else 1

        async def is_visible(self) -> bool:
            return True

        async def inner_text(self) -> str:
            return "无封面"

        async def evaluate(self, _script: str) -> bool:
            return False

        async def click(self, **_kwargs: object) -> None:
            if failure == "click":
                raise RuntimeError("fixture click error")

        def filter(self, **_kwargs: object) -> Label:
            return self

        def nth(self, _index: int) -> Label:
            return self

    class Group:
        async def count(self) -> int:
            return group_count

        async def is_visible(self) -> bool:
            return group_visible

        def locator(self, _selector: str) -> Label:
            return Label()

    class Page:
        def locator(self, _selector: str) -> Group:
            return Group()

    with pytest.raises(PlatformDownError):
        await publisher._select_cover_radio(Page(), "无封面", 0.001)  # noqa: SLF001
    assert publisher._cover_radio_failure_category == failure  # noqa: SLF001


@pytest.mark.asyncio
async def test_candidate_no_cover_group_probe_failure_is_bounded() -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {  # noqa: SLF001
        "fields": {"cover": {
            "group_locator": ".cover-group",
            "visible_labels": ["单图", "三图", "无封面"],
        }},
    }

    class Group:
        async def count(self) -> int:
            raise RuntimeError("fixture probe failure with private details")

    class Page:
        def locator(self, _selector: str) -> Group:
            return Group()

    with pytest.raises(PlatformDownError, match="候选封面控件未确认"):
        await publisher._select_cover_radio(Page(), "无封面", 0.001)  # noqa: SLF001
    assert publisher._cover_radio_failure_category == "group_probe"  # noqa: SLF001


@pytest.mark.asyncio
async def test_candidate_no_cover_accepts_state_after_click_rerender_error() -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {  # noqa: SLF001
        "fields": {"cover": {
            "group_locator": ".cover-group",
            "visible_labels": ["单图", "三图", "无封面"],
        }},
    }
    clicks = 0
    selected = False
    reads = 0

    class Label:
        def __init__(self, stale: bool = False) -> None:
            self.stale = stale

        async def count(self) -> int:
            return 1

        async def is_visible(self) -> bool:
            return True

        async def inner_text(self) -> str:
            return "无封面"

        async def evaluate(self, _script: str) -> bool:
            if self.stale and selected:
                raise RuntimeError("fixture detached label")
            return selected

        async def click(self, **_kwargs: object) -> None:
            nonlocal clicks, selected
            clicks += 1
            selected = True
            raise RuntimeError("fixture rerender after dispatch")

        def filter(self, **_kwargs: object) -> Label:
            return self

        def nth(self, _index: int) -> Label:
            return self

    old_label = Label(stale=True)
    fresh_label = Label()

    class Group:
        async def count(self) -> int:
            return 1

        async def is_visible(self) -> bool:
            return True

        def locator(self, _selector: str) -> Label:
            return old_label if reads == 1 else fresh_label

    class Page:
        def locator(self, _selector: str) -> Group:
            nonlocal reads
            reads += 1
            return Group()

    assert await publisher._select_cover_radio(Page(), "无封面", 1.0) is True  # noqa: SLF001
    assert clicks == 1
    assert publisher._cover_radio_failure_category == ""  # noqa: SLF001


def _strict_cover_rules() -> dict:
    return {"fields": {"cover": {
        "group_locator": ".cover-group",
        "visible_labels": ["单图", "三图", "无封面"],
    }}}


class _RadioLabel:
    def __init__(self, text: str) -> None:
        self.text = text
        self.selected = False

    async def is_visible(self) -> bool:
        return True

    async def inner_text(self) -> str:
        return self.text

    async def evaluate(self, _script: str) -> bool:
        return self.selected

    async def click(self, **_kwargs: object) -> None:
        self.selected = True


class _RadioLabels:
    def __init__(self, labels: list[_RadioLabel]) -> None:
        self.labels = labels

    async def count(self) -> int:
        return len(self.labels)

    def nth(self, index: int) -> _RadioLabel:
        return self.labels[index]


class _CoverGroup:
    def __init__(self, texts: list[str]) -> None:
        self.labels = [_RadioLabel(text) for text in texts]

    async def count(self) -> int:
        return 1

    async def is_visible(self) -> bool:
        return True

    async def evaluate(self, _script: str, expected: list[str]) -> bool:
        texts = [label.text for label in self.labels]
        return all(texts.count(label) == 1 for label in expected)

    def locator(self, selector: str) -> _RadioLabels:
        assert selector == "label"
        return _RadioLabels(self.labels)


class _FallbackGroups:
    def __init__(self, groups: list[_CoverGroup]) -> None:
        self.groups = groups

    async def count(self) -> int:
        return len(self.groups)

    def nth(self, index: int) -> _CoverGroup:
        return self.groups[index]


class _MissingPrimary:
    async def count(self) -> int:
        return 0


class _FallbackPage:
    def __init__(self, groups: list[_CoverGroup]) -> None:
        self.groups = groups

    def locator(self, selector: str):
        if selector == ".cover-group":
            return _MissingPrimary()
        assert selector == '[role="radiogroup"], .byte-radio-group'
        return _FallbackGroups(self.groups)

    async def evaluate(self, _script: str) -> None:
        return None


@pytest.mark.asyncio
async def test_candidate_cover_poll_waits_for_delayed_primary_group() -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = _strict_cover_rules()  # noqa: SLF001
    group = _CoverGroup(["单图", "三图", "无封面"])
    probes = 0

    class DelayedPrimary:
        async def count(self) -> int:
            nonlocal probes
            probes += 1
            return 0 if probes == 1 else 1

        async def is_visible(self) -> bool:
            return True

        def locator(self, selector: str) -> _RadioLabels:
            return group.locator(selector)

    class Page(_FallbackPage):
        def locator(self, selector: str):
            if selector == ".cover-group":
                return DelayedPrimary()
            return super().locator(selector)

    assert await publisher._select_cover_radio(  # noqa: SLF001
        Page([]), "无封面", 0.5,
    )
    assert probes >= 2
    assert group.labels[2].selected is True


@pytest.mark.asyncio
async def test_candidate_cover_probe_has_outer_hard_timeout() -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = _strict_cover_rules()  # noqa: SLF001

    class HangingPrimary:
        async def count(self) -> int:
            await asyncio.Event().wait()
            return 0

    class Page:
        def locator(self, _selector: str) -> HangingPrimary:
            return HangingPrimary()

    started = asyncio.get_running_loop().time()
    with pytest.raises(PlatformDownError, match="选项组缺失"):
        await publisher._select_cover_radio(Page(), "无封面", 0.02)  # noqa: SLF001
    elapsed = asyncio.get_running_loop().time() - started
    assert elapsed < 0.2
    assert publisher._cover_radio_failure_category == "group_missing"  # noqa: SLF001


@pytest.mark.asyncio
async def test_candidate_cover_uses_one_exact_fallback_group() -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = _strict_cover_rules()  # noqa: SLF001
    group = _CoverGroup(["单图", "三图", "无封面"])

    assert await publisher._select_cover_radio(  # noqa: SLF001
        _FallbackPage([group]), "无封面", 0.2,
    )
    assert group.labels[2].selected is True


@pytest.mark.asyncio
async def test_candidate_cover_rejects_multiple_exact_fallback_groups() -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = _strict_cover_rules()  # noqa: SLF001
    groups = [
        _CoverGroup(["单图", "三图", "无封面"]),
        _CoverGroup(["单图", "三图", "无封面"]),
    ]

    with pytest.raises(PlatformDownError):
        await publisher._select_cover_radio(  # noqa: SLF001
            _FallbackPage(groups), "无封面", 0.2,
        )
    assert publisher._cover_radio_failure_category == "group_multiple"  # noqa: SLF001
    assert all(not group.labels[2].selected for group in groups)


@pytest.mark.asyncio
@pytest.mark.parametrize("labels", [
    ["单图", "三图"],
    ["立即发布", "定时发布"],
    ["单图", "三图", "无封面", "无封面"],
])
async def test_candidate_cover_missing_or_unrelated_fallback_times_out_closed(
    labels: list[str],
) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = _strict_cover_rules()  # noqa: SLF001

    with pytest.raises(PlatformDownError, match="选项组缺失"):
        await publisher._select_cover_radio(  # noqa: SLF001
            _FallbackPage([_CoverGroup(labels)]), "无封面", 0.02,
        )
    category = publisher._cover_radio_failure_category  # noqa: SLF001
    assert category == "group_missing"
    assert module._COVER_RECHECK_SUBSTAGES[category] == (  # noqa: SLF001
        "toutiao_cover_recheck_group_missing"
    )
