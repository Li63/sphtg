"""Toutiao outcome verification uses only stable, complete management rows."""

from __future__ import annotations

import asyncio
import hashlib
from datetime import datetime
from types import SimpleNamespace
from zoneinfo import ZoneInfo

import pytest

from app import toutiao_list_preflight as listing
from app import unknown_toutiao as verifier
from app.schemas import Account, UnknownVerifyRequest, UnknownVerifyResult


SUBJECT = hashlib.sha256(b"toutiao\x0012345").hexdigest()
TITLE = "2026年12月临潼合同长质保的延保雨棚供应商能不能做？"
BEIJING = ZoneInfo("Asia/Shanghai")


def request() -> UnknownVerifyRequest:
    checkpoint = datetime(2026, 12, 5, 1, 27, 21, tzinfo=BEIJING)
    return UnknownVerifyRequest(
        platform_code="toutiao",
        account=Account(id=1, platform_code="toutiao", platform_subject_hash=SUBJECT),
        title=TITLE, window_start=checkpoint.replace(hour=1, minute=22),
        window_end=checkpoint.replace(hour=3, minute=27), checkpoint_at=checkpoint,
    )


def page_evidence(subject: str = SUBJECT) -> listing.ListingPage:
    return listing.ListingPage(
        kind="content_all", subject_hash=subject, page_number=1, total_pages=1,
        total_items=2, loaded=True, filter_verified=True, active_page_verified=True,
        next_page_available=False,
        row_hashes=(
            hashlib.sha256(b"toutiao:post:101").hexdigest(),
            hashlib.sha256(b"toutiao:post:100").hexdigest(),
        ),
        title_hashes=(listing.title_digest(TITLE), listing.title_digest(TITLE)),
        row_states=("已发布", "已发布"),
        row_times=("12-05 01:27", "12-04 16:19"),
    )


@pytest.mark.asyncio
async def test_only_post_in_checkpoint_window_is_returned(monkeypatch) -> None:
    async def navigate(*_args):
        return None

    async def checked(*_args):
        return page_evidence(), "/item/101/"

    async def rows(*_args):
        return [
            {"kind": "article", "title_count": 1, "time_count": 1, "state_count": 1, "title": TITLE, "path": "/item/101/", "time": "12-05 01:27", "state": "已发布"},
            {"title": TITLE, "path": "/item/100/", "time": "12-04 16:19", "state": "已发布"},
        ]

    monkeypatch.setattr(listing, "_single_page", lambda *_: None)
    monkeypatch.setattr(listing, "_navigate", navigate)
    monkeypatch.setattr(listing, "_read_content_page", checked)
    monkeypatch.setattr(verifier, "_read_rows", rows)
    result = await verifier.verify_toutiao_unknown(SimpleNamespace(), request())
    assert result.supported and result.complete and result.listing_exhaustive
    assert result.current_account_verified and result.pages_scanned == 1
    assert [c.platform_post_id for c in result.candidates] == ["101"]
    assert result.candidates[0].platform_published_at.astimezone(BEIJING).hour == 1


@pytest.mark.asyncio
@pytest.mark.parametrize("state", ["已发布", "审核中"])
async def test_two_posts_in_checkpoint_window_remain_ambiguous(monkeypatch, state: str) -> None:
    async def navigate(*_args):
        return None

    async def checked(*_args):
        return page_evidence(), "/item/101/"

    async def rows(*_args):
        return [
            {"kind": "article", "title_count": 1, "time_count": 1, "state_count": 1, "title": TITLE, "path": "/item/101/", "time": "12-05 01:27", "state": state},
            {"title": TITLE, "path": "/item/100/", "time": "12-05 01:29", "state": state},
        ]

    monkeypatch.setattr(listing, "_single_page", lambda *_: None)
    monkeypatch.setattr(listing, "_navigate", navigate)
    monkeypatch.setattr(listing, "_read_content_page", checked)
    monkeypatch.setattr(verifier, "_read_rows", rows)
    result = await verifier.verify_toutiao_unknown(SimpleNamespace(), request())
    assert result.complete and len(result.candidates) == 2
    expected_state = "published" if state == "已发布" else "reviewing"
    assert {candidate.listing_state for candidate in result.candidates} == {expected_state}


