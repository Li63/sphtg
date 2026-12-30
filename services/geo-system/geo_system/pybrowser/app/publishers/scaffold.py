"""新接入平台的 publisher 脚手架基类(框架模块,不自注册)。

用途:PythonOnly 平台的浏览器操作只在 Python 实现(无 Go 回落)。在拿到各平台真实登录态、
用 devtest 捕获真实编辑器 DOM 之前,
先用本脚手架把「能跑 devtest 抓 DOM」这一步打通:

  - 默认 publish() 流程:导航到编辑器 URL → (dry_run)留在编辑器供 devtest 全量留档并返回
    dry-run 结果;(--real)调子类 do_publish——未校准的子类会抛 UnsupportedError,
    **绝不在未校准时往平台乱发**(对齐铁律「禁止假站自测当交付」)。

校准流程(每平台)见 DEBUG.md:
  1. 你 viewer 登录该平台 → geoctl export-cookies 导出 cookie;
  2. `python -m app.devtest --platform <code> --cookies ck.json`(dry_run)→ 看 trace.zip/page.html/
     visible-buttons.txt 摸清真实编辑器选择器;
  3. 在该平台模块里实现 do_publish(标题/正文/封面/内嵌图/AI声明/发布),覆盖默认抛错;
  4. dry_run 跑通 → `--real` 真发验证 → 把真实 AuthCookieNames 回填 Go spec.go。

子类约定:
  - 覆盖类属性 code / name / editor_url(进入发文编辑器的入口 URL);
  - 需要先取 token / 跳转入口的(如微信公众号 appmsg token),覆盖 async open_editor();
  - 实现真发时覆盖 async do_publish(),用 browserkit 原语 + 平台特有奇技填编辑器。
"""

from __future__ import annotations

import abc
import asyncio
from typing import TYPE_CHECKING

from ..errors import PlatformDownError, UnsupportedError
from ..logging import get_logger
from ..schemas import Account, Article, PublishOpts, PublishResult
from . import browserkit as bk
from .base import OnStep, Publisher

if TYPE_CHECKING:
    from playwright.async_api import Page

# 整体超时(对齐各平台 publisher 的 5 分钟 ctx)。
_OVERALL_TIMEOUT_S = 300.0


class ScaffoldPublisher(Publisher):
    """新平台 publisher 的共享骨架;子类填 code/name/editor_url + do_publish。"""

    code: str = ""
    name: str = ""
    editor_url: str = ""
    # 进入编辑器后,确认「已就绪可填」的可见元素(css);留空则只等 load。
    ready_selector: str = ""

    def __init__(self) -> None:
        self._log = get_logger(f"publishers.{self.code or 'scaffold'}")

    async def publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        try:
            return await asyncio.wait_for(
                self._run(page, account, article, opts, on_step),
                timeout=_OVERALL_TIMEOUT_S,
            )
        except asyncio.TimeoutError:
            raise PlatformDownError(f"{self.name or self.code}发文超时(>5min)") from None

    async def _run(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        await self._step(on_step, "打开编辑器")
        await self.open_editor(page, account, article)
        if self.ready_selector:
            try:
                await bk.wait_visible(page, "css", self.ready_selector, "", 30.0)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError(
                    f"{self.name or self.code}编辑器未就绪(选择器 {self.ready_selector!r} 未出现)",
                    detail=str(exc),
                ) from exc

        # do_publish 全程执行填充(标题/正文/封面/插图/AI声明),并在内部按 opts.dry_run 决定
        # 「停在最后点发布前」(dry_run)还是「真发」——这样 dry_run 也能完整验证填充逻辑,
        # 与百家号等现有平台的 dry_run 语义一致(填好但不真发)。未实现的子类抛 not_calibrated。
        return await self.do_publish(page, account, article, opts, on_step)

    async def open_editor(self, page: "Page", account: Account, article: Article) -> None:
        """默认导航到 editor_url;需要先取 token/跳转入口的平台覆盖本方法。"""
        if not self.editor_url:
            raise UnsupportedError(f"{self.code} 未配置 editor_url")
        try:
            await page.goto(self.editor_url, wait_until="commit", timeout=30000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError(
                f"打开{self.name or self.code}编辑器失败", detail=str(exc)
            ) from exc
        # SPA 常在导航后再客户端重定向;容忍 load 报错,真正就绪以 ready_selector 为准。
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass

    @abc.abstractmethod
    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        """真实发布(填标题/正文/封面/内嵌图/AI声明 → 点发布 → 抓链接)。

        未校准的子类应抛 UnsupportedError(经 not_calibrated()),绝不在未校准时往平台乱发。
        """

    # ── 子类辅助 ─────────────────────────────────────────────────────────────
    def not_calibrated(self) -> "UnsupportedError":
        """未校准真发的统一报错(do_publish 占位返回)。"""
        return UnsupportedError(
            f"{self.name or self.code} 真实发布尚未校准:请先用 devtest dry_run 捕获真实编辑器 DOM 后实现 do_publish"
        )

    async def maybe_declare_ai(
        self, page: "Page", opts: PublishOpts, on_step: "OnStep | None" = None
    ) -> None:
        """按 opts.declare_ai_generated 勾选「AI 生成」声明(best-effort,绝不抛错挡发文)。

        默认用 browserkit 通用兜底;平台有精确控件时覆盖本方法。"""
        if not opts.declare_ai_generated:
            return
        res = await bk.try_declare_ai_generated(page)
        self._log.info("AI 声明勾选", extra={"fields": {"platform": self.code, "result": res}})
        await self._step(on_step, f"AI 生成声明:{res}")

    async def _step(self, on_step: "OnStep | None", msg: str) -> None:
        if on_step is not None:
            try:
                await on_step(msg, "")
            except Exception:  # noqa: BLE001 进度回报失败绝不阻断发文
                pass
