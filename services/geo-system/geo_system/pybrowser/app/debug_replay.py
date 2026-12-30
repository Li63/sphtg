"""Strict, network-free replay of sanitized self-media failure bundles.

Only the current ``@2`` bundle is accepted. It contains structural counts and
query-free origins, never HTML, screenshots, cookies, storage, request bodies,
article titles, or credentials. Legacy ``@1`` bundles are deliberately rejected.
"""

from __future__ import annotations

import hashlib
import json
import re
from dataclasses import asdict, dataclass
from datetime import datetime
from pathlib import Path
from typing import Iterable
from urllib.parse import urlsplit


_SCHEMA = "geo-pybrowser/selfmedia-debug-bundle@2"
_LEGACY_SCHEMA = "geo-pybrowser/selfmedia-debug-bundle@1"
_PLATFORMS = frozenset({
    "baijiahao", "bilibili", "csdn", "douyin", "douyin_article",
    "eastmoney", "jianshu", "lieju", "netease", "qiehao", "smzdm",
    "sohu", "taojianghu", "tonghuashun", "topnews", "toutiao", "weixin_mp",
    "xiaohongshu", "yidian", "zhihu",
})
_ERROR_CODES = frozenset({
    "login_required", "captcha", "rate_limit", "content_rejected",
    "account_banned", "platform_down", "unsupported", "unknown",
    "format_repair_exhausted", "submit_result_unknown", "cert_unverified",
})
_PHASES = frozenset({
    "navigation", "validation", "authentication", "rate_limit", "title",
    "body", "body_write", "media", "declaration", "pre_submit",
    "result_verification",
})
_CONTROL_CLASSES = frozenset({
    "body_editor", "title_control", "media_control", "tag_control",
    "declaration_control", "submit_control", "authentication",
    "generic_control",
})
_RETRY_SAFETY = frozenset({"safe_before_submit", "manual_action_required", "outcome_unknown"})
_EDITOR_EVIDENCE = frozenset({"none", "single", "ambiguous"})
_TOKEN = re.compile(r"^[A-Za-z_][A-Za-z0-9_.:-]{0,127}$")
_TAG = re.compile(r"^[a-z][a-z0-9:-]{0,63}$")
_METHOD = re.compile(r"^[A-Z]{1,16}$")
_RESOURCE = re.compile(r"^[a-z][a-z0-9_-]{0,31}$")
_CONTENT_LENGTH = re.compile(r"^[0-9]{1,20}$")
_CONSOLE_LINE = re.compile(
    r"^\[([^]]+)] ([A-Za-z0-9_.:-]{1,32}): <redacted>"
    r"(?:  @(https?://[^\s]+):([0-9]+))?$"
)
_ALLOWED_FILES = {
    "manifest.json": 64 << 10, "dom_shape.json": 128 << 10,
    "network.json": 512 << 10, "console.log": 128 << 10,
    "pageerrors.log": 64 << 10, "error.txt": 16 << 10,
}
_MANIFEST_KEYS = {
    "schema", "captured_at", "platform_code", "error_code", "error_detail",
    "failure_phase", "control_class", "exc_type", "driver", "headless",
    "proxy", "page_url", "account", "article", "opts", "counts",
    "network_failures", "frames", "files",
}
_NETWORK_KEYS = {
    "seq", "started", "method", "url", "resource_type", "status",
    "status_text", "request_headers", "response_headers", "from_cache",
    "failure", "duration_ms",
}
_MAX_COUNT = 10_000_000


