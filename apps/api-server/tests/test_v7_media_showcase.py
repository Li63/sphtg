"""v7 local media compatibility and commercial asset wiring regressions."""
import io
import json
from pathlib import Path
import shutil
import subprocess
import wave
from zipfile import ZipFile

import pytest
from sqlalchemy import select
from sqlalchemy.orm import Session

from app import core, creative_catalog, group_buy, matrix_media, shop_presets
from app.creative_catalog import CatalogSeed, CreativeTemplate
from app.group_buy_models import BookingForm, Category, Order, Product, Store, Verifier
from app.shop_package import miniapp_zip

ROOT = Path(__file__).resolve().parents[3]
MINIAPP = ROOT / "apps/wechat-miniapp"


@pytest.mark.parametrize("stream, expected", [
    ("Video: h264 (High), yuv420p, 1280x720 [SAR 1:1 DAR 16:9], 25 fps", {"video"}),
    ("Video: png, rgb24, 0x720, 25 fps", set()),
    ("Video: png, rgb24, 720x0, 25 fps", set()),
    ("Video: png, none, 25 fps", set()),
    ("Audio: pcm_s16le, 48000 Hz, stereo, s16", {"audio"}),
])
def test_probe_without_ffprobe_parses_streams(tmp_path, monkeypatch, stream, expected):
    source = tmp_path / "clip.mp4"
    source.touch()
    monkeypatch.setattr(shutil, "which", lambda _: None)
    import imageio_ffmpeg
    monkeypatch.setattr(imageio_ffmpeg, "get_ffmpeg_exe", lambda: "bundled-ffmpeg.exe")
    calls = []

    def run(args, **kwargs):
        calls.append(args)
        assert args[0] == "bundled-ffmpeg.exe"
        assert kwargs["timeout"] == 15
        assert all(flag in args for flag in matrix_media._READ_FLAGS)
        assert "-nostdin" in args
        assert args[args.index("-i") + 1] == str(source.resolve())
        return subprocess.CompletedProcess(args, 1, b"", (
            f"Input #0, mov, from 'clip.mp4':\n  Duration: 01:02:03.45, start: 0.0\n"
            f"  Stream #0:0[0x1](und): {stream}\nAt least one output file must be specified\n"
        ).encode())

    monkeypatch.setattr(subprocess, "run", run)
    assert matrix_media.probe(source) == (expected, 3723450)
    assert len(calls) == 1


def test_probe_bundled_ffmpeg_reads_real_wav(tmp_path, monkeypatch):
    source = tmp_path / "audio.wav"
    with wave.open(str(source), "wb") as output:
        output.setparams((1, 2, 8000, 0, "NONE", "not compressed"))
        output.writeframes(b"\0\0" * 10000)
    monkeypatch.setattr(shutil, "which", lambda _: None)
    assert matrix_media.probe(source) == ({"audio"}, 1250)


def test_probe_rejects_remote_or_missing_input(monkeypatch):
    monkeypatch.setattr(subprocess, "run", lambda *a, **k: pytest.fail("unexpected process"))
    assert matrix_media.probe(Path("https://example.invalid/video.mp4")) == (set(), 0)
    assert matrix_media.probe(Path("missing-v7.mp4")) == (set(), 0)


def test_probe_fallback_preserves_timeout(tmp_path, monkeypatch):
    source = tmp_path / "audio.wav"
    source.touch()
    monkeypatch.setattr(shutil, "which", lambda _: None)

    def timeout(args, **kwargs):
        assert kwargs["timeout"] == 15
        raise subprocess.TimeoutExpired(args, 15)

    monkeypatch.setattr(subprocess, "run", timeout)
    with pytest.raises(subprocess.TimeoutExpired):
        matrix_media.probe(source)


@pytest.mark.parametrize("name", ["ffmpeg", "ffprobe"])
def test_media_binary_prefers_path(monkeypatch, name):
    import imageio_ffmpeg
    from app.media_tools import resolve_binary

    monkeypatch.setattr(shutil, "which", lambda tool: f"C:/media tools/{tool}.exe")
    monkeypatch.setattr(imageio_ffmpeg, "get_ffmpeg_exe", lambda: pytest.fail("unexpected fallback"))
    assert resolve_binary(name) == f"C:/media tools/{name}.exe"


