"""单平台 publisher 本地调试 CLI —— 直接驱动一个平台的发布器跑一遍,并**全量留档**所有可用于
debug 的控制台输出与浏览器信息/数据。

用途(对应"在本地环境直接调用 debug、把一切能 debug 的都留下来、修复各平台规则"):
  - 挑一个平台 + 一份真实 cookie(JSON 文件)+ 一篇测试文章,直接调 publisher.publish。
  - 复用常驻池/指纹/cookie 注入/storage init(与线上 /v1/publish 同一套设置,行为一致)。
  - 默认 dry_run(走到最终发布前停,绝不真发);--real 才真实发布。
  - 纯执行器:不连 DB、不计费、不去重、不查每日上限(那些不变量在 Go,调试不需要)。

每次跑都把下列产物写进 out/<平台>-<时间戳>/(--keep-storage 才含敏感的 cookie/storage):
  run.log                控制台全量镜像(devtest 的人读输出 + 结构化 JSON 日志,交错)
  logs.jsonl             结构化日志(池/publisher/devtest 的 logging,含异常栈)
  browser-console.jsonl  浏览器 console.*(type/text/位置)
  page-errors.txt        页面未捕获 JS 异常
  network.jsonl          所有请求/响应/失败(method/url/status/resource_type)
  dialogs.txt            alert/confirm/prompt 弹窗(自动 dismiss 并记录)
  NN-<步骤>.jpg          publisher 每报告一步就截一图(publisher 须调 on_step)
  zz-final.jpg           终态截图
  page.html / page.mhtml 终态 DOM / 自包含 MHTML 快照(含资源,浏览器可直接打开)
  visible-buttons.txt    终态可见按钮文案(对齐头条错误里的「可见按钮[...]」)
  storage-final.json     终态 cookie + localStorage + sessionStorage(仅 --keep-storage,含登录态密钥)
  trace.zip              Playwright 追踪(动作/DOM 快照/截图/网络/源码;`playwright show-trace trace.zip` 查看)
  meta.json              本次跑的元信息 + 各类计数 + 结果/错误

运行(容器内;cookie 来源见 --print-sample,或用 geoctl export-cookies 解密本地账号):
  geoctl export-cookies --config configs/config-py.yaml --account 5 > ck.json
  docker cp ck.json geo-pybrowser-py:/tmp/ck.json
  docker exec geo-pybrowser-py python -m app.devtest --platform toutiao --cookies /tmp/ck.json
  docker cp geo-pybrowser-py:/app/devtest-out ./devtest-out      # 取回全部产物
"""

from __future__ import annotations

import argparse
import asyncio
import inspect
import json
import logging
import re
import sys
import time
from pathlib import Path
from typing import TYPE_CHECKING, Any, TextIO

from .api.publish import _cookies_to_playwright, _storage_init_script, rehydrate_article_images
from .config import get_config
from .errors import PyBrowserError
from .logging import _JsonFormatter, setup_logging
from .pool import BrowserPool, PoolUnavailableError
from .publishers import registry
from .schemas import Account, Article, CookieBundle, PublishOpts

if TYPE_CHECKING:
    from playwright.async_api import Page

_log = logging.getLogger("devtest")

_DEFAULT_ARTICLE = {
    "id": 999,
    "title": "本地调试测试标题(devtest)",
    "content": (
        "## 调试正文\n\n"
        + (
            "这是一段用于本地 publisher 调试的测试正文,内容足够长以越过各平台最小长度校验,"
            "从而让 publisher 进入真正的编辑器填充与发布流程,便于观察选择器/步骤是否正确。\n\n"
        )
        * 4
    ),
    "summary": "本地调试用摘要",
    "cover_url": "",
    "keywords": ["调试", "测试"],
}

_SAMPLE_COOKIES = {
    "domain": "example.com",
    "cookies": [
        {"name": "SESSIONID", "value": "粘贴真实值", "domain": ".example.com", "path": "/", "secure": True, "httpOnly": True}
    ],
    "localStorage": {},
    "sessionStorage": {},
}


def _safe(s: str, n: int = 48) -> str:
    return re.sub(r"[^0-9A-Za-z_一-鿿-]+", "_", (s or "").strip())[:n] or "step"


