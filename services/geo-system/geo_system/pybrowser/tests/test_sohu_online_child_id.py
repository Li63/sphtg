"""Sohu online writes use a saved numeric matrix child, never name alone."""
import asyncio
import json
import pytest

from app.publishers.sohu import SohuPublisher

PARENT = json.dumps({"id": 123, "name": "parent", "status": 1})


def group(child_id=456, child_name="child", *, parent_id=123):
    return {"accountInfos": [{"id": parent_id, "name": "parent", "status": 1}],
            "managerAccounts": [],
            "authorAccounts": [{"id": child_id, "nickName": child_name}]}


class ScopePage:
    def __init__(self, groups): self.groups = groups; self.calls = 0
    async def evaluate(self, script):
        assert "listV2" in script
        self.calls += 1
        return {"code": 8800000, "data": {"data": self.groups}}


def publisher(child_id="456"):
    p = SohuPublisher()
    p._online_matrix_name = "child"
    p._online_matrix_child_id = child_id
    p._online_parent_storage = PARENT
    return p


@pytest.mark.parametrize("rules_version", ["2026-12-05.3", "2026-12-06.1"])
def test_saved_child_id_accepts_only_original_unique_card(rules_version):
    p = publisher()
    p._online_page_rules = {"rules_version": rules_version}
    page = ScopePage([group()])
    assert asyncio.run(p._online_child_scope_ok(page))
    assert page.calls == 1
    for groups in ([group(child_id=789)],
                   [group(child_id=456, child_name="renamed")],
                   [group(), group(child_id=789, parent_id=999)],
                   [group(child_id=456, child_name="child"),
                    group(child_id=789, child_name="child", parent_id=999)]):
        assert not asyncio.run(p._online_child_scope_ok(ScopePage(groups)))


def test_legacy_name_only_credential_is_not_claimed_as_numeric_binding():
    p = publisher("")
    page = ScopePage([group(child_id=789)])
    assert asyncio.run(p._online_child_scope_ok(page))
    assert page.calls == 0


def test_new_rule_derives_unique_child_from_existing_session():
    p = publisher("")
    p._online_page_rules = {"rules_version": "2026-12-05.3"}
    page = ScopePage([group()])
    assert asyncio.run(p._online_child_scope_ok(page))
    assert p._online_matrix_child_id == "456"
    assert page.calls == 1
    assert not asyncio.run(p._online_child_scope_ok(ScopePage([group(child_id=789)])))
    assert p._online_matrix_child_id == "456"


def test_new_rule_rejects_ambiguous_or_missing_child():
    for groups in ([], [group(), group(child_id=789, parent_id=999)],
                   [group(child_id=789, child_name="other")]):
        p = publisher("")
        p._online_page_rules = {"rules_version": "2026-12-05.3"}
        assert not asyncio.run(p._online_child_scope_ok(ScopePage(groups)))
        assert p._online_matrix_child_id == ""


def test_binding_must_be_acknowledged_before_first_write():
    import pytest
    from unittest.mock import AsyncMock
    from app.errors import PlatformDownError
    from app.schemas import PublishOpts

    p = publisher("")
    p._online_page_rules = {"rules_version": "2026-12-05.3"}
    opts = PublishOpts(callback_url="http://localhost/callback", viewer_session_id="17", attempt_id="attempt")
    with pytest.raises(PlatformDownError):
        asyncio.run(p._persist_online_child_binding(opts))
    assert asyncio.run(p._online_child_scope_ok(ScopePage([group()])))
    with pytest.raises(PlatformDownError, match="回调不可用"):
        asyncio.run(p._persist_online_child_binding(opts))
    callback = AsyncMock()
    opts._sohu_child_binding = callback
    asyncio.run(p._persist_online_child_binding(opts))
    callback.assert_awaited_once_with("456")
    assert p._online_child_binding_persisted
    callback.side_effect = RuntimeError("rejected")
    with pytest.raises(PlatformDownError):
        asyncio.run(p._persist_online_child_binding(opts))


def test_online_binding_callback_is_not_serialized():
    from unittest.mock import AsyncMock
    from app.schemas import PublishOpts
    opts = PublishOpts(attempt_id="attempt")
    opts._sohu_child_binding = AsyncMock()
    assert "_sohu_child_binding" not in opts.model_dump()


async def _no_editor(*_args, **_kwargs):
    return False


async def _selection_page_eval(self, script, args):
    assert args == ["child", True]  # false would click a card
    return json.dumps({"screen": True, "cards": 1, "matched": True})


def test_matrix_entry_does_not_click_when_numeric_id_changed(monkeypatch):
    import pytest
    from unittest.mock import AsyncMock
    from app.publishers import sohu as sohu_mod
    from app.errors import PlatformDownError

    p = publisher()
    p._online_child_scope_ok = AsyncMock(return_value=False)
    monkeypatch.setattr(sohu_mod, "_has", _no_editor)
    page = type("Page", (), {"evaluate": _selection_page_eval})()
    with pytest.raises(PlatformDownError, match="数字身份未确认"):
        asyncio.run(p._select_matrix_account(page, "child"))
    p._online_child_scope_ok.assert_awaited_once()