def test_probe_keeps_ffprobe_json_behavior(tmp_path, monkeypatch):
    source = tmp_path / "video.mp4"
    source.touch()
    monkeypatch.setattr(shutil, "which", lambda _: "ffprobe.exe")

    def run(args, **kwargs):
        assert args[0] == "ffprobe.exe" and kwargs["timeout"] == 15
        assert all(flag in args for flag in matrix_media._READ_FLAGS)
        info = {"streams": [{"codec_type": "video", "width": 0, "height": 720},
                            {"codec_type": "video", "width": 720, "height": 1280, "duration": "1.234"},
                            {"codec_type": "audio"}], "format": {"duration": "2.000"}}
        return subprocess.CompletedProcess(args, 0, json.dumps(info).encode(), b"")

    monkeypatch.setattr(subprocess, "run", run)
    assert matrix_media.probe(source) == ({"video", "audio"}, 1234)


@pytest.mark.parametrize("diagnostic, expected", [
    (b"Invalid data found when processing input", (set(), 0)),
    (b"  Duration: N/A\n  Stream #0:0: Video: png, rgb24, 100x200, 25 fps", ({"video"}, 0)),
    (b"  Duration: 00:00:01.25\n  Stream #0:0: Video: h264, yuv420p, 100x200, 25 fps\n"
     b"  Stream #0:1: Audio: aac, 48000 Hz, stereo", ({"video", "audio"}, 1250)),
])
def test_probe_fallback_metadata_edge_cases(tmp_path, monkeypatch, diagnostic, expected):
    source = tmp_path / "video.mp4"
    source.touch()
    monkeypatch.setattr(shutil, "which", lambda _: None)
    monkeypatch.setattr(subprocess, "run", lambda args, **kwargs:
                        subprocess.CompletedProcess(args, 1, b"", diagnostic))
    assert matrix_media.probe(source) == expected


@pytest.mark.parametrize("code", list(shop_presets.STYLES))
def test_industry_banner_has_image_and_gradient(code):
    banner = next(c for c in shop_presets.preset(code)["components"] if c["type"] == "banner")
    first = banner["props"]["items"][0]
    assert first["image_url"] == f"/showcase/banners/{code}.jpg"
    assert first["bg"].startswith("linear-gradient(")


@pytest.mark.parametrize("username, slug, banner, title, content, rules", [
    ("coffee_direct", "coffee_combo", "coffee_gold", "拾光咖啡 · 双人餐",
     "两杯手冲咖啡、两份三明治和一份甜品", "仅限总店堂食，出示团购券核销"),
    ("window_oem", "window_consult", "home_blue", "静界门窗 · 全屋静音窗上门量尺体验",
     "专业工程师上门激光量尺、隔音玻璃现场对比与全屋焕新方案", "预约后上门服务或到总店展厅体验，出示团购券核销"),
])
def test_demo_product_assets_and_copy(client, username, slug, banner, title, content, rules):
    with Session(core.engine) as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).where(core.User.username == username))
        product = db.scalar(select(Product).filter_by(merchant_id=merchant.id))
        assert product.title == title
        assert product.content_desc == content and product.usage_rules == rules
        assert product.cover_image_url == f"/showcase/products/{slug}.jpg"
        assert product.detail_images == [product.cover_image_url, f"/showcase/banners/{banner}.jpg"]