@dataclass(frozen=True, slots=True)
class ReplayResult:
    bundle: str
    platform_code: str
    error_code: str
    failure_phase: str
    control_class: str
    failure_fingerprint: str
    retry_safety: str
    dry_run: bool
    frame_count: int
    network_event_count: int
    network_failure_count: int
    body_editor_candidate_count: int
    body_editor_evidence: str

    def public_dict(self) -> dict[str, object]:
        platform = _enum_token(self.platform_code, _PLATFORMS, "platform_code")
        error = _enum_token(self.error_code, _ERROR_CODES, "error_code")
        phase = _enum_token(self.failure_phase, _PHASES, "failure_phase")
        control = _enum_token(self.control_class, _CONTROL_CLASSES, "control_class")
        retry_safety = _enum_token(self.retry_safety, _RETRY_SAFETY, "retry_safety")
        evidence = _enum_token(self.body_editor_evidence, _EDITOR_EVIDENCE, "body_editor_evidence")
        bundle = str(self.bundle)
        if not re.fullmatch(r"bundle-[0-9a-f]{16}", bundle):
            raise ValueError("invalid replay result bundle identifier")
        if not isinstance(self.dry_run, bool):
            raise ValueError("invalid replay result dry_run")
        for count in (self.frame_count, self.network_event_count,
                      self.network_failure_count, self.body_editor_candidate_count):
            _count(count, "replay result count")
        result = asdict(self)
        result.update(
            bundle=bundle, platform_code=platform, error_code=error,
            failure_phase=phase, control_class=control,
            failure_fingerprint=f"{platform}:{phase}:{error}:{control}",
            retry_safety=retry_safety, body_editor_evidence=evidence,
        )
        return result


def _fail(label: str) -> ValueError:
    return ValueError(f"invalid debug bundle {label}")


def _exact_dict(value: object, keys: set[str], label: str) -> dict[str, object]:
    if not isinstance(value, dict) or set(value) != keys:
        raise _fail(label)
    return value


def _enum_token(value: object, allowed: frozenset[str], field: str) -> str:
    if not isinstance(value, str):
        raise _fail(field)
    token = value.strip().lower()
    if token not in allowed:
        raise _fail(field)
    return token


def _count(value: object, label: str) -> int:
    if (not isinstance(value, int) or isinstance(value, bool)
            or value < 0 or value > _MAX_COUNT):
        raise _fail(label)
    return value


def _timestamp(value: object, label: str) -> str:
    if not isinstance(value, str):
        raise _fail(label)
    try:
        parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        raise _fail(label) from None
    if parsed.tzinfo is None:
        raise _fail(label)
    return value


def _origin(value: object, label: str) -> str:
    if value == "":
        return ""
    if not isinstance(value, str):
        raise _fail(label)
    try:
        parsed = urlsplit(value)
        port = parsed.port
    except ValueError:
        raise _fail(label) from None
    if (parsed.scheme not in {"http", "https"} or not parsed.hostname
            or parsed.username is not None or parsed.password is not None
            or parsed.path != "" or parsed.query or parsed.fragment
            or (port is not None and not 1 <= port <= 65535)):
        raise _fail(label)
    return value


def _proxy(value: object) -> None:
    if value in {"", "<redacted>"}:
        return
    if not isinstance(value, str):
        raise _fail("proxy")
    candidate = value if "://" in value else f"http://{value}"
    try:
        parsed = urlsplit(candidate)
        port = parsed.port
    except ValueError:
        raise _fail("proxy") from None
    if (parsed.scheme not in {"http", "https", "socks4", "socks5"}
            or not parsed.hostname or parsed.username is not None
            or parsed.password is not None or parsed.path not in {"", "/"}
            or parsed.query or parsed.fragment
            or (port is not None and not 1 <= port <= 65535)):
        raise _fail("proxy")


def _read_bytes(path: Path, label: str, limit: int) -> bytes:
    try:
        if path.is_symlink() or not path.is_file() or path.stat().st_size > limit:
            raise _fail(label)
        data = path.read_bytes()
        data.decode("utf-8")
    except ValueError:
        raise
    except (OSError, UnicodeError):
        raise _fail(label) from None
    if b"\x00" in data:
        raise _fail(label)
    return data


