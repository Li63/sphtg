"""Offline desktop-login contract matrix.

Each platform exercises the candidate path without a browser or network:
read-only login detection followed by bundle collection.  Set
``GEO_DESKTOP_PLATFORM_CASE`` to run exactly one platform in an isolated
pytest process; an unknown code is a collection error rather than an empty,
falsely-green run.
"""

from __future__ import annotations

import asyncio
import copy
import json
import os
from pathlib import Path
from urllib.parse import urlsplit

import pytest

from app.login_service import LoginOpenParams, LoginService, LoginSession
from app.prober import detect_logged_in_by_rule, parse_rule
from app.schemas import Cookie, CookieBundle, OriginStorage


_REPO_ROOT = Path(__file__).resolve().parents[3]
_CONTRACT_PATH = _REPO_ROOT / "contracts" / "desktop-login-platform-cases.json"
_DETECTION_MODES = {"cookie_any", "cookie_groups", "login_rule"}


def _load_cases() -> list[dict[str, str]]:
    payload = json.loads(_CONTRACT_PATH.read_text(encoding="utf-8"))
    assert payload["schema"] == "geo/desktop-login-platform-cases@1"

    cases: list[dict[str, str]] = []
    for kind in ("selfmedia", "metric"):
        for raw in payload[kind]:
            cases.append(
                {
                    "kind": kind,
                    "code": str(raw["code"]),
                    "detection": str(raw["detection"]),
                }
            )

    codes = [case["code"] for case in cases]
    assert len(cases) == 28
    assert len(set(codes)) == 28
    assert sum(case["kind"] == "selfmedia" for case in cases) == 20
    assert sum(case["kind"] == "metric" for case in cases) == 8
    assert {case["detection"] for case in cases} <= _DETECTION_MODES
    return cases


def _manifest_field(manifest: dict, name: str):
    if name in manifest:
        return manifest[name]
    camel = name.split("_")[0] + "".join(
        part[:1].upper() + part[1:] for part in name.split("_")[1:]
    )
    return manifest.get(camel)


def _string_list_field(manifest: dict, name: str, code: str) -> list[str]:
    raw = _manifest_field(manifest, name)
    if raw is None:
        return []
    if not isinstance(raw, list) or any(
        not isinstance(item, str) or not item.strip() for item in raw
    ):
        raise pytest.UsageError(f"{code} has invalid {name}")
    return list(raw)


def _string_groups_field(manifest: dict, name: str, code: str) -> list[list[str]]:
    raw = _manifest_field(manifest, name)
    if raw is None:
        return []
    if not isinstance(raw, list) or any(
        not isinstance(group, list)
        or not group
        or any(not isinstance(item, str) or not item.strip() for item in group)
        for group in raw
    ):
        raise pytest.UsageError(f"{code} has invalid {name}")
    return [list(group) for group in raw]


def _origin(url: str) -> str:
    parsed = urlsplit(url)
    return f"{parsed.scheme}://{parsed.netloc}"


def _load_production_manifests(cases: list[dict[str, str]]) -> dict[str, dict]:
    raw_path = os.environ.get("GEO_DESKTOP_MANIFESTS_PATH", "").strip()
    if not raw_path:
        pytest.skip(
            "desktop platform matrix requires production manifest export",
            allow_module_level=True,
        )
    path = Path(raw_path)
    if not path.is_file():
        raise pytest.UsageError(f"production manifest export does not exist: {path}")
    payload = json.loads(path.read_text(encoding="utf-8"))
    if isinstance(payload, list):
        items = payload
    elif isinstance(payload, dict) and "manifests" in payload:
        if payload.get("schema") != "geo/desktop-login-manifests@1":
            raise pytest.UsageError("production manifest export has an invalid schema")
        items = payload["manifests"]
        if not isinstance(items, list):
            raise pytest.UsageError("production manifest export manifests must be an array")
    elif isinstance(payload, dict):
        items = []
        for kind in ("selfmedia", "metric"):
            section = payload.get(kind, [])
            if not isinstance(section, list):
                raise pytest.UsageError(f"manifest export {kind!r} must be an array")
            for raw in section:
                item = dict(raw)
                item.setdefault("kind", kind)
                items.append(item)
    else:
        raise pytest.UsageError("production manifest export must be an array or kind map")

    expected = {(case["kind"], case["code"]) for case in cases}
    manifests: dict[str, dict] = {}
    seen: set[tuple[str, str]] = set()
    for raw in items:
        if not isinstance(raw, dict):
            raise pytest.UsageError("production manifest entries must be objects")
        kind = _manifest_field(raw, "kind")
        code = _manifest_field(raw, "platform_code")
        if not isinstance(kind, str) or not isinstance(code, str):
            raise pytest.UsageError("production manifest kind/platform_code must be strings")
        key = (kind, code)
        if key in seen:
            raise pytest.UsageError(f"duplicate production manifest {kind}/{code}")
        seen.add(key)
        manifests[code] = raw
    if seen != expected:
        missing = sorted(expected - seen)
        extra = sorted(seen - expected)
        raise pytest.UsageError(
            f"production manifest set differs from contract; missing={missing!r} extra={extra!r}"
        )
    return manifests


