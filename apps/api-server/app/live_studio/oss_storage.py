from __future__ import annotations

import base64
import email.utils
import hashlib
import hmac
import re
import time
import uuid
from datetime import datetime, timezone
from typing import Any

import httpx

_INVALID_HOST_CHARS = re.compile(r"[\s/?#@]")
_ASCII_SAFE_RE = re.compile(r"[^a-zA-Z0-9._/-]+")


def _redact_secret(text: str, secret: str) -> str:
    if not secret:
        return text
    return text.replace(secret, "***")


def normalize_endpoint(endpoint: str, bucket: str = "") -> str:
    """
    Normalize Alibaba Cloud OSS endpoint into clean hostname (no scheme, no trailing slash,
    no duplicated bucket prefix).
    """
    ep = (endpoint or "").strip()
    if not ep:
        return ""
    ep = re.sub(r"^https?://", "", ep, flags=re.IGNORECASE)
    ep = ep.split("/", 1)[0].strip().rstrip(".")
    clean_bucket = (bucket or "").strip().lower()
    if clean_bucket and ep.lower().startswith(f"{clean_bucket}."):
        ep = ep[len(clean_bucket) + 1 :]
    if not ep or _INVALID_HOST_CHARS.search(ep):
        raise ValueError(f"OSS Endpoint 格式无效：{endpoint}")
    return ep


def normalize_prefix(prefix: str) -> str:
    raw = (prefix or "live-studio").strip().strip("/")
    cleaned = _ASCII_SAFE_RE.sub("-", raw).strip("/")
    return cleaned or "live-studio"


def build_ascii_object_key(prefix: str, folder: str, ext: str = ".wav") -> str:
    """
    Generate a strict ASCII UUID object key to guarantee OSS V1 HMAC-SHA1 signature
    compatibility across Chinese Windows/macOS locales.
    """
    clean_prefix = normalize_prefix(prefix)
    clean_folder = _ASCII_SAFE_RE.sub("-", (folder or "files").strip().strip("/")) or "files"
    clean_ext = ext.strip().lower()
    if clean_ext and not clean_ext.startswith("."):
        clean_ext = f".{clean_ext}"
    clean_ext = re.sub(r"[^a-z0-9.]", "", clean_ext) or ".bin"
    date_tag = datetime.now(timezone.utc).strftime("%Y%m%d")
    return f"{clean_prefix}/{clean_folder}/{date_tag}_{uuid.uuid4().hex[:16]}{clean_ext}"


def is_configured(settings: dict[str, Any]) -> bool:
    """Return True when OSS is enabled and all required credentials are populated."""
    if not bool(settings.get("oss_enabled", False)):
        return False
    return all(
        bool(str(settings.get(k) or "").strip())
        for k in ("oss_endpoint", "oss_bucket", "oss_access_key_id", "oss_access_key_secret")
    )


def _extract_oss_params(settings: dict[str, Any]) -> dict[str, str]:
    bucket = str(settings.get("oss_bucket") or "").strip()
    endpoint_raw = str(settings.get("oss_endpoint") or "").strip()
    access_key_id = str(settings.get("oss_access_key_id") or "").strip()
    access_key_secret = str(settings.get("oss_access_key_secret") or "").strip()
    domain = str(settings.get("oss_domain") or "").strip()
    prefix = normalize_prefix(str(settings.get("oss_prefix") or "live-studio"))

    missing = []
    if not endpoint_raw:
        missing.append("Endpoint")
    if not bucket:
        missing.append("Bucket")
    if not access_key_id:
        missing.append("AccessKey ID")
    if not access_key_secret:
        missing.append("AccessKey Secret")
    if missing:
        raise ValueError(f"OSS 配置不完整，缺少：{', '.join(missing)}")

    endpoint = normalize_endpoint(endpoint_raw, bucket=bucket)
    return {
        "bucket": bucket,
        "endpoint": endpoint,
        "access_key_id": access_key_id,
        "access_key_secret": access_key_secret,
        "domain": domain,
        "prefix": prefix,
    }


def build_virtual_host_url(bucket: str, endpoint: str, object_key: str) -> str:
    clean_key = object_key.lstrip("/")
    return f"https://{bucket}.{endpoint}/{clean_key}"


