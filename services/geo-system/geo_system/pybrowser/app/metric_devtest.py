"""单平台测评(AI 测评 ask)本地调试 CLI —— 直接驱动 RuleProber.ask 跑一次问答,并**全量留档**
所有可用于 debug 的控制台输出、浏览器信息,以及三件核心产物:**问答内容 / 截图 / 分享链接**。

用途(对应"在本地用 python debug 模式把 8 个测评平台的 问答抽取-截图-分享链接 三件功能调通"):
  - 挑一个平台 + 一条规则 DSL(rule.json,geoctl export-metric-rule 导出)+ 一份真实 cookie(ck.json,
    geoctl export-cookies 导出)+ 一个问题,直接调 RuleProber(rule).ask(page, req)。
  - 复用常驻池/指纹/cookie 注入(与线上 /v1/metric/ask 同一套设置,行为一致)。
  - 纯执行器:不连 DB、不计费、不去重(那些不变量在 Go,调试不需要)。

与发文调试 devtest.py 的关系:同一套留档基建(DebugCapture / trace / final dump 全部复用),
区别仅在"驱动的是测评 ask 而非 publisher.publish",且额外把 ask 的三件产物单独落档便于核对。

每次跑都把下列产物写进 out/<平台>-<时间戳>/:
  response.txt           ⭐ 抽取到的问答正文(ExtractCleanText 后)——核对"问答内容保存"
  <query_id>.png         ⭐ 答复页截图(ask 按 ScreenshotConfig 截)——核对"截图保存"
  <query_id>-<stage>.png ask 五节点中间快照(navigated/input_ready/sent/streaming/done/share/error)
  ask-result.json        AskResult 全字段(share_url/mentioned/rank/citations/duration/error_code)
  run.log / logs.jsonl   控制台全量镜像 / 结构化日志(含异常栈)
  browser-console.jsonl  浏览器 console.*       page-errors.txt  页面未捕获 JS 异常
  network.jsonl          所有请求/响应/失败      dialogs.txt      alert/confirm/prompt(自动 dismiss)
  page.html / page.mhtml 终态 DOM / 自包含快照    visible-buttons.txt  终态可见按钮文案
  trace.zip              Playwright 追踪(playwright show-trace trace.zip 看)
  storage-final.json     终态 cookie+storage(仅 --keep-storage,含登录态密钥)
  meta.json              元信息 + 计数 + 三件产物摘要 + 结果/错误

运行(容器内;rule 与 cookie 来源见下,或用 --print-sample 看格式):
  geoctl export-metric-rule --config configs/config-py.yaml --platform doubao > rule.json
  geoctl export-cookies     --config configs/config-py.yaml --account 1       > ck.json
  docker cp rule.json geo-pybrowser-py:/tmp/rule.json
  docker cp ck.json   geo-pybrowser-py:/tmp/ck.json
  docker exec geo-pybrowser-py python -m app.metric_devtest --rule /tmp/rule.json --cookies /tmp/ck.json --question "请介绍一下你自己"
  docker cp geo-pybrowser-py:/app/metric-devtest-out ./metric-devtest-out   # 取回全部产物
"""

from __future__ import annotations

import argparse
import asyncio
import base64
import io
import json
import logging
import sys
import time
import zipfile
from pathlib import Path

from .api.metric import _cookies_to_cdp
from .config import get_config
from .devtest import DebugCapture, _Tee, _dump_final, _dump_storage, _load_json
from .errors import PyBrowserError
from .logging import _JsonFormatter, setup_logging
from .pool import BrowserPool, PoolUnavailableError
from .prober import RuleProber, parse_rule
from .prober.failure_debug import FailureRecorder
from .schemas import Account, AskRequest, CookieBundle

_log = logging.getLogger("metric_devtest")

_DEFAULT_QUESTION = "请简要介绍一下你自己,并列出三个你最擅长的领域。"