class _Tee:
    """把写入复制到原流 + 一个文件,实现 run.log 全量镜像控制台输出。"""

    def __init__(self, stream: TextIO, fh: TextIO) -> None:
        self._stream = stream
        self._fh = fh

    def write(self, s: str) -> int:
        try:
            n = self._stream.write(s)
        except UnicodeEncodeError:
            # Windows GBK 控制台编不了 emoji/特殊字符(✅/❌ 等)会抛 → 退化为可编码近似,绝不让一次 print
            # 崩掉整个 devtest run(本机 live 调试常踩;run.log 是 UTF-8,仍记真实字符)。
            enc = getattr(self._stream, "encoding", None) or "utf-8"
            try:
                n = self._stream.write(s.encode(enc, errors="replace").decode(enc, errors="replace"))
            except Exception:  # noqa: BLE001
                n = len(s)
        try:
            self._fh.write(s)
        except Exception:  # noqa: BLE001
            pass
        return n

    def flush(self) -> None:
        self._stream.flush()
        try:
            self._fh.flush()
        except Exception:  # noqa: BLE001
            pass


class DebugCapture:
    """挂 page 事件,把浏览器侧一切可 debug 的信息按行写文件(console/网络/报错/弹窗)。"""

    def __init__(self, out: Path) -> None:
        self.out = out
        self._console = (out / "browser-console.jsonl").open("w", encoding="utf-8")
        self._network = (out / "network.jsonl").open("w", encoding="utf-8")
        self._errors = (out / "page-errors.txt").open("w", encoding="utf-8")
        self._dialogs = (out / "dialogs.txt").open("w", encoding="utf-8")
        self.counts = {"console": 0, "network": 0, "page_errors": 0, "dialogs": 0}

    def _line(self, fh: TextIO, obj: Any) -> None:
        try:
            fh.write(json.dumps(obj, ensure_ascii=False) + "\n")
            fh.flush()
        except Exception:  # noqa: BLE001
            pass

    def attach(self, page: "Page") -> None:
        page.on("console", self._on_console)
        page.on("pageerror", self._on_pageerror)
        page.on("request", self._on_request)
        page.on("response", self._on_response)
        page.on("requestfailed", self._on_requestfailed)
        page.on("dialog", self._on_dialog)

    def _on_console(self, msg: Any) -> None:
        self.counts["console"] += 1
        loc = ""
        try:
            lo = msg.location or {}
            loc = f"{lo.get('url', '')}:{lo.get('lineNumber', '')}"
        except Exception:  # noqa: BLE001
            pass
        self._line(self._console, {"type": getattr(msg, "type", ""), "text": getattr(msg, "text", ""), "loc": loc})

    def _on_pageerror(self, exc: Any) -> None:
        self.counts["page_errors"] += 1
        try:
            self._errors.write(str(exc) + "\n\n")
            self._errors.flush()
        except Exception:  # noqa: BLE001
            pass

    def _on_request(self, req: Any) -> None:
        self.counts["network"] += 1
        self._line(self._network, {"ev": "req", "method": req.method, "url": req.url, "type": req.resource_type})

    def _on_response(self, resp: Any) -> None:
        try:
            self._line(self._network, {"ev": "resp", "status": resp.status, "url": resp.url})
        except Exception:  # noqa: BLE001
            pass

    def _on_requestfailed(self, req: Any) -> None:
        try:
            self._line(self._network, {"ev": "fail", "url": req.url, "err": str(req.failure)})
        except Exception:  # noqa: BLE001
            pass

    def _on_dialog(self, dialog: Any) -> None:
        self.counts["dialogs"] += 1
        try:
            self._dialogs.write(f"[{dialog.type}] {dialog.message}\n")
            self._dialogs.flush()
        except Exception:  # noqa: BLE001
            pass
        # 必须处理弹窗,否则 publisher 可能阻塞;记录后 dismiss。
        asyncio.create_task(self._dismiss(dialog))

    async def _dismiss(self, dialog: Any) -> None:
        try:
            await dialog.dismiss()
        except Exception:  # noqa: BLE001
            pass

    def close(self) -> None:
        for fh in (self._console, self._network, self._errors, self._dialogs):
            try:
                fh.close()
            except Exception:  # noqa: BLE001
                pass