def build_public_url(bucket: str, endpoint: str, object_key: str, custom_domain: str = "") -> str:
    clean_key = object_key.lstrip("/")
    cd = (custom_domain or "").strip().rstrip("/")
    if cd:
        if not re.match(r"^https?://", cd, flags=re.IGNORECASE):
            cd = f"https://{cd}"
        return f"{cd}/{clean_key}"
    return build_virtual_host_url(bucket, endpoint, clean_key)


def sign_oss_v1_request(
    method: str,
    bucket: str,
    object_key: str,
    *,
    access_key_id: str,
    access_key_secret: str,
    content_type: str = "",
    content_md5: str = "",
    date_gmt: str | None = None,
    oss_headers: dict[str, str] | None = None,
) -> tuple[str, str]:
    """
    Compute standard Alibaba Cloud OSS V1 Authorization header using HMAC-SHA1.
    Always formats GMT Date via `email.utils.formatdate(usegmt=True)` so Chinese Windows
    system locales never corrupt RFC 2822 weekday/month names.
    """
    date_str = date_gmt or email.utils.formatdate(usegmt=True)
    canon_oss = ""
    if oss_headers:
        normalized = sorted(
            (k.strip().lower(), v.strip())
            for k, v in oss_headers.items()
            if k.strip().lower().startswith("x-oss-")
        )
        canon_oss = "".join(f"{k}:{v}\n" for k, v in normalized)

    clean_key = object_key.lstrip("/")
    canon_resource = f"/{bucket}/{clean_key}"
    string_to_sign = f"{method.upper()}\n{content_md5}\n{content_type}\n{date_str}\n{canon_oss}{canon_resource}"
    digest = hmac.new(
        access_key_secret.encode("utf-8"),
        string_to_sign.encode("utf-8"),
        hashlib.sha1,
    ).digest()
    signature = base64.b64encode(digest).decode("ascii")
    return f"OSS {access_key_id}:{signature}", date_str


async def upload_bytes(
    object_key: str,
    data: bytes,
    content_type: str,
    settings: dict[str, Any],
) -> str:
    """Upload raw bytes to OSS via pure async httpx PUT and return public HTTPS URL."""
    cfg = _extract_oss_params(settings)
    clean_key = object_key.lstrip("/")
    if not clean_key.isascii():
        raise ValueError("OSS object_key 必须为纯 ASCII 字符")

    content_md5 = base64.b64encode(hashlib.md5(data).digest()).decode("ascii")
    auth_header, date_str = sign_oss_v1_request(
        "PUT",
        cfg["bucket"],
        clean_key,
        access_key_id=cfg["access_key_id"],
        access_key_secret=cfg["access_key_secret"],
        content_type=content_type,
        content_md5=content_md5,
    )

    put_url = build_virtual_host_url(cfg["bucket"], cfg["endpoint"], clean_key)
    headers = {
        "Authorization": auth_header,
        "Date": date_str,
        "Content-Type": content_type,
        "Content-MD5": content_md5,
    }

    try:
        async with httpx.AsyncClient(timeout=30.0) as client:
            resp = await client.put(put_url, content=data, headers=headers)
        if resp.status_code not in (200, 201):
            detail = _redact_secret(resp.text[:240], cfg["access_key_secret"])
            raise RuntimeError(f"OSS 上传失败 HTTP {resp.status_code}: {detail}")
    except httpx.HTTPError as exc:
        raise RuntimeError(_redact_secret(f"OSS 网络请求异常：{exc}", cfg["access_key_secret"])) from exc

    return build_public_url(cfg["bucket"], cfg["endpoint"], clean_key, cfg["domain"])


async def delete_object(object_key: str, settings: dict[str, Any]) -> bool:
    """Delete an object from OSS via pure async httpx DELETE."""
    cfg = _extract_oss_params(settings)
    clean_key = object_key.lstrip("/")
    auth_header, date_str = sign_oss_v1_request(
        "DELETE",
        cfg["bucket"],
        clean_key,
        access_key_id=cfg["access_key_id"],
        access_key_secret=cfg["access_key_secret"],
    )
    del_url = build_virtual_host_url(cfg["bucket"], cfg["endpoint"], clean_key)
    headers = {
        "Authorization": auth_header,
        "Date": date_str,
    }
    try:
        async with httpx.AsyncClient(timeout=15.0) as client:
            resp = await client.delete(del_url, headers=headers)
        return resp.status_code in (200, 204, 404)
    except httpx.HTTPError as exc:
        raise RuntimeError(_redact_secret(f"OSS 删除异常：{exc}", cfg["access_key_secret"])) from exc


