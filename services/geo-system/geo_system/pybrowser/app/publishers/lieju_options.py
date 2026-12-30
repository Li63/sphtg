"""列举网账号发布参数的只读发现器。

只读取城市/栏目链接和发布页 select option；不会填写正文、联系人、电话、地址，也不会触碰
提交控件。列举网仍使用 GBK/GB18030 页面，调用方必须用 ``no_init_scripts`` 浏览器上下文。
"""

from __future__ import annotations

import asyncio
import re
from typing import TYPE_CHECKING
from urllib.parse import urlparse

from ..errors import ContentRejectedError, LoginRequiredError, PlatformDownError
from ..schemas import CookieBundle
from . import formkit as fk
from .config_option_result import OptionDiscoveryResult

if TYPE_CHECKING:
    from playwright.async_api import Page


_ROOT = "https://www.lieju.com/"
_MEMBER = "https://www.lieju.com/member/"
_POST_ROOT = "https://post.lieju.com/"
# 真站“切换城市”需要携带一个已存在的末级栏目；245=装修建材，仅用来展开城市列表，
# 返回值仍只取城市链接第一段，不把该栏目写入账号配置。
_CITY_SWITCH = "https://www.lieju.com/city.php?post=245"
_ZONE = ("#atc_zone_id", "select[name='atc_zone_id']")
_STREET = ("#atc_street_id", "select[name='atc_street_id']")
_LEIBIE = ("#atc_leibie", "select[name='atc_leibie']", "select[name='postdb[leibie]']")
_ALLOWED_FIELDS = {"city_code", "category_code", "zone_id", "street_id", "leibie"}
_NUMERIC_FIELDS = {"city_code", "category_code", "zone_id", "street_id"}
_CODE_RE = re.compile(r"^[0-9]+$")
_SAFE_VALUE_RE = re.compile(r"^[\w.-]{1,64}$", re.UNICODE)
_CONTROL_RE = re.compile(r"[\x00-\x1f\x7f]+")


def validate_discovery_codes(
    field: str,
    *,
    city_code: str = "",
    category_code: str = "",
    zone_id: str = "",
) -> tuple[str, str, str, str]:
    """校验字段依赖并返回归一值；URL 只由数字代码拼接，杜绝开放跳转。"""
    field = (field or "").strip()
    if field not in _ALLOWED_FIELDS:
        raise ContentRejectedError(f"列举网不支持发现发布参数:{field}")

    values = {
        "city_code": (city_code or "").strip(),
        "category_code": (category_code or "").strip(),
        "zone_id": (zone_id or "").strip(),
    }
    required: tuple[str, ...]
    if field == "category_code":
        required = ("city_code",)
    elif field in ("zone_id", "leibie"):
        required = ("city_code", "category_code")
    elif field == "street_id":
        required = ("city_code", "category_code", "zone_id")
    else:
        required = ()
    for key in required:
        value = values[key]
        if not value:
            raise ContentRejectedError(f"发现{field}前必须先选择{key}")
        if _CODE_RE.fullmatch(value) is None:
            raise ContentRejectedError(f"列举网发布参数 {key} 只能填写数字代码")
    return field, values["city_code"], values["category_code"], values["zone_id"]


def normalize_legacy_label(value: object) -> str:
    """清洗 option 文案，并修复可逆的 GBK/GB18030→Latin-1 错解。"""
    label = _CONTROL_RE.sub(" ", str(value or "")).strip()
    label = " ".join(label.split())
    if not label:
        return ""
    # Chromium 在 no-init 模式通常会按响应 charset 正确解码；此分支仅修复代理把字节
    # 错标成 Latin-1 的可逆情况。包含 replacement character 的不可逆文本不对外返回。
    if "\ufffd" in label:
        return ""
    if not re.search(r"[\u3400-\u9fff]", label) and any(0x80 <= ord(ch) <= 0xFF for ch in label):
        try:
            repaired = label.encode("latin1").decode("gb18030").strip()
            if repaired and "\ufffd" not in repaired:
                label = repaired
        except (UnicodeEncodeError, UnicodeDecodeError):
            pass
    return label[:80]


def clean_options(rows: object, *, numeric: bool) -> list[dict[str, str]]:
    """把页面返回的最小 option 行白名单化；不接受任意 DOM/HTML 字段。"""
    if not isinstance(rows, list):
        return []
    out: list[dict[str, str]] = []
    seen: set[str] = set()
    for row in rows[:1000]:
        if not isinstance(row, dict):
            continue
        value = str(row.get("value", "") or "").strip()
        if not value or value in seen:
            continue
        if numeric:
            if _CODE_RE.fullmatch(value) is None or value in ("0", "-1"):
                continue
        elif _SAFE_VALUE_RE.fullmatch(value) is None:
            continue
        label = normalize_legacy_label(row.get("label", "")) or value
        if any(word in label for word in ("请选择", "选择地区", "选择分类")):
            continue
        seen.add(value)
        out.append({"label": label, "value": value})
        if len(out) >= 500:
            break
    return out