def _normalize_login_rule(raw) -> dict:
    if raw in (None, "", {}):
        return {}
    if isinstance(raw, str):
        raw = json.loads(raw)
    if not isinstance(raw, dict):
        raise pytest.UsageError("login_rule must be a JSON object")
    return raw


def _validated_case(case: dict[str, str], manifest: dict) -> dict:
    auth_names = _string_list_field(manifest, "auth_cookie_names", case["code"])
    auth_groups = _string_groups_field(
        manifest, "auth_cookie_groups", case["code"]
    )
    required_names = _string_list_field(
        manifest, "required_cookie_names", case["code"]
    )
    login_rule = _normalize_login_rule(_manifest_field(manifest, "login_rule"))
    login_url = _manifest_field(manifest, "login_url")
    home_url = _manifest_field(manifest, "home_url")
    allowed_origins = _string_list_field(
        manifest, "allowed_origins", case["code"]
    )
    if not isinstance(login_url, str) or not isinstance(home_url, str):
        raise pytest.UsageError(f"{case['code']} has invalid login/home URL fields")
    if not login_url or not home_url or not allowed_origins:
        raise pytest.UsageError(f"{case['code']} has an incomplete production manifest")
    for target in (login_url, home_url):
        parsed = urlsplit(target)
        if parsed.scheme != "https" or not parsed.hostname:
            raise pytest.UsageError(f"{case['code']} has an invalid HTTPS target URL")
        if _origin(target) not in allowed_origins:
            raise pytest.UsageError(
                f"{case['code']} target origin {_origin(target)!r} is not allowed"
            )

    detection = (
        "cookie_groups"
        if auth_groups
        else "cookie_any"
        if auth_names
        else "login_rule"
        if login_rule
        else ""
    )
    if detection != case["detection"]:
        raise pytest.UsageError(
            f"{case['code']} production detection={detection!r}, "
            f"contract={case['detection']!r}"
        )
    if login_rule and (auth_names or auth_groups):
        raise pytest.UsageError(
            f"{case['code']} mixes cookie and login_rule detection"
        )
    parsed_rule = parse_rule(login_rule) if login_rule else None
    if parsed_rule is not None:
        if parsed_rule.platform_code != case["code"]:
            raise pytest.UsageError(
                f"{case['code']} login_rule platform_code={parsed_rule.platform_code!r}"
            )
        if parsed_rule.login_check.is_empty() and not parsed_rule.logged_in_check_js.strip():
            raise pytest.UsageError(f"{case['code']} login_rule has no usable detector")

    return {
        **case,
        "login_url": login_url,
        "home_url": home_url,
        "allowed_origins": allowed_origins,
        "auth_names": auth_names,
        "auth_groups": auth_groups,
        "required_names": required_names,
        "login_rule": login_rule,
        "parsed_rule": parsed_rule,
    }


