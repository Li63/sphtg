"""顶端新闻账号文章分类的只读发现器。

只读取编辑页 Vue 分类树中的末级分类，不填写文章、不点击分类、不触碰提交控件。
返回完整分类路径作为展示文案，稳定分类 ID 作为保存值。
"""

from __future__ import annotations

import asyncio
import re
from typing import TYPE_CHECKING

from ..errors import ContentRejectedError, PlatformDownError
from . import formkit as fk
from .config_option_result import OptionDiscoveryResult

if TYPE_CHECKING:
    from playwright.async_api import Page


_EDITOR = "https://mp.topnews.cn/#/scriptWrite"
_TITLE = (
    "input[placeholder*='2-35']",
    "input[placeholder*='标题']",
    "textarea[placeholder*='标题']",
)
_SAFE_ID_RE = re.compile(r"^[A-Za-z0-9_.-]{1,64}$")


def clean_topnews_categories(rows: object) -> list[dict[str, str]]:
    """白名单化页面分类树，只保留可保存的末级分类 ID 与可读路径。"""

    if not isinstance(rows, list):
        return []
    out: list[dict[str, str]] = []
    seen: set[str] = set()
    for row in rows[:1000]:
        if not isinstance(row, dict):
            continue
        value = str(row.get("value", "") or "").strip()
        label = " ".join(str(row.get("label", "") or "").split()).strip()
        if value in ("", "0", "-1") or not label or value in seen or _SAFE_ID_RE.fullmatch(value) is None:
            continue
        seen.add(value)
        out.append({"label": label[:120], "value": value})
        if len(out) >= 500:
            break
    return out


async def discover_topnews_options(page: "Page", *, field: str) -> OptionDiscoveryResult:
    if (field or "").strip() != "channel_id":
        raise ContentRejectedError(f"顶端新闻不支持发现发布参数:{field}")
    try:
        await page.goto(_EDITOR, wait_until="commit", timeout=30000)
        try:
            await page.wait_for_load_state("domcontentloaded", timeout=15000)
        except Exception:  # noqa: BLE001 页面资源可能仍在加载，继续等待结构化分类树
            pass
        await asyncio.sleep(1.0)
        await fk.classify_page_block(page)
    except Exception:
        raise

    if await fk.first_locator(page, _TITLE, timeout=20.0) is None:
        await fk.classify_page_block(page)
        raise PlatformDownError("顶端新闻标题框未出现，无法读取文章分类")

    deadline = asyncio.get_event_loop().time() + 20.0
    rows: object = []
    while asyncio.get_event_loop().time() < deadline:
        try:
            result = await page.evaluate(
                """() => {
                  const root = document.querySelector('.selecttree');
                  const vm = root && root.__vue__;
                  if (!vm || !Array.isArray(vm.list) || !vm.list.length) return {ready:false, rows:[]};
                  const rows = [];
                  const walk = (items, parents) => {
                    for (const item of items || []) {
                      const name = String(item && item.name || '').trim();
                      const path = name ? [...parents, name] : parents;
                      const children = Array.isArray(item && item.children) ? item.children : [];
                      if (children.length) {
                        walk(children, path);
                        continue;
                      }
                      const value = String(item && item.id || '').trim();
                      if (value && path.length) rows.push({label:path.join(' > '), value});
                    }
                  };
                  walk(vm.list, []);
                  return {ready:true, rows};
                }"""
            )
        except Exception:  # noqa: BLE001 Vue 分类树尚未挂载，短暂重试只读操作
            result = {}
        if isinstance(result, dict) and result.get("ready"):
            rows = result.get("rows", [])
            break
        await asyncio.sleep(0.4)

    options = clean_topnews_categories(rows)
    if not options:
        raise PlatformDownError("顶端新闻未发现可用的末级文章分类")
    return OptionDiscoveryResult(options=options, applicable=True, required=True)