@pytest.mark.asyncio
async def test_reviewing_target_is_returned_as_submitted_candidate(monkeypatch) -> None:
    async def navigate(*_args):
        return None

    async def checked(*_args):
        return page_evidence(), "/item/101/"

    async def rows(*_args):
        return [
            {"title": TITLE, "path": "/item/101/", "time": "12-05 01:27", "state": "审核中"},
            {"title": "other", "path": "/item/100/", "time": "12-04 16:19", "state": "已发布"},
        ]

    monkeypatch.setattr(listing, "_single_page", lambda *_: None)
    monkeypatch.setattr(listing, "_navigate", navigate)
    monkeypatch.setattr(listing, "_read_content_page", checked)
    monkeypatch.setattr(verifier, "_read_rows", rows)
    result = await verifier.verify_toutiao_unknown(SimpleNamespace(), request())
    assert result.complete and result.listing_exhaustive and result.current_account_verified
    assert [(candidate.platform_post_id, candidate.listing_state)
            for candidate in result.candidates] == [("101", "reviewing")]


@pytest.mark.asyncio
async def test_rejected_target_cannot_become_success(monkeypatch) -> None:
    async def navigate(*_args):
        return None

    async def checked(*_args):
        return page_evidence(), "/item/101/"

    async def rows(*_args):
        return [
            {"title": TITLE, "path": "/item/101/", "time": "12-05 01:27", "state": "未通过"},
            {"title": "other", "path": "/item/100/", "time": "12-04 16:19", "state": "已发布"},
        ]

    monkeypatch.setattr(listing, "_single_page", lambda *_: None)
    monkeypatch.setattr(listing, "_navigate", navigate)
    monkeypatch.setattr(listing, "_read_content_page", checked)
    monkeypatch.setattr(verifier, "_read_rows", rows)
    result = await verifier.verify_toutiao_unknown(SimpleNamespace(), request())
    assert not result.complete and not result.listing_exhaustive
    assert result.failure_substage == "same_title_non_success_ambiguous"
    assert not result.candidates


@pytest.mark.asyncio
async def test_bound_account_mismatch_fails_closed(monkeypatch) -> None:
    async def navigate(*_args):
        return None

    async def checked(*_args):
        return page_evidence("b" * 64), "/item/101/"

    monkeypatch.setattr(listing, "_single_page", lambda *_: None)
    monkeypatch.setattr(listing, "_navigate", navigate)
    monkeypatch.setattr(listing, "_read_content_page", checked)
    result = await verifier.verify_toutiao_unknown(SimpleNamespace(), request())
    assert not result.complete and not result.current_account_verified


@pytest.mark.asyncio
async def test_second_dom_read_must_match_checked_rows() -> None:
    checked = page_evidence()
    page = SimpleNamespace(evaluate=lambda *_: None)
    async def evaluate(*_args):
        return {"rows": [
            {"kind": "article", "title_count": 1, "time_count": 1, "state_count": 1, "title": "changed", "path": "/item/101/", "time": "12-05 01:27", "state": "已发布"},
            {"kind": "article", "title_count": 1, "time_count": 1, "state_count": 1, "title": TITLE, "path": "/item/100/", "time": "12-04 16:19", "state": "已发布"},
        ]}
    page.evaluate = evaluate
    with pytest.raises(listing._Reject) as raised:
        await verifier._read_rows(page, checked)
    assert raised.value.code == "pagination_rows_recheck_changed"
    assert (raised.value.observed_rows, raised.value.expected_rows) == (2, 2)


@pytest.mark.asyncio
async def test_second_dom_read_count_drop_is_separate_from_initial_loading() -> None:
    checked = page_evidence()

    async def evaluate(*_args):
        return {"rows": [
            {"kind": "article", "title_count": 1, "time_count": 1, "state_count": 1, "title": TITLE, "path": "/item/101/", "time": "12-05 01:27", "state": "已发布"},
        ]}

    with pytest.raises(listing._Reject) as raised:
        await verifier._read_rows(SimpleNamespace(evaluate=evaluate), checked)
    assert raised.value.code == "pagination_rows_recheck_changed"
    assert (raised.value.observed_rows, raised.value.expected_rows) == (1, 2)


@pytest.mark.asyncio
async def test_second_dom_read_accepts_unchanged_rows() -> None:
    checked = page_evidence()
    async def evaluate(*_args):
        return {"rows": [
            {"kind": "article", "title_count": 1, "time_count": 1, "state_count": 1, "title": TITLE, "path": "/item/101/", "time": "12-05 01:27", "state": "已发布"},
            {"kind": "article", "title_count": 1, "time_count": 1, "state_count": 1, "title": TITLE, "path": "/item/100/", "time": "12-04 16:19", "state": "已发布"},
        ]}
    rows = await verifier._read_rows(SimpleNamespace(evaluate=evaluate), checked)
    assert len(rows) == 2


