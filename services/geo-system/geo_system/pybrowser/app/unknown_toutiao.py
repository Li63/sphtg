"""Read-only Toutiao outcome check using the reviewed management-list DOM.

The adapter never opens an editor. A changed list, account, pager, or time
format leaves the record unknown rather than guessing that a submit worked.
"""

from __future__ import annotations

import asyncio
import hmac
import re
from datetime import datetime
from zoneinfo import ZoneInfo

from .errors import ErrorCode
from .schemas import UnknownVerifyCandidate, UnknownVerifyRequest, UnknownVerifyResult
from . import toutiao_list_preflight as listing


_BEIJING = ZoneInfo("Asia/Shanghai")
_LOCAL_MINUTE = re.compile(r"(?:(\d{4})-)?(\d{2})-(\d{2}) (\d{2}):(\d{2})\Z")


def _platform_time_scope(value: str, request: UnknownVerifyRequest) -> tuple[str, datetime | None]:
    """Distinguish a valid outside-window time from one we cannot verify."""

    match = _LOCAL_MINUTE.fullmatch(value)
    if not match or request.window_start.tzinfo is None or request.window_end.tzinfo is None:
        return "unverified", None
    year_text, month, day, hour, minute = match.groups()
    years = [int(year_text)] if year_text else range(
        request.window_start.astimezone(_BEIJING).year - 1,
        request.window_end.astimezone(_BEIJING).year + 2,
    )
    candidates = []
    valid_calendar_years = 0
    for year in years:
        try:
            observed = datetime(year, int(month), int(day), int(hour), int(minute), tzinfo=_BEIJING)
        except ValueError:
            if year_text:
                return "unverified", None
            continue
        valid_calendar_years += 1
        if request.window_start <= observed <= request.window_end:
            candidates.append(observed)
    if len(candidates) == 1:
        return "inside", candidates[0]
    return ("outside" if valid_calendar_years and not candidates else "unverified"), None


def _platform_minute(value: str, request: UnknownVerifyRequest) -> datetime | None:
    """Resolve the year only when the checkpoint window makes it unique."""

    return _platform_time_scope(value, request)[1]


async def _read_rows(page: object, checked: listing.ListingPage) -> list[dict]:
    """Read row fields again and prove they are the validated page's rows."""

    raw = await asyncio.wait_for(page.evaluate(listing._CONTENT_JS), 10)
    rows = raw.get("rows") if type(raw) is dict else None
    if (type(rows) is not list or len(rows) != len(checked.row_hashes)
            or len(checked.row_states) != len(rows)
            or len(checked.row_times) != len(rows)):
        raise listing._Reject(
            "pagination_rows_recheck_changed",
            observed_rows=len(rows) if type(rows) is list else 0,
            expected_rows=len(checked.row_hashes),
        )
    for index, row in enumerate(rows):
        row_hash, title_hash, state, time_text, _key, _kind = listing._row_evidence(row)
        if (not hmac.compare_digest(row_hash, checked.row_hashes[index])
                or not hmac.compare_digest(title_hash, checked.title_hashes[index])
                or state != checked.row_states[index]
                or time_text != checked.row_times[index]):
            raise listing._Reject(
                "pagination_rows_recheck_changed",
                observed_rows=len(rows), expected_rows=len(checked.row_hashes),
            )
    return rows


def _micro_time_scope(value: str, request: UnknownVerifyRequest) -> str:
    if not re.fullmatch(r"[0-9]{10}|[0-9]{13}", value):
        return "unverified"
    timestamp = int(value)
    if len(value) == 13:
        timestamp /= 1000
    try:
        observed = datetime.fromtimestamp(timestamp, tz=_BEIJING)
    except (OverflowError, OSError, ValueError):
        return "unverified"
    if not 2000 <= observed.year <= 2100:
        return "unverified"
    return "inside" if request.window_start <= observed <= request.window_end else "outside"


