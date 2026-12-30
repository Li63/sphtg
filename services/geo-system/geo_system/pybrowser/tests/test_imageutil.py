from __future__ import annotations

import asyncio
import contextlib
import random
import sys
import threading
from io import BytesIO
from pathlib import Path

import pytest
from PIL import Image

from app import imageutil
from app.imageutil import UploadImages, compress_for_upload


@pytest.mark.asyncio
@pytest.mark.parametrize("max_bytes", [900_000, 150_000, 15_000])
async def test_noisy_png_respects_dimension_and_byte_limits(tmp_path, max_bytes) -> None:
    source = tmp_path / "noise.png"
    image = Image.frombytes("RGB", (2048, 2048), random.Random(42).randbytes(2048 * 2048 * 3))
    image.save(source, compress_level=0)
    assert source.stat().st_size > 5 * 1024 * 1024
    image.thumbnail((1600, 1600))
    first_attempt = BytesIO()
    image.save(first_attempt, format="JPEG", quality=82, optimize=True)
    assert first_attempt.tell() > max_bytes

    result = Path(await compress_for_upload(str(source), max_bytes=max_bytes))

    assert result.parent == tmp_path
    assert 0 < result.stat().st_size <= max_bytes
    with Image.open(result) as compressed:
        assert compressed.format == "JPEG"
        assert 640 <= compressed.width == compressed.height <= 1600
        if max_bytes == 15_000:
            assert compressed.width == 640
        elif max_bytes == 150_000:
            assert compressed.width < 1600
        compressed.load()
    assert await compress_for_upload(str(result), max_bytes=max_bytes) == str(result)
    assert set(tmp_path.iterdir()) == {source, result}


@pytest.mark.asyncio
async def test_small_image_including_exact_thresholds_is_unchanged(tmp_path) -> None:
    source = tmp_path / "small.png"
    Image.new("RGBA", (64, 32)).save(source)
    original = source.read_bytes()
    assert await compress_for_upload(str(source), max_dim=64, max_bytes=len(original)) == str(source)
    assert source.read_bytes() == original
    assert list(tmp_path.iterdir()) == [source]


@pytest.mark.asyncio
async def test_invalid_and_missing_files_fall_back(tmp_path) -> None:
    source = tmp_path / "bad.png"
    assert await compress_for_upload(str(source)) == str(source)
    source.write_bytes(b"not an image")
    assert await compress_for_upload(str(source)) == str(source)
    assert list(tmp_path.iterdir()) == [source]


@pytest.mark.asyncio
async def test_byte_limit_alone_uses_separate_output_directory(tmp_path) -> None:
    originals = tmp_path / "originals"
    originals.mkdir()
    source = originals / "large.png"
    Image.new("RGB", (1200, 800)).save(source, compress_level=0)
    original = source.read_bytes()
    assert len(original) > 900_000

    result = Path(await compress_for_upload(str(source), out_dir=str(tmp_path)))

    assert result.parent == tmp_path
    assert result.stat().st_size <= 900_000
    with Image.open(result) as compressed:
        assert compressed.size == (1200, 800)
    assert list(originals.iterdir()) == [source]
    assert source.read_bytes() == original


@pytest.mark.asyncio
async def test_unwritable_destination_or_missing_pillow_falls_back(tmp_path, monkeypatch) -> None:
    source = tmp_path / "large.png"
    Image.new("RGB", (1800, 900)).save(source)
    assert await compress_for_upload(str(source), out_dir=str(source)) == str(source)
    monkeypatch.setitem(sys.modules, "PIL", None)
    assert await compress_for_upload(str(source)) == str(source)
    assert list(tmp_path.iterdir()) == [source]


@pytest.mark.asyncio
async def test_upload_images_cancel_race_leaves_no_files(tmp_path, monkeypatch) -> None:
    source = tmp_path / "large.png"
    Image.new("RGB", (2000, 1200)).save(source)

    entered = threading.Event()
    release = threading.Event()
    real_open = Image.open

    def slow_open(path, *args, **kwargs):
        img = real_open(path, *args, **kwargs)
        entered.set()
        release.wait(timeout=5.0)
        return img

    monkeypatch.setattr(Image, "open", slow_open)
    files = UploadImages()
    temp_dir = Path(files.directory)

    async def worker() -> None:
        with contextlib.closing(files):
            await files.compress(str(source))

    task = asyncio.create_task(worker())
    assert await asyncio.to_thread(entered.wait, 5.0)
    task.cancel()
    with contextlib.suppress(asyncio.CancelledError):
        await task
    release.set()
    # Allow the detached worker thread to finish exiting cleanly.
    await asyncio.sleep(0.05)

    assert not temp_dir.exists()
    assert list(tmp_path.iterdir()) == [source]


@pytest.mark.asyncio
async def test_upload_images_mkdtemp_failure_does_not_pollute_source_dir(tmp_path, monkeypatch) -> None:
    source = tmp_path / "large.png"
    Image.new("RGB", (2000, 1200)).save(source)
    monkeypatch.setattr(imageutil.tempfile, "mkdtemp", lambda **kwargs: (_ for _ in ()).throw(OSError("no tmp")))

    with contextlib.closing(UploadImages()) as files:
        assert await files.compress(str(source)) == str(source)
    assert list(tmp_path.iterdir()) == [source]