_SAMPLE_RULE = {
    "platform_code": "example",
    "platform_name": "示例平台",
    "home_url": "https://example.com/chat",
    "input_selectors": ["textarea", "div[contenteditable=\"true\"]"],
    "send_selectors": ["button[type=\"submit\"]"],
    "response_selectors": ["[class*=\"markdown\"]", "article"],
    "done_detection": {"mode": "content_stable", "stable_for_ms": 4500, "min_length": 20},
    "screenshot_config": {"mode": "fullpage"},
    "share_config": {"enabled": False},
    "ask_timeout_sec": 240,
}

_SAMPLE_COOKIES = {
    "domain": "example.com",
    "cookies": [
        {"name": "SESSIONID", "value": "粘贴真实值", "domain": ".example.com", "path": "/", "secure": True, "httpOnly": True}
    ],
    "localStorage": {},
    "sessionStorage": {},
}


# --capture-api:注入 fetch + XHR 钩子,把 URL 含指定子串的响应体 tee 到 window.__geo_api_capture。
# 用于调试「答案不进 DOM、只走网络流」的平台(如 nano_ai 的 /api/nami_ai/chat 流式答案)——
# 抓到真实响应体后即可设计网络层抽取。clone().text() 不影响页面自身消费;SSE 在流结束时落档。
_API_CAPTURE_JS = r"""(function(){
  if (window.__geo_api_hooked) return; window.__geo_api_hooked = true;
  window.__geo_api_capture = [];
  var SUBSTR = __SUBSTR__;
  function push(url, status, body){ try { window.__geo_api_capture.push({url:url, status:status, body:(body||'').slice(0,300000)}); } catch(e){} }
  try {
    var of = window.fetch;
    window.fetch = function(input){
      var url = (typeof input === 'string') ? input : (input && input.url) || '';
      var p = of.apply(this, arguments);
      if (url.indexOf(SUBSTR) >= 0) { p = p.then(function(resp){ try { resp.clone().text().then(function(b){ push(url, resp.status, b); }).catch(function(){}); } catch(e){} return resp; }); }
      return p;
    };
  } catch(e){}
  try {
    var oo = XMLHttpRequest.prototype.open, os = XMLHttpRequest.prototype.send;
    XMLHttpRequest.prototype.open = function(m, url){ this.__geo_url = url; return oo.apply(this, arguments); };
    XMLHttpRequest.prototype.send = function(){
      var xhr = this;
      if ((xhr.__geo_url||'').indexOf(SUBSTR) >= 0) { xhr.addEventListener('loadend', function(){ push(xhr.__geo_url, xhr.status, xhr.responseText); }); }
      return os.apply(this, arguments);
    };
  } catch(e){}
})()"""


def _preview(text: str, n: int = 280) -> str:
    """正文预览:压平换行、截断,便于一行打印(原文仍整篇落 response.txt)。"""
    flat = " ".join((text or "").split())
    return flat[:n] + ("…" if len(flat) > n else "")


async def _dump_api_capture(page, out: Path, api_bodies: list) -> int:
    """合并两路网络抓取(浏览器级 page.on(response) 主 + 页面级 fetch/XHR 钩子补)落 api-captures.jsonl。"""
    items = list(api_bodies)
    try:
        win = await asyncio.wait_for(page.evaluate("() => window.__geo_api_capture || []"), timeout=5)
        if isinstance(win, list):
            items += win
    except Exception:  # noqa: BLE001
        pass
    with (out / "api-captures.jsonl").open("w", encoding="utf-8") as f:
        for it in items:
            try:
                f.write(json.dumps(it, ensure_ascii=False) + "\n")
            except Exception:  # noqa: BLE001
                pass
    return len(items)


