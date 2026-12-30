from __future__ import annotations

import re

import pytest

from app.errors import PlatformDownError
from app.publishers import formkit


class _Candidate:
    def __init__(
        self,
        *,
        kind: str = "contenteditable",
        tag_name: str = "div",
        visible: bool = True,
        writable: bool = True,
        readonly: bool = False,
        eligible_tiers: set[str] | None = None,
    ) -> None:
        self.kind = kind
        self.tag_name = tag_name
        self.visible = visible
        self.writable = writable
        self.readonly = readonly
        self.eligible_tiers = eligible_tiers or set()
        self.evaluations: list[dict[str, object]] = []
        self.markers: set[str] = set()

    async def count(self) -> int:
        return 1

    async def is_visible(self) -> bool:
        return self.visible

    async def evaluate(self, script: str, options: object = None):
        if script == formkit._INSPECT_EDITOR_JS:  # noqa: SLF001
            assert isinstance(options, dict)
            self.evaluations.append(options)
            return {
                "eligible": options["tier"] in self.eligible_tiers,
                "kind": self.kind,
                "tag_name": self.tag_name,
            }
        if script == formkit._SET_EDITOR_MARKER_JS:  # noqa: SLF001
            self.markers.add(str(options))
            return None
        if "el.disabled || el.readOnly" in script:
            return self.readonly
        if "el instanceof HTMLInputElement" in script or "el instanceof HTMLTextAreaElement" in script:
            return self.writable
        raise AssertionError(f"unexpected script: {script}")


class _Candidates:
    def __init__(self, candidates: list[_Candidate]) -> None:
        self.candidates = candidates

    async def count(self) -> int:
        return len(self.candidates)

    async def evaluate_all(self, script: str, argument: object = None):
        assert script == formkit._CLEAR_EDITOR_MARKER_JS  # noqa: SLF001
        for candidate in self.candidates:
            candidate.markers.discard(str(argument))

    @property
    def first(self) -> _Candidate:
        return self.candidates[0]

    def nth(self, index: int) -> _Candidate:
        return self.candidates[index]


class _Frame:
    def __init__(self, matches: dict[str, list[_Candidate]] | None = None) -> None:
        self.matches = matches or {}

    def locator(self, selector: str) -> _Candidates:
        marker_match = re.fullmatch(r'\[(data-geo-[a-z0-9-]+)="1"\]', selector)
        if marker_match:
            marker = marker_match.group(1)
            marked = {
                id(candidate): candidate
                for candidates in self.matches.values()
                for candidate in candidates
                if marker in candidate.markers
            }
            return _Candidates(list(marked.values()))
        return _Candidates(self.matches.get(selector, []))


class _Page:
    def __init__(self, *frames: _Frame) -> None:
        self.frames = list(frames)


@pytest.mark.asyncio
async def test_detector_prioritizes_stable_business_hook_across_frames() -> None:
    framework = _Candidate(kind="prosemirror", eligible_tiers={"framework"})
    business = _Candidate(kind="contenteditable", eligible_tiers={"business_attribute"})
    page = _Page(
        _Frame({'.ProseMirror[contenteditable="true"]': [framework]}),
        _Frame({'[data-testid*="editor" i]': [business]}),
    )

    detected = await formkit.detect_body_editor(page, timeout=0)

    assert detected is not None
    assert detected.locator is business
    assert detected.priority == "business_attribute"
    assert detected.frame_scope == "iframe"
    assert detected.root is page.frames[1]
    # The lower-priority framework candidate must not even be inspected once a
    # higher-priority stable business hook has succeeded.
    assert framework.evaluations == []


@pytest.mark.asyncio
async def test_detector_skips_hidden_and_ineligible_candidates() -> None:
    hidden = _Candidate(visible=False, eligible_tiers={"framework"})
    disabled_or_readonly = _Candidate(eligible_tiers=set())
    writable = _Candidate(kind="draftjs", eligible_tiers={"framework"})
    selector = '.public-DraftEditor-content[contenteditable="true"]'
    page = _Page(_Frame({selector: [hidden, disabled_or_readonly, writable]}))

    detected = await formkit.detect_body_editor(page, timeout=0)

    assert detected is not None
    assert detected.locator is writable
    assert detected.kind == "draftjs"
    assert detected.selector == selector
    assert hidden.evaluations == []
    assert disabled_or_readonly.evaluations == [
        {"tier": "framework", "child_frame": False}
    ]


