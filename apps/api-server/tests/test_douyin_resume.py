import base64
import hashlib
from io import BytesIO
import os

import httpx
import pytest

from app import core, media_parser as parser, media_parser_resume as resume

URL = 'https://cdn.example.test/test.mp4'
BODY = b'first chunk' + b'x' * 131072
TAG = '"test-version"'
HEADERS = {'Content-MD5': base64.b64encode(hashlib.md5(BODY, usedforsecurity=False).digest()).decode(),
           'Content-Type': 'video/mp4', 'Content-Length': str(len(BODY)), 'ETag': TAG, 'Accept-Ranges': 'bytes'}


@pytest.fixture
def part(tmp_path, monkeypatch):
    monkeypatch.setattr(core, 'DATA', tmp_path)
    monkeypatch.setattr(resume, 'MIN_SIZE', 1000)
    root = tmp_path / 'viral-downloads'
    root.mkdir()
    return root / '1-123.part'


def read(handler, events=None, sink=None):
    output = sink or BytesIO()
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        parser.fetch(client, URL, len(BODY), output, resume=(1, '123'),
                     progress=(lambda *evt: events.append(evt)) if events is not None else None)
    return output.getvalue()


def tail(start, **extra):
    headers = {'Content-Range': f'bytes {start}-{len(BODY)-1}/{len(BODY)}', 'ETag': TAG, 'Content-Type': 'video/mp4'}
    return httpx.Response(206, headers={**headers, **extra}, content=BODY[start:])


def test_drop_then_resume_after_fresh_public_check(part):
    class Interrupted(httpx.SyncByteStream):
        def __iter__(self):
            yield BODY[:65536]
            raise httpx.ReadError('lost')

    with pytest.raises(resume.TransferInterrupted):
        read(lambda r: httpx.Response(200, headers=HEADERS, stream=Interrupted()))
    assert part.read_bytes() == BODY[:65536]
    calls = []

    def handle(r):
        calls.append(r.headers.get('range'))
        if calls[-1]:
            assert r.headers['if-range'] == TAG and 'cookie' not in r.headers
            return tail(65536)
        return httpx.Response(200, headers=HEADERS, content=BODY)

    events = []
    assert read(handle, events) == BODY
    assert calls == [None, 'bytes=65536-']
    assert events[0] == ('download', 65536, len(BODY)) and events[-1] == ('download', len(BODY), len(BODY))
    assert not part.exists()


def test_download_automatically_reconnects_only_while_advancing(part, monkeypatch, tmp_path):
    class Interrupted(httpx.SyncByteStream):
        def __iter__(self):
            yield BODY[:65536]
            raise httpx.RemoteProtocolError('socket closed')

    calls, events = [], []
    def handle(r):
        calls.append(r.headers.get('range'))
        if calls[-1]:
            return tail(65536)
        return httpx.Response(200, headers=HEADERS, stream=Interrupted())

    monkeypatch.setattr(parser.time, 'sleep', lambda _: None)
    with httpx.Client(transport=httpx.MockTransport(handle)) as client:
        path = tmp_path / 'download.mp4'
        parser._stream_candidate(client, URL, len(BODY), path, lambda *e: events.append(e), (1, '123'))
    assert path.read_bytes() == BODY and not part.exists()
    assert ('reconnecting', 65536) in events and calls == [None, None, 'bytes=65536-']


@pytest.mark.parametrize('bad', ['tag', 'range', 'ignored', 'expired'])
def test_never_join_mismatched_ranges(part, bad):
    part.write_bytes(b'wrong')
    if bad == 'expired':
        os.utime(part, (100, 100))

    def handle(r):
        if 'range' not in r.headers:
            return httpx.Response(200, headers=HEADERS, content=BODY)
        assert bad != 'expired'
        if bad == 'ignored':
            return httpx.Response(200, headers=HEADERS, content=BODY)
        return tail(5, **({'ETag': '"different"'} if bad == 'tag' else {'Content-Range': 'bytes 1-2/3'}))

    events = []
    assert read(handle, events) == BODY and not part.exists()
    assert events[0][1] == 0


def test_changed_file_cannot_reach_saved_video(part):
    part.write_bytes(b'wrong')
    sink = BytesIO()
    with pytest.raises(parser.ParseStageError, match='摘要'):
        read(lambda r: tail(5) if 'range' in r.headers else httpx.Response(200, headers=HEADERS, content=BODY), sink=sink)
    assert not part.exists() and not sink.getvalue()


def test_no_resume_across_merchants_or_works(part):
    other = part.with_name('2-123.part')
    old = part.with_name('1-124.part')
    other.write_bytes(b'other')
    old.write_bytes(b'old')
    seen = []

    def handle(r):
        seen.append(r.headers.get('range'))
        return httpx.Response(200, headers=HEADERS, content=BODY)

    assert read(handle) == BODY and seen == [None]
    assert not old.exists() and other.read_bytes() == b'other'


def test_unverifiable_server_uses_plain_download(part):
    part.write_bytes(b'old')
    seen = []

    def handle(r):
        seen.append(r.headers.get('range'))
        return httpx.Response(200, headers={**HEADERS, 'ETag': 'W/"test-version"'}, content=BODY)

    assert read(handle) == BODY and seen == [None]