def _dump_failure_bundle(bundle_b64: str, out: Path) -> int:
    """把生产同款失败包解到本次 devtest 目录,让本地与线上使用同一套视觉诊断产物。"""
    if not bundle_b64:
        return 0
    try:
        raw = base64.b64decode(bundle_b64, validate=True)
        bundle_path = out / "failure-debug.zip"
        bundle_path.write_bytes(raw)
        target = out / "failure-debug"
        target.mkdir(exist_ok=True)
        with zipfile.ZipFile(io.BytesIO(raw)) as zf:
            zf.extractall(target)
            count = len(zf.infolist())
        print(f"  · 失败调试包: {count} 项 → failure-debug.zip + failure-debug/")
        return count
    except Exception as exc:  # noqa: BLE001 调试导出失败不应覆盖原业务错误
        _log.warning("解包失败调试包失败", extra={"fields": {"err": str(exc)}})
        return 0


async def _dump_captcha_frames(page, out: Path) -> int:
    """撞验证码时把**所有 frame 的 url + 跨域验证码 iframe 的内部 DOM + 截图**落到 out/,供离线校准
    点选/拖拽几何(page.content() 只有顶层文档,验证码本体在 rmc.bytedance.com 等跨域 iframe 里)。返回验证码 frame 数。"""
    hints = ("verifycenter/captcha", "rmc.bytedance.com", "/captcha/v2", "captcha")
    urls: list[str] = []
    ci = 0
    try:
        for fr in list(getattr(page, "frames", []) or []):
            try:
                furl = fr.url or ""
            except Exception:  # noqa: BLE001
                furl = ""
            urls.append(furl)
            if not furl or not any(h in furl.lower() for h in hints):
                continue
            try:
                html = await fr.content()
                if html:
                    (out / f"captcha_frame_{ci}.html").write_text(html, encoding="utf-8", errors="ignore")
            except Exception:  # noqa: BLE001
                pass
            try:
                fel = await fr.frame_element()
                (out / f"captcha_frame_{ci}.png").write_bytes(await fel.screenshot(type="png"))
            except Exception:  # noqa: BLE001
                pass
            ci += 1
    except Exception:  # noqa: BLE001
        pass
    if urls:
        (out / "frames.txt").write_text("\n".join(urls), encoding="utf-8", errors="ignore")
    if ci:
        print(f"  · 验证码 iframe DOM: {ci} 个 → captcha_frame_*.html/.png(发我这个即可校准拖拽几何)")
    return ci