async def _shot(page: "Page", path: Path, tag: str) -> bool:
    try:
        await asyncio.wait_for(page.screenshot(path=str(path), type="jpeg", quality=60), timeout=8)
        return True
    except Exception as exc:  # noqa: BLE001
        _log.warning("screenshot failed", extra={"fields": {"tag": tag, "err": str(exc)}})
        return False


async def _visible_buttons(page: "Page") -> list[str]:
    js = (
        "() => Array.from(document.querySelectorAll("
        "'button,[role=button],a,input[type=submit],input[type=button],[class*=btn]'))"
        ".filter(el => { const r = el.getBoundingClientRect();"
        " return r.width > 0 && r.height > 0 && el.offsetParent !== null; })"
        ".map(el => (el.innerText || el.value || '').replace(/\\s+/g,' ').trim())"
        ".filter(Boolean).slice(0, 80)"
    )
    try:
        return await asyncio.wait_for(page.evaluate(js), timeout=5)
    except Exception:  # noqa: BLE001
        return []


async def _dump_mhtml(page: "Page", out: Path) -> None:
    """CDP Page.captureSnapshot 抓自包含 MHTML(含资源,浏览器可直接打开还原页面)。"""
    try:
        cdp = await page.context.new_cdp_session(page)
        res = await asyncio.wait_for(cdp.send("Page.captureSnapshot", {"format": "mhtml"}), timeout=10)
        (out / "page.mhtml").write_text(res.get("data", ""), encoding="utf-8")
        await cdp.detach()
    except Exception as exc:  # noqa: BLE001
        _log.warning("mhtml snapshot failed", extra={"fields": {"err": str(exc)}})


async def _dump_storage(page: "Page", out: Path) -> None:
    """终态 cookie + localStorage + sessionStorage(含登录态密钥,仅 --keep-storage 调用)。"""
    data: dict = {}
    try:
        data["cookies"] = await asyncio.wait_for(page.context.cookies(), timeout=5)
    except Exception:  # noqa: BLE001
        data["cookies"] = []
    for key, js in (("localStorage", "() => ({...localStorage})"), ("sessionStorage", "() => ({...sessionStorage})")):
        try:
            data[key] = await asyncio.wait_for(page.evaluate(js), timeout=5)
        except Exception:  # noqa: BLE001
            data[key] = {}
    (out / "storage-final.json").write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")


async def _dump_final(page: "Page", out: Path, label: str) -> dict:
    """跑完/失败的终态全量存档:截图 + HTML + MHTML + 可见按钮。返回 {url, buttons}。"""
    await _shot(page, out / "zz-final.jpg", "final")
    try:
        (out / "page.html").write_text(await asyncio.wait_for(page.content(), timeout=5), encoding="utf-8")
    except Exception as exc:  # noqa: BLE001
        _log.warning("dump html failed", extra={"fields": {"err": str(exc)}})
    await _dump_mhtml(page, out)
    btns = await _visible_buttons(page)
    (out / "visible-buttons.txt").write_text("\n".join(btns), encoding="utf-8")
    try:
        url = page.url
    except Exception:  # noqa: BLE001
        url = "?"
    print(f"  · 终态[{label}] url={url}")
    if btns:
        print(f"  · 可见按钮: [{' | '.join(btns[:24])}]")
    return {"url": url, "buttons": btns}


def _load_json(path: str) -> dict:
    return json.loads(Path(path).read_text(encoding="utf-8"))


