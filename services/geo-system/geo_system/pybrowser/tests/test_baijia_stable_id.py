from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.baijia_stable_id import read_stable_subject
from app.baijia_subject import hash_baijiahao_subject
from app.errors import PlatformDownError
from app.publishers import baijiahao as module
from app.publishers.baijiahao_page_rules import load_baijiahao_page_rules


class SettingsPage:
    def __init__(self, dom_name="platform author", account_id="1234567890123456"):
        self.url = "about:blank"
        self.dom_name = dom_name
        self.account_id = account_id
        self.closed = False

    async def goto(self, url, **_):
        self.url = url

    async def evaluate(self, _, anchors):
        assert anchors == {
            "container": '[class*="userInfoBox"]',
            "id": '[class*="bjhIdName"]',
            "name": '[class*="userName"]',
        }
        return {"state": "ok", "id": f"百家号ID：{self.account_id}", "name": self.dom_name}

    async def close(self):
        self.closed = True


@pytest.mark.asyncio
async def test_settings_card_provides_id_without_background_profile_request():
    settings = SettingsPage()
    editor = SimpleNamespace(context=SimpleNamespace(new_page=AsyncMock(return_value=settings)))
    subject, name, reason = await read_stable_subject(
        editor, load_baijiahao_page_rules(version="2026-12-06.1")["identity"]["stable_id_proof"]
    )
    assert subject == "bjh2.1234567890123456" and name == "platform author" and not reason
    assert settings.closed
    assert len(hash_baijiahao_subject(subject)) == 64
    assert not hash_baijiahao_subject("bjh2.bad")


@pytest.mark.asyncio
@pytest.mark.parametrize("dom_name,account_id", [
    ("platform author", "bad"),
    ("", "1234567890123456"),
    ("bad\x01name", "1234567890123456"),
])
async def test_settings_id_shape_or_author_label_stops(dom_name, account_id):
    settings = SettingsPage(dom_name, account_id)
    editor = SimpleNamespace(context=SimpleNamespace(new_page=AsyncMock(return_value=settings)))
    subject, _, reason = await read_stable_subject(
        editor, load_baijiahao_page_rules(version="2026-12-06.1")["identity"]["stable_id_proof"]
    )
    assert not subject and reason
    assert settings.closed


@pytest.mark.asyncio
@pytest.mark.parametrize("version", ["2026-12-06.1", "2026-12-06.2", "2026-12-06.3", "2026-12-06.4", "2026-12-06.5", "2026-12-06.6", "2026-12-06.7", "2026-12-06.8"])
async def test_publisher_binds_before_first_field_and_rechecks(monkeypatch, version):
    pub = module.BaijiahaoPublisher()
    pub._online_page_rules = load_baijiahao_page_rules(version=version)
    pub._online_subject_observer = SimpleNamespace(
        wait_authenticated_author_present=AsyncMock(return_value=True),
        wait_authenticated_author=AsyncMock(return_value=True),
    )
    pub._online_stable_binding = AsyncMock()
    pub._ensure_editor_ready = AsyncMock()
    pub._require_legacy_editor_layout = AsyncMock()
    page = SimpleNamespace(reload=AsyncMock())
    read = AsyncMock(return_value=("bjh2.1234567890123456", "platform author", ""))
    monkeypatch.setattr(module, "read_stable_subject", read)
    await pub._assert_online_stable_subject(page, allow_prewrite_refresh=True)
    assert pub._online_stable_bound and pub._online_subject_hash
    pub._online_stable_binding.assert_awaited_once_with(pub._online_subject_hash)
    page.reload.assert_awaited_once()
    assert pub._online_subject_observer.wait_authenticated_author.await_count == 2
    await pub._assert_online_stable_subject(page)
    pub._online_stable_binding.assert_awaited_once()
    read.return_value = ("bjh2.9999999999999999", "platform author", "")
    with pytest.raises(PlatformDownError):
        await pub._assert_online_stable_subject(page)