def test_partial_year_is_only_resolved_within_the_checkpoint_window() -> None:
    req = request()
    assert verifier._platform_minute("12-05 01:27", req) == datetime(2026, 12, 5, 1, 27, tzinfo=BEIJING)
    assert verifier._platform_minute("12-04 16:19", req) is None
    assert verifier._platform_minute("just now", req) is None


@pytest.mark.asyncio
@pytest.mark.parametrize("failure, expected", [
    (listing._Reject("pagination_incomplete"), "pagination_incomplete"),
    (listing._Reject("row_unverified"), "row_unverified"),
    (asyncio.TimeoutError(), "verification_timeout"),
])
async def test_incomplete_read_only_listing_reports_only_fixed_substage(
    monkeypatch, failure, expected,
) -> None:
    async def navigate(*_args):
        return None

    async def failed_page(*_args):
        raise failure

    monkeypatch.setattr(listing, "_single_page", lambda *_: None)
    monkeypatch.setattr(listing, "_navigate", navigate)
    monkeypatch.setattr(listing, "_read_content_page", failed_page)
    result = await verifier.verify_toutiao_unknown(SimpleNamespace(), request())
    assert result.error_code == "platform_down"
    assert result.failure_substage == expected
    assert not result.complete and not result.listing_exhaustive
    assert not result.current_account_verified and not result.candidates
    assert result.pages_scanned == 0


def test_read_only_failure_substage_rejects_raw_page_or_exception_text() -> None:
    from pydantic import ValidationError

    with pytest.raises(ValidationError):
        UnknownVerifyResult(failure_substage="pagination_incomplete: private title")



def test_read_only_pages_scanned_is_bounded() -> None:
    from pydantic import ValidationError

    with pytest.raises(ValidationError):
        UnknownVerifyResult(pages_scanned=51)
    with pytest.raises(ValidationError):
        UnknownVerifyResult(pages_scanned=-1)
    assert UnknownVerifyResult(pages_scanned=22).pages_scanned == 22



def test_row_counts_are_bounded() -> None:
    from pydantic import ValidationError

    assert UnknownVerifyResult(row_count_observed=11, row_count_expected=10)
    with pytest.raises(ValidationError):
        UnknownVerifyResult(row_count_observed=12)
    with pytest.raises(ValidationError):
        UnknownVerifyResult(row_count_expected=11)


@pytest.mark.asyncio
async def test_mixed_page_recheck_includes_micro_identity_and_title() -> None:
    micro = {"kind": "weitoutiao", "micro_id": "1234567890123456", "title": "other",
             "time": "1796405220", "state": "2"}
    article = {"kind": "article", "title_count": 1, "time_count": 1, "state_count": 1,
               "title": TITLE, "path": "/item/101/", "time": "12-05 01:27", "state": "已发布"}
    evidence = [listing._row_evidence(row) for row in (article, micro)]
    checked = listing.ListingPage(
        kind="content_all", subject_hash=SUBJECT, page_number=1, total_pages=1,
        total_items=2, loaded=True, filter_verified=True, active_page_verified=True,
        next_page_available=False, row_hashes=tuple(row[0] for row in evidence),
        title_hashes=tuple(row[1] for row in evidence),
        row_states=tuple(row[2] for row in evidence),
        row_times=tuple(row[3] for row in evidence),
    )
    async def evaluate(*_args):
        return {"rows": [article, micro]}
    assert len(await verifier._read_rows(SimpleNamespace(evaluate=evaluate), checked)) == 2
    micro["micro_id"] = "1234567890123457"
    with pytest.raises(listing._Reject) as raised:
        await verifier._read_rows(SimpleNamespace(evaluate=evaluate), checked)
    assert raised.value.code == "pagination_rows_recheck_changed"