async def run(args: argparse.Namespace) -> int:
    registry.autodiscover()
    try:
        pub = registry.get(args.platform)
    except PyBrowserError:
        print(f"未知平台 code: {args.platform!r};已注册: {', '.join(registry.known())}", file=sys.stderr)
        return 2

    bundle = CookieBundle(**_load_json(args.cookies)) if args.cookies else CookieBundle()
    if not bundle.cookies and not args.allow_no_cookies:
        print("cookie 为空(多数平台未登录会直接 login_required)。确认 --cookies 文件,或加 --allow-no-cookies。", file=sys.stderr)
        return 2
    account_extra = _load_json(args.account_extra) if args.account_extra else {}
    account = Account(
        id=args.account_id,
        platform_code=args.platform,
        account_name="devtest",
        login_name="devtest",
        cookies=bundle,
        extra_config=account_extra,
    )
    article = Article(**(_load_json(args.article) if args.article else _DEFAULT_ARTICLE))
    # 与线上 /v1/publish 一致:把内联(base64)的封面/插图字节落成容器本地临时文件,回填本地路径。
    # 这样 devtest 调图片平台(百家号/抖音/小红书)时,article JSON 里给 cover_image_b64/inline_images_b64
    # 即可真实验证 SetFiles(而非依赖宿主机路径)。无内联字节时为 no-op。
    cleanup_imgs = rehydrate_article_images(article)

    stamp = time.strftime("%Y%m%d-%H%M%S")
    out = Path(args.out) / f"{args.platform}-{stamp}"
    out.mkdir(parents=True, exist_ok=True)
    opts = PublishOpts(
        dry_run=not args.real,
        snapshot_dir=str(out),
        declare_ai_generated=args.declare_ai,
        category=args.category,
    )

    # ── 控制台全量镜像 + 结构化日志落文件 ──────────────────────────────────────
    orig_out, orig_err = sys.stdout, sys.stderr
    run_log = (out / "run.log").open("w", encoding="utf-8")
    sys.stdout = _Tee(orig_out, run_log)  # type: ignore[assignment]
    sys.stderr = _Tee(orig_err, run_log)  # type: ignore[assignment]
    setup_logging("debug")  # StreamHandler 现指向 Tee 后的 stdout → JSON 日志也进 run.log
    jsonl_handler = logging.FileHandler(out / "logs.jsonl", encoding="utf-8")
    jsonl_handler.setFormatter(_JsonFormatter())
    logging.getLogger().addHandler(jsonl_handler)

    meta: dict = {
        "platform": args.platform, "dry_run": opts.dry_run, "account_id": account.id,
        "cookies_in": len(bundle.cookies), "real": args.real, "started_at": stamp,
    }
    print(f"=== devtest 平台={args.platform} dry_run={opts.dry_run} 账号id={account.id} cookies={len(bundle.cookies)} ===")
    print(f"调试产物目录: {out}")

    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()

    page = None
    lease = None
    cap: DebugCapture | None = None
    tracing_on = False
    step_n = 0
    rc = 0
    final: dict = {}

    async def on_step(step: str, detail: str = "") -> None:
        # 对齐 base.OnStep = Callable[[step, detail], ...]:scaffold._step 调 on_step(msg, "")
        # 传两个实参;此处须收第二个 detail(默认空),否则 TypeError 被 _step 吞掉 → 逐步截图
        # 全部静默失效(scaffold 系平台校准时严重影响调试)。
        nonlocal step_n
        step_n += 1
        line = f"  [{step_n:02d}] {step}" + (f" — {detail}" if detail else "")
        print(line)
        if page is not None:
            await _shot(page, out / f"{step_n:02d}-{_safe(step)}.jpg", step)

    try:
        try:
            lease = await pool.acquire(
                account.id,
                args.proxy,
                no_init_scripts=(args.platform or "").strip().lower() == "lieju",
            )
        except PoolUnavailableError as exc:
            print(f"池不可用: {exc}", file=sys.stderr)
            meta["outcome"] = "pool_unavailable"
            return 1

        # Playwright 追踪(动作/DOM 快照/截图/网络/源码),开在建 page 之前。
        if not args.no_trace:
            try:
                await lease.context.raw.tracing.start(screenshots=True, snapshots=True, sources=True)
                tracing_on = True
            except Exception as exc:  # noqa: BLE001
                _log.warning("tracing 不可用,跳过", extra={"fields": {"err": str(exc)}})

        await lease.context.apply_cookies(_cookies_to_playwright(account))
        page = await lease.context.new_page()
        cap = DebugCapture(out)
        cap.attach(page)
        init_js = _storage_init_script(account)
        if init_js and (args.platform or "").strip().lower() != "lieju":
            await page.add_init_script(init_js)

        kwargs = {}
        if "on_step" in inspect.signature(pub.publish).parameters:
            kwargs["on_step"] = on_step

        t0 = time.monotonic()
        try:
            result = await pub.publish(page, account, article, opts, **kwargs)
            meta.update(outcome="success", url=result.url, preview_url=result.preview_url, platform_post_id=result.platform_post_id)
            print(f"\n✅ 成功: url={result.url!r} preview={result.preview_url!r} post_id={result.platform_post_id!r}")
        except PyBrowserError as exc:
            rc = 1
            meta.update(outcome="business_error", error_code=exc.code.value, error_detail=exc.message or str(exc))
            print(f"\n❌ 业务失败 [{exc.code.value}]: {exc.message or exc}")
        except Exception as exc:  # noqa: BLE001
            rc = 1
            meta.update(outcome="exception", error_detail=f"{type(exc).__name__}: {exc}")
            _log.exception("devtest 未知异常")
            print(f"\n❌ 未知异常: {type(exc).__name__}: {exc}")
        finally:
            meta["elapsed_s"] = round(time.monotonic() - t0, 1)
            if page is not None:
                final = await _dump_final(page, out, "ok" if rc == 0 else "fail")
                if args.keep_storage:
                    await _dump_storage(page, out)
    finally:
        if tracing_on and lease is not None:
            try:
                await lease.context.raw.tracing.stop(path=str(out / "trace.zip"))
            except Exception as exc:  # noqa: BLE001
                _log.warning("tracing stop failed", extra={"fields": {"err": str(exc)}})
        if cap is not None:
            meta["counts"] = {**cap.counts, "steps": step_n}
            cap.close()
        if page is not None:
            try:
                await page.close()
            except Exception:  # noqa: BLE001
                pass
        if lease is not None:
            await pool.release(lease)
        await pool.stop()
        cleanup_imgs()  # 删 rehydrate 落的临时图片目录

        meta["final_url"] = final.get("url", "")
        meta["ended_at"] = time.strftime("%Y%m%d-%H%M%S")
        (out / "meta.json").write_text(json.dumps(meta, ensure_ascii=False, indent=2), encoding="utf-8")
        print(f"\n步骤数={step_n}  计数={meta.get('counts', {})}  产物={out}")
        print(f"取回: docker cp <容器>:{out} ./   trace: playwright show-trace {out}/trace.zip")

        # 还原流 + 关日志文件句柄(进程随后退出)。
        logging.getLogger().removeHandler(jsonl_handler)
        jsonl_handler.close()
        sys.stdout, sys.stderr = orig_out, orig_err
        run_log.close()
    return rc


