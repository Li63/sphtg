"""Stable, auditable success evidence shared by online publishers.

Real platform identifiers are preferred.  A canonical direct platform URL is
used only when the platform does not expose an identifier that can be parsed
safely; the ``url:`` prefix keeps that fallback explicit in persisted data.
"""

from __future__ import annotations

import json
import re
import sys
from pathlib import Path
from urllib.parse import parse_qs, urlencode, urlsplit, urlunsplit


_CONTRACT_NAME = "selfmedia-success-evidence.json"


def _contract_candidates() -> tuple[Path, ...]:
    candidates: list[Path] = []
    frozen_root = getattr(sys, "_MEIPASS", "")
    if frozen_root:
        candidates.append(Path(frozen_root) / "contracts" / _CONTRACT_NAME)
    candidates.append(
        Path(__file__).resolve().parents[3] / "contracts" / _CONTRACT_NAME
    )
    return tuple(candidates)


def _load_contract() -> tuple[Path, dict]:
    for candidate in _contract_candidates():
        if candidate.is_file():
            return candidate, json.loads(candidate.read_text(encoding="utf-8"))
    searched = ", ".join(str(path) for path in _contract_candidates())
    raise RuntimeError(f"selfmedia success evidence contract missing: {searched}")


_CONTRACT_PATH, _CONTRACT = _load_contract()
if _CONTRACT.get("schema") != "geo/selfmedia-success-evidence@1":
    raise RuntimeError("invalid selfmedia success evidence contract")
_PLATFORM_RULES: dict[str, dict] = _CONTRACT["platforms"]
_PLATFORM_DOMAINS: dict[str, tuple[str, ...]] = {
    code: tuple(str(host).lower() for host in rule["hosts"])
    for code, rule in _PLATFORM_RULES.items()
}

_PLACEHOLDER_IDS = {
    str(value).strip().lower() for value in _CONTRACT["placeholder_ids"]
}


def _is_reliable_post_id(value: str, platform_code: str) -> bool:
    normalized = (value or "").strip()
    policy = _CONTRACT["id_policies"].get(platform_code, {})
    minimum = int(policy.get("min_length", 0))
    maximum = int(policy.get("max_length", 0))
    pattern = str(policy.get("pattern", ""))
    return (
        normalized.lower() not in _PLACEHOLDER_IDS
        and minimum <= len(normalized) <= maximum
        and bool(pattern and re.fullmatch(pattern, normalized))
    )


def _article_route_matches(code: str, path: str, query: dict[str, list[str]], fragment: str) -> bool:
    pairs = [(key, value) for key, values in query.items() for value in values]
    route = path + (("?" + urlencode(sorted(pairs))) if pairs else "")
    if fragment:
        route += "#" + fragment
    pattern = str(_PLATFORM_RULES.get(code, {}).get("route_regex", ""))
    return bool(pattern and re.search(pattern, route, re.I))


def _host_matches(host: str, domains: tuple[str, ...]) -> bool:
    host = host.rstrip(".").lower()
    return host in domains


def canonical_platform_url(platform_code: str, value: str) -> str:
    """Return a canonical, article-specific HTTPS URL for a supported mode."""
    url_policy = _CONTRACT["url_policy"]
    if len(value or "") > int(url_policy["max_length"]):
        return ""
    try:
        parsed = urlsplit(value or "")
        port = parsed.port
    except ValueError:
        return ""
    code = (platform_code or "").strip().lower()
    host = (parsed.hostname or "").rstrip(".").lower()
    if (
        parsed.scheme.lower() != "https"
        or not host
        or parsed.username is not None
        or parsed.password is not None
        or port is not None
        or (parsed.fragment and not bool(url_policy["allow_fragment"]))
        or not _host_matches(host, _PLATFORM_DOMAINS.get(code, ()))
    ):
        return ""
    query = parse_qs(parsed.query, keep_blank_values=True)
    if not _article_route_matches(code, parsed.path or "/", query, parsed.fragment):
        return ""
    if code == "tonghuashun":
        if parsed.path.lower().startswith("/pid_"):
            if "pid" in query or not re.fullmatch(r"/pid_[0-9]{3,40}\.shtml", parsed.path, re.I):
                return ""
        else:
            pids = query.get("pid", [])
            if len(pids) != 1 or not _is_reliable_post_id(pids[0], code):
                return ""
    pairs = []
    for key, values in query.items():
        pairs.extend((key, value) for value in values)
    query = urlencode(sorted(pairs))
    path = parsed.path or "/"
    return urlunsplit(("https", host, path, query, parsed.fragment))


def stable_post_id_from_url(platform_code: str, value: str) -> str:
    """Extract a real platform identifier only from a canonical direct URL."""
    canonical = canonical_platform_url(platform_code, value)
    if not canonical:
        return ""
    code = (platform_code or "").strip().lower()
    if code == "tonghuashun":
        parsed = urlsplit(canonical)
        if parsed.path.lower().startswith("/pid_"):
            match = re.fullmatch(r"/pid_([0-9]{3,40})\.shtml", parsed.path, re.I)
            return match.group(1) if match else ""
        pids = parse_qs(parsed.query, keep_blank_values=True).get("pid", [])
        return pids[0] if len(pids) == 1 else ""
    for pattern in _CONTRACT["url_id_patterns"].get(code, ()):
        match = re.search(str(pattern), canonical, re.I)
        if match:
            return match.group(1)
    return ""


def stable_success_evidence(
    platform_code: str,
    platform_post_id: str,
    published_url: str,
) -> tuple[str, str]:
    """Normalize success evidence or return empty evidence when it is unsafe."""
    canonical_url = canonical_platform_url(platform_code, published_url)
    # Some platform JSON decoders expose booleans through generic ``id`` keys;
    # stringify defensively, then reject their placeholder spellings below.
    reported = str(platform_post_id or "").strip()
    # ``url:`` is a persisted canonical-URL marker, not an ordinary platform
    # ID. Validate it before the per-platform ID policy so an attacker cannot
    # pair marker A with canonical URL B and fall through to B's extracted ID.
    if reported.startswith("url:"):
        expected = "url:" + canonical_url if canonical_url else ""
        if not expected or reported != expected:
            return "", ""
        return reported, canonical_url
    extracted = stable_post_id_from_url(platform_code, canonical_url)
    reliable_reported = _is_reliable_post_id(reported, platform_code)
    if extracted and not _is_reliable_post_id(extracted, platform_code):
        extracted = ""
    if reliable_reported:
        if extracted and reported != extracted:
            # A stable response ID is still sufficient evidence under the OR
            # contract; discard a conflicting URL instead of persisting it.
            return reported, ""
        return reported, canonical_url
    if extracted:
        return extracted, canonical_url
    # Canonical article URLs (notably WeChat links) can legitimately exceed
    # the platform-ID length bound.  The URL has already passed the strict
    # platform-domain and article-route checks above, so preserve it in full.
    fallback = "url:" + canonical_url if canonical_url else ""
    return fallback, canonical_url
