"""上传前图片压缩。

抖音图文走 imagex 直传字节跳动 TOS CDN(tos-*.douyin.com / *.bytedancevod.com / *.snssdk.com),
原图(尤其 AI 生成的高分辨率大图)经 per-context 代理时大体积二进制 POST 易被连接重置(实测 0/5 全
ERR_CONNECTION_RESET),而别的平台 CDN 更宽容/图更小故不复现。**上传前先压缩**(限长边 + 转 JPEG)
显著降体积,既减少被重置概率、又加快上传。

Pillow 已在 requirements;此处懒 import + run_in_executor(PIL 同步,避免阻塞事件循环)。压缩失败/缺
依赖一律回退原图。压缩产物默认写在原图同目录,也可指定由调用方清理的临时目录。
"""

from __future__ import annotations

import asyncio
import contextvars
import os
import shutil
import tempfile
import threading
from contextlib import suppress
from io import BytesIO

from .logging import get_logger

_log = get_logger("imageutil")
_ACTIVE_GUARD: contextvars.ContextVar[tuple[str, threading.Lock, threading.Event] | None] = (
    contextvars.ContextVar("imageutil_active_guard", default=None)
)


def _compress_sync(
    path: str,
    max_dim: int,
    max_bytes: int,
    quality: int,
    out_dir: str | None,
    write_lock: threading.Lock | None = None,
    cancel_event: threading.Event | None = None,
) -> str:
    output = None
    try:
        if cancel_event is not None and cancel_event.is_set():
            return path
        st = os.stat(path)
        from PIL import Image

        with Image.open(path) as im:
            if max(im.size) <= max_dim and st.st_size <= max_bytes:
                return path
            image = im.convert("RGB")
        image.thumbnail((max_dim, max_dim))
        while True:
            if cancel_event is not None and cancel_event.is_set():
                return path
            encoded = BytesIO()
            image.save(encoded, format="JPEG", quality=quality, optimize=True)
            if 0 < encoded.tell() <= max_bytes:
                break
            if quality > 42:
                quality = max(42, quality - 10)
            elif max(image.size) > 640:
                limit = max(640, max(image.size) * 4 // 5)
                image.thumbnail((limit, limit))
            elif quality > 1:
                quality = max(1, quality - 10)
            else:
                return path

        directory = out_dir if out_dir is not None else (os.path.dirname(path) or ".")
        if write_lock is not None:
            with write_lock:
                if cancel_event is not None and cancel_event.is_set():
                    return path
                with tempfile.NamedTemporaryFile(dir=directory, prefix="cmp_", suffix=".jpg", delete=False) as dest:
                    output = dest.name
                    dest.write(encoded.getbuffer())
        else:
            if cancel_event is not None and cancel_event.is_set():
                return path
            with tempfile.NamedTemporaryFile(dir=directory, prefix="cmp_", suffix=".jpg", delete=False) as dest:
                output = dest.name
                dest.write(encoded.getbuffer())
        _log.info(
            "上传前压缩图片",
            extra={"fields": {
                "src_bytes": st.st_size,
                "out_bytes": encoded.tell(),
                "wh": f"{image.width}x{image.height}",
            }},
        )
        return output
    except Exception as exc:  # noqa: BLE001 任何失败回退原图,绝不挡上传
        if output:
            with suppress(OSError):
                os.unlink(output)
        _log.debug("压缩失败,回退原图", extra={"fields": {"exception_type": type(exc).__name__}})
        return path


async def compress_for_upload(
    path: str,
    *,
    max_dim: int = 1600,
    max_bytes: int = 900_000,
    quality: int = 82,
    out_dir: str | None = None,
) -> str:
    """返回符合长边、字节上限的 JPEG 路径。小图、压缩失败或无法满足上限时返回原路径。"""
    if not path:
        return path
    guard = _ACTIVE_GUARD.get()
    if guard is not None:
        guard_dir, write_lock, cancel_event = guard
        if out_dir is None:
            out_dir = guard_dir
    else:
        write_lock, cancel_event = None, None
    return await asyncio.to_thread(
        _compress_sync, path, max_dim, max_bytes, quality, out_dir, write_lock, cancel_event
    )


class UploadImages:
    """一次发布或直连上传的临时图片,同一路径只压缩一次,关闭时与后台写入串行清理。"""

    def __init__(self) -> None:
        self._directory: str | None = None
        self._paths: dict[tuple[str, int, int, int], str] = {}
        self._lock = threading.Lock()
        self._cancel = threading.Event()
        self._closed = False

    @property
    def directory(self) -> str:
        with self._lock:
            if self._closed:
                raise OSError("upload image directory already closed")
            if self._directory is None:
                self._directory = tempfile.mkdtemp(prefix="geo-pub-img-")
            return self._directory

    async def compress(
        self,
        path: str,
        *,
        max_dim: int | None = None,
        max_bytes: int | None = None,
        quality: int | None = None,
    ) -> str:
        if not path:
            return path
        key = (
            path,
            1600 if max_dim is None else max_dim,
            900_000 if max_bytes is None else max_bytes,
            82 if quality is None else quality,
        )
        if key not in self._paths:
            try:
                out_dir = self.directory
            except OSError:
                return path
            kwargs: dict[str, int] = {}
            if max_dim is not None:
                kwargs["max_dim"] = max_dim
            if max_bytes is not None:
                kwargs["max_bytes"] = max_bytes
            if quality is not None:
                kwargs["quality"] = quality
            token = _ACTIVE_GUARD.set((out_dir, self._lock, self._cancel))
            try:
                self._paths[key] = await compress_for_upload(path, **kwargs)
            finally:
                _ACTIVE_GUARD.reset(token)
        return self._paths[key]

    def close(self) -> None:
        self._cancel.set()
        with self._lock:
            self._closed = True
            if self._directory is not None:
                shutil.rmtree(self._directory, ignore_errors=True)