@pytest.mark.asyncio
async def test_same_title_micro_in_checkpoint_window_blocks_article_success(monkeypatch) -> None:
    article = {"kind": "article", "title": TITLE, "path": "/item/101/",
               "time": "12-05 01:27", "state": "已发布"}
    micro = {"kind": "weitoutiao", "title": TITLE, "micro_id": "1234567890123456",
             "time": "1796405220", "state": "2"}
    evidence = [listing._row_evidence({**article, "title_count": 1, "time_count": 1, "state_count": 1}),
                listing._row_evidence(micro)]
    checked = listing.ListingPage(
        kind="content_all", subject_hash=SUBJECT, page_number=1, total_pages=1,
        total_items=2, loaded=True, filter_verified=True, active_page_verified=True,
        next_page_available=False, row_hashes=tuple(row[0] for row in evidence),
        title_hashes=tuple(row[1] for row in evidence),
        row_states=tuple(row[2] for row in evidence), row_times=tuple(row[3] for row in evidence),
    )
    async def navigate(*_args):
        return None
    async def checked_page(*_args):
        return checked, "article:/item/101/"
    async def rows(*_args):
        return [article, micro]
    monkeypatch.setattr(listing, "_single_page", lambda *_: None)
    monkeypatch.setattr(listing, "_navigate", navigate)
    monkeypatch.setattr(listing, "_read_content_page", checked_page)
    monkeypatch.setattr(verifier, "_read_rows", rows)
    result = await verifier.verify_toutiao_unknown(SimpleNamespace(), request())
    assert not result.complete and not result.candidates
    assert result.failure_substage == "same_title_micro_ambiguous"

@pytest.mark.asyncio
@pytest.mark.parametrize("other, complete, expected_ids", [
    ({"kind": "article", "title": TITLE, "path": "/item/100/",
      "time": "12-04 16:19", "state": "审核中"}, True, ["101"]),
    ({"kind": "article", "title": TITLE, "path": "/item/100/",
      "time": "12-05 01:29", "state": "审核中"}, True, ["101", "100"]),
    ({"kind": "article", "title": TITLE, "path": "/item/100/",
      "time": "just now", "state": "审核中"}, False, []),
    ({"kind": "article", "title": TITLE, "path": "/item/100/",
      "time": "12-05 01:29", "state": "未通过"}, False, []),
    ({"kind": "weitoutiao", "title": TITLE, "micro_id": "1234567890123456",
      "time": "1796335200", "state": "2"}, True, ["101"]),
    ({"kind": "weitoutiao", "title": TITLE, "micro_id": "1234567890123456",
      "time": "0000000000", "state": "2"}, False, []),
    ({"kind": "article", "title": TITLE, "path": "/item/100/",
      "time": "12-32 16:19", "state": "已发布"}, False, []),
])
async def test_same_title_other_row_only_excluded_when_time_proves_outside_window(
    monkeypatch, other: dict, complete: bool, expected_ids: list[str],
) -> None:
    current = {"kind": "article", "title": TITLE, "path": "/item/101/",
               "time": "12-05 01:27", "state": "已发布"}
    rows = [current, other]
    evidence = [listing._row_evidence({**row, **({
        "title_count": 1, "time_count": 1, "state_count": 1,
    } if row["kind"] == "article" else {})}) for row in rows]
    checked = listing.ListingPage(
        kind="content_all", subject_hash=SUBJECT, page_number=1, total_pages=1,
        total_items=2, loaded=True, filter_verified=True, active_page_verified=True,
        next_page_available=False, row_hashes=tuple(row[0] for row in evidence),
        title_hashes=tuple(row[1] for row in evidence),
        row_states=tuple(row[2] for row in evidence),
        row_times=tuple(row[3] for row in evidence),
    )

    async def navigate(*_args):
        return None

    async def checked_page(*_args):
        return checked, "/item/101/"

    async def checked_rows(*_args):
        return rows

    monkeypatch.setattr(listing, "_single_page", lambda *_: None)
    monkeypatch.setattr(listing, "_navigate", navigate)
    monkeypatch.setattr(listing, "_read_content_page", checked_page)
    monkeypatch.setattr(verifier, "_read_rows", checked_rows)
    result = await verifier.verify_toutiao_unknown(SimpleNamespace(), request())
    assert result.complete is complete
    if complete:
        assert result.listing_exhaustive and result.current_account_verified
        assert [candidate.platform_post_id for candidate in result.candidates] == expected_ids
    else:
        expected = {
            "审核中": "same_title_reviewing_ambiguous",
            "已发布": "same_title_published_time_unverified",
            "未通过": "same_title_non_success_ambiguous",
        }.get(other["state"], "same_title_micro_ambiguous")
        assert result.failure_substage == expected
        assert not result.candidates