def test_final_identity_check_stops_when_numeric_id_changed():
    from app.publishers.sohu import _navigation_route_class
    import hashlib
    from unittest.mock import AsyncMock
    p = publisher()
    p._online_subject_hash = hashlib.sha256(b"sohu\x00123").hexdigest()
    p._online_child_scope_ok = AsyncMock(return_value=False)
    calls = iter([["child"], {"state":"ready", "id":"123", "name":"parent"}])
    class Page:
        url = "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
        async def evaluate(self, *_): return next(calls)
    assert _navigation_route_class(Page.url) == "creator_editor"
    assert asyncio.run(p._online_identity_failure(Page())) == "sohu_identity_target"
    p._online_child_scope_ok.assert_awaited_once()


def test_unique_single_child_scope_requires_exact_single_child_and_parent():
    from app.sohu_child_binding import unique_single_child_scope

    api_one = {"code": 8800000, "data": {"data": [group()]}}
    assert unique_single_child_scope(api_one, PARENT) == ("456", "child", PARENT, "123")
    child_id, child_name, synth_parent, parent_id = unique_single_child_scope(api_one, "")
    assert (child_id, child_name, parent_id) == ("456", "child", "123")
    assert json.loads(synth_parent)["id"] == 123

    two_children_same_group = {
        "code": 8800000,
        "data": {"data": [{
            "accountInfos": [{"id": 123, "name": "parent", "status": 1}],
            "managerAccounts": [{"id": 111, "nickName": "mgr"}],
            "authorAccounts": [{"id": 456, "nickName": "child"}],
        }]},
    }
    two_groups = {"code": 8800000, "data": {"data": [group(), group(child_id=789, child_name="other", parent_id=999)]}}
    two_parents_no_saved = {
        "code": 8800000,
        "data": {"data": [{
            "accountInfos": [
                {"id": 123, "name": "parent", "status": 1},
                {"id": 999, "name": "parent2", "status": 1},
            ],
            "managerAccounts": [],
            "authorAccounts": [{"id": 456, "nickName": "child"}],
        }]},
    }
    wrong_parent = json.dumps({"id": 999, "name": "other", "status": 1})
    for bad_api, saved in (
        ({"code": 8800000, "data": {"data": []}}, PARENT),
        (two_children_same_group, PARENT),
        (two_children_same_group, ""),
        (two_groups, PARENT),
        (two_groups, ""),
        (two_parents_no_saved, ""),
        (api_one, wrong_parent),
    ):
        assert unique_single_child_scope(bad_api, saved) == ("", "", "", "")


def test_post_refresh_bundle_v2_origins_binds_parent_and_child_under_current_rules(monkeypatch):
    import hashlib
    from types import SimpleNamespace
    from unittest.mock import AsyncMock
    import httpx
    from app import progress
    from app.api.publish import _storage_init_script
    from app.errors import PlatformDownError
    from app.schemas import Account, Article, CookieBundle, OriginStorage, PublishOpts

    sent = []
    transport = httpx.MockTransport(lambda req: (
        sent.append(json.loads(req.content)) or httpx.Response(200, json={"ok": True})
    ))
    monkeypatch.setattr(progress, "get_config", lambda: SimpleNamespace(token="test-token"))
    original_client = httpx.AsyncClient
    monkeypatch.setattr(progress.httpx, "AsyncClient", lambda **_: original_client(transport=transport))

    account = Account(
        id=469,
        platform_code="sohu",
        account_name="generic desktop label",
        platform_subject_hash="",
        extra_config={},
        cookies=CookieBundle(
            origins=[OriginStorage(
                origin="https://mp.sohu.com",
                sessionStorage={"currentAccount": PARENT},
            )],
        ),
    )
    seed = _storage_init_script(account)
    assert "https://mp.sohu.com" in seed and "currentAccount" in seed

    p = SohuPublisher()
    opened_targets = []

    async def fake_open(page, target):
        opened_targets.append(target)
        page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"

    p._open_editor = fake_open
    p._fill_title = AsyncMock(side_effect=PlatformDownError("stop-after-bind"))

    eval_items = iter([
        ["child"],
        {"state": "ready", "id": "123", "name": "parent", "raw": PARENT},
        {"code": 8800000, "data": {"data": [group()]}},
    ])

    class EditorPage:
        url = "https://mp.sohu.com/"
        async def evaluate(self, *_): return next(eval_items)

    opts = PublishOpts(
        page_rules_version="2026-12-06.2",
        callback_url="http://localhost/progress",
        viewer_session_id="8336",
        attempt_id="attempt-8336",
    )
    opts._sohu_child_binding = progress.make_sohu_child_binding(
        callback_url=opts.callback_url,
        viewer_session_id=opts.viewer_session_id,
        attempt_id=opts.attempt_id,
    )
    with pytest.raises(PlatformDownError, match="stop-after-bind"):
        asyncio.run(p.publish(EditorPage(), account, Article(title="搜狐刷新后绑定验证标题", content="<p>正文</p>"), opts))

    assert opened_targets == [""]
    assert p._online_matrix_name == "child"
    assert p._online_matrix_child_id == "456"
    assert p._online_subject_hash == hashlib.sha256(b"sohu\x00123").hexdigest()
    assert not p._online_runtime_target_allowed
    assert sent == [{
        "viewer_session_id": "8336",
        "attempt_id": "attempt-8336",
        "sohu_child_id_hash": hashlib.sha256(b"sohu-child\x00456").hexdigest(),
        "sohu_subject_hash": hashlib.sha256(b"sohu\x00123").hexdigest(),
    }]