async def verify_toutiao_unknown(page: object, request: UnknownVerifyRequest) -> UnknownVerifyResult:
    """Exhaustively read this account's content pages and return scoped rows."""

    observed: list[UnknownVerifyCandidate] = []
    pages_checked = 0
    try:
        bound = request.account.platform_subject_hash.strip()
        if not listing._valid_hash(bound):
            raise listing._Reject("identity_unverified")
        listing._single_page(page)
        await listing._navigate(page, listing._CONTENT_URL, listing._CONTENT_PATH)
        first, first_path = await listing._read_content_page(page, 1, None)
        if not hmac.compare_digest(first.subject_hash, bound):
            raise listing._Reject("identity_unverified")
        pages = [first]
        row_ids: set[str] = set()
        for number in range(1, first.total_pages + 1):
            if number != 1:
                await listing._next_page(page, number, first_path)
                current, first_path = await listing._read_content_page(page, number, first.total_items)
                pages.append(current)
            else:
                current = first
            if not hmac.compare_digest(current.subject_hash, bound):
                raise listing._Reject("identity_unverified")
            rows = await _read_rows(page, current)
            if row_ids.intersection(current.row_hashes):
                raise listing._Reject("duplicate_row")
            row_ids.update(current.row_hashes)
            pages_checked += 1
            for row in rows:
                # Micro Toutiao entries count toward every page and title dedup,
                # but have no verified article destination. A same-title item in
                # the checkpoint window, or with unverifiable time, leaves
                # the result unknown.
                if row.get("kind") == "weitoutiao":
                    if listing.title_digest(row["title"]) == listing.title_digest(request.title):
                        if _micro_time_scope(row["time"], request) != "outside":
                            raise listing._Reject("same_title_micro_ambiguous")
                    continue
                listing_state = {
                    "已发布": "published",
                    "审核中": "reviewing",
                }.get(row["state"])
                same_title = listing.title_digest(row["title"]) == listing.title_digest(request.title)
                if listing_state is None:
                    if same_title and _platform_time_scope(row["time"], request)[0] != "outside":
                        raise listing._Reject("same_title_non_success_ambiguous")
                    continue
                scope, published_at = _platform_time_scope(row["time"], request)
                if scope == "unverified" and same_title:
                    substage = ("same_title_reviewing_ambiguous"
                                if listing_state == "reviewing"
                                else "same_title_published_time_unverified")
                    raise listing._Reject(substage)
                if published_at is None:
                    continue
                post = listing._POST_PATH.fullmatch(row["path"])
                observed.append(UnknownVerifyCandidate(
                    platform_code="toutiao", account_id=request.account.id,
                    account_subject_hash=current.subject_hash,
                    title=row["title"], platform_post_id=post.group(1) or post.group(2),
                    published_url="https://www.toutiao.com" + row["path"],
                    platform_published_at=published_at, listing_state=listing_state,
                ))
        if len(row_ids) != first.total_items:
            raise listing._Reject("pagination_final_count_mismatch")
        if first.total_pages > 1:
            await listing._first_page(page, first_path, first.total_pages)
        recheck, _ = await listing._read_content_page(page, 1, first.total_items)
        if recheck != first:
            raise listing._Reject("page_changed")
        return UnknownVerifyResult(
            supported=True, complete=True, listing_exhaustive=True,
            current_account_verified=True, pages_scanned=pages_checked,
            covered_start=request.window_start, covered_end=request.window_end,
            candidates=observed,
        )
    except Exception as exc:
        if isinstance(exc, listing._Reject):
            substage = exc.detail or exc.code
            observed_rows, expected_rows = exc.observed_rows, exc.expected_rows
        elif listing._is_timeout_error(exc):
            substage = "verification_timeout"
            observed_rows, expected_rows = 0, 0
        else:
            raise
        return UnknownVerifyResult(
            supported=True, error_code=ErrorCode.PLATFORM_DOWN.value,
            error_detail="头条只读列表证据不完整", pages_scanned=min(pages_checked, 50),
            failure_substage=substage,
            row_count_observed=observed_rows,
            row_count_expected=expected_rows,
        )