_CONTRACT_CASES = _load_cases()
_PRODUCTION_MANIFESTS = _load_production_manifests(_CONTRACT_CASES)
_ALL_CASES = [
    _validated_case(case, _PRODUCTION_MANIFESTS[case["code"]])
    for case in _CONTRACT_CASES
]
_CASE_FILTER = os.environ.get("GEO_DESKTOP_PLATFORM_CASE", "").strip()
if _CASE_FILTER:
    _SELECTED_CASES = [case for case in _ALL_CASES if case["code"] == _CASE_FILTER]
    if not _SELECTED_CASES:
        raise pytest.UsageError(
            f"unknown GEO_DESKTOP_PLATFORM_CASE={_CASE_FILTER!r}; "
            f"expected one of {sorted(case['code'] for case in _ALL_CASES)!r}"
        )
else:
    _SELECTED_CASES = _ALL_CASES


class _Context:
    def __init__(self, bundle: CookieBundle):
        self._bundle = bundle

    async def cookies(self):
        return [cookie.model_dump() for cookie in self._bundle.cookies]


class _Page:
    def __init__(
        self,
        bundle: CookieBundle,
        *,
        rule_logged_in: bool,
        login_url: str,
        home_url: str,
        parsed_rule,
    ):
        self.bundle = bundle
        self.context = _Context(bundle)
        self.rule_logged_in = rule_logged_in
        self.url = home_url if rule_logged_in else login_url
        checks = getattr(parsed_rule, "login_check", None)
        rules = [
            *(getattr(checks, "all_of", []) or []),
            *(getattr(checks, "any_of", []) or []),
        ]
        self.no_text_probes = {
            tuple(rule.texts)
            for rule in rules
            if getattr(rule, "kind", "") == "no_text"
        }

    def is_closed(self) -> bool:
        return False

    async def evaluate(self, script):
        if script == "location.href":
            return self.url
        if "var targets=" in script:
            encoded = script.split("var targets=", 1)[1].split(".map(", 1)[0]
            targets = tuple(json.loads(encoded))
            is_no_text_probe = targets in self.no_text_probes
            return not self.rule_logged_in if is_no_text_probe else self.rule_logged_in
        if "var sels=" in script:
            return self.rule_logged_in
        return self.rule_logged_in


def _cookie(name: str, domain: str, *, value: str | None = None) -> Cookie:
    return Cookie(
        name=name,
        value=f"test-{name}" if value is None else value,
        domain=domain,
        path="/",
    )


def _scenario(case: dict[str, str], variant: str):
    code = case["code"]
    mode = case["detection"]
    auth_names = case["auth_names"]
    auth_groups = case["auth_groups"]
    required_names = case["required_names"]
    rule = case["login_rule"]
    rule_logged_in = False
    primary_origin = _origin(case["home_url"] or case["login_url"])
    cookie_domain = urlsplit(primary_origin).hostname or ""

    if mode == "cookie_any":
        complete_names = list(dict.fromkeys([*auth_names, *required_names]))
        if variant == "complete":
            bundle = CookieBundle(
                primaryOrigin=primary_origin,
                cookies=[_cookie(name, cookie_domain) for name in complete_names],
            )
        elif variant == "partial":
            if required_names:
                missing = required_names[-1]
                bundle = CookieBundle(
                    primaryOrigin=primary_origin,
                    cookies=[
                        _cookie(name, cookie_domain)
                        for name in complete_names
                        if name != missing
                    ],
                )
            else:
                bundle = CookieBundle(
                    primaryOrigin=primary_origin,
                    cookies=[
                        _cookie(auth_names[0], cookie_domain, value=""),
                        _cookie("anonymous_bootstrap", cookie_domain),
                    ],
                )
        else:
            bundle = CookieBundle(
                primaryOrigin=primary_origin,
                cookies=[_cookie("anonymous_bootstrap", cookie_domain)],
            )
    elif mode == "cookie_groups":
        complete_names = list(
            dict.fromkeys(
                [
                    *(auth_names[:1]),
                    *(group[0] for group in auth_groups),
                    *required_names,
                ]
            )
        )
        if variant == "complete":
            bundle = CookieBundle(
                primaryOrigin=primary_origin,
                cookies=[_cookie(name, cookie_domain) for name in complete_names],
            )
        elif variant == "partial":
            missing_group = set(auth_groups[-1])
            bundle = CookieBundle(
                primaryOrigin=primary_origin,
                cookies=[
                    _cookie(name, cookie_domain)
                    for name in complete_names
                    if name not in missing_group
                ],
            )
        else:
            bundle = CookieBundle(
                primaryOrigin=primary_origin,
                cookies=[_cookie("anonymous_bootstrap", cookie_domain)],
            )
    else:
        rule_logged_in = variant in {"complete", "partial"}
        if variant == "complete":
            bundle = CookieBundle(
                primaryOrigin=primary_origin,
                localStorage={"access_token": f"test-{code}-token"},
                origins=[
                    OriginStorage(
                        origin=primary_origin,
                        localStorage={"access_token": f"test-{code}-token"},
                    )
                ],
            )
        elif variant == "partial":
            # The DOM can look authenticated while no transferable credential
            # exists. Collection must remain incomplete.
            bundle = CookieBundle()
        else:
            bundle = CookieBundle(
                primaryOrigin=primary_origin,
                cookies=[_cookie("anonymous_bootstrap", cookie_domain)],
            )

    return {
        "bundle": bundle,
        "rule": rule,
        "rule_logged_in": rule_logged_in,
        "auth_names": auth_names,
        "auth_groups": auth_groups,
        "required_names": required_names,
        "primary_origin": primary_origin,
    }