@pytest.mark.parametrize("username, brand, slug, banner", [
    ("coffee_direct", "拾光咖啡", "coffee_combo", "coffee_gold"),
    ("window_oem", "静界门窗", "window_consult", "home_blue"),
])
def test_seed_upgrades_legacy_product_with_existing_stores(client, username, brand, slug, banner):
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).where(core.User.username == username))
        assert db.scalar(select(Store.id).filter_by(merchant_id=merchant.id))
        product = db.scalar(select(Product).filter_by(merchant_id=merchant.id))
        product.title = brand + " · 双人餐"
        product.content_desc = "两杯手冲咖啡、两份三明治和一份甜品"
        product.usage_rules = "仅限总店堂食，出示团购券核销"
        product.cover_image_url = ""
        product.detail_images = []
        db.flush()
        models = (Store, Product, Category, Verifier, Order, BookingForm)
        before = {model: [group_buy.fields(row) for row in db.scalars(select(model))] for model in models}

        group_buy.seed(db, merchant)
        db.flush()
        db.refresh(product)
        assert product.cover_image_url == f"/showcase/products/{slug}.jpg"
        assert product.detail_images == [product.cover_image_url, f"/showcase/banners/{banner}.jpg"]
        if username == "window_oem":
            assert product.title == "静界门窗 · 全屋静音窗上门量尺体验"
            assert product.content_desc == "专业工程师上门激光量尺、隔音玻璃现场对比与全屋焕新方案"
            assert product.usage_rules == "预约后上门服务或到总店展厅体验，出示团购券核销"
        else:
            assert product.title == "拾光咖啡 · 双人餐"
            assert product.content_desc == "两杯手冲咖啡、两份三明治和一份甜品"
            assert product.usage_rules == "仅限总店堂食，出示团购券核销"
        upgraded = group_buy.fields(product)
        original = next(row for row in before[Product] if row["id"] == product.id)
        changed = {"title", "content_desc", "usage_rules", "cover_image_url", "detail_images"}
        assert {k: v for k, v in upgraded.items() if k not in changed} == {
            k: v for k, v in original.items() if k not in changed}

        group_buy.seed(db, merchant)
        db.flush()
        db.refresh(product)
        assert group_buy.fields(product) == upgraded
        assert [row.id for row in db.scalars(select(Product))] == [row["id"] for row in before[Product]]
        for model in models:
            if model is not Product:
                assert [group_buy.fields(row) for row in db.scalars(select(model))] == before[model]


@pytest.mark.parametrize("username, overrides", [
    ("coffee_direct", {"title": "商家自定义咖啡套餐"}),
    ("coffee_direct", {"cover_image_url": "/media/custom-cover.jpg"}),
    ("window_oem", {"title": "商家自定义量尺服务"}),
    ("window_oem", {"content_desc": "商家自定义服务内容"}),
])
def test_seed_preserves_custom_legacy_products(client, username, overrides):
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).where(core.User.username == username))
        assert db.scalar(select(Store.id).filter_by(merchant_id=merchant.id))
        product = db.scalar(select(Product).filter_by(merchant_id=merchant.id))
        product.title = ("拾光咖啡" if username == "coffee_direct" else "静界门窗") + " · 双人餐"
        product.content_desc = "两杯手冲咖啡、两份三明治和一份甜品"
        product.cover_image_url = ""
        product.detail_images = []
        for key, value in overrides.items():
            setattr(product, key, value)
        db.flush()
        before = group_buy.fields(product)
        group_buy.seed(db, merchant)
        group_buy.seed(db, merchant)
        db.flush()
        db.refresh(product)
        assert group_buy.fields(product) == before


def test_seed_coffee_fills_cover_without_replacing_custom_details(client):
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).where(core.User.username == "coffee_direct"))
        product = db.scalar(select(Product).filter_by(merchant_id=merchant.id))
        product.cover_image_url = ""
        product.detail_images = ["/media/custom-detail.jpg"]
        db.flush()
        group_buy.seed(db, merchant)
        db.flush()
        db.refresh(product)
        assert product.cover_image_url == "/showcase/products/coffee_combo.jpg"
        assert product.detail_images == ["/media/custom-detail.jpg"]


def test_catalog_v5_upgrade_preserves_custom_samples_and_is_once_only(client):
    with core.transaction() as db:
        marker = db.get(CatalogSeed, 5)
        if marker:
            db.delete(marker)
        rows = db.scalars(select(CreativeTemplate).order_by(CreativeTemplate.id)).all()
        videos = [r for r in rows if r.app_code in ("shop_review", "short_drama", "video_gen")]
        images = [r for r in rows if r not in videos]
        for row in rows:
            row.sample_video_url = ""
        videos[0].sample_video_url = "/media/custom.mp4"
        creative_catalog.seed(db)
        db.flush()
        assert db.get(CatalogSeed, 5) is not None
        assert videos[0].sample_video_url == "/media/custom.mp4"
        assert all(r.sample_video_url == f"/showcase/cases/{r.app_code}_demo.mp4" for r in videos[1:])
        assert all(r.sample_video_url == "" for r in images)
        videos[1].sample_video_url = ""
        creative_catalog.seed(db)
        assert videos[1].sample_video_url == ""
        assert len(db.scalars(select(CreativeTemplate)).all()) == len(rows)


