"""Same-origin HTTP proxy for the bundled GEO portal, independent of the v1 JSON envelope."""
import asyncio
import hashlib
import hmac
import re
import time
from base64 import b64encode
from http.cookies import CookieError, SimpleCookie
from urllib.parse import quote, urlsplit

import httpx
from fastapi import APIRouter, Request
from fastapi.responses import HTMLResponse, JSONResponse, Response

from . import geo_bridge
from .core import BusinessError

router = APIRouter()
PREFIX = "/geo-embed"
METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"]
# Forward only application headers. Laike credentials and client-selected target headers
# must never reach another service, even when a merchant opens an iframe from an OEM.
REQUEST_HEADERS = {"accept", "accept-language", "content-type", "range", "if-range", "if-match",
                   "x-requested-with", "x-csrf-token", "x-xsrf-token", "x-idempotency-key", "idempotency-key"}
RESPONSE_HEADERS = {"content-type", "content-disposition", "content-range", "accept-ranges",
                    "last-modified", "x-content-type-options", "referrer-policy", "retry-after"}
OFFLINE = """<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>GEO 服务暂不可用</title>
<h2>暂时无法连接 GEO 服务</h2><p>请检查服务地址，或在项目根目录运行
<code>start-geo-docker.bat</code> 后刷新页面。也可切换到离线工作台继续使用。</p></html>"""


CITY_SCRIPT = (b'if(location.hash==="#/station-group-publish")'
               b'history.replaceState(null,"","/geo-embed/portal/station-group")')
CITY_HASH = b64encode(hashlib.sha256(CITY_SCRIPT).digest()).decode()
HTML_CSP = ("default-src 'self'; connect-src 'self'; base-uri 'self'; object-src 'none'; form-action 'self'; "
            f"script-src 'self' 'sha256-{CITY_HASH}'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:")


def cookie_namespace(target):
    # Never reuse an upstream login across merchants or after an endpoint change.
    digest = hashlib.sha256(f"{target.tenant}|{target.url}".encode()).hexdigest()[:16]
    return f"geo_{target.merchant_id}_{digest}_"


def forward_headers(request, target, url, body):
    headers = {k: v for k, v in request.headers.items() if k in REQUEST_HEADERS}
    headers["x-geo-tenant-code"] = target.tenant
    headers["x-forwarded-prefix"] = PREFIX
    if target.bridge_secret:
        # Protocol: UTF-8, LF-separated tenant, Unix seconds, method, raw path+query, SHA256(body) hex.
        timestamp = str(int(time.time()))
        payload = "\n".join((target.tenant, timestamp, request.method, url.raw_path.decode("ascii"),
                             hashlib.sha256(body).hexdigest()))
        headers["x-laike-tenant"] = target.tenant
        headers["x-laike-timestamp"] = timestamp
        headers["x-laike-signature"] = hmac.new(
            target.bridge_secret.encode(), payload.encode(), hashlib.sha256).hexdigest()
    namespace = cookie_namespace(target)
    cookies = SimpleCookie()
    for name, value in request.cookies.items():
        if name.startswith(namespace):
            try:
                cookies[name.removeprefix(namespace)] = value
            except CookieError:
                continue
    if cookies:
        headers["cookie"] = cookies.output(header="", sep="; ").strip()
    return headers


def transfer_cookies(upstream, response, target):
    for raw in upstream.headers.get_list("set-cookie"):
        try:
            cookies = SimpleCookie(raw)
            for name, cookie in cookies.items():
                path = cookie["path"]
                cookie["domain"] = ""
                cookie["path"] = PREFIX + (path if path.startswith("/") else "/")
                cookie.set(cookie_namespace(target) + name, cookie.value, cookie.coded_value)
                response.headers.append("set-cookie", cookie.OutputString())
        except CookieError:
            continue


def redirect_location(upstream, target):
    location = geo_bridge.local_redirect(upstream, target.url)
    root = urlsplit(target.url)
    path = location.path
    if root.path and (path == root.path or path.startswith(root.path + "/")):
        path = path[len(root.path):]
    return location._replace(scheme="", netloc="", path=PREFIX + "/" + path.lstrip("/")).geturl()


