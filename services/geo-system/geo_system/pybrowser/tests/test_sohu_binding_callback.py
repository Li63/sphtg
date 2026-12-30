"""The pre-write identity callback carries only a bounded hash and exact attempt."""
import asyncio
import hashlib
from types import SimpleNamespace

import httpx
import pytest

from app import progress
from app.api.publish import _requires_sohu_child_binding


@pytest.mark.parametrize("version", ["2026-12-05.3", "2026-12-06.1", "2026-12-06.2"])
def test_online_child_bound_rules_receive_callback(version):
    assert _requires_sohu_child_binding("sohu", version, False)
    assert not _requires_sohu_child_binding("sohu", version, True)
    assert not _requires_sohu_child_binding("baijiahao", version, False)


def test_strict_callback_sends_only_domain_separated_hash(monkeypatch):
    sent = []

    def handler(request):
        sent.append(request)
        return httpx.Response(200, json={"ok": True})

    transport = httpx.MockTransport(handler)
    monkeypatch.setattr(progress, "get_config", lambda: SimpleNamespace(token="test-token"))
    original_client = httpx.AsyncClient
    monkeypatch.setattr(progress.httpx, "AsyncClient", lambda **_: original_client(transport=transport))
    asyncio.run(progress.persist_sohu_child_binding(
        callback_url="http://localhost/progress", viewer_session_id="17",
        attempt_id="attempt-1", child_id="456"))
    payload = __import__("json").loads(sent[0].content)
    assert payload == {
        "viewer_session_id": "17", "attempt_id": "attempt-1",
        "sohu_child_id_hash": hashlib.sha256(b"sohu-child\0" + b"456").hexdigest(),
    }
    assert b"456" not in sent[0].content


@pytest.mark.parametrize("child_id,attempt_id", [("", "a"), ("0", "a"), ("456", "")])
def test_invalid_binding_never_posts(monkeypatch, child_id, attempt_id):
    with pytest.raises(RuntimeError):
        asyncio.run(progress.persist_sohu_child_binding(
            callback_url="http://localhost/progress", viewer_session_id="17",
            attempt_id=attempt_id, child_id=child_id))


def test_binding_requires_success_acknowledgement(monkeypatch):
    transport = httpx.MockTransport(lambda request: httpx.Response(409, json={"ok": False}))
    monkeypatch.setattr(progress, "get_config", lambda: SimpleNamespace(token="test-token"))
    original_client = httpx.AsyncClient
    monkeypatch.setattr(progress.httpx, "AsyncClient", lambda **_: original_client(transport=transport))
    with pytest.raises(RuntimeError):
        asyncio.run(progress.persist_sohu_child_binding(
            callback_url="http://localhost/progress", viewer_session_id="17",
            attempt_id="attempt-1", child_id="456"))


def test_injected_binding_keeps_attempt_and_duplicate_calls(monkeypatch):
    sent = []
    transport = httpx.MockTransport(lambda request: (
        sent.append(__import__("json").loads(request.content)) or
        httpx.Response(200, json={"ok": True})
    ))
    monkeypatch.setattr(progress, "get_config", lambda: SimpleNamespace(token="test-token"))
    original_client = httpx.AsyncClient
    monkeypatch.setattr(progress.httpx, "AsyncClient", lambda **_: original_client(transport=transport))
    bind = progress.make_sohu_child_binding(
        callback_url="http://localhost/progress", viewer_session_id="17", attempt_id="attempt-2"
    )
    asyncio.run(bind("456"))
    asyncio.run(bind("456"))
    assert len(sent) == 2 and sent[0] == sent[1]
    assert sent[0]["attempt_id"] == "attempt-2"
    wrong_attempt = progress.make_sohu_child_binding(
        callback_url="http://localhost/progress", viewer_session_id="17", attempt_id=""
    )
    with pytest.raises(RuntimeError):
        asyncio.run(wrong_attempt("456"))
    assert len(sent) == 2


def test_callback_includes_sohu_subject_hash_when_provided_and_rejects_invalid_hash(monkeypatch):
    sent = []
    transport = httpx.MockTransport(lambda request: (
        sent.append(__import__("json").loads(request.content)) or
        httpx.Response(200, json={"ok": True})
    ))
    monkeypatch.setattr(progress, "get_config", lambda: SimpleNamespace(token="test-token"))
    original_client = httpx.AsyncClient
    monkeypatch.setattr(progress.httpx, "AsyncClient", lambda **_: original_client(transport=transport))
    bind = progress.make_sohu_child_binding(
        callback_url="http://localhost/progress", viewer_session_id="8336", attempt_id="attempt-8336",
    )
    assert getattr(bind, "_accepts_subject_hash", False) is True
    parent_hash = hashlib.sha256(b"sohu\0" + b"123").hexdigest()
    asyncio.run(bind("456", parent_hash))
    assert sent == [{
        "viewer_session_id": "8336",
        "attempt_id": "attempt-8336",
        "sohu_child_id_hash": hashlib.sha256(b"sohu-child\0" + b"456").hexdigest(),
        "sohu_subject_hash": parent_hash,
    }]
    with pytest.raises(RuntimeError):
        asyncio.run(bind("456", "not-a-hex-hash"))
    assert len(sent) == 1