def _candidate_urls(field: str, city_code: str, category_code: str) -> tuple[str, ...]:
    if field == "city_code":
        return (_CITY_SWITCH, _ROOT, _MEMBER, _POST_ROOT)
    if field == "category_code":
        return (_POST_ROOT, f"{_POST_ROOT}{city_code}/", _MEMBER)
    return (f"{_POST_ROOT}{city_code}/{category_code}/",)


async def _restore_storage_after_navigation(
    page: "Page",
    bundle: CookieBundle,
    restored_origins: set[str],
) -> None:
    """导航完成后写 Storage，再 reload 让页面启动代码读取；绝不使用 add_init_script。"""
    local = dict(bundle.localStorage or {})
    session = dict(bundle.sessionStorage or {})
    if not local and not session:
        return
    try:
        origin = str(await page.evaluate("() => location.origin") or "")
    except Exception:  # noqa: BLE001
        return
    if not origin or origin in restored_origins:
        return
    restored_origins.add(origin)
    try:
        await page.evaluate(
            """data => {
              try { for (const [k,v] of Object.entries(data.local || {})) localStorage.setItem(k, String(v)); } catch (_) {}
              try { for (const [k,v] of Object.entries(data.session || {})) sessionStorage.setItem(k, String(v)); } catch (_) {}
            }""",
            {"local": local, "session": session},
        )
        await page.reload(wait_until="domcontentloaded", timeout=20000)
    except Exception:  # noqa: BLE001 Storage 是补充登录态；Cookie 已注入，恢复失败继续只读发现
        return


async def _navigate(page: "Page", url: str, bundle: CookieBundle, restored_origins: set[str]) -> None:
    try:
        # 旧站第三方资源经常让 domcontentloaded/load 长时间不结束；commit 已足以证明主文档
        # 建立，后续再尽力等 DOM。不能因无关资源挂起把实际已渲染的选项误报 platform_down。
        await page.goto(url, wait_until="commit", timeout=30000)
    except Exception as exc:  # noqa: BLE001
        raise PlatformDownError("打开列举网配置来源页面失败") from exc
    try:
        await page.wait_for_load_state("domcontentloaded", timeout=8000)
    except Exception:  # noqa: BLE001 DOM 可能已经可查询，继续走结构化 selector
        pass
    await _restore_storage_after_navigation(page, bundle, restored_origins)
    # city.php 可能先落 WAF/JS 跳转页；给最终 URL 和 DOM 一个短稳定窗口，但不读取或记录 HTML。
    try:
        await page.wait_for_load_state("load", timeout=3000)
    except Exception:  # noqa: BLE001 部分旧页面资源长期 pending，DOM 可用即可
        pass
    await asyncio.sleep(0.75)
    host = (urlparse(str(getattr(page, "url", "") or "")).hostname or "").lower()
    if host and host not in ("www.lieju.com", "lieju.com", "post.lieju.com"):
        raise PlatformDownError("列举网配置来源页面发生异常跳转")


async def _extract_dom_state(
    page: "Page",
    field: str,
    city_code: str,
) -> tuple[list[dict], bool]:
    """页面内只提取 option/link 的 label/value，不读取 input value 或 outerHTML。"""
    try:
        rows = await page.evaluate(
            r"""args => {
              const out = [];
              const add = (label, value) => out.push({label: String(label || ''), value: String(value || '')});
              const field = args.field;
              let selectors = [];
              if (field === 'city_code') selectors = ['select[id*=city i]', 'select[name*=city i]', 'select[id*=chengshi i]', 'select[name*=chengshi i]'];
              if (field === 'category_code') selectors = ['select[id*=category i]', 'select[name*=category i]', 'select[id*=cate i]', 'select[name*=cate i]', 'select[id*=fenlei i]', 'select[name*=fenlei i]'];
              if (field === 'zone_id') selectors = ['#atc_zone_id', "select[name='atc_zone_id']"];
              if (field === 'street_id') selectors = ['#atc_street_id', "select[name='atc_street_id']"];
              if (field === 'leibie') selectors = ['#atc_leibie', "select[name='atc_leibie']", "select[name='postdb[leibie]']"];
              let present = field === 'city_code' || field === 'category_code';
              if (field === 'leibie') {
                present = Array.from(document.querySelectorAll('label,th,td,.form-label'))
                  .some(node => /^(子类别|类别)[:：]?$/.test(String(node.textContent || '').trim()));
              }
              for (const selector of selectors) {
                for (const select of document.querySelectorAll(selector)) {
                  present = true;
                  for (const option of select.options || []) add(option.textContent, option.value);
                }
              }
              if (field === 'city_code' || field === 'category_code') {
                for (const link of document.querySelectorAll('a[href]')) {
                  let url;
                  try { url = new URL(link.href, location.href); } catch (_) { continue; }
                  if (url.hostname !== 'post.lieju.com') continue;
                  const parts = url.pathname.split('/').filter(Boolean);
                  if (field === 'city_code' && parts.length >= 1 && /^\d+$/.test(parts[0])) add(link.textContent, parts[0]);
                  if (field === 'category_code' && parts.length >= 2 && (parts[0] === '0' || parts[0] === args.city) && /^\d+$/.test(parts[1])) add(link.textContent, parts[1]);
                }
                const dataKey = field === 'city_code' ? 'cityId' : 'categoryId';
                for (const node of document.querySelectorAll(field === 'city_code' ? '[data-city-id]' : '[data-category-id]')) {
                  add(node.textContent, node.dataset[dataKey]);
                }
              }
              return {rows: out.slice(0, 1000), present};
            }""",
            {"field": field, "city": city_code},
        )
    except Exception as exc:  # noqa: BLE001
        raise PlatformDownError("读取列举网配置选项失败") from exc
    if not isinstance(rows, dict):
        return [], False
    values = rows.get("rows", [])
    return (values if isinstance(values, list) else []), bool(rows.get("present"))


