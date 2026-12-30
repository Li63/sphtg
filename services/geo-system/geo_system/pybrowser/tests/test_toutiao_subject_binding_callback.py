"""The editor subject must be acknowledged before title input."""
import asyncio
import hashlib
import json
from types import SimpleNamespace

import httpx
import pytest

from app import progress
from app.api.publish import _requires_toutiao_subject_binding


@pytest.mark.parametrize("version", ["2026-12-05.5", "2026-12-06.1", "2026-12-06.2"])
def test_online_toutiao_rules_install_subject_callback(version):
    assert _requires_toutiao_subject_binding("toutiao", version, False)
    assert not _requires_toutiao_subject_binding("toutiao", version, True)
    assert not _requires_toutiao_subject_binding("sohu", version, False)


def test_toutiao_subject_callback_is_strict_and_bounded(monkeypatch):
    sent = []
    transport = httpx.MockTransport(lambda request: (
        sent.append(json.loads(request.content)) or httpx.Response(200, json={"ok": True})
    ))
    monkeypatch.setattr(progress, "get_config", lambda: SimpleNamespace(token="test-token"))
    original = httpx.AsyncClient
    monkeypatch.setattr(progress.httpx, "AsyncClient", lambda **_: original(transport=transport))
    digest = hashlib.sha256(b"toutiao\0" + b"123").hexdigest()
    asyncio.run(progress.persist_toutiao_subject_binding(
        callback_url="http://localhost/progress", viewer_session_id="17",
        attempt_id="attempt-1", subject_hash=digest,
    ))
    assert sent == [{"viewer_session_id": "17", "attempt_id": "attempt-1", "toutiao_subject_hash": digest}]
    for invalid in ("", "BAD", "0" * 63):
        with pytest.raises(RuntimeError):
            asyncio.run(progress.persist_toutiao_subject_binding(
                callback_url="http://localhost/progress", viewer_session_id="17",
                attempt_id="attempt-1", subject_hash=invalid,
            ))
    assert len(sent) == 1


def test_toutiao_subject_callback_requires_server_ack(monkeypatch):
    transport = httpx.MockTransport(lambda _: httpx.Response(409, json={"ok": False}))
    monkeypatch.setattr(progress, "get_config", lambda: SimpleNamespace(token="test-token"))
    original = httpx.AsyncClient
    monkeypatch.setattr(progress.httpx, "AsyncClient", lambda **_: original(transport=transport))
    with pytest.raises(RuntimeError):
        asyncio.run(progress.persist_toutiao_subject_binding(
            callback_url="http://localhost/progress", viewer_session_id="17",
            attempt_id="attempt-1", subject_hash="a" * 64,
        ))

@pytest.mark.asyncio
@pytest.mark.parametrize("version", ["2026-12-05.5", "2026-12-06.1", "2026-12-06.2"])
async def test_online_rule_requires_acknowledged_subject_before_write(version):
    from unittest.mock import AsyncMock

    from app.errors import PlatformDownError
    from app.publishers.toutiao import ToutiaoPublisher
    from app.schemas import PublishOpts

    publisher = ToutiaoPublisher()
    publisher._online_rules_enabled = True  # noqa: SLF001
    publisher._expected_candidate_subject_hash = "a" * 64  # noqa: SLF001
    opts = PublishOpts(page_rules_version=version)
    with pytest.raises(PlatformDownError):
        await publisher._bind_candidate_subject(opts)  # noqa: SLF001
    binder = AsyncMock(side_effect=RuntimeError("callback rejected"))
    opts._toutiao_subject_binding = binder
    with pytest.raises(PlatformDownError):
        await publisher._bind_candidate_subject(opts)  # noqa: SLF001
    binder.assert_awaited_once_with("a" * 64)
    opts._toutiao_subject_binding = AsyncMock()
    await publisher._bind_candidate_subject(opts)  # noqa: SLF001
    opts._toutiao_subject_binding.assert_awaited_once_with("a" * 64)
