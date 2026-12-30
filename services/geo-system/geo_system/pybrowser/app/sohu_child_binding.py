"""Read-only, same-session binding of a Sohu matrix child to its numeric ID."""

from __future__ import annotations

import asyncio
import json
import re
from urllib.parse import urlsplit


_ACCOUNT_URL = "https://mp.sohu.com/accountSelect"
_LIST_PATH = "/mpbp/bp/account/listV2"
_ID = re.compile(r"[1-9][0-9]{0,19}\Z")


def account_scope(api: object, target_name: str, parent_storage: str) -> str:
    """Bind a unique child card to the saved parent in one account-list group."""
    if (type(api) is not dict or api.get("success") is False
            or not (api.get("success") is True or api.get("code") == 8800000)
            or type(api.get("data")) is not dict):
        return ""
    try:
        parent = json.loads(parent_storage)
        parent_id = str(parent["id"])
        parent_status = parent["status"]
        parent_name = parent.get("nickName") or parent.get("name")
    except (TypeError, ValueError, KeyError, AttributeError):
        return ""
    if (not _ID.fullmatch(parent_id) or type(parent_status) is not int
            or type(parent_name) is not str or not parent_name.strip()
            or type(target_name) is not str or not target_name.strip()):
        return ""
    groups = api["data"].get("data")
    if type(groups) is not list or not 1 <= len(groups) <= 100:
        return ""
    matched: list[str] = []
    paired: list[str] = []
    seen: set[tuple[str, str]] = set()
    parent_count = 0
    for group in groups:
        if type(group) is not dict:
            return ""
        parents = group.get("accountInfos")
        if type(parents) is not list or len(parents) > 500:
            return ""
        group_parents = 0
        group_children: list[str] = []
        for account in parents:
            if type(account) is not dict:
                return ""
            account_id = str(account.get("id"))
            status = account.get("status")
            name = account.get("nickName") or account.get("name")
            if (not _ID.fullmatch(account_id) or type(status) is not int
                    or type(name) is not str or not name.strip()):
                return ""
            if (account_id == parent_id and status == parent_status
                    and name.strip() == parent_name.strip()):
                parent_count += 1
                group_parents += 1
        for field in ("managerAccounts", "authorAccounts"):
            cards = group.get(field, [])
            if type(cards) is not list or len(cards) > 500:
                return ""
            for card in cards:
                if type(card) is not dict:
                    return ""
                card_id, name = str(card.get("id")), card.get("nickName")
                if not _ID.fullmatch(card_id) or type(name) is not str or not name.strip():
                    return ""
                pair = (card_id, name)
                if pair in seen:
                    return ""
                seen.add(pair)
                if name.strip() == target_name.strip():
                    matched.append(card_id)
                    group_children.append(card_id)
        if group_parents == 1 and len(group_children) == 1:
            paired.append(group_children[0])
    return paired[0] if len(matched) == len(paired) == 1 and parent_count == 1 else ""