async def _wait_for_control(page: "Page", selectors: tuple[str, ...], *, timeout: float = 6.0) -> bool:
    """等待延迟挂载的可选 select；超时只表示控件不存在，不等于平台故障。"""

    deadline = asyncio.get_event_loop().time() + timeout
    while asyncio.get_event_loop().time() < deadline:
        try:
            if await page.evaluate(
                "selectors => selectors.some(selector => document.querySelector(selector))",
                list(selectors),
            ):
                return True
        except Exception:  # noqa: BLE001 页面仍在替换旧站 DOM，短暂重试
            pass
        await asyncio.sleep(0.25)
    return False


async def discover_lieju_options(
    page: "Page",
    bundle: CookieBundle,
    *,
    field: str,
    city_code: str = "",
    category_code: str = "",
    zone_id: str = "",
) -> OptionDiscoveryResult:
    field, city_code, category_code, zone_id = validate_discovery_codes(
        field,
        city_code=city_code,
        category_code=category_code,
        zone_id=zone_id,
    )
    restored_origins: set[str] = set()
    found: list[dict] = []
    for url in _candidate_urls(field, city_code, category_code):
        await _navigate(page, url, bundle, restored_origins)
        # 发布表单字段只能在登录态下读取；严格复用 publisher 的“安全退出”信号。
        if field in ("zone_id", "street_id", "leibie"):
            if await fk.first_locator(page, ("a[href*='action=quit']",), timeout=3.0) is None:
                raise LoginRequiredError("列举网登录态已失效")
        if field == "street_id":
            await fk.choose_value(page, _ZONE, zone_id, label="区域")
            try:
                await page.wait_for_function(
                    """() => Array.from(document.querySelectorAll("#atc_street_id option,select[name='atc_street_id'] option"))
                      .some(o => String(o.value || '').trim() && !['0','-1'].includes(String(o.value)))""",
                    timeout=5000,
                )
            except Exception:  # noqa: BLE001 某些区域无街道，按空列表返回
                pass
        if field == "leibie":
            await _wait_for_control(page, _LEIBIE)
        rows, present = await _extract_dom_state(page, field, city_code)
        found.extend(rows)
        options = clean_options(found, numeric=field in _NUMERIC_FIELDS)
        if options:
            return OptionDiscoveryResult(
                options=options,
                applicable=True,
                required=field == "leibie",
            )

        if field == "leibie" and present:
            # 控件已经出现却没有任何可选值，通常是旧站联动脚本尚未完成或失败。
            # 不能把它伪装成“该栏目无需子类别”，否则门户会保存缺失配置并进入发布队列。
            try:
                await page.wait_for_function(
                    """() => Array.from(document.querySelectorAll(
                      "#atc_leibie option,select[name='atc_leibie'] option,select[name='postdb[leibie]'] option"
                    )).some(o => String(o.value || '').trim() && !['0','-1'].includes(String(o.value)))""",
                    timeout=8000,
                )
            except Exception as exc:  # noqa: BLE001 控件存在但未加载出值是明确的发现失败
                raise PlatformDownError("列举网子类别控件已出现，但选项加载失败") from exc
            rows, _ = await _extract_dom_state(page, field, city_code)
            options = clean_options(rows, numeric=False)
            if options:
                return OptionDiscoveryResult(options=options, applicable=True, required=True)
            raise PlatformDownError("列举网子类别控件已出现，但没有可用选项")

        if field in ("street_id", "leibie"):
            return OptionDiscoveryResult(options=[], applicable=present, required=False)

    raise PlatformDownError(f"列举网未发现可用的{field}选项")
