"""Retry large public Douyin downloads. Never publish or trust a partial file."""
import base64
from contextlib import contextmanager, ExitStack
import hashlib
import os
import re
import shutil
import time

import httpx

from . import core

MIN_SIZE = 200 * core.MB
MAX_AGE = 3600


class TransferInterrupted(OSError):
    """A validated public transfer stopped before the declared size."""

    def __init__(self, offset):
        self.offset = offset
        super().__init__('视频传输中断')


@contextmanager
def _slot(merchant_id, work_id):
    """Keep at most one incomplete large download per merchant, outside /media."""
    root = core.DATA / 'viral-downloads'
    root.mkdir(mode=0o700, exist_ok=True)
    if root.is_symlink():
        yield None
        return
    # A process exit also releases this advisory lock. Concurrent requests
    # still work normally, using their own private non-resumable temp file.
    with (root / f'{merchant_id}.lock').open('a+b') as lock:
        try:
            lock.seek(0)
            if os.name == 'nt':
                import msvcrt
                msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
            else:
                import fcntl
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except OSError:
            yield None
            return
        path = root / f'{merchant_id}-{work_id}.part'
        for old in root.glob(f'{merchant_id}-*.part'):
            if old.is_symlink() or old != path or old.stat().st_mtime < time.time() - MAX_AGE:
                old.unlink(missing_ok=True)
        yield path


def transfer(client, original, url, headers, sink, size, merchant_id, work_id, progress):
    """Resume only after a fresh authorized 200 response for the selected work."""
    from .media_parser import ParseStageError, UserActionRequired, public_stream
    h = original.headers
    tag = h.get('etag', '')
    checksum = h.get('content-md5', '').strip()
    if (not size or size <= MIN_SIZE or not re.fullmatch(r'[0-9]{1,22}', str(work_id))
            or not isinstance(merchant_id, int) or merchant_id <= 0
            or not h.get('content-type', '').lower().startswith('video/')
            or h.get('content-encoding', 'identity').lower() != 'identity'
            or 'bytes' not in h.get('accept-ranges', '').lower()
            or not re.fullmatch(r'"[A-Za-z0-9._:-]{1,128}"', tag)
            or not re.fullmatch(r'[A-Za-z0-9+/]{22}==', checksum)):
        return False

    with _slot(merchant_id, work_id) as path, ExitStack() as stack:
        if path is None:
            return False
        offset = path.stat().st_size if path.exists() else 0
        response = original
        if offset > size:
            offset = 0
        if 0 < offset < size:
            # Only the already checked final URL, with no redirects or credentials.
            requested = {**headers, 'Range': f'bytes={offset}-', 'If-Range': tag, 'Accept-Encoding': 'identity'}
            tail = stack.enter_context(public_stream(client, 'GET', url, headers=requested, allow_credentials=False))
            if tail.status_code in (401, 403):
                raise UserActionRequired('续传需要重新授权')
            if tail.status_code not in (200, 206, 416):
                raise ParseStageError('download', '续传请求失败')
            if (tail.status_code == 206 and tail.headers.get('etag') == tag
                    and tail.headers.get('content-encoding', 'identity').lower() == 'identity'
                    and tail.headers.get('content-range') == f'bytes {offset}-{size-1}/{size}'
                    and tail.headers.get('content-length') == str(size - offset)
                    and tail.headers.get('content-type', '').lower().startswith('video/')):
                original.close()
                response = tail
            else:
                # Never append an unsolicited range or mix two representations.
                tail.close()
                offset = 0

        with path.open('ab' if offset else 'wb') as output:
            if progress:
                progress('download', offset, size)
            if offset < size:
                try:
                    for chunk in response.iter_bytes(64 * 1024):
                        if offset + len(chunk) > size:
                            raise ParseStageError('download', '视频响应超出声明长度')
                        output.write(chunk)
                        offset += len(chunk)
                        if progress:
                            progress('download', offset, size)
                except (httpx.ReadError, httpx.ReadTimeout, httpx.RemoteProtocolError) as exc:
                    raise TransferInterrupted(offset) from exc
        if offset != size or path.stat().st_size != size:
            raise TransferInterrupted(offset)
        try:
            # Content-MD5 is the server's transport checksum, not authentication.
            with path.open('rb') as source:
                digest = hashlib.file_digest(source, lambda: hashlib.md5(usedforsecurity=False))
                if base64.b64encode(digest.digest()).decode('ascii') != checksum:
                    raise ParseStageError('download', '文件摘要不匹配，请重新下载')
                source.seek(0)
                shutil.copyfileobj(source, sink, core.MB)
        finally:
            path.unlink(missing_ok=True)
        return True
