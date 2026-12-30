"""知识库导入端点(需求5 完整版):网页渲染抓取 + PDF 解析(含扫描件 OCR 兜底)。

/v1/ingest/fetch-url  : 用浏览器(Playwright)渲染网页后抽正文 —— 覆盖 SPA / 微信公众号文章等
                        纯 HTTP 抓不到正文的动态页(Go 侧 net/http 抓不到时回落到这里)。
/v1/ingest/parse-pdf  : pymupdf(fitz)提取电子版 PDF 文字;无文字(扫描件 / 图片型)→ 栅格化每页
                        用 ddddocr 做 OCR 兜底(已随包,无需 tesseract;质量基础但可用)。

纯执行器:无 DB / 计费,失败归一为 {error_code, error_detail}(HTTP 200,绝不 5xx)。
"""

from __future__ import annotations

import asyncio
import base64
import binascii
import ipaddress
import logging
import socket
from urllib.parse import urlparse

from fastapi import APIRouter, Depends, Request
from pydantic import BaseModel

from ..auth import require_token
from ..pool import PoolUnavailableError

# SSRF 额外保留段(Python ipaddress.is_private 未覆盖,与 Go knowledge/weburl.go 同口径):
# 100.64.0.0/10=CGNAT(含阿里云元数据 100.100.100.200)。其余内网/保留由 is_* 判定覆盖。
_CGNAT = ipaddress.ip_network("100.64.0.0/10")


def _ssrf_reject(url: str) -> str:
    """SSRF 防护(纵深防御):解析主机名,任一解析 IP 非公网即拒绝。返回错误串(空=放行)。
    Go 侧 FetchURL 已先做一次预检;此处在渲染发起前再解析一次,缩小 DNS rebinding 窗口。"""
    try:
        host = urlparse(url).hostname
    except Exception:  # noqa: BLE001
        return "URL 解析失败"
    if not host:
        return "URL 无主机名"
    # 主机名直接是 IP 字面量时也校验。
    try:
        infos = socket.getaddrinfo(host, None)
    except Exception as exc:  # noqa: BLE001
        return f"域名解析失败: {exc}"
    for info in infos:
        try:
            ip = ipaddress.ip_address(info[4][0])
        except ValueError:
            continue
        if (ip.is_private or ip.is_loopback or ip.is_link_local or ip.is_reserved
                or ip.is_multicast or ip.is_unspecified or ip in _CGNAT):
            return f"拒绝访问内网 / 非公网地址: {ip}"
    return ""

router = APIRouter()
_log = logging.getLogger("geo.pybrowser.ingest")

# 抓取上限:与 Go knowledge.MaxUploadBytes 同口径(10MB)。
_MAX_BYTES = 10 * 1024 * 1024
# 网页渲染抓取用的伪 account_id(固定负值,与登录会话 -sessID / 真实账号隔离)。
_INGEST_ACCOUNT_ID = -990001

# 渲染后抽正文 JS:剥离噪声(script/style/nav/header/footer/aside/form),优先 article/main,
# 否则取「文本最多的块」;返回 {title, text}。与 Go knowledge/weburl.go 的启发式同源。
_EXTRACT_JS = r"""
() => {
  const noise = ['script','style','noscript','nav','header','footer','aside','form','svg','iframe','template'];
  const pick = (sel) => document.querySelector(sel);
  const root = pick('article') || pick('main') || document.body;
  if (!root) return { title: document.title || '', text: '' };
  const clone = root.cloneNode(true);
  noise.forEach(tag => clone.querySelectorAll(tag).forEach(n => n.remove()));
  const text = (clone.innerText || clone.textContent || '').replace(/\n{3,}/g, '\n\n').trim();
  return { title: (document.title || '').trim(), text };
}
"""


class FetchURLBody(BaseModel):
    url: str
    proxy_url: str = ""


@router.post("/v1/ingest/fetch-url", dependencies=[Depends(require_token)])
async def fetch_url(body: FetchURLBody, request: Request) -> dict:
    """浏览器渲染网页 → 抽正文。SPA / 公众号等动态页用。"""
    url = (body.url or "").strip()
    if not (url.startswith("http://") or url.startswith("https://")):
        return {"error_code": "content_rejected", "error_detail": "仅支持 http(s) 网址"}
    if reason := _ssrf_reject(url):
        return {"error_code": "content_rejected", "error_detail": reason}
    pool = request.app.state.pool
    try:
        lease = await pool.acquire(_INGEST_ACCOUNT_ID, body.proxy_url or "")
    except PoolUnavailableError as exc:
        return {"error_code": "platform_down", "error_detail": str(exc)}
    try:
        page = await lease.context.new_page()
        try:
            await page.goto(url, wait_until="domcontentloaded", timeout=30000)
            # 给 SPA 一点渲染 + 网络空闲时间(best-effort,不强等)。
            try:
                await page.wait_for_load_state("networkidle", timeout=8000)
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(1.0)
            res = await page.evaluate(_EXTRACT_JS)
            title = (res or {}).get("title", "") or url
            text = (res or {}).get("text", "") or ""
            text = text.strip()
            if not text:
                return {"error_code": "content_rejected",
                        "error_detail": "渲染后仍未提取到正文(可能需登录 / 付费 / 反爬)"}
            return {"title": title, "content": text}
        finally:
            try:
                await page.close()
            except Exception:  # noqa: BLE001
                pass
    except Exception as exc:  # noqa: BLE001
        return {"error_code": "unknown", "error_detail": str(exc)}
    finally:
        await pool.release(lease)