def _bundle_files(root: Path) -> dict[str, bytes]:
    try:
        if root.is_symlink() or not root.is_dir():
            raise _fail("directory")
        entries = list(root.iterdir())
    except OSError:
        raise _fail("directory") from None
    contents: dict[str, bytes] = {}
    for entry in entries:
        if entry.name not in _ALLOWED_FILES:
            raise _fail("file allowlist")
        contents[entry.name] = _read_bytes(entry, entry.name, _ALLOWED_FILES[entry.name])
    if not {"manifest.json", "network.json", "error.txt"} <= contents.keys():
        raise _fail("required files")
    return contents


def _shape(value: object, label: str) -> int:
    shape = _exact_dict(value, {"tags", "editable_count", "iframe_count",
                                "input_count", "button_count"}, label)
    tags = shape["tags"]
    if not isinstance(tags, dict) or len(tags) > 2048:
        raise _fail(label)
    for tag, count in tags.items():
        if not isinstance(tag, str) or not _TAG.fullmatch(tag):
            raise _fail(label)
        _count(count, label)
    for key in ("editable_count", "iframe_count", "input_count", "button_count"):
        _count(shape[key], label)
    return int(shape["editable_count"])


def _safe_headers(value: object) -> None:
    if not isinstance(value, dict) or len(value) > 2:
        raise _fail("headers")
    for key, item in value.items():
        if not isinstance(key, str) or not isinstance(item, str) or len(item) > 256:
            raise _fail("headers")
        if key == "content-length":
            if not _CONTENT_LENGTH.fullmatch(item):
                raise _fail("headers")
        elif key == "content-type":
            if "/" not in item or any(ch in item for ch in "\r\n"):
                raise _fail("headers")
        else:
            raise _fail("headers")


def _network(value: object, expected: int) -> tuple[list[dict[str, object]], int]:
    if not isinstance(value, list) or len(value) != expected or len(value) > 400:
        raise _fail("network data")
    entries: list[dict[str, object]] = []
    seen: set[int] = set()
    failures = 0
    for raw in value:
        item = _exact_dict(raw, _NETWORK_KEYS, "network entry")
        seq = item["seq"]
        if not isinstance(seq, int) or isinstance(seq, bool) or seq < 1 or seq in seen:
            raise _fail("network entry")
        seen.add(seq)
        _timestamp(item["started"], "network timestamp")
        if not isinstance(item["method"], str) or not _METHOD.fullmatch(item["method"]):
            raise _fail("network method")
        _origin(item["url"], "network URL")
        resource = item["resource_type"]
        if resource != "" and (not isinstance(resource, str) or not _RESOURCE.fullmatch(resource)):
            raise _fail("network resource type")
        status = item["status"]
        if status is not None and (not isinstance(status, int) or isinstance(status, bool)
                                   or not 100 <= status <= 599):
            raise _fail("network status")
        if item["status_text"] != "" or not isinstance(item["from_cache"], bool):
            raise _fail("network entry")
        if item["failure"] not in {"", "request_failed"}:
            raise _fail("network failure")
        duration = item["duration_ms"]
        if duration is not None and (not isinstance(duration, int) or isinstance(duration, bool)
                                     or not 0 <= duration <= 86_400_000):
            raise _fail("network duration")
        _safe_headers(item["request_headers"])
        _safe_headers(item["response_headers"])
        if item["failure"] or (isinstance(status, int) and status >= 500):
            failures += 1
        entries.append(item)
    return entries, failures


def _bundle_id(root: Path) -> str:
    digest = hashlib.sha256(root.name.encode("utf-8", "surrogatepass")).hexdigest()[:16]
    return f"bundle-{digest}"


def _editor_evidence(count: int) -> str:
    return "none" if count == 0 else "single" if count == 1 else "ambiguous"


def _retry_safety(error_code: str, dry_run: bool) -> str:
    if error_code in {"unknown", "submit_result_unknown"}:
        return "outcome_unknown"
    return "safe_before_submit" if dry_run else "manual_action_required"


