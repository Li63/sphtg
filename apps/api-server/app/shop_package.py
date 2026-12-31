"""Export a tenant-specific WeChat project without writing to the source tree."""
import json
from zipfile import ZIP_DEFLATED, ZipFile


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


def miniapp_zip(root, merchant_id, shop_name, miniapp):
    app_id = miniapp["app_id"] or "wx_replace_with_your_appid"
    settings = {"MERCHANT_ID": merchant_id, "API_BASE_URL": miniapp["api_base_url"],
                "SHOP_NAME": shop_name, "APP_ID": app_id}
    # JSON literals safely escape quotes, backslashes and line breaks in user-provided strings.
    config = "module.exports = {\n" + ",\n".join(
        f"  {key}: {json.dumps(value, ensure_ascii=False)}" for key, value in settings.items()) + "\n}\n"
    files = dict(_files(root)) if root.is_dir() else {}
    project = files.get("project.config.json")
    metadata = json.loads(project.read_text("utf-8-sig")) if project else {"compileType": "miniprogram"}
    metadata.update(appid=app_id, projectname=shop_name)
    files.pop("config.js", None)
    files.pop("project.config.json", None)
    return _stream(files, config, metadata)


def _stream(files, config, metadata):
    sink = _Chunks()
    with ZipFile(sink, "w", compression=ZIP_DEFLATED) as archive:
        archive.writestr("project.config.json", json.dumps(metadata, ensure_ascii=False, indent=2))
        archive.writestr("config.js", config)
        yield from sink.drain()
        if not {"app.json", "app.js"} <= files.keys():
            for path, source in _minimal_project().items():
                archive.writestr(path, source)
        else:
            for path, source in files.items():
                with source.open("rb") as original, archive.open(path, "w") as entry:
                    while chunk := original.read(64 * 1024):
                        entry.write(chunk)
                        yield from sink.drain()
                yield from sink.drain()
    yield from sink.drain()
