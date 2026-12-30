# PyInstaller spec(onedir)。在 Linux 上经 build-pybrowser.sh 调用。
#
# 关键:--collect-all 收 playwright driver(内含 node 子进程)与 ddddocr 的 onnx 模型,
# 否则运行期找不到。chromium 浏览器二进制【不】收(运行期复用 Go installer 的 chromium)。
# -*- mode: python ; coding: utf-8 -*-
import os
import sys
from PyInstaller.utils.hooks import collect_all, collect_submodules

# spec 目录(= pybrowser/,PyInstaller 注入 SPECPATH)入 sys.path,确保下面 collect_submodules 能 import 到 app.* 包。
sys.path.insert(0, SPECPATH)

datas, binaries, hiddenimports = [], [], []

# Shared self-media success-evidence contract is a runtime dependency. Keep
# the same ``contracts/...`` layout in the onedir bundle so frozen code can
# resolve it below ``sys._MEIPASS`` without repository paths.
_success_evidence_contract = os.path.abspath(
    os.path.join(SPECPATH, "..", "..", "contracts", "selfmedia-success-evidence.json")
)
datas.append((_success_evidence_contract, "contracts"))

# Shared schema-v2 rules are independently replaceable platform data. Keep
# the source layout under the extraction root used by platform_rules_v2.
for _rule_file in (
    "sohu.v2.json", "baijiahao.v2.json", "zhihu.v2.json", "toutiao.v2.json",
):
    _v2_rules = os.path.join(
        SPECPATH, "app", "publishers", "platform_rules", _rule_file
    )
    datas.append((_v2_rules, "app/publishers/platform_rules"))

# Online page-rule routing loads this pinned JSON from the frozen package.
# Keep its path identical to the source tree for page_rules._rule_path().
_toutiao_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao.json")
datas.append((_toutiao_rules, "app/publishers/platform_rules"))
_toutiao_stable_cover_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-2026-12-06.2.json")
datas.append((_toutiao_stable_cover_rules, "app/publishers/platform_rules"))
_toutiao_list_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-list.json")
datas.append((_toutiao_list_rules, "app/publishers/platform_rules"))
_toutiao_postsubmit_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-postsubmit.json")
datas.append((_toutiao_postsubmit_rules, "app/publishers/platform_rules"))
_toutiao_four_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-2026-12-05.4.json")
datas.append((_toutiao_four_rules, "app/publishers/platform_rules"))
_toutiao_last_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-2026-12-05.3.json")
datas.append((_toutiao_last_rules, "app/publishers/platform_rules"))
_toutiao_prior_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-2026-12-05.2.json")
datas.append((_toutiao_prior_rules, "app/publishers/platform_rules"))
_toutiao_intermediate_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-2026-12-05.1.json")
datas.append((_toutiao_intermediate_rules, "app/publishers/platform_rules"))
_toutiao_previous_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "toutiao-2026-11-27.2.json")
datas.append((_toutiao_previous_rules, "app/publishers/platform_rules"))

_zhihu_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "zhihu.json")
datas.append((_zhihu_rules, "app/publishers/platform_rules"))

_sohu_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "sohu.json")
datas.append((_sohu_rules, "app/publishers/platform_rules"))
_sohu_previous_current_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "sohu-2026-12-06.1.json")
datas.append((_sohu_previous_current_rules, "app/publishers/platform_rules"))
_sohu_last_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "sohu-2026-12-05.3.json")
datas.append((_sohu_last_rules, "app/publishers/platform_rules"))
_sohu_intermediate_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "sohu-2026-12-05.2.json")
datas.append((_sohu_intermediate_rules, "app/publishers/platform_rules"))
_sohu_prior_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "sohu-2026-12-05.1.json")
datas.append((_sohu_prior_rules, "app/publishers/platform_rules"))
_sohu_previous_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "sohu-2026-12-02.2.json")
datas.append((_sohu_previous_rules, "app/publishers/platform_rules"))

_baijiahao_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao.json")
datas.append((_baijiahao_rules, "app/publishers/platform_rules"))
_baijiahao_stable_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.1.json")
datas.append((_baijiahao_stable_rules, "app/publishers/platform_rules"))
_baijiahao_waited_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.2.json")
datas.append((_baijiahao_waited_rules, "app/publishers/platform_rules"))
_baijiahao_long_wait_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.3.json")
datas.append((_baijiahao_long_wait_rules, "app/publishers/platform_rules"))
_baijiahao_all_unready_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.4.json")
datas.append((_baijiahao_all_unready_rules, "app/publishers/platform_rules"))
_baijiahao_focus_reprobe_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.5.json")
datas.append((_baijiahao_focus_reprobe_rules, "app/publishers/platform_rules"))
_baijiahao_window_probe_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.6.json")
datas.append((_baijiahao_window_probe_rules, "app/publishers/platform_rules"))
_baijiahao_lifecycle_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.7.json")
datas.append((_baijiahao_lifecycle_rules, "app/publishers/platform_rules"))
_baijiahao_editor_shape_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.8.json")
datas.append((_baijiahao_editor_shape_rules, "app/publishers/platform_rules"))
_baijiahao_native_paste_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.9.json")
datas.append((_baijiahao_native_paste_rules, "app/publishers/platform_rules"))
_baijiahao_server_save_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-06.10.json")
datas.append((_baijiahao_server_save_rules, "app/publishers/platform_rules"))
_baijiahao_prior_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-05.3.json")
datas.append((_baijiahao_prior_rules, "app/publishers/platform_rules"))
_baijiahao_diagnostic_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-05.2.json")
datas.append((_baijiahao_diagnostic_rules, "app/publishers/platform_rules"))
_baijiahao_intermediate_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-05.1.json")
datas.append((_baijiahao_intermediate_rules, "app/publishers/platform_rules"))
_baijiahao_previous_rules = os.path.join(SPECPATH, "app", "publishers", "platform_rules", "baijiahao-2026-12-02.3.json")
datas.append((_baijiahao_previous_rules, "app/publishers/platform_rules"))