def rewrite_portal(content, mime):
    if mime not in {"text/html", "text/css", "text/javascript", "application/javascript"}:
        return content
    # Vite emits root-absolute asset URLs, a /portal/ history base and /api/v1/ API paths.
    # Keep these requests under the proxy without touching JSON or external origins.
    content = re.sub(rb"""(?<=["'(\x60])/(portal|api|assets|article-share|mcp)(?=[/"'\x60?#])""",
                     rb"/geo-embed/\1", content)
    if mime == "text/html" and b"<head>" in content:
        # The portal now uses HTML5 history. Keep compatibility with the contracted hash entry.
        entry = b"<script>" + CITY_SCRIPT + b"</script>"
        content = content.replace(b"<head>", b"<head>" + entry, 1)
    return content


def proxy_response(upstream, target):
    headers = {k: v for k, v in upstream.headers.items() if k in RESPONSE_HEADERS}
    headers["cache-control"] = "private, no-store"
    if "location" in upstream.headers:
        headers["location"] = redirect_location(upstream, target)
    mime = upstream.headers.get("content-type", "").split(";")[0].lower().strip()
    headers["x-content-type-options"] = "nosniff"
    if mime in {"text/html", "application/xhtml+xml"}:
        headers["content-security-policy"] = HTML_CSP
    # httpx has already decompressed the response. Let Starlette calculate its new length.
    result = Response(rewrite_portal(upstream.content, mime), status_code=upstream.status_code, headers=headers)
    for header in ("content-security-policy", "content-security-policy-report-only"):
        for policy in upstream.headers.get_list(header):
            rules = [rule.strip() for rule in policy.split(";") if rule.strip()
                     and rule.strip().split()[0].lower() != "frame-ancestors"]
            if rules:
                result.headers.append(header, "; ".join(rules))
    transfer_cookies(upstream, result, target)
    return result


@router.api_route(PREFIX, methods=METHODS, include_in_schema=False)
@router.api_route(PREFIX + "/{path:path}", methods=METHODS, include_in_schema=False)
async def embed(request: Request):
    path = request.path_params.get("path", "")
    if "\\" in path or set(path.split("/")) & {".", ".."} or path.startswith("/") or "//" in path:
        return HTMLResponse("GEO 路径无效", status_code=400)
    try:
        target, default_url = await asyncio.to_thread(geo_bridge.resolve_embed, request)
    except BusinessError as exc:
        if exc.code in (10001, 10002):
            result = HTMLResponse("请从商家端 GEO 页面重新进入。", status_code=401)
            result.delete_cookie(geo_bridge.COOKIE, path=PREFIX)
            return result
        return JSONResponse({"code": exc.code, "message": exc.message, "data": None}, status_code=exc.status)
    if not target:
        # A direct visit to an unstarted deployment should still show the startup hint.
        if not await geo_bridge.probe(default_url):
            return HTMLResponse(OFFLINE, status_code=503)
        return HTMLResponse("请从商家端 GEO 页面重新进入。", status_code=401)
    try:
        # Build the path relative to the fixed origin, never urljoin a caller-supplied host.
        url = httpx.URL(target.url + "/" + quote(path, safe="/:@!$&'()*+,;=-._~"))
        if request.scope["query_string"]:
            url = url.copy_with(query=request.scope["query_string"])
        address = await asyncio.to_thread(geo_bridge.checked_address, target.url)
        body = await request.body()
        async with httpx.AsyncClient(transport=geo_bridge.PinnedTransport(address),
                                     timeout=httpx.Timeout(30, connect=0.8), trust_env=False,
                                     follow_redirects=False) as client:
            response = await client.request(request.method, url, headers=forward_headers(request, target, url, body),
                                            content=body)
        return proxy_response(response, target)
    except ValueError:
        return HTMLResponse("GEO 上游地址或重定向未获授权", status_code=403)
    except (httpx.HTTPError, httpx.InvalidURL, TimeoutError, OSError):
        return HTMLResponse(OFFLINE, status_code=503)