@pytest.mark.asyncio
async def test_lifecycle_snapshot_precedes_binding_refresh(monkeypatch):
    pub = module.BaijiahaoPublisher()
    pub._online_page_rules = load_baijiahao_page_rules(version="2026-12-06.7")
    pub._online_subject_observer = SimpleNamespace(
        wait_authenticated_author_present=AsyncMock(return_value=True),
        wait_authenticated_author=AsyncMock(return_value=True),
    )
    pub._online_stable_binding = AsyncMock()
    pub._ensure_editor_ready = AsyncMock()
    pub._require_legacy_editor_layout = AsyncMock()
    monkeypatch.setattr(module, "read_stable_subject", AsyncMock(return_value=(
        "bjh2.1234567890123456", "platform author", "",
    )))
    events = []
    async def probe(_page):
        events.append("probe")
        return "ready"
    async def reload(**_kwargs):
        events.append("reload")
    monkeypatch.setattr(module, "_probe_ueditor_binding_snapshot", probe)
    page = SimpleNamespace(reload=reload)
    await pub._assert_online_stable_subject(page, allow_prewrite_refresh=True)
    assert events == ["probe", "reload"]
    assert pub._model_lifecycle["before_binding_refresh"] == "ready"


@pytest.mark.asyncio
async def test_publisher_unacknowledged_binding_stops_before_write(monkeypatch):
    pub = module.BaijiahaoPublisher()
    pub._online_page_rules = load_baijiahao_page_rules(version="2026-12-06.1")
    pub._online_subject_observer = SimpleNamespace(
        wait_authenticated_author_present=AsyncMock(return_value=True),
        wait_authenticated_author=AsyncMock(return_value=True),
    )
    pub._online_stable_binding = AsyncMock(side_effect=RuntimeError("not acknowledged"))
    pub._ensure_editor_ready = AsyncMock()
    pub._require_legacy_editor_layout = AsyncMock()
    monkeypatch.setattr(module, "read_stable_subject", AsyncMock(return_value=(
        "bjh2.1234567890123456", "platform author", "",
    )))
    with pytest.raises(PlatformDownError):
        await pub._assert_online_stable_subject(SimpleNamespace(reload=AsyncMock()), allow_prewrite_refresh=True)
    assert not pub._online_stable_bound


@pytest.mark.asyncio
async def test_editor_author_must_exist_before_settings_read(monkeypatch):
    pub = module.BaijiahaoPublisher()
    pub._online_page_rules = load_baijiahao_page_rules(version="2026-12-06.1")
    pub._online_subject_observer = SimpleNamespace(
        wait_authenticated_author_present=AsyncMock(return_value=False),
    )
    read = AsyncMock()
    monkeypatch.setattr(module, "read_stable_subject", read)
    with pytest.raises(PlatformDownError):
        await pub._assert_online_stable_subject(SimpleNamespace(reload=AsyncMock()), allow_prewrite_refresh=True)
    read.assert_not_awaited()


@pytest.mark.asyncio
async def test_fresh_editor_author_must_match_after_reload(monkeypatch):
    pub = module.BaijiahaoPublisher()
    pub._online_page_rules = load_baijiahao_page_rules(version="2026-12-06.1")
    pub._online_subject_observer = SimpleNamespace(
        wait_authenticated_author_present=AsyncMock(return_value=True),
        wait_authenticated_author=AsyncMock(side_effect=[True, False]),
    )
    pub._online_stable_binding = AsyncMock()
    pub._ensure_editor_ready = AsyncMock()
    pub._require_legacy_editor_layout = AsyncMock()
    monkeypatch.setattr(module, "read_stable_subject", AsyncMock(return_value=(
        "bjh2.1234567890123456", "platform author", "",
    )))
    with pytest.raises(PlatformDownError):
        await pub._assert_online_stable_subject(SimpleNamespace(reload=AsyncMock()), allow_prewrite_refresh=True)
    pub._online_stable_binding.assert_not_awaited()
