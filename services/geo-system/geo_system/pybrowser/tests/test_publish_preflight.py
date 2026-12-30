from __future__ import annotations

import asyncio
import base64
import os
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock

import pytest
from PIL import Image

from app.api import publish as publish_api
from app.api.publish import (
    _CONTENT_RULES,
    _publish_media_preflight,
    _publish_preflight,
    rehydrate_article_images,
)
from app.dry_run_inspections import InspectionRegistry
from app.publishers import registry
from app.pool import PoolUnavailableError
from app.schemas import Account, Article, HealthAccountRequest, PublishRequest, PublishResult


def _request(code: str, *, title: str = "合格测试标题", content: str = "正文" * 80) -> PublishRequest:
    extra: dict[str, str] = {}
    sensitive: dict[str, str] = {}
    if code == "taojianghu":
        extra = {"topic_id": "122601", "category_code": "synthesis"}
    elif code == "lieju":
        extra = {"city_code": "1", "category_code": "2", "zone_id": "3"}
        sensitive = {"contact_phone": "masked", "business_address": "masked"}
    article = Article(title=title, content=content)
    if code in {"baijiahao", "weixin_mp", "douyin_article", "topnews"}:
        article.cover_image_b64 = "eA=="
    if code in {"xiaohongshu", "douyin"}:
        article.inline_images_b64 = {"image": "eA=="}
    return PublishRequest(
        platform_code=code,
        account=Account(
            id=1,
            platform_code=code,
            extra_config=extra,
            sensitive_config=sensitive,
        ),
        article=article,
    )


def test_preflight_rules_exactly_cover_runtime_platforms() -> None:
    registry.autodiscover()
    assert set(_CONTENT_RULES) == set(registry.known())
    assert len(_CONTENT_RULES) == 20
    assert _CONTENT_RULES["tonghuashun"] == (1, 60, 50, False, False)


@pytest.mark.parametrize("code", sorted(_CONTENT_RULES))
def test_every_platform_accepts_valid_preflight(code: str) -> None:
    assert _publish_preflight(_request(code)) == ""


def test_preflight_rejects_before_browser_for_blank_and_oversized_content() -> None:
    assert _publish_preflight(_request("toutiao", title="   ")) == "标题为空"
    assert "标题过长" in _publish_preflight(_request("toutiao", title="题" * 31))
    assert "正文过短" in _publish_preflight(_request("toutiao", content="短"))


def test_preflight_rejects_platform_mismatch_media_and_required_account_config() -> None:
    mismatch = _request("toutiao")
    mismatch.account.platform_code = "csdn"
    assert _publish_preflight(mismatch) == "账号与目标平台不匹配"

    image_required = _request("douyin")
    image_required.article.inline_images_b64 = {}
    image_required.article.inline_images = {"remote": "https://example.test/image.png"}
    image_required.article.content += " ![远程图](https://example.test/image.png)<img src='remote'>"
    assert _publish_media_preflight(image_required) == "该平台要求可读取的本地正文插图"

    config_required = _request("taojianghu")
    config_required.account.extra_config.pop("topic_id")
    assert _publish_preflight(config_required) == "账号缺少必要发布参数:topic_id"

    # Go's Topnews account spec has no required channel/declaration fields.
    assert _publish_preflight(_request("topnews")) == ""

    no_cover = _request("topnews")
    no_cover.account.extra_config["cover_mode"] = "none"
    no_cover.article.cover_image_b64 = ""
    assert _publish_media_preflight(no_cover) == ""


def test_local_douyin_inspection_requires_explicit_dry_run(monkeypatch) -> None:
    req = _request("douyin")
    req.opts.inspection_id = "a" * 32
    req.opts.viewer_session_id = req.opts.inspection_id
    assert _publish_preflight(req)
    monkeypatch.setenv("GEO_LOCAL_DOUYIN_INSPECTION", "1")
    assert _publish_preflight(req)
    req.opts.dry_run = True
    assert _publish_preflight(req) == ""
    req.opts.viewer_session_id = "b" * 32
    assert _publish_preflight(req)
    req.platform_code = "toutiao"
    req.account.platform_code = "toutiao"
    assert _publish_preflight(req)


@pytest.mark.asyncio
async def test_dry_run_inspection_discards_browser_context() -> None:
    events: list[str] = []

    class Page:
        async def close(self) -> None:
            events.append("page")

    class Pool:
        async def discard(self, lease: object) -> None:
            events.append("context")

    registry = InspectionRegistry()
    await registry.retain("c" * 32, Page(), Pool(), object())
    assert await registry.close("c" * 32)
    assert events == ["page", "context"]
    assert not await registry.close("c" * 32)


def test_media_preflight_only_accepts_readable_local_files(tmp_path) -> None:
    cover_required = _request("baijiahao")
    cover_required.article.cover_image_b64 = ""
    cover_required.article.cover_url = "https://example.test/cover.png"
    assert _publish_media_preflight(cover_required) == "该平台要求可读取的本地封面图"

    image_path = tmp_path / "upload.png"
    image_path.write_bytes(b"image payload")
    cover_required.article.inline_images = {"source": str(image_path)}
    assert _publish_media_preflight(cover_required) == ""