async def test_read_write(settings: dict[str, Any]) -> dict[str, Any]:
    """
    End-to-end 3-step OSS verification:
      1. PUT probe file with V1 HMAC-SHA1 signature
      2. Public unauthenticated GET against public/CDN URL to confirm public-read access
      3. `finally` DELETE cleanup of probe file
    Never leaks AccessKey Secret in error messages.
    """
    t0 = time.monotonic()
    secret = str(settings.get("oss_access_key_secret") or "").strip()
    steps: dict[str, Any] = {
        "put": {"ok": False, "detail": ""},
        "get": {"ok": False, "detail": ""},
        "delete": {"ok": False, "detail": ""},
    }
    try:
        cfg = _extract_oss_params(settings)
    except Exception as exc:
        return {
            "ok": False,
            "message": _redact_secret(str(exc), secret),
            "elapsed_ms": int((time.monotonic() - t0) * 1000),
            "steps": steps,
        }

    probe_key = build_ascii_object_key(cfg["prefix"], "healthcheck", ".txt")
    probe_body = f"livekit-oss-probe-{uuid.uuid4().hex}".encode("utf-8")
    uploaded = False
    public_url = ""

    try:
        # Step 1: PUT
        public_url = await upload_bytes(probe_key, probe_body, "text/plain; charset=utf-8", settings)
        uploaded = True
        steps["put"] = {"ok": True, "detail": f"写入成功 ({probe_key})"}

        # Step 2: Public unauthenticated GET
        async with httpx.AsyncClient(timeout=15.0, follow_redirects=True) as client:
            get_resp = await client.get(public_url)
        if get_resp.status_code == 200 and get_resp.content == probe_body:
            steps["get"] = {"ok": True, "detail": f"公网读取校验通过 ({public_url})"}
        elif get_resp.status_code == 403:
            steps["get"] = {
                "ok": False,
                "detail": "公网读取返回 HTTP 403，请确认 Bucket 读写权限已设为「公共读」或检查自定义域名回源配置",
            }
            return {
                "ok": False,
                "message": "OSS 写入成功，但公网读取被拒（HTTP 403），请将 Bucket 权限调整为「公共读」以支持百炼克隆公网拉取",
                "elapsed_ms": int((time.monotonic() - t0) * 1000),
                "public_url": public_url,
                "steps": steps,
            }
        else:
            steps["get"] = {
                "ok": False,
                "detail": f"公网读取异常 HTTP {get_resp.status_code}",
            }
            return {
                "ok": False,
                "message": f"OSS 写入成功，但公网读取校验失败（HTTP {get_resp.status_code}）",
                "elapsed_ms": int((time.monotonic() - t0) * 1000),
                "public_url": public_url,
                "steps": steps,
            }

        elapsed_ms = int((time.monotonic() - t0) * 1000)
        return {
            "ok": True,
            "message": f"OSS 写入、公网读取与自动清理全部通过（{elapsed_ms}ms）",
            "elapsed_ms": elapsed_ms,
            "public_url": public_url,
            "steps": steps,
        }
    except Exception as exc:
        safe_err = _redact_secret(str(exc), secret)
        if not uploaded:
            steps["put"] = {"ok": False, "detail": safe_err}
        else:
            steps["get"] = {"ok": False, "detail": safe_err}
        return {
            "ok": False,
            "message": f"OSS 测试失败：{safe_err}",
            "elapsed_ms": int((time.monotonic() - t0) * 1000),
            "public_url": public_url,
            "steps": steps,
        }
    finally:
        if uploaded:
            try:
                deleted = await delete_object(probe_key, settings)
                steps["delete"] = {
                    "ok": deleted,
                    "detail": "测试文件已自动清理" if deleted else "清理测试文件返回非 2xx",
                }
            except Exception as exc:
                steps["delete"] = {"ok": False, "detail": _redact_secret(str(exc), secret)}