# Portal Markdown preview parity runs pinned marked/DOMPurify in an isolated
# browser page. Include their browser distributions and redistribution notices.
_portal_markdown_assets = os.path.join(SPECPATH, "app", "portal_markdown_assets")
for _asset in (
    "marked.umd.js", "marked.LICENSE", "purify.min.js",
    "dompurify.LICENSE", "README.md",
):
    datas.append((os.path.join(_portal_markdown_assets, _asset), "app/portal_markdown_assets"))

# pymupdf 收 .so + 数据(知识库 PDF 导入用);ingest.py 里 `import fitz` 是惰性 import,
# PyInstaller 静态分析收不到,必须经 collect_all + hiddenimports 显式纳入,否则二进制运行期 No module fitz。
# ⭐onnxruntime 必须显式 collect_all:它是 ddddocr(B站验证码 OCR)的运行时,但 ddddocr 在函数内
#   惰性 `import onnxruntime`,PyInstaller 静态图常追不到;且 onnxruntime 的原生库(capi/
#   onnxruntime_pybind11_state.so + libonnxruntime_providers_*.so)是漏收高发点 —— 漏了运行期
#   `import ddddocr` 即抛(ModuleNotFoundError/动态库缺失),发布器报「未配识别器」B站验证码 100% 过不了。
for pkg in ("patchright", "playwright", "ddddocr", "onnxruntime", "pymupdf"):
    try:
        d, b, h = collect_all(pkg)
    except Exception:
        # 某驱动未装(如只装 patchright 不装 playwright)时跳过,不阻断构建。
        continue
    datas += d
    binaries += b
    hiddenimports += h

# uvicorn/fastapi 的部分动态导入需显式声明;fitz/pymupdf 惰性 import 也显式补(双保险)。
hiddenimports += [
    "app.portal_markdown",
    "uvicorn.logging",
    "uvicorn.loops.auto",
    "uvicorn.protocols.http.auto",
    "uvicorn.protocols.websockets.auto",
    "uvicorn.lifespan.on",
    "fitz",
    "pymupdf",
]

# app/publishers 下各平台 publisher 仅由 registry.autodiscover() 在运行期用 importlib 动态加载,
# 无任何静态 import 引用 → PyInstaller 静态依赖图追不到;不显式收集则冻结二进制【缺】平台模块,
# 运行期 registry.known() 为空、所有自媒体发文抛 UnsupportedError(源码/容器模式能跑会掩盖此缺陷)。
# app.prober.__getattr__ 同样使用 importlib 延迟加载 rule_prober；桌面专用 spec 会明确排除它，
# 但服务端冻结包必须全量收集 prober，否则进程在 app.api.metric 导入期就会崩溃。
hiddenimports += collect_submodules("app.publishers")
hiddenimports += collect_submodules("app.prober")

# onnxruntime(ddddocr / B站验证码 OCR)在运行期 dlopen libgomp.so.1(OpenMP 线程池)—— 属【非 DT_NEEDED 的
# 动态加载】,PyInstaller 静态依赖分析收不到。服务器若无 libgomp 会在跑 OCR 时报
# "libgomp.so.1: cannot open shared object file"(纯净生产机常无 libgomp)。
# 把【构建容器】(deploy.ps1 docker 已 apt 装 libgomp1)里的 libgomp 显式打进 _internal:onnxruntime 的 .so 经
# PyInstaller 设的 RUNPATH=$ORIGIN 即可在 _internal 找到它,使发布包完全自包含(B站 OCR 不再依赖宿主装 libgomp)。
import glob as _glob

_seen_gomp = set()
for _pat in (
    "/usr/lib/x86_64-linux-gnu/libgomp.so*",
    "/usr/lib64/libgomp.so*",
    "/usr/lib/libgomp.so*",
    "/lib/x86_64-linux-gnu/libgomp.so*",
):
    for _gomp in _glob.glob(_pat):
        _name = _gomp.rsplit("/", 1)[-1]
        if _name in _seen_gomp:
            continue
        _seen_gomp.add(_name)
        binaries.append((_gomp, "."))  # dest "." = _internal 根,与其它 .so 同级

block_cipher = None

a = Analysis(
    ["run.py"],
    pathex=[],
    binaries=binaries,
    datas=datas,
    hiddenimports=hiddenimports,
    hookspath=[],
    runtime_hooks=[],
    excludes=[],
    cipher=block_cipher,
    noarchive=False,
)

pyz = PYZ(a.pure, a.zipped_data, cipher=block_cipher)

exe = EXE(
    pyz,
    a.scripts,
    [],
    exclude_binaries=True,
    name="geo-pybrowser",
    debug=False,
    bootloader_ignore_signals=False,
    strip=False,
    upx=False,
    console=True,
)

coll = COLLECT(
    exe,
    a.binaries,
    a.zipfiles,
    a.datas,
    strip=False,
    upx=False,
    name="geo-pybrowser",
)