def unique_single_child_scope(
    api: object, parent_storage: str = "",
) -> tuple[str, str, str, str]:
    """Bind the sole matrix child card when a refreshed credential has no target label.

    Fails closed whenever the authenticated listV2 response contains zero or
    multiple child cards across all groups, multiple parent accounts without a
    saved parent snapshot, or a mismatched saved parent snapshot.
    Returns ``(child_id, child_name, parent_storage, parent_id)`` or four empty strings.
    """
    empty = ("", "", "", "")
    if (type(api) is not dict or api.get("success") is False
            or not (api.get("success") is True or api.get("code") == 8800000)
            or type(api.get("data")) is not dict):
        return empty
    saved_parent_id = ""
    saved_parent_status = 0
    saved_parent_name = ""
    if parent_storage:
        try:
            parent = json.loads(parent_storage)
            saved_parent_id = str(parent["id"])
            saved_parent_status = parent["status"]
            saved_parent_name = parent.get("nickName") or parent.get("name")
        except (TypeError, ValueError, KeyError, AttributeError):
            return empty
        if (not _ID.fullmatch(saved_parent_id) or type(saved_parent_status) is not int
                or type(saved_parent_name) is not str or not saved_parent_name.strip()):
            return empty
    groups = api["data"].get("data")
    if type(groups) is not list or not 1 <= len(groups) <= 100:
        return empty
    seen: set[tuple[str, str]] = set()
    all_children: list[tuple[int, str, str]] = []
    all_parents: list[tuple[int, object, str, int]] = []
    matched_parent_groups: list[int] = []
    for idx, group in enumerate(groups):
        if type(group) is not dict:
            return empty
        parents = group.get("accountInfos")
        if type(parents) is not list or len(parents) > 500:
            return empty
        group_matched_parents = 0
        for account in parents:
            if type(account) is not dict:
                return empty
            raw_id = account.get("id")
            account_id = str(raw_id)
            status = account.get("status")
            name = account.get("nickName") or account.get("name")
            if (type(raw_id) is bool or not _ID.fullmatch(account_id)
                    or type(status) is not int
                    or type(name) is not str or not name.strip()):
                return empty
            all_parents.append((idx, raw_id, name.strip(), status))
            if parent_storage and (
                account_id == saved_parent_id and status == saved_parent_status
                and name.strip() == saved_parent_name.strip()
            ):
                group_matched_parents += 1
        if group_matched_parents > 1:
            return empty
        if group_matched_parents == 1:
            matched_parent_groups.append(idx)
        for field in ("managerAccounts", "authorAccounts"):
            cards = group.get(field, [])
            if type(cards) is not list or len(cards) > 500:
                return empty
            for card in cards:
                if type(card) is not dict:
                    return empty
                card_id, name = str(card.get("id")), card.get("nickName")
                if not _ID.fullmatch(card_id) or type(name) is not str or not name.strip():
                    return empty
                pair = (card_id, name)
                if pair in seen:
                    return empty
                seen.add(pair)
                all_children.append((idx, card_id, name.strip()))
    if len(all_children) != 1:
        return empty
    child_group_idx, child_id, child_name = all_children[0]
    if parent_storage:
        if len(matched_parent_groups) != 1 or matched_parent_groups[0] != child_group_idx:
            return empty
        resolved_parent = parent_storage
        resolved_parent_id = saved_parent_id
    else:
        if len(groups) != 1 or len(all_parents) != 1 or all_parents[0][0] != child_group_idx:
            return empty
        _, raw_id, parent_name, parent_status = all_parents[0]
        resolved_parent = json.dumps(
            {"id": raw_id, "nickName": parent_name, "status": parent_status},
            ensure_ascii=False,
        )
        resolved_parent_id = str(raw_id)
    if account_scope(api, child_name, resolved_parent) != child_id:
        return empty
    return (child_id, child_name, resolved_parent, resolved_parent_id)


def _list_response(response: object) -> bool:
    try:
        url = urlsplit(response.url)
        return (url.scheme == "https" and url.hostname == "mp.sohu.com"
                and url.port is None and url.path == _LIST_PATH
                and not url.query and not url.fragment
                and response.request.method == "GET" and response.status == 200)
    except (TypeError, ValueError, AttributeError):
        return False


async def read_sohu_child_id(page: object, parent_storage: str, child_name: str) -> str:
    """Open a temporary account chooser, observe its own list GET, then close it.

    The editor is left untouched. Any missing or ambiguous binding yields an
    empty value and never becomes a guessed child ID.
    """
    probe = None
    try:
        if not parent_storage or not child_name:
            return ""
        probe = await asyncio.wait_for(page.context.new_page(), 8)
        async with probe.expect_response(_list_response, timeout=12000) as event:
            await asyncio.wait_for(probe.goto(
                _ACCOUNT_URL, wait_until="domcontentloaded", timeout=12000), 13)
        response = await event.value
        route = urlsplit(probe.url)
        if (route.scheme != "https" or route.hostname != "mp.sohu.com"
                or route.port is not None or route.path != "/accountSelect"
                or route.query or route.fragment):
            return ""
        child_id = account_scope(await asyncio.wait_for(response.json(), 5),
                                  child_name, parent_storage)
        return child_id if _ID.fullmatch(child_id) else ""
    except Exception:
        return ""
    finally:
        if probe is not None:
            try:
                await asyncio.wait_for(probe.close(), 5)
            except Exception:
                pass