def replay_bundle(path: str | Path) -> ReplayResult:
    """Analyze one sanitized bundle without opening a browser or changing state.

    Real-publish failure bundles are intentionally accepted: offline replay is
    a metadata-only diagnostic stage, not a retry.  Their retry safety remains
    ``manual_action_required`` (or ``outcome_unknown``), so this evidence can
    never authorize another submission.
    """
    unresolved = Path(path)
    if unresolved.is_symlink():
        raise _fail("directory")
    root = unresolved.resolve()
    contents = _bundle_files(root)
    try:
        manifest_raw = json.loads(contents["manifest.json"])
    except (json.JSONDecodeError, UnicodeError):
        raise _fail("manifest") from None
    manifest = _exact_dict(manifest_raw, _MANIFEST_KEYS, "manifest")
    schema = manifest["schema"]
    if schema == _LEGACY_SCHEMA:
        raise ValueError("legacy debug bundle schema is sensitive and cannot be replayed")
    if schema != _SCHEMA:
        raise ValueError("unsupported debug bundle schema")

    platform = _enum_token(manifest["platform_code"], _PLATFORMS, "platform_code")
    error_code = _enum_token(manifest["error_code"], _ERROR_CODES, "error_code")
    phase = _enum_token(manifest["failure_phase"], _PHASES, "failure_phase")
    control = _enum_token(manifest["control_class"], _CONTROL_CLASSES, "control_class")
    if manifest["error_detail"] != "":
        raise _fail("error_detail")
    _timestamp(manifest["captured_at"], "captured_at")
    for key in ("exc_type", "driver"):
        value = manifest[key]
        if value != "" and (not isinstance(value, str) or not _TOKEN.fullmatch(value)):
            raise _fail(key)
    if manifest["headless"] is not None and not isinstance(manifest["headless"], bool):
        raise _fail("headless")
    _proxy(manifest["proxy"])
    _origin(manifest["page_url"], "page_url")

    account = manifest["account"]
    if account is not None:
        account = _exact_dict(account, {"id", "tenant_id", "platform_code"}, "account")
        _count(account["id"], "account")
        _count(account["tenant_id"], "account")
        if _enum_token(account["platform_code"], _PLATFORMS, "account platform") != platform:
            raise _fail("account platform")
    article = manifest["article"]
    if article is not None:
        article = _exact_dict(article, {"id", "inline_image_count", "content_len"}, "article")
        for value in article.values():
            _count(value, "article")
    opts = manifest["opts"]
    if opts is None:
        raise _fail("opts")
    opts = _exact_dict(opts, {"dry_run", "declare_ai_generated", "record_id"}, "opts")
    if not isinstance(opts["dry_run"], bool) or not isinstance(opts["declare_ai_generated"], bool):
        raise _fail("opts")
    _count(opts["record_id"], "opts")
    dry_run = opts["dry_run"]

    counts = _exact_dict(manifest["counts"], {"network", "console", "pageerrors", "frames"}, "counts")
    for value in counts.values():
        _count(value, "counts")
    files = manifest["files"]
    if (not isinstance(files, list) or any(not isinstance(name, str) for name in files)
            or len(files) != len(set(files))
            or sorted(files) != sorted(name for name in contents if name != "manifest.json")):
        raise _fail("file manifest")

    dom_candidates = 0
    if "dom_shape.json" in contents:
        try:
            dom_raw = json.loads(contents["dom_shape.json"])
        except (json.JSONDecodeError, UnicodeError):
            raise _fail("DOM shape") from None
        dom_candidates = _shape(dom_raw, "DOM shape")

    frames = manifest["frames"]
    if not isinstance(frames, list) or len(frames) != counts["frames"] or len(frames) > 12:
        raise _fail("frame metadata")
    frame_candidates = 0
    seen_frames: set[int] = set()
    for raw in frames:
        frame = _exact_dict(raw, {"index", "url", "shape"}, "frame metadata")
        index = frame["index"]
        if not isinstance(index, int) or isinstance(index, bool) or not 0 <= index < 12 or index in seen_frames:
            raise _fail("frame metadata")
        seen_frames.add(index)
        _origin(frame["url"], "frame URL")
        frame_candidates += _shape(frame["shape"], "frame shape")

    try:
        network_raw = json.loads(contents["network.json"])
    except (json.JSONDecodeError, UnicodeError):
        raise _fail("network data") from None
    network, failure_count = _network(network_raw, int(counts["network"]))

    failures = manifest["network_failures"]
    if not isinstance(failures, list) or len(failures) > 40:
        raise _fail("network failures")
    by_seq = {int(item["seq"]): item for item in network}
    for raw in failures:
        failure = _exact_dict(raw, {"seq", "method", "url", "status", "failure"}, "network failure")
        entry = by_seq.get(failure["seq"] if isinstance(failure["seq"], int) else -1)
        if entry is None or any(entry[key] != failure[key] for key in ("method", "url", "status", "failure")):
            raise _fail("network failure")
        if not failure["failure"] and not (isinstance(failure["status"], int) and failure["status"] >= 400):
            raise _fail("network failure")

    expected_error = (
        f"error_code: {manifest['error_code']}\n"
        f"exc_type: {manifest['exc_type']}\n"
        f"page_url: {manifest['page_url']}\n"
    ).encode()
    if contents["error.txt"] != expected_error:
        raise _fail("error metadata")
    if ("console.log" in contents) != (counts["console"] > 0):
        raise _fail("console count")
    if "console.log" in contents:
        lines = contents["console.log"].decode().splitlines()
        if len(lines) != counts["console"] or len(lines) > 500:
            raise _fail("console count")
        for line in lines:
            match = _CONSOLE_LINE.fullmatch(line)
            if match is None:
                raise _fail("console metadata")
            _timestamp(match.group(1), "console timestamp")
            if match.group(2):
                _origin(match.group(2), "console URL")
    if ("pageerrors.log" in contents) != (counts["pageerrors"] > 0):
        raise _fail("page error count")
    if "pageerrors.log" in contents:
        errors = contents["pageerrors.log"].decode().split("\n\n")
        if len(errors) != counts["pageerrors"] or len(errors) > 120:
            raise _fail("page error count")
        if any(not _TOKEN.fullmatch(error) for error in errors):
            raise _fail("page error metadata")

    candidates = dom_candidates + frame_candidates
    return ReplayResult(
        bundle=_bundle_id(root), platform_code=platform, error_code=error_code,
        failure_phase=phase, control_class=control,
        failure_fingerprint=f"{platform}:{phase}:{error_code}:{control}",
        retry_safety=_retry_safety(error_code, dry_run), dry_run=dry_run,
        frame_count=len(frames), network_event_count=len(network),
        network_failure_count=failure_count,
        body_editor_candidate_count=candidates,
        body_editor_evidence=_editor_evidence(candidates),
    )


def replay_tree(root: str | Path) -> list[ReplayResult]:
    results: list[ReplayResult] = []
    for manifest in sorted(Path(root).resolve().rglob("manifest.json")):
        # A storage tree may contain historical @1 captures.  Do not inspect any
        # of their sensitive companion files; direct replay still rejects them.
        try:
            header = json.loads(
                _read_bytes(manifest, "manifest", _ALLOWED_FILES["manifest.json"])
            )
        except (json.JSONDecodeError, UnicodeError):
            raise _fail("manifest") from None
        if isinstance(header, dict) and header.get("schema") == _LEGACY_SCHEMA:
            continue
        results.append(replay_bundle(manifest.parent))
    return results


def public_report(results: Iterable[ReplayResult]) -> str:
    return json.dumps([result.public_dict() for result in results], ensure_ascii=False, indent=2)