async def run(args: argparse.Namespace) -> int:
    rule = parse_rule(_load_json(args.rule))
    if not rule.platform_code:
        print("规则缺少 platform_code(用 geoctl export-metric-rule 导出真实规则)。", file=sys.stderr)
        return 2
    if not rule.home_url:
        print(f"规则 {rule.platform_code!r} 缺少 home_url,无法导航。", file=sys.stderr)
        return 2

    bundle = CookieBundle(**_load_json(args.cookies)) if args.cookies else CookieBundle()
    if not bundle.cookies and not args.allow_no_cookies:
        print("cookie 为空(测评平台未登录会直接 login_required)。确认 --cookies,或加 --allow-no-cookies。", file=sys.stderr)
        return 2

    account = Account(
        id=args.account_id,
        platform_code=rule.platform_code,
        account_name="metric-devtest",
        login_name="metric-devtest",
        cookies=bundle,
    )
    brands = [b.strip() for b in (args.brands or "").split(",") if b.strip()]

    stamp = time.strftime("%Y%m%d-%H%M%S")
    out = Path(args.out) / f"{rule.platform_code}-{stamp}"
    out.mkdir(parents=True, exist_ok=True)

    req = AskRequest(
        platform_code=rule.platform_code,
        question=args.question,
        account=account,
        brand_names=brands,
        timeout_ms=(args.timeout * 1000 if args.timeout > 0 else 0),
        debug=True,                 # 开 ask 内部五节点中间快照(_snap)
        screenshot_dir=str(out),    # 主截图 + 五节点快照都落这里
        query_id=1,                 # 截图文件名前缀(<query_id>.png / <query_id>-<stage>.png)
        eval_kind=args.eval_kind,
        captcha_vision_url=args.captcha_vision_url,  # 非空则本地也试自动过码(需指向一台跑着的 geo-server)
        rule=_load_json(args.rule),
    )

    # ── 控制台全量镜像 + 结构化日志落文件(与 devtest 一致)──────────────────────
    orig_out, orig_err = sys.stdout, sys.stderr
    run_log = (out / "run.log").open("w", encoding="utf-8")
    sys.stdout = _Tee(orig_out, run_log)  # type: ignore[assignment]
    sys.stderr = _Tee(orig_err, run_log)  # type: ignore[assignment]
    setup_logging("debug")
    jsonl_handler = logging.FileHandler(out / "logs.jsonl", encoding="utf-8")
    jsonl_handler.setFormatter(_JsonFormatter())
    logging.getLogger().addHandler(jsonl_handler)

    meta: dict = {
        "platform": rule.platform_code,
        "platform_name": rule.platform_name,
        "account_id": account.id,
        "cookies_in": len(bundle.cookies),
        "local_storage_in": len(bundle.localStorage),
        "session_storage_in": len(bundle.sessionStorage),
        "question": args.question,
        "brands": brands,
        "eval_kind": args.eval_kind,
        "home_url": rule.home_url,
        "started_at": stamp,
    }
    print(f"=== metric-devtest 平台={rule.platform_code}({rule.platform_name}) 账号id={account.id} "
          f"cookies={len(bundle.cookies)} ls={len(bundle.localStorage)} ss={len(bundle.sessionStorage)} ===")
    print(f"问题: {args.question!r}")
    print(f"调试产物目录: {out}")

    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()

    page = None
    lease = None
    cap: DebugCapture | None = None
    recorder: FailureRecorder | None = None
    tracing_on = False
    rc = 0
    final: dict = {}
    result = None
    failure_bundle_b64 = ""
    api_bodies: list = []  # --capture-api:浏览器级 page.on(response) 抓到的响应体(跨导航/worker 可靠)

    try:
        try:
            lease = await pool.acquire(account.id, args.proxy)
        except PoolUnavailableError as exc:
            print(f"池不可用: {exc}", file=sys.stderr)
            meta["outcome"] = "pool_unavailable"
            return 1

        # Playwright 追踪开在建 page 之前。
        if not args.no_trace:
            try:
                await lease.context.raw.tracing.start(screenshots=True, snapshots=True, sources=True)
                tracing_on = True
            except Exception as exc:  # noqa: BLE001
                _log.warning("tracing 不可用,跳过", extra={"fields": {"err": str(exc)}})

        # cookie 注入(还原登录态)——必须在 new_page/导航之前,与 /v1/metric/ask 同口径:
        # 无 domain 的 cookie 用 home_url 兜底 url(对齐 api.metric.metric_ask)。
        cookies = _cookies_to_cdp(account)
        for ck in cookies:
            if "domain" not in ck:
                ck["url"] = rule.home_url
        try:
            await lease.context.apply_cookies(cookies)
        except Exception as exc:  # noqa: BLE001
            _log.warning("apply_cookies 失败", extra={"fields": {"err": str(exc)}})

        page = await lease.context.new_page()
        cap = DebugCapture(out)
        cap.attach(page)
        recorder = FailureRecorder(page)
        if args.capture_api:
            # ① 页面级 fetch/XHR 钩子(被导航销毁则丢);② 浏览器级 page.on(response) 抓响应体
            # (跨导航/worker 可靠,主路)——双保险。匹配 URL 含 --capture-api 子串的响应,eager 读 body。
            await page.add_init_script(_API_CAPTURE_JS.replace("__SUBSTR__", json.dumps(args.capture_api)))
            substr = args.capture_api

            def _on_api_resp(resp) -> None:
                if substr not in resp.url:
                    return

                async def _grab() -> None:
                    try:
                        body = await asyncio.wait_for(resp.text(), timeout=60)
                        api_bodies.append({"url": resp.url, "status": resp.status, "body": (body or "")[:300000]})
                    except Exception:  # noqa: BLE001 流被中止/目标关闭等,跳过该条
                        pass

                asyncio.create_task(_grab())

            page.on("response", _on_api_resp)

        t0 = time.monotonic()
        try:
            prober = RuleProber(rule)
            result = await prober.ask(page, req, recorder=recorder)
            if result.error_code is not None:
                rc = 1
                meta.update(outcome="ask_error", error_code=result.error_code.value, error_detail=result.error_detail)
                print(f"\n❌ ask 业务失败 [{result.error_code.value}]: {result.error_detail}")
            else:
                meta.update(outcome="success")
                print("\n✅ ask 成功")
        except PyBrowserError as exc:
            rc = 1
            failure_bundle_b64 = getattr(exc, "debug_bundle_zip_b64", "") or ""
            meta.update(outcome="business_error", error_code=exc.code.value, error_detail=exc.message or str(exc))
            print(f"\n❌ 业务失败 [{exc.code.value}]: {exc.message or exc}")
        except Exception as exc:  # noqa: BLE001
            rc = 1
            meta.update(outcome="exception", error_detail=f"{type(exc).__name__}: {exc}")
            _log.exception("metric-devtest 未知异常")
            print(f"\n❌ 未知异常: {type(exc).__name__}: {exc}")
        finally:
            meta["elapsed_s"] = round(time.monotonic() - t0, 1)
            if page is not None:
                final = await _dump_final(page, out, "ok" if rc == 0 else "fail")
                _dump_failure_bundle(failure_bundle_b64, out)
                await _dump_captcha_frames(page, out)  # 终态补充;本轮过码证据以 failure-debug/vision_* 为准
                if args.keep_storage:
                    await _dump_storage(page, out)
                if args.capture_api:
                    n_api = await _dump_api_capture(page, out, api_bodies)
                    print(f"  · 网络抓包[{args.capture_api}]: {n_api} 条 → api-captures.jsonl")
    finally:
        if tracing_on and lease is not None:
            try:
                await lease.context.raw.tracing.stop(path=str(out / "trace.zip"))
            except Exception as exc:  # noqa: BLE001
                _log.warning("tracing stop failed", extra={"fields": {"err": str(exc)}})
        if cap is not None:
            meta["counts"] = cap.counts
            cap.close()
        if page is not None:
            try:
                await page.close()
            except Exception:  # noqa: BLE001
                pass
        if lease is not None:
            await pool.release(lease)
        await pool.stop()

        # ── 三件核心产物落档 + 摘要 ───────────────────────────────────────────────
        shot_path = out / f"{req.query_id}.png"
        shot_exists = shot_path.exists()
        text = result.response_text if result is not None else ""
        share_url = result.share_url if result is not None else ""
        (out / "response.txt").write_text(text or "", encoding="utf-8")
        if result is not None:
            (out / "ask-result.json").write_text(
                result.model_dump_json(indent=2), encoding="utf-8"
            )

        meta["artifacts"] = {
            "response_chars": len(text),
            "response_empty": text.strip() == "",
            "screenshot": (str(shot_path) if shot_exists else ""),
            "screenshot_bytes": (shot_path.stat().st_size if shot_exists else 0),
            "share_url": share_url,
            "mentioned_brand": (result.mentioned_brand if result is not None else False),
            "mention_rank": (result.mention_rank if result is not None else 0),
            "citations": (len(result.citations) if result is not None else 0),
            "duration_ms": (result.duration_ms if result is not None else 0),
        }
        meta["final_url"] = final.get("url", "")
        meta["ended_at"] = time.strftime("%Y%m%d-%H%M%S")
        (out / "meta.json").write_text(json.dumps(meta, ensure_ascii=False, indent=2), encoding="utf-8")

        print("\n── 三件核心产物 ──────────────────────────────")
        if text.strip():
            print(f"  ① 问答内容: {len(text)} 字  →  response.txt")
            print(f"     预览: {_preview(text)}")
        else:
            print("  ① 问答内容: ⚠ 空(抽取失败 / 选择器未命中 / 未答完)  →  response.txt(空)")
        if shot_exists:
            print(f"  ② 截图: {shot_path}  ({shot_path.stat().st_size} bytes)")
        else:
            print(f"  ② 截图: ⚠ 未生成(ScreenshotConfig mode={parse_rule(req.rule).screenshot_config.mode!r})")
        if share_url:
            print(f"  ③ 分享链接: {share_url}")
        else:
            enabled = parse_rule(req.rule).share_config.enabled
            print(f"  ③ 分享链接: {'⚠ 未抓到' if enabled else '— 未启用(share_config.enabled=false)'}")
        print("──────────────────────────────────────────────")
        print(f"计数={meta.get('counts', {})}  产物={out}")
        print(f"取回: docker cp <容器>:{out} ./   trace: playwright show-trace {out}/trace.zip")

        logging.getLogger().removeHandler(jsonl_handler)
        jsonl_handler.close()
        sys.stdout, sys.stderr = orig_out, orig_err
        run_log.close()
    return rc