async def _candidate_completes(case: dict[str, str], variant: str) -> bool:
    scenario = _scenario(case, variant)
    page = _Page(
        scenario["bundle"],
        rule_logged_in=scenario["rule_logged_in"],
        login_url=case["login_url"],
        home_url=case["home_url"],
        parsed_rule=case["parsed_rule"],
    )

    async def collect_bundle(_page, _home_url):
        return copy.deepcopy(_page.bundle)

    service = LoginService(
        bundle_collector=collect_bundle,
        allow_probe=False,
        stable_login_detection=True,
        collect_account_name=False,
    )
    req = LoginOpenParams(
        platform_code=case["code"],
        login_url=case["login_url"],
        home_url=case["home_url"],
        allowed_origins=case["allowed_origins"],
        auth_cookie_names=scenario["auth_names"],
        auth_cookie_groups=scenario["auth_groups"],
        required_cookie_names=scenario["required_names"],
        rule=scenario["rule"],
    )
    assert req.login_url == case["login_url"]
    assert req.home_url == case["home_url"]
    assert req.allowed_origins == case["allowed_origins"]
    assert req.auth_cookie_names == case["auth_names"]
    assert req.auth_cookie_groups == case["auth_groups"]
    assert req.required_cookie_names == case["required_names"]
    assert req.rule == case["login_rule"]
    session = LoginSession(
        session_id=f"{case['code']}-{variant}",
        req=req,
        account_id=-1,
        page=page,
        allow_probe=False,
        stable_login_detection=True,
    )
    if scenario["rule"]:
        session.rule = case["parsed_rule"]
    service.sessions[session.session_id] = session

    if scenario["rule"]:
        # Production metric login stability is advanced only by the background
        # passive detector.  ``status`` is intentionally a pure read so rapid
        # client polling cannot turn one transient guest-shell frame into three
        # stable observations.  This offline matrix has no background task, so
        # explicitly model its three consecutive read-only rule samples before
        # checking the public status/collect contract.
        for _ in range(3):
            if await detect_logged_in_by_rule(page, session.rule):
                session.login_detection_streak += 1
            else:
                session.login_detection_streak = 0
        session.probe_done = session.login_detection_streak >= 3

    status = None
    for _ in range(3):
        status = await service.status(session.session_id)
    assert status is not None
    if not status.logged_in:
        return False
    result = await service.collect(session.session_id)
    return result.complete


@pytest.mark.parametrize(
    "case",
    _SELECTED_CASES,
    ids=[case["code"] for case in _SELECTED_CASES],
)
def test_desktop_platform_login_candidate_matrix(case):
    assert asyncio.run(_candidate_completes(case, "complete"))
    assert not asyncio.run(_candidate_completes(case, "anonymous"))
    assert not asyncio.run(_candidate_completes(case, "partial"))