@pytest.mark.asyncio
async def test_detector_recognizes_tinymce_inside_iframe_without_body_readback() -> None:
    editor = _Candidate(
        kind="tinymce", tag_name="body", eligible_tiers={"framework"}
    )
    selector = 'body#tinymce[contenteditable="true"]'
    page = _Page(_Frame(), _Frame({selector: [editor]}))

    detected = await formkit.detect_body_editor(page, timeout=0)

    assert detected is not None
    assert detected.kind == "tinymce"
    assert detected.frame_scope == "iframe"
    assert editor.evaluations == [{"tier": "framework", "child_frame": True}]
    assert detected.safe_metadata() == {
        "kind": "tinymce",
        "selector": selector,
        "priority": "framework",
        "frame_scope": "iframe",
        "tag_name": "body",
    }
    assert "locator=" not in repr(detected)
    assert "root=" not in repr(detected)


@pytest.mark.asyncio
async def test_detector_rejects_unqualified_page_wide_contenteditable() -> None:
    page_shell = _Candidate(eligible_tiers=set())
    page = _Page(_Frame({'[contenteditable="true"]': [page_shell]}))

    detected = await formkit.detect_body_editor(page, timeout=0)

    assert detected is None
    assert {item["tier"] for item in page_shell.evaluations} == {
        "accessible_semantics",
        "dom_fallback",
    }


def test_detector_script_enforces_writable_and_fail_closed_guards() -> None:
    script = formkit._INSPECT_EDITOR_JS  # noqa: SLF001

    assert "el.disabled || el.readOnly" in script
    assert "aria-disabled" in script
    assert "el.isContentEditable" in script
    assert "pageWide" in script
    assert "parentEditable" in script
    assert "tag === 'body'" in script
    assert "!!framework && bodySemantic" in script
    assert "largeEnough && !reject.test(allSemantic)" in script
    assert "compactBodyClass && !reject.test(allSemantic)" in script
    assert "rect.width >= 100 && rect.height >= 8" in script
    # The probe may inspect labels/attributes but must never extract or return
    # the draft body itself.
    assert "innerHTML" not in script
    assert "textContent: " not in script


@pytest.mark.asyncio
async def test_detector_recognizes_ueditor_only_in_child_frame() -> None:
    main_body = _Candidate(kind="", tag_name="body")
    iframe_body = _Candidate(
        kind="ueditor", tag_name="body", eligible_tiers={"framework"}
    )
    selector = 'body.view[contenteditable="true"]'
    page = _Page(
        _Frame({selector: [main_body]}),
        _Frame({selector: [iframe_body]}),
    )

    detected = await formkit.detect_body_editor(page, timeout=0)

    assert detected is not None
    assert detected.kind == "ueditor"
    assert detected.root is page.frames[1]
    assert main_body.evaluations == [{"tier": "framework", "child_frame": False}]
    assert iframe_body.evaluations == [{"tier": "framework", "child_frame": True}]


@pytest.mark.asyncio
async def test_resolver_prefers_dedicated_selector_without_detector(monkeypatch) -> None:
    editor = _Candidate(eligible_tiers={"dedicated"})
    page = _Page(_Frame({".platform-editor": [editor]}))

    async def detector_must_not_run(*args, **kwargs):
        raise AssertionError("generic detector unexpectedly ran")

    monkeypatch.setattr(formkit, "detect_body_editor", detector_must_not_run)
    detected = await formkit.resolve_body_editor(
        page,
        (".platform-editor",),
        timeout=0,
        marker="data-geo-platform-body",
    )

    assert detected is not None
    assert detected.locator is editor
    assert detected.root is page
    assert detected.selector == '[data-geo-platform-body="1"]'
    assert detected.priority == "dedicated"
    assert editor.markers == {"data-geo-platform-body"}


@pytest.mark.asyncio
async def test_compact_body_requires_explicit_selector_and_unique_raw_match() -> None:
    selector = ".public-DraftEditor-content"
    body = _Candidate(kind="draftjs", eligible_tiers={"dedicated_compact"})
    page = _Page(_Frame({selector: [body]}))

    assert await formkit.resolve_body_editor(
        page, (selector,), timeout=0, marker="data-geo-body"
    ) is None
    detected = await formkit.resolve_body_editor(
        page, (selector,), timeout=0, marker="data-geo-body",
        compact_dedicated_selectors=(selector,),
    )

    assert detected is not None
    assert detected.locator is body
    assert {"tier": "dedicated_compact", "child_frame": False} in body.evaluations


