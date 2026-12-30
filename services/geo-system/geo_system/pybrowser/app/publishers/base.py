"""Publisher 抽象基类(对齐 Go platform.Publisher)。阶段5 各平台实现。

公共步骤:登录态校验 → 打开编辑器 → 填标题 → 填正文 → 传封面/插图 → 设置 → 发布 → 抓结果 URL。
铁律:
  - 合成事件优先(抗共享浏览器抢焦点导致的"本地不复现"静默落空)。
  - set_input_files 对隐藏 input(绝不点系统文件框)。
  - 发布判定三套:URL 跳转 / 成功文案 / page.on("response") 监听。
  - 失败归一为 ErrorCode 8 码之一(见 errors.py)。
"""

from __future__ import annotations

import abc
from collections.abc import Awaitable, Callable
from typing import TYPE_CHECKING

from ..schemas import Account, Article, PublishOpts, PublishResult

if TYPE_CHECKING:
    from playwright.async_api import Page

# (step, detail) -> 异步发一条进度;对齐 Go PublishOpts.OnStep。None 时各步 no-op。
# 增量接入:publisher 可选在 publish() 形参里声明 on_step;publish.py 用 inspect.signature
# 探测,只给声明了的 publisher 传钩子,未改造平台照旧不报错。
OnStep = Callable[[str, str], Awaitable[None]]


def desktop_editor_prepared(page: "Page") -> bool:
    """Return whether the desktop coordinator already opened and verified the editor.

    This is an in-process marker on the guarded Page proxy, never page-controlled
    state. Online publishing has no marker and therefore keeps each publisher's
    historical navigation path unchanged.
    """
    return bool(getattr(page, "_geo_desktop_editor_prepared", False))


class Publisher(abc.ABC):
    """一个平台一个实现。构造轻量(每任务一个新实例)。"""

    code: str = ""

    @abc.abstractmethod
    async def publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        """在已注入登录态的 page 上发布一篇文章;on_step 非空时在各阶段起点回报进度。"""

    async def check_health(self, page: "Page", account: Account) -> bool:
        """注 cookie 后判登录态是否仍有效(默认未实现)。"""
        raise NotImplementedError