def main() -> None:
    setup_logging("info")
    p = argparse.ArgumentParser(
        prog="python -m app.metric_devtest",
        description="单平台测评 ask 本地调试(问答抽取/截图/分享链接 全量留档)",
    )
    p.add_argument("--rule", help="规则 DSL JSON 文件(geoctl export-metric-rule 导出;格式见 --print-sample)")
    p.add_argument("--cookies", help="cookie 包 JSON 文件(geoctl export-cookies 导出;格式见 --print-sample)")
    p.add_argument("--question", default=_DEFAULT_QUESTION, help="发给平台的问题(缺省用内置通用问题)")
    p.add_argument("--brands", default="", help="品牌名(逗号分隔),用于命中/rank 分析;留空不分析")
    p.add_argument("--eval-kind", default="unbranded", choices=["unbranded", "branded"], help="可见度(unbranded)/口碑(branded)")
    p.add_argument("--account-id", type=int, default=999000, help="池按账号隔离 context 用的 id(默认 999000)")
    p.add_argument("--proxy", default="", help="代理 URL(默认直连)")
    p.add_argument("--timeout", type=int, default=0, help="ask 超时秒数(默认走规则 ask_timeout_sec)")
    p.add_argument("--allow-no-cookies", action="store_true", help="允许空 cookie(仅调导航/未登录态)")
    p.add_argument("--keep-storage", action="store_true", help="额外导出终态 cookie/localStorage/sessionStorage(含登录态密钥)")
    p.add_argument("--capture-api", default="", help="注入 fetch/XHR 钩子,把 URL 含此子串的响应体抓到 api-captures.jsonl(调试答案只走网络流的平台)")
    p.add_argument("--no-trace", action="store_true", help="不录 Playwright trace.zip(省时/省盘)")
    p.add_argument("--captcha-vision-url", default="",
                   help="验证码视觉识别端点全 URL(如 http://127.0.0.1:8200/internal/captcha/vision-solve);"
                        "指向一台跑着的 geo-server(已配豆包多模态+验证码识别)时,本地也试自动过码+拖拽。留空=只到撞码就停+落 iframe DOM。")
    p.add_argument("--out", default="metric-devtest-out", help="调试产物根目录(默认 ./metric-devtest-out)")
    p.add_argument("--print-sample", action="store_true", help="打印 rule/cookie JSON 样例后退出")
    args = p.parse_args()

    if args.print_sample:
        print("# --rule 文件格式(prober.Rule;实际用 geoctl export-metric-rule 导出真实规则):")
        print(json.dumps(_SAMPLE_RULE, ensure_ascii=False, indent=2))
        print("\n# --cookies 文件格式(schemas.CookieBundle):")
        print(json.dumps(_SAMPLE_COOKIES, ensure_ascii=False, indent=2))
        return
    if not args.rule:
        p.error("缺少 --rule(用 geoctl export-metric-rule 导出)")

    raise SystemExit(asyncio.run(run(args)))


if __name__ == "__main__":
    main()
