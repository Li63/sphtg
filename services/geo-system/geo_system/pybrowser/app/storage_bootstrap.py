"""Origin-scoped browser storage bootstrap for desktop account sessions."""

from __future__ import annotations

import json

from .schemas import Account


def desktop_storage_seed_script(account: Account) -> str:
    """Fill missing saved keys without undoing storage rotated by the platform."""
    origins = [item.model_dump(mode="json") for item in account.cookies.origins]
    primary = account.cookies.primaryOrigin
    if not primary and account.platform_code == "baijiahao":
        # Older Baijiahao bundles predate primaryOrigin. The desktop manifest
        # resolves this same fixed home origin before opening the browser.
        primary = "https://baijiahao.baidu.com"
    payload = json.dumps(
        {
            "primary": primary,
            "origins": origins,
            "ls": account.cookies.localStorage,
            "ss": account.cookies.sessionStorage,
        },
        ensure_ascii=False,
    )
    return (
        "(() => { try { const d=__DATA__; const o=location.origin;"
        "const row=(d.origins||[]).find(x=>x.origin===o);"
        "const ls=row?row.localStorage:(o===d.primary?d.ls:{});"
        "const ss=row?row.sessionStorage:(o===d.primary?d.ss:{});"
        "for(const k in (ls||{}))if(localStorage.getItem(k)===null)localStorage.setItem(k,ls[k]);"
        "for(const k in (ss||{}))if(sessionStorage.getItem(k)===null)sessionStorage.setItem(k,ss[k]);"
        "} catch (_) {} })()"
    ).replace("__DATA__", payload)
