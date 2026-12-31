"""Export a tenant-specific WeChat project without writing to the source tree."""
import json
import re
from zipfile import ZIP_DEFLATED, ZipFile

from .core import fail


def _minimal_project():
    return {
        "app.js": "App({})",
        "app.json": '{"pages":["pages/index/index"],"window":{"navigationBarTitleText":"团购商城"}}',
        "app.wxss": "page {padding:32rpx;color:#1c2536} .product {padding:20rpx 0;}",
        "pages/index/index.wxml": (
            '<view>{{name}}</view><view class="product" wx:for="{{products}}" wx:key="id">'
            '{{item.title}} · ¥{{item.price_fen / 100}}</view>'),
        "pages/index/index.js": """const cfg = require('../../config')
Page({
  data: { name: cfg.SHOP_NAME, products: [] },
  onLoad() {
    wx.setNavigationBarTitle({ title: cfg.SHOP_NAME })
    wx.request({
      url: cfg.API_BASE_URL + '/api/v1/customer/shop/' + cfg.MERCHANT_ID,
      success: ({data}) => { if (data.code === 0) this.setData({ products: data.data.products }) }
    })
  }
})""",
    }


class _Chunks:
    """Unseekable ZIP sink. Drain compressed data after each file block."""
    def __init__(self):
        self.parts = []

    def write(self, block):
        if block:
            self.parts.append(block)
        return len(block)

    def flush(self):
        pass

    def drain(self):
        if self.parts:
            data = b"".join(self.parts)
            self.parts.clear()
            yield data


def _files(root):
    for folder, directories, names in root.walk():
        directories[:] = [d for d in directories if not d.startswith(".") and d != "node_modules"
                           and not (folder / d).is_symlink() and not (folder / d).is_junction()]
        for name in names:
            source = folder / name
            if (name.startswith(".") or name == "project.private.config.json" or source.is_symlink()
                    or not source.is_file()):
                continue
            yield source.relative_to(root).as_posix(), source


def _configure_app(manifest, shop_name, miniapp, theme):
    if shop_name:
        manifest.setdefault("window", {})["navigationBarTitleText"] = shop_name
    tabs = miniapp.get("tab_bar")
    if not tabs and not manifest.get("tabBar"):
        return
    tab_bar = manifest.setdefault("tabBar", {})
    color = miniapp.get("tab_selected_color") or (theme or {}).get("primary_color")
    if isinstance(color, str) and re.fullmatch(r"#[a-fA-F0-9]{6}", color):
        tab_bar["selectedColor"] = color

    if tabs:
        if any(tab["pagePath"] not in manifest.get("pages", []) for tab in tabs):
            fail(40001, "小程序工程缺少已配置的底部导航页面")
        # Keep any existing icon paths attached to their respective pages after reordering.
        existing = {tab["pagePath"]: tab for tab in tab_bar.get("list", [])}
        tab_bar["list"] = [{**existing.get(tab["pagePath"], {}), **tab} for tab in tabs]


def config_js(merchant_id, shop_name, miniapp):
    app_id = miniapp["app_id"] or "wx_replace_with_your_appid"
    tabs = [tab["pagePath"] for tab in (miniapp.get("tab_bar") or []) if isinstance(tab, dict) and tab.get("pagePath")]
    if not tabs:
        tabs = ["pages/index/index", "pages/menu/menu", "pages/orders/orders", "pages/mine/mine"]
    settings = {"MERCHANT_ID": merchant_id, "API_BASE_URL": miniapp["api_base_url"],
                "SHOP_NAME": shop_name, "APP_ID": app_id, "TAB_PAGES": tabs}
    # JSON literals safely escape quotes, backslashes and line breaks in user-provided strings.
    return "module.exports = {\n" + ",\n".join(
        f"  {key}: {json.dumps(value, ensure_ascii=False)}" for key, value in settings.items()) + "\n}\n"


def miniapp_zip(root, merchant_id, shop_name, miniapp, theme=None):
    app_id = miniapp["app_id"] or "wx_replace_with_your_appid"
    files = dict(_files(root)) if root.is_dir() else {}
    project = files.get("project.config.json")
    metadata = json.loads(project.read_text("utf-8-sig")) if project else {"compileType": "miniprogram"}
    metadata.update(appid=app_id, projectname=shop_name)
    files.pop("config.js", None)
    files.pop("project.config.json", None)
    if {"app.json", "app.js"} <= files.keys():
        manifest = json.loads(files.pop("app.json").read_text("utf-8-sig"))
        generated = {}
    else:
        files = {}
        generated = _minimal_project()
        manifest = json.loads(generated.pop("app.json"))
        # A standalone backend without the native source can still export a shop preview.
        for tab in miniapp.get("tab_bar", []):
            page = tab["pagePath"]
            if page not in manifest["pages"]:
                manifest["pages"].append(page)
                generated[page + ".js"] = generated["pages/index/index.js"]
                generated[page + ".wxml"] = generated["pages/index/index.wxml"]
    _configure_app(manifest, shop_name, miniapp, theme)
    generated["app.json"] = json.dumps(manifest, ensure_ascii=False, indent=2)
    generated["project.config.json"] = json.dumps(metadata, ensure_ascii=False, indent=2)
    generated["config.js"] = config_js(merchant_id, shop_name, miniapp)
    return _stream(files, generated)


def _stream(files, generated):
    sink = _Chunks()
    with ZipFile(sink, "w", compression=ZIP_DEFLATED) as archive:
        for path, content in generated.items():
            archive.writestr(path, content)
            yield from sink.drain()
        for path, source in files.items():
            with source.open("rb") as original, archive.open(path, "w") as entry:
                while chunk := original.read(64 * 1024):
                    entry.write(chunk)
                    yield from sink.drain()
            yield from sink.drain()
    yield from sink.drain()