class ParsePDFBody(BaseModel):
    # PDF 原始字节的 base64(Go 侧 rsc.io/pdf 抽不到文字时回落到这里做强解析/OCR)。
    pdf_base64: str


@router.post("/v1/ingest/parse-pdf", dependencies=[Depends(require_token)])
async def parse_pdf(body: ParsePDFBody) -> dict:
    """pymupdf 提取 PDF 文字;扫描件无文字 → 栅格化 + ddddocr OCR 兜底。CPU 重活放线程池。"""
    try:
        raw = base64.b64decode(body.pdf_base64 or "", validate=True)
    except (binascii.Error, ValueError):
        return {"error_code": "content_rejected", "error_detail": "pdf_base64 解码失败"}
    if not raw:
        return {"error_code": "content_rejected", "error_detail": "PDF 为空"}
    if len(raw) > _MAX_BYTES:
        return {"error_code": "content_rejected", "error_detail": "PDF 超过 10MB"}
    try:
        return await asyncio.to_thread(_parse_pdf_blocking, raw)
    except Exception as exc:  # noqa: BLE001
        return {"error_code": "unknown", "error_detail": str(exc)}


def _parse_pdf_blocking(raw: bytes) -> dict:
    try:
        import fitz  # PyMuPDF;noqa: PLC0415 局部 import,缺依赖不拖垮模块
    except Exception as exc:  # noqa: BLE001
        return {"error_code": "unsupported", "error_detail": f"PDF 解析组件未就绪: {exc}"}

    text_parts: list[str] = []
    try:
        doc = fitz.open(stream=raw, filetype="pdf")
    except Exception as exc:  # noqa: BLE001
        return {"error_code": "content_rejected", "error_detail": f"PDF 打开失败(可能加密/损坏): {exc}"}
    try:
        for page in doc:
            text_parts.append(page.get_text("text") or "")
        joined = "\n".join(text_parts).strip()
        if len(joined) >= 40:  # 有实质文字 = 电子版
            return {"content": joined, "ocr_used": False}
        # 文字太少 → 扫描件/图片型,走 OCR 兜底(逐页栅格化 + ddddocr)。
        ocr_text = _ocr_pdf(doc)
        if ocr_text.strip():
            return {"content": ocr_text.strip(), "ocr_used": True}
        return {"error_code": "content_rejected",
                "error_detail": "PDF 无可提取文字,且 OCR 未识别出内容"}
    finally:
        doc.close()


def _ocr_pdf(doc) -> str:
    """扫描件 OCR:每页 2x 栅格化为 PNG → ddddocr 检测文本框 → 逐框识别 → 按上→下、左→右拼。
    best-effort:任一页失败跳过;页数上限 30 防超时。"""
    try:
        import ddddocr  # noqa: PLC0415
        import fitz  # noqa: PLC0415
    except Exception as exc:  # noqa: BLE001
        _log.warning("OCR 依赖缺失", extra={"fields": {"err": str(exc)}})
        return ""
    try:
        det = ddddocr.DdddOcr(det=True, show_ad=False)
        rec = ddddocr.DdddOcr(show_ad=False)
    except Exception as exc:  # noqa: BLE001
        _log.warning("ddddocr 初始化失败", extra={"fields": {"err": str(exc)}})
        return ""
    out: list[str] = []
    for i, page in enumerate(doc):
        if i >= 30:
            out.append("[超过 30 页,仅 OCR 前 30 页]")
            break
        try:
            pix = page.get_pixmap(matrix=fitz.Matrix(2, 2))
            png = pix.tobytes("png")
            boxes = det.detection(png)
            if not boxes:
                continue
            # 按行(y)再列(x)排序,近似阅读顺序。
            boxes.sort(key=lambda b: (round(b[1] / 20), b[0]))
            from PIL import Image  # noqa: PLC0415
            import io  # noqa: PLC0415
            im = Image.open(io.BytesIO(png))
            line_y = None
            line: list[str] = []
            for (x1, y1, x2, y2) in boxes:
                crop = im.crop((x1, y1, x2, y2))
                buf = io.BytesIO()
                crop.save(buf, format="PNG")
                try:
                    word = rec.classification(buf.getvalue())
                except Exception:  # noqa: BLE001
                    word = ""
                if not word:
                    continue
                if line_y is None or abs(y1 - line_y) <= 20:
                    line.append(word)
                    line_y = y1 if line_y is None else line_y
                else:
                    out.append("".join(line))
                    line = [word]
                    line_y = y1
            if line:
                out.append("".join(line))
        except Exception as exc:  # noqa: BLE001
            _log.warning("OCR 单页失败", extra={"fields": {"page": i, "err": str(exc)}})
            continue
    return "\n".join(out)
