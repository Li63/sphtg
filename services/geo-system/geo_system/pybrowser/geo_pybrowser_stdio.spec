# One-file desktop login sidecar for Windows production and macOS integration.
# -*- mode: python ; coding: utf-8 -*-
import os
import sys

from PyInstaller.utils.hooks import collect_all

sys.path.insert(0, SPECPATH)

datas, binaries, hiddenimports = [], [], []

# The desktop publishers import the shared success-evidence contract at
# process startup. Keep the repository-relative ``contracts/...`` layout in
# the one-file extraction root so app.publish_evidence can resolve it through
# ``sys._MEIPASS`` after freezing.
_success_evidence_contract = os.path.abspath(
    os.path.join(SPECPATH, "..", "..", "contracts", "selfmedia-success-evidence.json")
)
datas.append((_success_evidence_contract, "contracts"))

# Keep independently versioned schema-v2 platform rules available through
# platform_rules_v2's sys._MEIPASS lookup in the one-file extraction root.
for _rule_file in (
    "sohu.v2.json", "baijiahao.v2.json", "zhihu.v2.json", "toutiao.v2.json",
):
    _v2_rules = os.path.join(
        SPECPATH, "app", "publishers", "platform_rules", _rule_file
    )
    datas.append((_v2_rules, "app/publishers/platform_rules"))

# Keep the same isolated Markdown renderer available in the desktop bundle.
_portal_markdown_assets = os.path.join(SPECPATH, "app", "portal_markdown_assets")
for _asset in (
    "marked.umd.js", "marked.LICENSE", "purify.min.js",
    "dompurify.LICENSE", "README.md",
):
    datas.append((os.path.join(_portal_markdown_assets, _asset), "app/portal_markdown_assets"))

# Candidate Toutiao page rules are read by the local desktop dry-run only.
# PyInstaller does not collect arbitrary files from the app package.
_toutiao_page_rule = os.path.join(
    SPECPATH, "app", "publishers", "platform_rules", "toutiao.json"
)
datas.append((_toutiao_page_rule, "app/publishers/platform_rules"))
_toutiao_list_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-list.json")
datas.append((_toutiao_list_rules, "app/publishers/platform_rules"))
_toutiao_postsubmit_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-postsubmit.json")
datas.append((_toutiao_postsubmit_rules, "app/publishers/platform_rules"))

for package in ("patchright", "playwright", "pydantic", "httpx"):
    try:
        package_datas, package_binaries, package_hidden = collect_all(package)
    except Exception:
        continue
    datas += package_datas
    binaries += package_binaries
    hiddenimports += package_hidden

# These imports are intentionally lazy. Include the fixed desktop publisher
# implementations and the local metric engine without the HTTP server.
hiddenimports += [
    "app.desktop_metric",
    "app.prober.rule_prober",
    "app.prober.metric_captcha",
    "app.prober.captcha_vision",
    "app.portal_markdown",
    "app.prober.common",
    "app.prober.login_detector",
    "app.prober.rule",
    "app.desktop_agents",
    "app.publishers.baijiahao",
    "app.publishers.csdn",
    "app.publishers.zhihu",
    "app.publishers.weixin_mp",
    "app.publishers.xiaohongshu",
    "app.publishers.smzdm",
    "app.publishers.qiehao",
    "app.publishers.douyin",
    "app.publishers.jianshu",
    "app.publishers.sohu",
    "app.publishers.toutiao",
    "app.publishers.netease",
    "app.publishers.bilibili",
    "app.publishers.taojianghu",
    "app.publishers.eastmoney",
    "app.publishers.topnews",
    "app.publishers.lieju",
    "app.publishers.yidian",
    "app.publishers.tonghuashun",
]

excluded = [
    "app.api",
    "app.captcha_client",
    "app.prober.failure_debug",
    "app.viewer",
    "app.debugdump",
    "fastapi",
    "uvicorn",
    "ddddocr",
    "onnxruntime",
    "fitz",
    "pymupdf",
]

a = Analysis(
    ["run_desktop.py"],
    pathex=[],
    binaries=binaries,
    datas=datas,
    hiddenimports=hiddenimports,
    hookspath=[],
    runtime_hooks=[],
    excludes=excluded,
    noarchive=False,
)
pyz = PYZ(a.pure)
exe = EXE(
    pyz,
    a.scripts,
    a.binaries,
    a.datas,
    [],
    name="geo-pybrowser-stdio",
    debug=False,
    bootloader_ignore_signals=False,
    strip=False,
    upx=False,
    console=True,
)