@pytest.mark.asyncio
async def test_compact_body_rejects_multiple_raw_candidates() -> None:
    selector = ".cfh_editor_area[contenteditable='true']"
    body = _Candidate(eligible_tiers={"dedicated_compact"})
    other = _Candidate(eligible_tiers=set())
    page = _Page(_Frame({selector: [body, other]}))

    detected = await formkit.resolve_body_editor(
        page, (selector,), timeout=0, marker="data-geo-body",
        compact_dedicated_selectors=(selector,),
    )

    assert detected is None
    assert body.markers == set()


@pytest.mark.asyncio
async def test_compact_body_rejects_incomplete_frame_inventory() -> None:
    selector = ".public-DraftEditor-content"
    body = _Candidate(eligible_tiers={"dedicated_compact"})

    class BrokenFrame:
        def locator(self, _selector):
            raise RuntimeError("detached frame")

    page = _Page(_Frame({selector: [body]}), BrokenFrame())
    detected = await formkit.resolve_body_editor(
        page, (selector,), timeout=0, marker="data-geo-body",
        compact_dedicated_selectors=(selector,),
    )

    assert detected is None
    assert body.markers == set()


@pytest.mark.asyncio
async def test_compact_body_rejects_unlisted_selector_before_dom_access() -> None:
    with pytest.raises(ValueError, match="compact selectors"):
        await formkit.resolve_body_editor(
            _Page(_Frame()), (".body",), timeout=0,
            marker="data-geo-body",
            compact_dedicated_selectors=(".comment",),
        )


@pytest.mark.asyncio
async def test_resolver_skips_unsafe_first_dedicated_match() -> None:
    title = _Candidate(eligible_tiers=set())
    body = _Candidate(eligible_tiers={"dedicated"})
    page = _Page(_Frame({".broad-editor": [title, body]}))

    detected = await formkit.resolve_body_editor(
        page,
        (".broad-editor",),
        timeout=0,
        marker="data-geo-platform-body",
    )

    assert detected is not None
    assert detected.locator is body
    assert title.markers == set()
    assert body.markers == {"data-geo-platform-body"}


@pytest.mark.asyncio
async def test_resolver_rejects_multiple_safe_dedicated_matches() -> None:
    title_like = _Candidate(eligible_tiers={"dedicated"})
    body_like = _Candidate(eligible_tiers={"dedicated"})
    page = _Page(_Frame({".broad-editor": [title_like, body_like]}))

    detected = await formkit.resolve_body_editor(
        page,
        (".broad-editor",),
        timeout=0,
        marker="data-geo-platform-body",
    )

    assert detected is None
    assert title_like.markers == set()
    assert body_like.markers == set()


@pytest.mark.asyncio
async def test_detector_rejects_ambiguous_framework_editors() -> None:
    title_like = _Candidate(kind="prosemirror", eligible_tiers={"framework"})
    body_like = _Candidate(kind="prosemirror", eligible_tiers={"framework"})
    selector = '.ProseMirror[contenteditable="true"]'
    page = _Page(_Frame({selector: [title_like, body_like]}))

    detected = await formkit.detect_body_editor(page, timeout=0)

    assert detected is None


@pytest.mark.asyncio
async def test_resolver_replaces_stale_marker_before_marking_new_editor(
    monkeypatch,
) -> None:
    marker = "data-geo-platform-body"
    stale = _Candidate()
    stale.markers.add(marker)
    current = _Candidate(eligible_tiers={"dedicated"})
    page = _Page(
        _Frame({".stale-editor": [stale]}),
        _Frame({".current-editor": [current]}),
    )

    async def detector_must_not_run(*args, **kwargs):
        raise AssertionError("generic detector unexpectedly ran")

    monkeypatch.setattr(formkit, "detect_body_editor", detector_must_not_run)
    detected = await formkit.resolve_body_editor(
        page,
        (".current-editor",),
        timeout=0,
        marker=marker,
    )

    assert detected is not None
    assert detected.locator is current
    assert stale.markers == set()
    assert current.markers == {marker}
    marked_count = 0
    for frame in page.frames:
        marked_count += await frame.locator(detected.selector).count()
    assert marked_count == 1


@pytest.mark.asyncio
async def test_resolver_falls_back_to_detector_and_marks_result() -> None:
    editor = _Candidate(kind="prosemirror", eligible_tiers={"framework"})
    selector = '.ProseMirror[contenteditable="true"]'
    page = _Page(_Frame({selector: [editor]}))

    detected = await formkit.resolve_body_editor(
        page,
        (".missing-platform-editor",),
        timeout=0,
        marker="data-geo-fallback-body",
    )

    assert detected is not None
    assert detected.locator is editor
    assert detected.root is page
    assert detected.selector == '[data-geo-fallback-body="1"]'
    assert detected.priority == "framework"
    assert editor.markers == {"data-geo-fallback-body"}


