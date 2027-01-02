"""Outbound HTTP for configured inference services and untrusted media URLs."""
from ipaddress import ip_address
import os
import re
import socket

import httpx


def _public(address):
    ip = ip_address(address)
    ip = getattr(ip, "ipv4_mapped", None) or ip
    return (ip.is_global and not ip.is_multicast and not ip.is_reserved
            and not getattr(ip, "is_site_local", False)
            and str(ip) != "168.63.129.16")  # Azure platform virtual IP


def is_share_entry(value):
    """The only plaintext request is a credential-free public short-link GET."""
    try:
        url = httpx.URL(value)
        host = url.raw_host.decode('ascii')
        if url.scheme != 'http' or url.port not in (None, 80) or url.userinfo:
            return False
        pattern = r'/(?:o|a)/[A-Za-z0-9_-]+/?' if host == 'xhslink.com' else r'/[A-Za-z0-9_-]+/?'
        return host in {'xhslink.com', 'v.douyin.com', 'v.kuaishou.com', 'b23.tv', 'bili2233.cn'} and bool(re.fullmatch(pattern, url.path))
    except (ValueError, httpx.InvalidURL):
        return False


def check_url(value, *, media=False, local_demo=False, share_entry=False):
    """Check literals and syntax without DNS on save. Resolve and pin at connection time."""
    if not value or any(ord(c) < 33 or ord(c) == 127 for c in value) or "\\" in value:
        raise ValueError("无效的服务地址")
    try:
        url = httpx.URL(value)
    except httpx.InvalidURL as exc:
        raise ValueError("无效的服务地址") from exc
    host = url.raw_host.decode("ascii").rstrip(".")
    if (url.scheme not in ("http", "https") or not host or url.userinfo
            or (url.port is not None and not 1 <= url.port <= 65535)
            or "@" in value.split("://", 1)[-1].split("/", 1)[0] or "#" in value
            or (not media and "?" in value) or "%" in host or len(host) > 253):
        raise ValueError("请填写完整的 HTTP(S) 服务地址")
    if url.scheme == "http" and not local_demo:
        # The legacy administrator opt-in is never used by media or share requests.
        allowed = is_share_entry(value) if media and share_entry else (not media and os.getenv("LAIKE_ALLOW_HTTP_AI_GATEWAY") == "1")
        if not allowed:
            raise ValueError("分享后续请求及媒体必须使用 HTTPS" if media else "AI 网关必须使用 HTTPS")
    try:
        ip_address(host)
    except ValueError:
        labels = host.split(".")
        # Require a DNS name. Reject inet_aton shorthand, decimal and hex IPv4 variants.
        if (len(labels) < 2 or not re.search("[a-z]", labels[-1])
                or all(re.fullmatch(r"(0x[0-9a-f]+|[0-9]+)", label) for label in labels)
                or any(not re.fullmatch("[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", label) for label in labels)
                or host.endswith((".local", ".localhost", ".internal", ".localdomain", ".lan"))
                or host in {"metadata.google.com", "metadata.tencentyun.com"}):
            raise ValueError("请使用公网服务地址")
    else:
        if not _public(host):
            raise ValueError("请使用公网服务地址")
    return value


class PublicTransport(httpx.HTTPTransport):
    """Send only to a checked IP, preserving the original Host header and TLS identity."""
    def handle_request(self, request):
        url = request.url
        share_entry = request.extensions.get('share_entry') is True
        if url.scheme == 'http' and share_entry:
            if request.method != 'GET' or any(request.headers.get(key) for key in ('cookie', 'authorization', 'proxy-authorization')):
                raise ValueError('HTTP 分享入口仅允许无凭据 GET')
        # Inference keeps its historical explicit administrator opt-in; all parser
        # requests mark their policy, so that switch cannot relax media protection.
        media_policy = request.extensions.get('public_media', False) or share_entry or url.scheme == 'https'
        check_url(str(url), media=media_policy, share_entry=share_entry)
        host = url.raw_host.decode("ascii")
        port = url.port or (443 if url.scheme == "https" else 80)
        answers = socket.getaddrinfo(host, port, type=socket.SOCK_STREAM)
        addresses = [item[4][0] for item in answers]
        if not addresses or not all(_public(addr) for addr in addresses):
            raise ValueError("服务地址未解析到公网")
        # A second resolver lookup could otherwise yield an internal address.
        pinned = httpx.Request(request.method, url.copy_with(host=addresses[0]), headers=request.headers,
                               stream=request.stream, extensions={**request.extensions, "sni_hostname": host})
        return super().handle_request(pinned)


def client(timeout):
    # No cross-host connection reuse when different hostnames share an IP.
    transport = PublicTransport(trust_env=False, limits=httpx.Limits(max_keepalive_connections=0))
    return httpx.Client(timeout=timeout, transport=transport, trust_env=False, follow_redirects=False)


def headers(config):
    # Recheck the snapshot before handing credentials to any inference adapter.
    check_url(config["base_url"])
    return {**config["extra_headers"], "Authorization": "Bearer " + config["api_key"]}
