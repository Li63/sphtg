"""Offline Toutiao list evidence tests; no real account or final submit."""

from __future__ import annotations

from dataclasses import replace

import pytest

from app.toutiao_list_preflight import (
    ListingPage,
    check_toutiao_list_pages,
    inspect_toutiao_no_duplicate,
    title_digest,
)

SUBJECT = "a" * 64
SAMPLE = "头条预填-84097828fc31a8c8d29210df"


def _row(number: int) -> str:
    return f"{number:064x}"


def _pages(kind: str, total: int) -> tuple[ListingPage, ...]:
    count = max(1, (total + 9) // 10)
    return tuple(
        ListingPage(
            kind=kind,
            subject_hash=SUBJECT,
            page_number=page,
            total_pages=count,
            total_items=total,
            loaded=True,
            filter_verified=True,
            active_page_verified=True,
            next_page_available=page < count,
            row_hashes=tuple(_row(i) for i in range((page - 1) * 10, min(page * 10, total))),
            title_hashes=tuple(
                title_digest(f"existing-{i}")
                for i in range((page - 1) * 10, min(page * 10, total))
            ),
        )
        for page in range(1, count + 1)
    )


def _check(
    draft: tuple[ListingPage, ...] | None = None,
    content: tuple[ListingPage, ...] | None = None,
    *, draft_recheck: ListingPage | None = None,
    content_recheck: ListingPage | None = None,
    subject: str = SUBJECT,
) -> str:
    draft = _pages("draft", 0) if draft is None else draft
    content = _pages("content_all", 21) if content is None else content
    return check_toutiao_list_pages(
        draft,
        draft[0] if draft_recheck is None else draft_recheck,
        content,
        content[0] if content_recheck is None else content_recheck,
        subject,
        SAMPLE,
    ).code


def test_complete_draft_and_content_walk_clears_only_exact_sample() -> None:
    draft = _pages("draft", 0)
    content = _pages("content_all", 468)
    result = check_toutiao_list_pages(
        draft, draft[0], content, content[0], SUBJECT, SAMPLE,
    )
    assert (result.code, result.pages_checked, result.rows_seen) == ("clear", 48, 468)
    assert title_digest(" a\u00a0b ") == title_digest("a b")


def test_sample_title_must_fit_the_title_written_by_the_adapter() -> None:
    from app.publishers.toutiao import _truncate_toutiao_title

    assert len(SAMPLE) <= 30
    assert _truncate_toutiao_title(SAMPLE) == SAMPLE
    draft = _pages("draft", 0)
    content = _pages("content_all", 1)
    oversized = SAMPLE + "bb"
    assert check_toutiao_list_pages(
        draft, draft[0], content, content[0], SUBJECT, oversized,
    ).code == "filter_unverified"


@pytest.mark.parametrize(
    ("change", "expected"),
    [
        (lambda p: replace(p, subject_hash="b" * 64), "identity_unverified"),
        (lambda p: replace(p, filter_verified=False), "filter_unverified"),
        (lambda p: replace(p, active_page_verified=False), "pagination_incomplete"),
        (lambda p: replace(p, next_page_available=False), "pagination_incomplete"),
        (lambda p: replace(p, total_items=22), "pagination_incomplete"),
        (lambda p: replace(p, title_hashes=(title_digest(SAMPLE), *p.title_hashes[1:])), "duplicate_title"),
        (lambda p: replace(p, sample_family_present=True), "duplicate_title"),
    ],
)
def test_draft_or_content_evidence_failure_blocks(change, expected: str) -> None:
    pages = _pages("content_all", 21)
    changed = (change(pages[0]), *pages[1:])
    assert _check(content=changed, content_recheck=changed[0]) == expected


def test_incomplete_walk_and_changed_first_page_block() -> None:
    pages = _pages("content_all", 21)
    assert _check(content=pages[:2]) == "pagination_incomplete"
    assert _check(content=pages, content_recheck=replace(pages[0], loaded=False)) == "page_changed"


def test_duplicate_row_and_missing_draft_evidence_block() -> None:
    pages = _pages("content_all", 21)
    duplicate = replace(pages[1], row_hashes=(pages[0].row_hashes[0], *pages[1].row_hashes[1:]))
    assert _check(content=(pages[0], duplicate, pages[2])) == "duplicate_row"
    assert check_toutiao_list_pages(
        None, None, pages, pages[0], SUBJECT, SAMPLE,
    ).code == "extractor_unavailable"


@pytest.mark.asyncio
async def test_live_entry_point_stays_closed_without_a_browser_page() -> None:
    result = await inspect_toutiao_no_duplicate(object(), SUBJECT, SAMPLE)
    assert (result.code, result.pages_checked, result.rows_seen) == (
        "page_unavailable", 0, 0,
    )
