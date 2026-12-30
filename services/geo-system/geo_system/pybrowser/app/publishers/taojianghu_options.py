"""淘江湖账号商品分类的只读发现器。"""

from __future__ import annotations

import re
from typing import TYPE_CHECKING

from ..errors import ContentRejectedError, PlatformDownError
from ..schemas import Account, Article
from .config_option_result import OptionDiscoveryResult
from .taojianghu import TaojianghuPublisher, practical_category_options

if TYPE_CHECKING:
    from playwright.async_api import Page


_TOPIC_RE = re.compile(r"^[0-9]{1,18}$")


async def discover_taojianghu_options(
    page: "Page",
    account: Account,
    *,
    field: str,
    topic_id: str,
) -> OptionDiscoveryResult:
    if (field or "").strip() != "category_code":
        raise ContentRejectedError(f"淘江湖不支持发现发布参数:{field}")
    topic_id = (topic_id or "").strip()
    if _TOPIC_RE.fullmatch(topic_id) is None:
        raise ContentRejectedError("读取淘江湖商品分类前必须先选择目标板块")

    extra_config = dict(account.extra_config or {})
    extra_config["topic_id"] = topic_id
    probe_account = account.model_copy(update={"extra_config": extra_config})
    publisher = TaojianghuPublisher()
    await publisher.open_editor(page, probe_account, Article(title="发布参数只读发现"))
    options = await publisher._discover_category_options(page)
    # 「实用经验」的 tagCode/中文名已经过真站发布与回读验收。编辑器偶发卡在
    # SkeletonScreen 时下拉虽然不可展开，但真实发布路径仍会在正文初始化后使用同一
    # 组稳定 code。此时向配置页返回已验收集合，避免用户只能手填内部代码。
    if not options and topic_id == "122601":
        options = practical_category_options()
    if not options:
        raise PlatformDownError("淘江湖当前板块未发现可用商品分类")
    return OptionDiscoveryResult(options=options, applicable=True, required=True)