@pytest.mark.parametrize("missing_manifest", [False, True])
def test_showcase_has_digital_human_and_viral_clone(tmp_path, monkeypatch, missing_manifest):
    if missing_manifest:
        monkeypatch.setattr(creative_catalog, "SHOWCASE", tmp_path)
    items = {r["id"]: r for r in creative_catalog.showcase()["items"]}
    for code in ("digital_human", "viral_clone"):
        assert items[f"case_{code}"]["media_url"] == f"/showcase/cases/{code}_demo.mp4"
        assert items[f"case_{code}"]["media_type"] == "video"


def test_miniapp_zip_preserves_tab_icons_after_reordering():
    settings = {"app_id": "wx_test", "api_base_url": "https://shop.example",
                "tab_bar": [{"pagePath": f"pages/{code}/{code}", "text": label}
                            for code, label in (("mine", "我的"), ("index", "首页"),
                                                ("orders", "订单"), ("menu", "选购"))]}
    bundle = b"".join(miniapp_zip(MINIAPP, 1, "测试店铺", settings))
    with ZipFile(io.BytesIO(bundle)) as archive:
        tabs = json.loads(archive.read("app.json"))["tabBar"]["list"]
        assert [t["pagePath"] for t in tabs] == [t["pagePath"] for t in settings["tab_bar"]]
        for tab in tabs:
            code = tab["pagePath"].split("/")[1]
            for key, suffix in (("iconPath", ""), ("selectedIconPath", "-active")):
                path = f"assets/tab/{code}{suffix}.png"
                assert tab[key] == path
                assert archive.read(path) == (MINIAPP / path).read_bytes()


def test_miniapp_resolves_media_urls_in_actual_page_data():
    script = r"""
const assert = require('node:assert/strict');
const api = require('./utils/api');
api.config.API_BASE_URL = 'https://shop.example/';
assert.equal(api.resolveUrl('/showcase/banners/food_red.jpg'), 'https://shop.example/showcase/banners/food_red.jpg');
assert.equal(api.resolveUrl('/media/product.jpg'), 'https://shop.example/media/product.jpg');
assert.equal(api.resolveUrl('https://cdn.example/a.jpg'), 'https://cdn.example/a.jpg');
assert.equal(api.resolveUrl(''), '');
global.wx = {getStorageSync: () => '', setNavigationBarTitle: () => {}};
const product = {id: 1, title: 'demo', cover_image_url: '/showcase/products/coffee_combo.jpg',
  detail_images: ['/media/detail.jpg', 'https://cdn.example/detail.jpg']};
const payload = {products: [product], schema: {components: [
  {type: 'banner', props: {items: [{image_url: '/showcase/banners/coffee_gold.jpg'}]}}
]}};
function load(file) {
  let page;
  global.Page = value => {page = value};
  require(file);
  page.setData = (values, callback) => {Object.assign(page.data, values); if (callback) callback()};
  return page;
}
(async () => {
  api.get = async () => payload;
  const index = load('./pages/index/index');
  await index.loadShop();
  const cover = 'https://shop.example/showcase/products/coffee_combo.jpg';
  const details = ['https://shop.example/media/detail.jpg', 'https://cdn.example/detail.jpg'];
  assert.equal(index.data.products[0].cover_image_url, cover);
  assert.equal(index.data.components[0].props.items[0].image_url,
    'https://shop.example/showcase/banners/coffee_gold.jpg');
  const menu = load('./pages/menu/menu');
  await menu.loadMenu();
  assert.equal(menu.data.allProducts[0].cover_image_url, cover);
  assert.deepEqual(menu.data.allProducts[0].detail_images, details);
  api.get = async () => product;
  const detail = load('./pages/product/product');
  await detail.onLoad({id: 1});
  assert.equal(detail.data.product.cover_image_url, cover);
  assert.deepEqual(detail.data.detailImages, details);
})().catch(error => {console.error(error); process.exit(1)});
"""
    result = subprocess.run(["node", "-e", script], cwd=MINIAPP, capture_output=True, timeout=15)
    assert result.returncode == 0, result.stderr.decode(errors="replace")
