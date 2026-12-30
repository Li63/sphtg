"""测评失败脱敏诊断包：只收集结构元数据，失败时内存打 zip → base64 回传。

为什么不复用发布侧 debugdump.FailureRecorder:那套依赖共享文件系统落盘;测评 geo-server(宿主)与
pybrowser(可能容器)不共享 FS,故这里在**内存**打 zip、base64 交给上层(api/metric.py 塞进 AskResult),
Go 侧解码落本机 storage。严禁保存 Cookie、Storage、页面 HTML、完整截图、问题/回答、
URL 路径或查询参数、console 文本、网络 URL或任何截图。

铁律:纯旁路留证,任何异常一律吞掉,绝不影响 ask 主流程。
"""

from __future__ import annotations

import base64
import collections
import io
import json
import zipfile
from datetime import datetime, timezone
from urllib.parse import urlsplit

from ..logging import get_logger
from . import common

_log = get_logger("prober.failure_debug")

_CONSOLE_CAP = 400     # console/pageerror 环形缓冲条数
_NETWORK_CAP = 300     # 网络事件环形缓冲条数


class FailureRecorder:
    """attach 到 page,累积 console/网络事件;失败时 build_bundle_b64() 抓完整现场。

    构造即 attach 监听器,故应在 page 创建后、导航前尽早构造,才能收全网络/console 历史。
    """

    def __init__(self, page) -> None:
        self._page = page
        self._console: "collections.deque[str]" = collections.deque(maxlen=_CONSOLE_CAP)
        self._network: "collections.deque[str]" = collections.deque(maxlen=_NETWORK_CAP)
        # 监听器 best-effort:attach 失败(page 已关等)不影响主流程。
        for event, handler in (
            ("console", self._on_console),
            ("pageerror", self._on_pageerror),
            ("requestfailed", self._on_requestfailed),
            ("response", self._on_response),
        ):
            try:
                page.on(event, handler)
            except Exception:  # noqa: BLE001
                pass

    # ── 监听器(全同步、吞异常,绝不阻塞页面事件循环;只留元数据不取响应体,取体需 async 会阻塞)──
    def _on_console(self, msg) -> None:
        try:
            # Console text may contain prompts, responses, tokens or credentials.
            self._console.append(f"[{str(msg.type)[:32]}]")
        except Exception:  # noqa: BLE001
            pass

    def _on_pageerror(self, err) -> None:
        try:
            self._console.append(f"[pageerror:{type(err).__name__}]")
        except Exception:  # noqa: BLE001
            pass

    def _on_requestfailed(self, request) -> None:
        try:
            self._network.append(f"FAILED {str(request.method)[:16]}")
        except Exception:  # noqa: BLE001
            pass

    def _on_response(self, response) -> None:
        try:
            req = response.request
            self._network.append(
                f"{int(response.status)} {str(req.method)[:16]} {str(req.resource_type)[:32]}"
            )
        except Exception:  # noqa: BLE001
            pass

    # ── 采集 ────────────────────────────────────────────────────────────────
    async def build_bundle_b64(
        self, *, platform_code: str, question: str, error_code: str, detail: str,
        captcha_config=None, vision_trace=None
    ) -> str:
        """抓完整现场打成内存 zip 并 base64;抓不到返回空串(调用方据此不回传)。全程 best-effort。"""
        data = await self._build(
            platform_code=platform_code,
            question=question,
            error_code=error_code,
            detail=detail,
            captcha_config=captcha_config,
            vision_trace=vision_trace,
        )
        return base64.b64encode(data).decode("ascii") if data else ""

    async def _build(
        self, *, platform_code, question, error_code, detail, captcha_config, vision_trace=None
    ) -> "bytes | None":
        # API compatibility only. Never retain free-form prompt/error content.
        del question, detail
        page = self._page
        files: dict[str, bytes] = {}
        meta: dict = {
            "schema": "geo-pybrowser/metric-debug-bundle@2",
            "platform": platform_code,
            "error_code": error_code,
        }
        try:
            try:
                raw_url = await common.current_url(page)
                parsed = urlsplit(raw_url)
                # Query/path/fragment often carry session IDs, article text or tokens.
                meta["origin"] = f"{parsed.scheme}://{parsed.netloc}" if parsed.scheme and parsed.netloc else ""
            except Exception:  # noqa: BLE001
                pass

            if self._network:
                files["network.log"] = "\n".join(self._network).encode("utf-8", "ignore")
            if self._console:
                files["console.log"] = "\n".join(self._console).encode("utf-8", "ignore")

            files["error.txt"] = f"error_code={error_code}\n".encode("utf-8")

            # 验证码失败也只留计数。验证码截图属于会话专用挑战数据，
            # 可能同时带出账号或页面内容，不能进入持久化调试包。
            if captcha_config is not None:
                matched_count = 0
                for i, sel in enumerate(list(getattr(captcha_config, "selectors", []) or [])):
                    try:
                        el = await page.query_selector(sel)
                        if el is None or not await el.is_visible():
                            continue
                        matched_count += 1
                    except Exception:  # noqa: BLE001
                        continue
                meta["captcha_matched_count"] = matched_count

            # 跨域验证码 iframe 只记录数量和来源域；不读取内部 DOM或截图。
            try:
                frame_urls: list[str] = []
                _hints = ("verifycenter/captcha", "rmc.bytedance.com", "/captcha/v2", "captcha")
                ci = 0
                for fr in list(getattr(page, "frames", []) or []):
                    try:
                        furl = fr.url or ""
                    except Exception:  # noqa: BLE001
                        furl = ""
                    parsed = urlsplit(furl)
                    origin = f"{parsed.scheme}://{parsed.netloc}" if parsed.scheme and parsed.netloc else ""
                    if origin:
                        frame_urls.append(origin)
                    if not furl or not any(h in furl.lower() for h in _hints):
                        continue
                    ci += 1
                if frame_urls:
                    files["frames.txt"] = "\n".join(frame_urls).encode("utf-8", "ignore")
                meta["captcha_frame_count"] = ci
            except Exception:  # noqa: BLE001
                pass

            # 验证码自动过码尝试的诊断(rule_prober 传入):模型实际输入、拖前/逐次拖后/提交前截图
            # 单独写图片,JSON 只留可序列化元数据。必须保存模型实际看到的图,否则无法区分识别错与映射/拖动错。
            if vision_trace:
                # Model inputs and screenshots can contain the user's question,
                # generated answer or session-specific challenge data. Keep only
                # non-content shape metadata.
                meta["vision_image_count"] = sum(
                    1 for key, value in vision_trace.items()
                    if key.endswith("_png") and isinstance(value, (bytes, bytearray))
                )
                meta["vision_metadata_keys"] = sorted(
                    str(key)[:64] for key in vision_trace if not str(key).endswith("_png")
                )

            meta["captured_at"] = datetime.now(timezone.utc).isoformat()
            files["meta.json"] = json.dumps(meta, ensure_ascii=False, indent=2).encode("utf-8")

            buf = io.BytesIO()
            with zipfile.ZipFile(buf, "w", zipfile.ZIP_DEFLATED) as z:
                for fname, fdata in files.items():
                    z.writestr(fname, fdata)
            return buf.getvalue()
        except Exception as exc:  # noqa: BLE001 留证失败绝不影响主流程
            _log.debug(
                "build failure bundle failed",
                extra={"fields": {"error_type": type(exc).__name__}},
            )
            return None