def test_rehydrate_requires_valid_base64_and_cleanup_removes_files() -> None:
    invalid = _request("douyin")
    invalid.article.inline_images_b64 = {"image": "%%%not-base64%%%"}
    cleanup_invalid = rehydrate_article_images(invalid.article)
    try:
        assert _publish_media_preflight(invalid) == "该平台要求可读取的本地正文插图"
    finally:
        cleanup_invalid()

    valid = _request("douyin")
    cleanup_valid = rehydrate_article_images(valid.article)
    path = valid.article.inline_images["image"]
    assert _publish_media_preflight(valid) == ""
    assert os.path.isfile(path)
    cleanup_valid()
    assert not os.path.exists(path)


@pytest.mark.asyncio
@pytest.mark.parametrize("rehydrate_cover", [False, True])
async def test_publish_compresses_and_cleans_local_and_rehydrated_images(
    tmp_path, monkeypatch, rehydrate_cover,
) -> None:
    req = _request("baijiahao")
    req.opts.dry_run = True
    cover = tmp_path / "cover.png"
    inline = tmp_path / "inline.png"
    Image.new("RGB", (2048, 1024), "red").save(cover, compress_level=0)
    Image.new("RGB", (1024, 2048), "blue").save(inline, compress_level=0)
    req.article.cover_image_b64 = base64.b64encode(cover.read_bytes()).decode() if rehydrate_cover else ""
    req.article.cover_local_path = "" if rehydrate_cover else str(cover)
    req.article.inline_images = {"first": str(inline), "alias": str(inline), "missing": "missing.png"}

    async def inspect_media(request, _http_request):
        article = request.article
        assert article.inline_images["first"] == article.inline_images["alias"]
        assert article.inline_images["missing"] == "missing.png"
        for path, size in [(article.cover_local_path, (1600, 800)), (article.inline_images["first"], (800, 1600))]:
            assert Path(path).parent != tmp_path
            assert 0 < os.path.getsize(path) <= 900_000
            with Image.open(path) as image:
                assert image.format == "JPEG"
                assert image.size == size
        if rehydrate_cover:
            raise RuntimeError("simulated failure")
        return PublishResult()

    monkeypatch.setattr(publish_api, "_publish_with_browser", inspect_media)
    if rehydrate_cover:
        with pytest.raises(RuntimeError, match="simulated failure"):
            await publish_api.publish(req, object())
    else:
        await publish_api.publish(req, object())

    assert not Path(req.article.cover_local_path).parent.exists()
    assert not Path(req.article.inline_images["first"]).parent.exists()
    assert set(tmp_path.iterdir()) == {cover, inline}
    assert min(cover.stat().st_size, inline.stat().st_size) > 5 * 1024 * 1024


@pytest.mark.asyncio
async def test_publish_preserves_local_path_if_temp_directory_creation_fails(tmp_path, monkeypatch) -> None:
    req = _request("baijiahao")
    req.opts.dry_run = True
    source = tmp_path / "cover.png"
    Image.new("RGB", (2048, 1024)).save(source)
    req.article.cover_local_path = str(source)
    monkeypatch.setattr(publish_api.imageutil.tempfile, "mkdtemp", Mock(side_effect=OSError()))
    browser = AsyncMock(return_value=PublishResult())
    monkeypatch.setattr(publish_api, "_publish_with_browser", browser)

    await publish_api.publish(req, object())

    browser.assert_awaited_once()
    assert req.article.cover_local_path == str(source)
    assert list(tmp_path.iterdir()) == [source]


def test_pool_acquire_failure_cleans_rehydrated_media() -> None:
    class Pool:
        observed_path = ""

        async def acquire(self, *_args, **_kwargs):
            self.observed_path = request.article.cover_local_path
            assert os.path.isfile(self.observed_path)
            raise PoolUnavailableError("test")

    from app.api.publish import publish

    request = _request("baijiahao")
    pool = Pool()
    http_request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
    result = asyncio.run(publish(request, http_request))
    assert result.error_code.value == "platform_down"
    assert pool.observed_path
    assert not os.path.exists(pool.observed_path)


def test_health_pool_error_canary_never_crosses_http_boundary() -> None:
    from app.api.publish import health_account

    canary = "PRIVATE MULTI WORD COOKIE BODY CANARY"

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            raise PoolUnavailableError(canary)

    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=Pool())))
    result = asyncio.run(
        health_account(
            HealthAccountRequest(account=Account(id=1, platform_code="toutiao")),
            request,
        )
    )

    assert result == {
        "ok": False,
        "status": "platform_down",
        "note": "浏览器资源暂不可用: error_type=PoolUnavailableError",
        "quota_left": -1,
    }
    assert canary not in repr(result)