def test_post_refresh_raw_cookie_without_saved_storage_binds_from_live_session_and_rejects_drift():
    import hashlib
    from app.errors import PlatformDownError

    p = SohuPublisher()
    p._online_rules_enabled = True
    p._online_page_rules = {"rules_version": "2026-12-06.2"}
    p._online_runtime_target_allowed = True

    eval_items = iter([
        ["child"],
        {"state": "ready", "id": "123", "name": "parent", "raw": PARENT},
        {"code": 8800000, "data": {"data": [group()]}},
        ["other-child"],
        {"state": "ready", "id": "123", "name": "parent", "raw": PARENT},
    ])

    class LivePage:
        url = "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
        async def evaluate(self, *_): return next(eval_items)

    page = LivePage()
    asyncio.run(p._assert_online_identity(page))
    assert p._online_matrix_name == "child"
    assert p._online_matrix_child_id == "456"
    assert p._online_parent_storage == PARENT
    assert p._online_subject_hash == hashlib.sha256(b"sohu\x00123").hexdigest()
    assert not p._online_runtime_target_allowed
    with pytest.raises(PlatformDownError, match="账号主体未确认"):
        asyncio.run(p._assert_online_identity(page))


def test_post_refresh_account_select_single_card_binds_and_multi_card_fails_closed(monkeypatch):
    import hashlib
    from app.errors import PlatformDownError
    from app.publishers import sohu as sohu_mod

    monkeypatch.setattr(sohu_mod, "_has", _no_editor)
    original_sleep = asyncio.sleep
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", lambda *_: original_sleep(0))

    # 1) Single DOM card + single listV2 child -> binds child & parent before clicking
    p = SohuPublisher()
    p._online_rules_enabled = True
    p._online_page_rules = {"rules_version": "2026-12-06.2"}
    p._online_runtime_target_allowed = True
    p._wait_account_screen_cleared = lambda _page: original_sleep(0, result=True)
    clicks = []

    class SingleSelectPage:
        async def evaluate(self, script, args=None):
            if "listV2" in script:
                return {"code": 8800000, "data": {"data": [group()]}}
            target, dry = args
            assert target == ""
            if not dry:
                clicks.append("clicked")
            return json.dumps({"screen": True, "cards": 1, "matched": True, "clicked": "login-btn"})

    t = [0.0]

    def fake_time():
        t[0] += 0.7
        return t[0]

    from types import SimpleNamespace
    monkeypatch.setattr(sohu_mod.asyncio, "get_event_loop", lambda: SimpleNamespace(time=fake_time))
    assert asyncio.run(p._select_matrix_account(SingleSelectPage(), "")) is True
    assert clicks == ["clicked"]
    assert p._online_matrix_name == "child"
    assert p._online_matrix_child_id == "456"
    assert p._online_subject_hash == hashlib.sha256(b"sohu\x00123").hexdigest()
    assert not p._online_runtime_target_allowed

    # 2) Single DOM card, but listV2 has 2 children -> fails closed before clicking
    p2 = SohuPublisher()
    p2._online_rules_enabled = True
    p2._online_page_rules = {"rules_version": "2026-12-06.2"}
    p2._online_runtime_target_allowed = True
    clicks2 = []

    class AmbiguousApiPage:
        async def evaluate(self, script, args=None):
            if "listV2" in script:
                return {"code": 8800000, "data": {"data": [
                    group(child_id=456, child_name="child"),
                    group(child_id=789, child_name="other", parent_id=999),
                ]}}
            if not args[1]:
                clicks2.append("clicked")
            return json.dumps({"screen": True, "cards": 1, "matched": True, "clicked": "login-btn"})

    t[0] = 0.0
    with pytest.raises(PlatformDownError, match="数字身份未确认"):
        asyncio.run(p2._select_matrix_account(AmbiguousApiPage(), ""))
    assert clicks2 == []