def main() -> None:
    setup_logging("info")
    p = argparse.ArgumentParser(prog="python -m app.devtest", description="单平台 publisher 本地调试(全量留档)")
    p.add_argument("--platform", help="平台 code,如 toutiao/baijiahao/zhihu/csdn/cnblogs/jianshu/sohu/netease/bilibili")
    p.add_argument("--cookies", help="cookie 包 JSON 文件(格式见 --print-sample)")
    p.add_argument("--article", help="文章 JSON 文件(缺省用内置测试文章)")
    p.add_argument("--account-extra", help="账号发布参数 JSON 文件(如 topic_id/频道/分类；不放密码等敏感字段)")
    p.add_argument("--account-id", type=int, default=999000, help="池按账号隔离 context 用的 id(默认 999000)")
    p.add_argument("--proxy", default="", help="代理 URL(默认直连)")
    p.add_argument("--real", action="store_true", help="真实发布(默认 dry_run,走到最终发布前停)")
    p.add_argument("--declare-ai", action="store_true", help="勾选「内容由 AI 生成」声明(平台支持时)")
    p.add_argument("--category", default="", help="发布分类/模式提示(如抖音 imagetext 切图文路径)")
    p.add_argument("--allow-no-cookies", action="store_true", help="允许空 cookie(仅调导航/未登录态)")
    p.add_argument("--keep-storage", action="store_true", help="额外导出终态 cookie/localStorage/sessionStorage(含登录态密钥)")
    p.add_argument("--no-trace", action="store_true", help="不录 Playwright trace.zip(省时/省盘)")
    p.add_argument("--out", default="devtest-out", help="调试产物根目录(默认 ./devtest-out)")
    p.add_argument("--print-sample", action="store_true", help="打印 cookie/文章 JSON 样例后退出")
    args = p.parse_args()

    if args.print_sample:
        print("# --cookies 文件格式(schemas.CookieBundle):")
        print(json.dumps(_SAMPLE_COOKIES, ensure_ascii=False, indent=2))
        print("\n# --article 文件格式(可选,缺省用内置):")
        print(json.dumps(_DEFAULT_ARTICLE, ensure_ascii=False, indent=2))
        return
    if not args.platform:
        p.error("缺少 --platform")

    raise SystemExit(asyncio.run(run(args)))


if __name__ == "__main__":
    main()