@pytest.mark.asyncio
async def test_resolver_preserves_iframe_root_for_dedicated_editor() -> None:
    editor = _Candidate(tag_name="body", eligible_tiers={"dedicated"})
    iframe = _Frame({"body.editor": [editor]})
    page = _Page(_Frame(), iframe)

    detected = await formkit.resolve_body_editor(
        page,
        ("body.editor",),
        timeout=0,
        marker="data-geo-iframe-body",
    )

    assert detected is not None
    assert detected.root is iframe
    assert detected.frame_scope == "iframe"
    assert editor.evaluations == [{"tier": "dedicated", "child_frame": True}]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "marker",
    (
        "data-editor",
        "data-geo-",
        "data-geo-BODY",
        "data-geo-body'] ; alert(1) //",
        '[data-geo-body="1"]',
    ),
)
async def test_resolver_rejects_invalid_marker_before_dom_access(marker: str) -> None:
    page = _Page(_Frame())

    with pytest.raises(ValueError, match=r"data-geo-\*"):
        await formkit.resolve_body_editor(page, (), timeout=0, marker=marker)


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "candidate",
    (
        _Candidate(readonly=True, eligible_tiers={"dedicated"}),
        _Candidate(eligible_tiers=set()),
    ),
    ids=("readonly", "title-semantics"),
)
async def test_resolver_rejects_readonly_or_title_dedicated_candidate(candidate) -> None:
    page = _Page(_Frame({".title-editor": [candidate]}))

    detected = await formkit.resolve_body_editor(
        page,
        (".title-editor",),
        timeout=0,
        marker="data-geo-safe-body",
    )

    assert detected is None
    assert candidate.markers == set()


@pytest.mark.asyncio
async def test_health_with_authenticated_selectors_rejects_nonempty_public_shell(
    monkeypatch,
) -> None:
    class Body:
        async def inner_text(self, **_kwargs):
            raise AssertionError("public body text must not replace authenticated-shell evidence")

    class Page:
        url = "https://platform.invalid/"

        async def goto(self, *_args, **_kwargs):
            return None

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

        def locator(self, selector):
            assert selector == "body"
            return Body()

    async def no_sleep(_seconds):
        return None

    async def no_block(_page):
        return None

    async def no_authenticated_shell(*_args, **_kwargs):
        return None

    monkeypatch.setattr(formkit.asyncio, "sleep", no_sleep)
    monkeypatch.setattr(formkit, "classify_page_block", no_block)
    monkeypatch.setattr(formkit, "first_locator", no_authenticated_shell)

    with pytest.raises(PlatformDownError):
        await formkit.check_health_url(
            Page(),
            "https://platform.invalid/",
            healthy_selectors=("[class*=avatar]", "a[href*=logout]"),
        )


@pytest.mark.asyncio
async def test_resolver_ignores_chrome_error_child_frame_for_compact_editor() -> None:
    compact_draft = _Candidate(
        kind="draftjs",
        eligible_tiers={"dedicated_compact"},
    )

    class ErrorChildFrame:
        url = "chrome-error://chromewebdata/"

        def locator(self, _selector: str):
            raise RuntimeError("error child frame must be skipped")

    main_frame = _Frame({".public-DraftEditor-content": [compact_draft]})
    main_frame.url = "https://mp.163.com/subscribe_v4/index.html#/article-publish"
    page = _Page(main_frame, ErrorChildFrame())

    detected = await formkit.resolve_body_editor(
        page,
        (".public-DraftEditor-content", ".ql-editor", ".ProseMirror"),
        timeout=0,
        marker="data-geo-netease-body",
        compact_dedicated_selectors=(".public-DraftEditor-content", ".ql-editor", ".ProseMirror"),
    )

    assert detected is not None
    assert detected.priority == "dedicated"
    assert detected.frame_scope == "main"
    assert detected.selector == '[data-geo-netease-body="1"]'
    assert compact_draft.markers == {"data-geo-netease-body"}


@pytest.mark.asyncio
async def test_resolver_does_not_skip_chrome_error_main_frame() -> None:
    class ErrorMainFrame:
        url = "chrome-error://chromewebdata/"

        def locator(self, _selector: str):
            raise RuntimeError("main frame failed to load")

    page = _Page(ErrorMainFrame())

    detected = await formkit.resolve_body_editor(
        page,
        (".public-DraftEditor-content",),
        timeout=0,
        marker="data-geo-netease-body",
        compact_dedicated_selectors=(".public-DraftEditor-content",),
    )

    assert detected is None
