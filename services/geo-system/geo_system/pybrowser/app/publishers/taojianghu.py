"""淘江湖(淘宝论坛)帖子发布器。

按固定末级 topic_id 进入板块，帖子正文使用论坛富文本；话题标签自动取文章关键词前 5 个。
平台正在进行账号真站验收；dry-run/真发路径均完整且严格取证。
"""

from __future__ import annotations

import asyncio
import json
import re
from typing import TYPE_CHECKING
from urllib.parse import urlsplit

from ..errors import (
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from ..logging import get_logger
from ..publish_protocol import SUBMIT_STATE_FINAL_STARTED
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..portal_markdown import render_publish_body_html
from . import browserkit as bk
from . import formkit as fk
from . import mdrender, registry
from .base import OnStep, desktop_editor_prepared
from .scaffold import ScaffoldPublisher

if TYPE_CHECKING:
    from playwright.async_api import Page


CODE = "taojianghu"
_HOME = "https://jianghu.taobao.com/"
_TITLE = ("input[placeholder*='标题']", "textarea[placeholder*='标题']", "input[name='title']")
_BODY = (
    "body#tinymce",
    "[contenteditable='true'][data-placeholder*='正文']",
    ".ProseMirror[contenteditable='true']",
    ".ql-editor[contenteditable='true']",
    "textarea[name='content']",
)
_BODY_MARKER = "data-geo-taojianghu-body"
_NATIVE_CLIPBOARD_LOCK = asyncio.Lock()
_TAG = ("input[placeholder*='标签']", "input[placeholder*='话题']", "input[name='tags']")
_IMAGES = ("input[type='file'][accept*='image']", "input[type='file'][multiple]")
_SUBMIT = ("发布帖子", "立即发布", "发布")
_SUBMIT_OBSERVATION_SECONDS = 90.0
_SUBMIT_HELPER_SECONDS = 75.0
_CONTENT_POST_PATH_RE = re.compile(
    r"^/h5/mtop\.taobao\.bbs\.edit\.content\.post/[0-9]+(?:\.[0-9]+)*/?$"
)
_DESKTOP_EDITOR_URL = "https://jianghu.taobao.com/editor.html"
DESKTOP_EDITOR_RULE = {
    "hosts": ("jianghu.taobao.com",),
    "paths": ("/editor.html",),
    "title": _TITLE,
    "body": _BODY,
    "final": (
        "button:text-is('发布帖子')",
        "button:text-is('立即发布')",
        "button:text-is('发布')",
    ),
    "final_labels": _SUBMIT,
}

# 真站 mtop.taobao.bbs.tag.get 返回的「实用经验」商品分类。页面下拉只展示中文名，
# 发布 payload 则写 tagCode；账号配置保存稳定 code，操作页面时再映射到当前文案。
_PRACTICAL_CATEGORY_LABELS = {
    "synthesis": "综合",
    "computer": "电脑",
    "cellphone": "手机",
    "appliance": "家电",
    "digital-appliance": "数码影音",
    "necessities": "家居日用",
    "snack": "零食",
    "pet": "爱宠",
    "go-fishing": "垂钓",
    "outdoors": "运动户外",
    "fitment": "家装",
    "beauty-makeup": "美妆",
    "cars": "出行",
    "Personal-care": "个护",
    "mother-baby": "母婴",
    "cooking": "厨房烹饪",
    "game": "游戏",
    "antique": "文玩",
    "books": "图书",
    "horticulture": "园艺",
}
_CATEGORY_CODES_BY_LABEL = {label: code for code, label in _PRACTICAL_CATEGORY_LABELS.items()}
_CATEGORY_MARKER = "data-geo-taojianghu-category"
_CATEGORY_LABEL_SELECTOR = (
    "label,.ant-form-item-label,.form-label,[class*='label'],[class*='Label'],.topic-title"
)
_SAFE_CATEGORY_CODE_RE = re.compile(r"^[A-Za-z0-9_.-]{1,64}$")
_IDENTITY_COOKIE_NAMES = frozenset({"unb", "_nk_", "tracknick", "lgc"})
_SESSION_COOKIE_NAMES = frozenset({"cookie2", "cookie17", "sgcookie", "skt"})
_SAFE_COOKIE_FIELD_RE = re.compile(r"^[A-Za-z0-9_.-]{1,253}$")
_log = get_logger("publishers.taojianghu")


def _is_content_post_request(request: object) -> bool:
    try:
        if str(getattr(request, "method", "") or "").upper() != "POST":
            return False
        route = urlsplit(str(getattr(request, "url", "") or ""))
        return (
            route.scheme == "https"
            and route.hostname == "h5api.m.taobao.com"
            and bool(_CONTENT_POST_PATH_RE.fullmatch(route.path))
        )
    except Exception:  # noqa: BLE001 malformed request cannot prove submission
        return False


def _structure_counts(summary: bk.StructureSummary) -> dict[str, int]:
    return {
        "text_length": summary.text_length,
        "paragraph": summary.paragraph,
        "heading": summary.heading,
        "bold": summary.bold,
        "list_item": summary.list_item,
        "blockquote": summary.blockquote,
        "table": summary.table,
        "image": summary.image,
        "link": summary.link,
        "code": summary.code,
        "italic": summary.italic,
    }


def _safe_health_host(page: "Page") -> str:
    """Return only the hostname; paths can themselves contain login tokens."""

    try:
        parsed = urlsplit(str(getattr(page, "url", "") or ""))
    except Exception:  # noqa: BLE001
        return ""
    host = (parsed.hostname or "").lower()
    if not _SAFE_COOKIE_FIELD_RE.fullmatch(host):
        return ""
    return host


def _safe_cookie_inventory(cookies: object) -> list[dict[str, str]]:
    """Keep only cookie names/domains; values and storage never reach logs."""

    if not isinstance(cookies, list):
        return []
    inventory: set[tuple[str, str]] = set()
    for cookie in cookies:
        if not isinstance(cookie, dict):
            continue
        name = str(cookie.get("name", "") or "")
        domain = str(cookie.get("domain", "") or "").lower()
        if not _SAFE_COOKIE_FIELD_RE.fullmatch(name):
            continue
        if domain and not _SAFE_COOKIE_FIELD_RE.fullmatch(domain):
            domain = ""
        inventory.add((name, domain))
    return [
        {"name": name, "domain": domain}
        for name, domain in sorted(inventory, key=lambda item: (item[1], item[0]))
    ]


def _log_health_rejection(page: "Page", reason: str, cookies: object = None) -> None:
    _log.info(
        "淘江湖只读验活拒绝",
        extra={
            "fields": {
                "reason": reason,
                "page_host": _safe_health_host(page),
                "cookies": _safe_cookie_inventory(cookies),
            }
        },
    )


def practical_category_options() -> list[dict[str, str]]:
    """返回已在「实用经验」真站验收过的稳定商品分类。

    淘江湖编辑器偶发停在骨架屏，导致只读发现接口无法展开下拉。这里的映射同时
    被真实发布回填与最终回读校验使用，因此可作为该已验收板块的安全降级数据源。
    """

    return [
        {"label": label, "value": code}
        for code, label in _PRACTICAL_CATEGORY_LABELS.items()
    ]


def clean_category_options(rows: object) -> list[dict[str, str]]:
    """只保留真站当前下拉中可回填的稳定 code/中文名。"""

    if not isinstance(rows, list):
        return []
    out: list[dict[str, str]] = []
    seen: set[str] = set()
    for row in rows[:200]:
        if not isinstance(row, dict):
            continue
        label = " ".join(str(row.get("label", "") or "").split()).strip()
        raw_value = str(row.get("value", "") or "").strip()
        value = raw_value if _SAFE_CATEGORY_CODE_RE.fullmatch(raw_value) else ""
        if not value or value in ("0", "-1") or value == label:
            value = _CATEGORY_CODES_BY_LABEL.get(label, "")
        if not label or not value or value in seen:
            continue
        seen.add(value)
        out.append({"label": label[:80], "value": value})
    return out


class TaojianghuPublisher(ScaffoldPublisher):
    code = CODE
    name = "淘江湖"
    editor_url = _HOME


    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Read-only check of a newly reached, fully loaded public article."""
        return await bk.classify_loaded_article_page(page, article.title, CODE)
    @staticmethod
    def _configured_topic_id(account: Account) -> str:
        topic_id = fk.config(account, "topic_id", required=True)
        if re.fullmatch(r"[0-9]+", topic_id) is None:
            raise ContentRejectedError("淘江湖账号发布参数 topic_id 只能填写数字代码")
        return topic_id

    def desktop_editor_url(self, account: Account) -> str:
        # topic_id is mandatory even though the final editor path is static:
        # desktop_prepare_editor must first verify that exact topic and bind it.
        self._configured_topic_id(account)
        return _DESKTOP_EDITOR_URL

    async def publish(
        self, page: "Page", account: Account, article: Article,
        opts: PublishOpts, on_step: "OnStep | None" = None,
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")
        return await super().publish(page, account, article, opts, on_step)

    async def desktop_prepare_editor(
        self, page: "Page", account: Account, article: Article
    ) -> None:
        raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")

    async def open_editor(self, page: "Page", account: Account, article: Article) -> None:
        if desktop_editor_prepared(page):
            self._configured_topic_id(account)
            await fk.classify_page_block(page)
            if await self._find_title_control(page, timeout=8.0) is None:
                raise PlatformDownError("淘江湖已验证编辑器标题框不可用，已停止填写")
            return
        topic_id = self._configured_topic_id(account)
        target_url = f"{_HOME}topicId/{topic_id}"
        topic_name = ""
        parent_topic_name = ""
        parent_topic_id = ""
        try:
            nav_error: Exception | None = None
            try:
                await page.goto(target_url, wait_until="commit", timeout=30000)
            except Exception as exc:  # noqa: BLE001
                # 淘宝页面偶发有永不结束的子资源/安全脚本导航；只要已经到目标 URL，就继续用
                # DOM 判断页面是否可操作。真正没有到达目标板块时才按平台故障退出。
                nav_error = exc
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=15000)
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(2)
            await fk.classify_page_block(page)
            if nav_error is not None and not page.url.startswith(target_url):
                raise nav_error
            try:
                topic_name = (await page.locator(".topic-name h1").first.inner_text(timeout=3000)).strip()
            except Exception:  # noqa: BLE001
                pass
            try:
                parent_link = page.locator(".tb-nav-list-item.active > a.topic-item").first
                parent_topic_name = (await parent_link.inner_text(timeout=3000)).strip()
                parent_href = await parent_link.get_attribute("href") or ""
                match = re.search(r"topicId/(\d+)", parent_href)
                if match:
                    parent_topic_id = match.group(1)
            except Exception:  # noqa: BLE001
                pass
        except LoginRequiredError:
            raise
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开淘江湖目标板块失败", detail=str(exc)) from exc

        # 编辑页不会从 Referer 自动继承当前板块；若没有本地草稿，它先盖 SkeletonScreen，
        # 此时级联下拉反而不可点击。先在同源板块页写入一个“仅含板块、无正文”的官方
        # bbs_publish 草稿，让编辑页首屏直接得到 parentTopicId/topicId。
        if parent_topic_id:
            await page.evaluate(
                """draft => localStorage.setItem('bbs_publish', JSON.stringify({
                  title: '', topicId: Number(draft.topicId), parentTopicId: Number(draft.parentTopicId),
                  content: '{}', userInputTags: [], time: Date.now()
                }))""",
                {"topicId": topic_id, "parentTopicId": parent_topic_id},
            )

        # 真站右栏入口是无 href 的 <div class="add-post-btn">发布新帖</div>。
        # 先走稳定 class，避免通用文本扫描在大量不存在的旧文案上逐项等待。
        add_post = page.locator(".add-post-btn").first
        if await add_post.count() and await add_post.is_visible():
            # 真站点击后动态创建 target=_blank 的 /editor.html 链接。publisher 必须继续操作
            # 传入的 page，直接进入同一个官方编辑地址可避免遗留一个不可控的新标签页；此时
            # Referer 仍是刚验证过权限的目标板块页面。
            await self._goto_editor(page)
        else:
            # 兼容旧版/灰度页面：优先取发帖入口 href，避免 target=_blank 留在旧页；
            # 取不到再点 SPA 按钮。
            href = await page.evaluate(
                """() => {
                  const re=/发布新帖|我要发帖|发布帖子|发帖/;
                  const a=[...document.querySelectorAll('a[href]')].find(x=>re.test((x.textContent||'').trim()));
                  return a ? a.href : '';
                }"""
            )
            if href:
                await self._goto_editor(page, href)
            elif not await fk.click_text(page, ["发布新帖", "我要发帖", "发布帖子", "发帖"]):
                raise PlatformDownError("淘江湖板块未找到发帖入口(账号可能无该板块权限)")
        await fk.classify_page_block(page)
        title_control = await self._find_title_control(page, timeout=15.0)
        # 编辑页的数据接口偶发只留下骨架屏；冷导航重试能恢复，且此时尚未填写任何内容，
        # 不会丢失草稿或造成重复提交。
        for _ in range(2):
            if title_control is not None:
                break
            try:
                await self._goto_editor(page)
            except Exception:  # noqa: BLE001
                pass
            await fk.classify_page_block(page)
            title_control = await self._find_title_control(page, timeout=20.0)
        if title_control is None:
            raise PlatformDownError("淘江湖发帖标题框未出现")
        if topic_name:
            path = [x for x in (parent_topic_name, topic_name) if x]
            topic_error: PlatformDownError | None = None
            for attempt in range(3):
                try:
                    await self._choose_topic(page, list(dict.fromkeys(path)))
                    topic_error = None
                    break
                except PlatformDownError as exc:
                    topic_error = exc
                    if attempt >= 2:
                        break
                    # 话题接口偶发失败时 editor 其余区域已可用，但 topic-wrapper 为空；此时同样
                    # 可以安全冷加载，因为尚未写入标题/正文。
                    try:
                        await self._goto_editor(page)
                    except Exception:  # noqa: BLE001
                        pass
                    await fk.classify_page_block(page)
                    await self._find_title_control(page, timeout=20.0)
            if topic_error is not None:
                raise topic_error

    async def _goto_editor(self, page: "Page", url: str | None = None) -> None:
        """等编辑器主文档可查询后再碰 locator。

        淘江湖编辑页在 ``commit`` 后仍会替换 React 根节点。此时 Patchright 的
        ``locator.count`` 偶发会一直等到发布器总超时；等待 DOMContentLoaded 可隔离
        该窗口，额外的 asyncio 边界则保证页面通道异常时快速失败。这里发生在任何
        表单填写之前，因此重载不会提交或重复帖子。
        """
        target = url or f"{_HOME}editor.html"
        try:
            await asyncio.wait_for(
                page.goto(target, wait_until="domcontentloaded", timeout=45000), timeout=50.0
            )
        except Exception as exc:  # noqa: BLE001
            try:
                current_url = page.url
            except Exception:  # noqa: BLE001
                current_url = ""
            if not current_url.startswith(f"{_HOME}editor.html"):
                raise PlatformDownError("打开淘江湖发帖编辑器失败", detail=str(exc)) from exc
        await asyncio.sleep(2)

    async def _find_title_control(self, page: "Page", *, timeout: float):
        """给 formkit 的逐 selector 探测增加不可突破的通道级超时。"""
        try:
            return await asyncio.wait_for(
                fk.first_locator(page, _TITLE, timeout=timeout), timeout=timeout + 5.0
            )
        except TimeoutError:
            return None

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("淘江湖分类与草稿回读尚未完成原生迁移，已停止填写")
        if opts.desktop_execution and opts.schedule_at:
            raise ContentRejectedError("淘江湖桌面端尚不支持预约发布，已阻止即时提交")
        await self._dismiss_notification_prompt(page)
        await self._step(on_step, "填论坛帖子标题")
        await fk.fill_control(page, _TITLE, article.title.strip(), label="标题")

        await self._step(on_step, "转换并填论坛正文")
        await self._repair_tinymce_body(page, article.content or "")

        images = fk.local_image_paths(article, limit=9)
        if images:
            await self._step(on_step, f"上传帖子图片({len(images)}张)")
            await self._upload_images(page, images)

        tags = fk.split_tags(",".join(article.keywords or []), limit=5)
        if tags:
            await self._step(on_step, "填写话题标签")
            await self._fill_tags(page, tags)

        # 部分末级板块（当前真站包括「实用经验」）会出现第三个必选下拉。
        # 图片上传和话题弹层都可能触发编辑器 React 树重渲染；把商品分类放到所有
        # 内容操作之后选择，避免先前选中的 tagCode 被平台用旧状态覆盖。
        await self._choose_required_category(page, account)

        # 通知订阅弹层可能在编辑过程中延迟出现；最终校验/提交前必须再关闭一次。
        await self._dismiss_notification_prompt(page)
        await self._validate_ready_for_submit(page, account, article)
        if opts.dry_run:
            await self._step(on_step, "dry-run:停在发布帖子前")
            return PublishResult(platform_post_id="dry-run")

        # 这是首次不可逆点击。必须同步等待 geo-server 把 final_submit_started
        # 与账号冷却锚点原子落库；回调缺失/失败时宁可不发，也不能绕过限流或重试闩锁。
        if on_step is None:
            raise PlatformDownError("淘江湖最终提交检查点不可用，已停止发布")
        if getattr(self, "_final_submit_attempted", False):
            raise UnknownError("淘江湖最终提交已尝试，禁止再次点击")
        # A lost checkpoint acknowledgement can mean it was persisted. Latch
        # before crossing that boundary, even when the click is never reached.
        self._final_submit_attempted = True
        await on_step("提交淘江湖最终发布", SUBMIT_STATE_FINAL_STARTED)
        # formkit 的导航/全局文案仅用于等待，不作为本次收稿的证据。
        # 唯一权威信号是最终点击后的 content.post 业务成功回执。
        receipts: list[str] = []
        receipt_tasks: set[asyncio.Task] = set()
        submit_requests: list[object] = []

        def on_submit_request(request) -> None:
            if _is_content_post_request(request) and not any(
                request is sent for sent in submit_requests
            ):
                submit_requests.append(request)

        async def capture_post(response) -> None:
            try:
                body = await asyncio.wait_for(response.text(), timeout=5.0)
                if 200 <= int(response.status) < 300:
                    receipts.append(body)
            except Exception:  # noqa: BLE001 ambiguous response remains unknown
                pass

        def on_post_response(response) -> None:
            try:
                request = response.request
                if not any(request is sent for sent in submit_requests):
                    return
                task = asyncio.ensure_future(capture_post(response))
                receipt_tasks.add(task)
                task.add_done_callback(receipt_tasks.discard)
            except Exception:  # noqa: BLE001
                pass

        page.on("request", on_submit_request)
        page.on("response", on_post_response)
        submit_error: UnknownError | None = None
        try:
            deadline = asyncio.get_event_loop().time() + _SUBMIT_OBSERVATION_SECONDS

            try:
                await fk.submit_once(
                    page,
                    submit_texts=_SUBMIT,
                    api_hints=("mtop.taobao.bbs.edit.content.post",),
                    request_guard_hints=("mtop.taobao.bbs.edit.content.post",),
                    request_guard_matcher=_is_content_post_request,
                    on_submit_request=on_submit_request,
                    success_url_parts=("/detail", "/post", "/thread"),
                    on_step=on_step,
                    before_final_click=bk.note_final_publish_click,
                    after_final_click=bk.note_final_publish_click_completed,
                    timeout=_SUBMIT_HELPER_SECONDS,
                )
            except UnknownError as exc:
                submit_error = exc
            while asyncio.get_event_loop().time() < deadline:
                if any(_post_receipt_accepted(body) for body in receipts):
                    break
                await asyncio.sleep(0.25)
            if len(submit_requests) != 1:
                if not submit_requests and submit_error is not None:
                    raise submit_error
                raise UnknownError("淘江湖最终提交请求数量无法唯一确认")
            if not any(_post_receipt_accepted(body) for body in receipts):
                if submit_error is not None:
                    raise submit_error
                raise UnknownError("淘江湖最终提交后未取得本次 content.post 业务成功回执")
            return PublishResult(submission_receipt="publish_api_accepted")
        finally:
            try:
                page.remove_listener("request", on_submit_request)
                page.remove_listener("response", on_post_response)
            except Exception:  # noqa: BLE001
                pass
            if receipt_tasks:
                await asyncio.wait(receipt_tasks, timeout=1.0)

    async def _resolve_submitted_post(
        self, page: "Page", exact_title: str
    ) -> tuple[str, str, str] | None:
        """Deprecated: management/history pages are never submit evidence."""
        del page, exact_title
        return None
        """Legacy unreachable implementation kept for patch compatibility."""
        """用真站 getuserposts 只读回查刚提交的唯一同标题帖子。"""
        for attempt in range(4):
            try:
                matches = await asyncio.wait_for(
                    page.evaluate(
                        """async title => {
                          const chunks = window.webpackChunk_ali_tb_pc_page_tb_bbs_ssr;
                          if (!chunks || typeof chunks.push !== 'function') return [];
                          let webpackRequire;
                          chunks.push([['geo_read_posts_' + Date.now()], {}, require => {
                            webpackRequire = require;
                          }]);
                          if (!webpackRequire) return [];
                          const api = webpackRequire(92204);
                          if (!api || typeof api.HE !== 'function') return [];
                          const response = await api.HE({pageNum: 1, pageSize: 20});
                          const rows = response && response.data && response.data.data
                            && response.data.data.list || [];
                          return rows.filter(row => String(row.title || '').trim() === title)
                            .map(row => ({
                              appId: String(row.appId || ''),
                              postId: String(row.postId || ''),
                              versionStatus: String(row.versionStatus || '')
                            }));
                        }""",
                        exact_title,
                    ),
                    timeout=12.0,
                )
                valid = [
                    row
                    for row in (matches or [])
                    if isinstance(row, dict) and row.get("appId") and row.get("postId")
                ]
                if len(valid) == 1:
                    row = valid[0]
                    return str(row["appId"]), str(row["postId"]), str(row.get("versionStatus") or "")
                if len(valid) > 1:
                    return None
            except Exception:  # noqa: BLE001 发布已成功；回查故障不能把成功误报为失败
                pass
            if attempt < 3:
                await asyncio.sleep(1.5)
        return None

    async def check_health(self, page: "Page", account: Account) -> bool:
        # The forum home/topic pages are public, so generic avatar/topic links
        # and a non-empty body are not authenticated evidence. Require both
        # cookies applicable to this exact origin and the server-rendered
        # userIdStr identity marker. The previous probe imported a fixed Webpack
        # module id; that id changes whenever 淘江湖 republishes its bundle and
        # caused valid credentials to be rejected as "probe unavailable".
        # Never enter the editor or invoke a write/publish endpoint here.
        try:
            await page.goto(_HOME, wait_until="commit", timeout=30000)
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=15000)
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(2)
            await fk.classify_page_block(page)
        except LoginRequiredError:
            _log_health_rejection(page, "redirected_to_login")
            return False
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开淘江湖首页失败", detail=str(exc)) from exc

        try:
            cookies = await page.context.cookies([_HOME])
        except Exception as exc:  # noqa: BLE001
            _log_health_rejection(page, "cookie_inventory_unavailable")
            raise PlatformDownError("淘江湖登录凭据无法读取", detail=type(exc).__name__) from exc
        names = {
            str(cookie.get("name", ""))
            for cookie in cookies
            if isinstance(cookie, dict)
        }
        has_identity = bool(names & _IDENTITY_COOKIE_NAMES)
        has_session = bool(names & _SESSION_COOKIE_NAMES)
        if not has_identity or not has_session:
            if not has_identity and not has_session:
                reason = "missing_identity_and_session_cookies"
            elif not has_identity:
                reason = "missing_identity_cookie"
            else:
                reason = "missing_session_cookie"
            _log_health_rejection(page, reason, cookies)
            return False

        script = r"""() => {
          try {
            const marker = document.querySelector('#userIdStr');
            if (!marker) return {state: document.readyState === 'loading' ? 'pending' : 'unavailable'};
            const userId = String(marker.value || marker.getAttribute('value') || '').trim();
            return {state: userId ? 'authenticated' : 'guest'};
          } catch (_) {
            return {state: 'unavailable'};
          }
        }"""
        for _ in range(3):
            try:
                result = await asyncio.wait_for(page.evaluate(script), timeout=12.0)
                state = result.get("state", "") if isinstance(result, dict) else ""
                if state == "authenticated":
                    return True
                if state == "guest":
                    _log_health_rejection(page, "guest_user_marker", cookies)
                    return False
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(0.5)
        _log_health_rejection(page, "user_marker_unavailable", cookies)
        raise PlatformDownError("淘江湖只读登录态标记暂不可用")

    async def _validate_ready_for_submit(
        self, page: "Page", account: Account, article: Article
    ) -> None:
        """Confirm the publish control and selected category without reading the body."""
        if not await fk.has_submit(page, _SUBMIT):
            raise PlatformDownError("淘江湖最终发布按钮未出现")
        category_code = fk.config(account, "category_code")
        expected_category = _PRACTICAL_CATEGORY_LABELS.get(category_code, "")
        if expected_category:
            control = await self._find_category_control(page, timeout=3.0)
            selected = ""
            if control is not None:
                current = control.locator(".ant-select-selection-item").first
                if await current.count():
                    selected = (await current.inner_text()).strip()
            if selected != expected_category:
                raise PlatformDownError("淘江湖商品分类未选中")
        prior_submit = await page.evaluate(
            "() => performance.getEntriesByType('resource').some(entry => "
            "String(entry.name || '').includes('mtop.taobao.bbs.edit.content.post'))"
        )
        if prior_submit:
            raise PlatformDownError("淘江湖提交前已观测到发布请求，已中止")

    async def _choose_topic(self, page: "Page", topic_path: list[str]) -> None:
        """按“一级板块→末级板块”选择；编辑页使用级联 Ant Select，不接受 topic_id 参数。"""
        for index, topic_name in enumerate(topic_path):
            selectors = page.locator(".ant-select-selector")
            try:
                await selectors.nth(index).wait_for(state="visible", timeout=8000)
                current = page.locator(".ant-select-selection-item").nth(index)
                if await current.count() and (await current.inner_text()).strip() == topic_name:
                    continue
                await selectors.nth(index).click(timeout=8000)
                exact = re.compile(r"^\s*" + re.escape(topic_name) + r"\s*$")
                option = (
                    page.locator(".ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option")
                    .filter(has_text=exact)
                    .first
                )
                await option.wait_for(state="visible", timeout=8000)
                await option.click(timeout=8000)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError(f"淘江湖未能选择板块:{topic_name}", detail=str(exc)) from exc

    async def _choose_required_category(self, page: "Page", account: Account) -> None:
        control = await self._find_category_control(page, timeout=12.0)
        if control is None:
            # 部分板块确实没有商品分类字段；只有页面没有该字段时才允许跳过。
            configured = fk.config(account, "category_code")
            if configured:
                raise PlatformDownError("淘江湖已配置商品分类，但页面未找到对应下拉控件")
            return

        category_code = fk.config(account, "category_code", required=True)
        category_name = _PRACTICAL_CATEGORY_LABELS.get(category_code)
        if not category_name:
            raise ContentRejectedError(f"淘江湖商品分类代码不受支持:{category_code}")

        try:
            skeleton = page.locator("#SkeletonScreen").first
            if await skeleton.count() and await skeleton.is_visible():
                try:
                    await skeleton.wait_for(state="hidden", timeout=20000)
                except Exception:  # noqa: BLE001 灰度页偶发不卸载遮罩，下面定点 force 仍可操作
                    pass
            current = control.locator(".ant-select-selection-item").first
            if await current.count() and (await current.inner_text()).strip() == category_name:
                return
            await self._open_category_dropdown(page, control, force=await skeleton.is_visible())
            found = await self._click_category_option(page, category_code, category_name)
            if not found:
                raise ContentRejectedError(
                    f"淘江湖当前板块没有商品分类:{category_name}({category_code})，请重新配置发布参数"
                )
            exact = re.compile(r"^\s*" + re.escape(category_name) + r"\s*$")
            await control.locator(".ant-select-selection-item").filter(has_text=exact).wait_for(
                state="visible", timeout=8000
            )
            # Ant Select 的选项文本会先更新，再由 React 提交状态。等待一个短稳定窗口，
            # 防止瞬时显示成功、随后的异步重渲染又恢复成“请选择”。
            for _ in range(4):
                current = control.locator(".ant-select-selection-item").first
                if not await current.count() or (await current.inner_text()).strip() != category_name:
                    raise PlatformDownError(
                        f"淘江湖商品分类选择未稳定生效:{category_name}({category_code})"
                    )
                await asyncio.sleep(0.25)
        except ContentRejectedError:
            raise
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError(
                f"淘江湖未能选择商品分类:{category_name}({category_code})", detail=str(exc)
            ) from exc

    async def _find_category_control(self, page: "Page", *, timeout: float):
        """按“商品分类”字段容器定位下拉，避免把全页面第三个 Select 当成分类。"""

        deadline = asyncio.get_event_loop().time() + timeout
        marked = page.locator(f"[{_CATEGORY_MARKER}='1']").first
        while asyncio.get_event_loop().time() < deadline:
            try:
                found = await page.evaluate(
                    r"""cfg => {
                      const text = node => String(node && node.textContent || '').replace(/\s+/g, ' ').trim();
                      const labels = Array.from(document.querySelectorAll(cfg.labelSelector))
                        .filter(node => /商品分类|商品类目/.test(text(node)));
                      for (const label of labels) {
                        // 当前真站是 .topic-title 后紧跟对应 Ant Select。只向后找相邻
                        // 控件，不能上溯到 .topic-wrapper 后误取第一个“发布板块”下拉。
                        let sibling = label.nextElementSibling;
                        for (let step = 0; sibling && step < 3; step += 1, sibling = sibling.nextElementSibling) {
                          if (step > 0 && sibling.matches && sibling.matches('.topic-title,label')) break;
                          const select = sibling.matches && sibling.matches('.ant-select-selector')
                            ? sibling : sibling.querySelector && sibling.querySelector('.ant-select-selector');
                          if (select) {
                            document.querySelectorAll(`[${cfg.marker}]`).forEach(node => node.removeAttribute(cfg.marker));
                            select.setAttribute(cfg.marker, '1');
                            return true;
                          }
                        }
                        const formItem = label.closest && label.closest('.ant-form-item,.form-item,[class*="field"]');
                        const scopedSelect = formItem && formItem.querySelector('.ant-select-selector');
                        if (scopedSelect) {
                          document.querySelectorAll(`[${cfg.marker}]`).forEach(node => node.removeAttribute(cfg.marker));
                          scopedSelect.setAttribute(cfg.marker, '1');
                          return true;
                        }
                      }
                      const scoped = document.querySelector(
                        '.category-wrapper .ant-select-selector,.product-category .ant-select-selector,.category-select .ant-select-selector'
                      );
                      if (scoped) { scoped.setAttribute(cfg.marker, '1'); return true; }
                      return false;
                    }""",
                    {"marker": _CATEGORY_MARKER, "labelSelector": _CATEGORY_LABEL_SELECTOR},
                )
                if found and await marked.count() and await marked.is_visible():
                    return marked
            except Exception:  # noqa: BLE001 React 根节点仍在替换，短暂重试
                pass
            await asyncio.sleep(0.25)
        return None

    @staticmethod
    async def _open_category_dropdown(page: "Page", control, *, force: bool = False) -> None:
        dropdown = page.locator(
            ".ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option"
        )
        if await dropdown.count() and await dropdown.first.is_visible():
            return
        await control.click(timeout=8000, force=force)
        await dropdown.first.wait_for(state="visible", timeout=10000)

    @staticmethod
    async def _mounted_category_rows(page: "Page") -> list[dict[str, str]]:
        rows = await page.evaluate(
            """() => Array.from(document.querySelectorAll(
              '.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option'
            )).map(node => {
              const propsKey = Object.keys(node).find(key => key.startsWith('__reactProps$'));
              const props = propsKey ? node[propsKey] : null;
              const candidates = [
                node.getAttribute('data-value'),
                props && props.value,
                props && props.option && props.option.value,
                props && props.data && props.data.value,
                props && props.children && props.children.props && props.children.props.value
              ];
              const value = candidates.find(item => item !== undefined && item !== null) || '';
              return {label:String(node.textContent || '').trim(), value:String(value)};
            })"""
        )
        return rows if isinstance(rows, list) else []

    async def _discover_category_options(self, page: "Page") -> list[dict[str, str]]:
        control = await self._find_category_control(page, timeout=12.0)
        if control is None:
            return []
        await self._open_category_dropdown(page, control)
        holder = page.locator(
            ".ant-select-dropdown:not(.ant-select-dropdown-hidden) .rc-virtual-list-holder"
        ).first
        if await holder.count():
            await holder.evaluate("el => { el.scrollTop = 0; }")
        rows: list[dict[str, str]] = []
        unchanged = 0
        last_count = 0
        for _ in range(30):
            rows.extend(await self._mounted_category_rows(page))
            cleaned = clean_category_options(rows)
            if len(cleaned) == last_count:
                unchanged += 1
            else:
                unchanged = 0
                last_count = len(cleaned)
            if not await holder.count():
                break
            at_end = bool(
                await holder.evaluate("el => el.scrollTop + el.clientHeight >= el.scrollHeight - 2")
            )
            if at_end and unchanged >= 1:
                break
            await holder.evaluate("el => { el.scrollTop += Math.max(64, el.clientHeight * 0.8); }")
            await asyncio.sleep(0.15)
        return clean_category_options(rows)

    async def _click_category_option(self, page: "Page", code: str, label: str) -> bool:
        holder = page.locator(
            ".ant-select-dropdown:not(.ant-select-dropdown-hidden) .rc-virtual-list-holder"
        ).first
        if await holder.count():
            await holder.evaluate("el => { el.scrollTop = 0; }")
        exact = re.compile(r"^\s*" + re.escape(label) + r"\s*$")
        for _ in range(30):
            rows = clean_category_options(await self._mounted_category_rows(page))
            if any(row["value"] == code for row in rows):
                option = page.locator(
                    ".ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option"
                ).filter(has_text=exact).first
                if await option.count() and await option.is_visible():
                    await option.click(timeout=8000, force=True)
                    return True
            if not await holder.count():
                return False
            at_end = bool(
                await holder.evaluate("el => el.scrollTop + el.clientHeight >= el.scrollHeight - 2")
            )
            if at_end:
                return False
            await holder.evaluate("el => { el.scrollTop += Math.max(64, el.clientHeight * 0.8); }")
            await asyncio.sleep(0.15)
        return False

    async def _native_fill_title(self, page: "Page", title: str) -> None:
        for selector in _TITLE:
            fields = page.locator(selector)
            if await fields.count() != 1 or not await fields.first.is_visible():
                continue
            field = fields.first
            await field.click()
            await page.keyboard.press("ControlOrMeta+a")
            await page.keyboard.insert_text(title)
            if (await field.input_value()).strip() != title.strip():
                raise PlatformDownError("淘江湖标题原生输入未被编辑器接收")
            return
        raise PlatformDownError("淘江湖标题控件不唯一或不可见")

    async def _native_fill_body(self, page: "Page", markdown: str) -> None:
        html = mdrender.apply_inline_style(await render_publish_body_html(page, markdown))
        candidates = []
        for frame in page.frames:
            for selector in _BODY:
                fields = frame.locator(selector)
                if await fields.count() == 1 and await fields.first.is_visible():
                    candidates.append(fields.first)
                    break
        if len(candidates) != 1:
            raise PlatformDownError("淘江湖正文编辑区不唯一或不可见")
        parsed = urlsplit(page.url)
        if parsed.scheme not in {"http", "https"} or not parsed.netloc:
            raise PlatformDownError("淘江湖编辑器来源不可验证")
        field = candidates[0]
        async with _NATIVE_CLIPBOARD_LOCK:
            await page.context.grant_permissions(
                ["clipboard-write"],
                origin=f"{parsed.scheme}://{parsed.netloc}",
            )
            try:
                ready = await page.evaluate(
                    """async html => {
                      if (!navigator.clipboard?.write || !window.ClipboardItem) return false;
                      try {
                        await navigator.clipboard.write([new ClipboardItem({
                          'text/html': new Blob([html], {type:'text/html'}),
                          'text/plain': new Blob([''], {type:'text/plain'})
                        })]);
                        return true;
                      } catch (_) { return false; }
                    }""",
                    html,
                )
                if not ready:
                    raise PlatformDownError("淘江湖真实剪贴板不可用")
                await field.click()
                await page.keyboard.press("ControlOrMeta+a")
                await page.keyboard.press("Backspace")
                await page.keyboard.press("ControlOrMeta+v")
                expected = bk.summarize_html_structure(html)
                actual = bk.summarize_html_structure(await field.inner_html())
                if not bk.format_structure_preserved(expected, actual, "rich"):
                    raise FormatRepairExhaustedError("淘江湖正文原生粘贴未被编辑器接收")
            finally:
                await page.evaluate(
                    "async () => { try { await navigator.clipboard.writeText(''); } catch (_) {} }"
                )

    async def _repair_tinymce_body(self, page: "Page", markdown: str) -> None:
        """从权威 Markdown 经三条富文本路径写入，并以官方本地草稿重载复核。"""

        detected_editor: fk.DetectedEditor | None = None
        detector_attempted = False

        async def detect_editor(*, refresh: bool = False) -> fk.DetectedEditor | None:
            nonlocal detected_editor, detector_attempted
            if refresh:
                detected_editor = None
                detector_attempted = False
            if not detector_attempted:
                detector_attempted = True
                detected_editor = await fk.resolve_body_editor(
                    page, _BODY, timeout=8.0, marker=_BODY_MARKER
                )
            return detected_editor

        prepared_html = mdrender.apply_inline_style(
            await render_publish_body_html(page, markdown)
        )

        def render(source: str) -> str:
            if source != markdown:
                raise ValueError("淘江湖正文来源已变化")
            return prepared_html

        async def clear() -> None:
            cleared = await page.evaluate(
                r"""() => {
                  const manager=window.tinyMCE||window.tinymce;
                  const ed=manager&&(manager.activeEditor||
                    (typeof manager.get==='function'&&manager.get('bbsEditor')));
                  if(ed&&typeof ed.setContent==='function'){
                    ed.setContent('');ed.fire('input');ed.fire('change');ed.save();return true;
                  }
                  const iframe=document.querySelector('iframe#bbsEditor_ifr');
                  const body=iframe&&iframe.contentDocument&&iframe.contentDocument.body;
                  if(body){body.innerHTML='';body.dispatchEvent(new Event('input',{bubbles:true}));return true;}
                  return false;
                }"""
            )
            if not cleared:
                editor = await detect_editor()
                if editor is not None:
                    cleared = bool(
                        await bk.eval_script(
                            editor.root,
                            None,
                            default=False,
                            _arg=editor.selector,
                            _func=r"""sel=>{
                              const body=document.querySelector(sel);if(!body)return false;
                              body.focus();if(body.tagName==='TEXTAREA')body.value='';else body.innerHTML='';
                              for(const type of ['beforeinput','input','change'])
                                body.dispatchEvent(new Event(type,{bubbles:true}));
                              return true;
                            }""",
                        )
                    )
            if not cleared:
                raise PlatformDownError("淘江湖正文编辑器无法清空")
            await asyncio.sleep(0.2)


        async def tinymce_write(html: str) -> bool:
            return bool(await page.evaluate(
                r"""html => {
                  const manager=window.tinyMCE||window.tinymce;
                  const ed=manager&&(manager.activeEditor||
                    (typeof manager.get==='function'&&manager.get('bbsEditor')));
                  if(!ed||!ed.initialized||typeof ed.setContent!=='function')return false;
                  ed.setContent(html);ed.fire('input');ed.fire('change');ed.save();return true;
                }""",
                html,
            ))


        async def iframe_write(html: str) -> bool:
            # Resolve the destination before writing. A false write result can
            # follow a dispatched DOM mutation; it must not trigger a second
            # write through the detected editor fallback.
            iframe_ready = bool(await page.evaluate(
                """() => {const f=document.querySelector('iframe#bbsEditor_ifr');return Boolean(f&&f.contentDocument&&f.contentDocument.body);}"""
            ))
            if iframe_ready:
                return bool(await page.evaluate(
                    r"""html => {
                      const iframe=document.querySelector('iframe#bbsEditor_ifr');
                      const body=iframe&&iframe.contentDocument&&iframe.contentDocument.body;
                      if(!body)return false;
                      body.innerHTML=html;
                      for(const type of ['beforeinput','input','change','blur'])
                        body.dispatchEvent(new Event(type,{bubbles:true}));
                      const manager=window.tinyMCE||window.tinymce;
                      const ed=manager&&typeof manager.get==='function'&&manager.get('bbsEditor');
                      if(ed&&typeof ed.save==='function')ed.save();
                      return true;
                    }""",
                    html,
                ))
            editor = await detect_editor()
            if editor is None:
                return False
            return bool(
                await bk.eval_script(
                    editor.root,
                    None,
                    default=False,
                    _arg=[editor.selector, html],
                    _func=r"""args=>{
                      const [sel,html]=args,body=document.querySelector(sel);if(!body)return false;
                      body.focus();if(body.tagName==='TEXTAREA')body.value=html;else body.innerHTML=html;
                      for(const type of ['beforeinput','input','change','blur'])
                        body.dispatchEvent(new Event(type,{bubbles:true}));
                      return true;
                    }""",
                )
            )

        tinymce_ready = bool(await page.evaluate(
            "() => {const m=window.tinyMCE||window.tinymce;const e=m&&(m.activeEditor||"
            "(typeof m.get==='function'&&m.get('bbsEditor')));return Boolean(e&&e.initialized&&typeof e.setContent==='function')}"
        ))
        if not tinymce_ready:
            try:
                await self._init_tinymce_fallback(page)
            except PlatformDownError:
                pass
            tinymce_ready = bool(await page.evaluate(
                "() => {const m=window.tinyMCE||window.tinymce;const e=m&&(m.activeEditor||"
                "(typeof m.get==='function'&&m.get('bbsEditor')));return Boolean(e&&e.initialized&&typeof e.setContent==='function')}"
            ))
        strategy = (
            bk.BodyWriteStrategy("tinymce_api", render, clear, tinymce_write)
            if tinymce_ready else
            bk.BodyWriteStrategy("iframe_compat", render, clear, iframe_write)
        )
        result = await bk.execute_body_write_repair(
            authoritative_source=markdown,
            capability="rich",
            strategies=(strategy,),
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "淘江湖三条富文本正文修复路径均失败",
                detail=result.reason,
                format_validation={
                    "strategy": result.strategy,
                    "capability": result.capability,
                    "text_coverage": result.text_coverage,
                    "format_preserved": result.format_preserved,
                    "draft_reloaded": result.draft_reloaded,
                    "reason": result.reason,
                    "failure_stage": result.failure_stage,
                    "expected_structure": _structure_counts(result.expected_structure),
                    "actual_structure": _structure_counts(result.actual_structure),
                },
            )
        self._body_write_result = result



    async def _init_tinymce_fallback(self, page: "Page") -> None:
        try:
            result = await asyncio.wait_for(
                page.evaluate(
                    """async () => {
                      const textarea = document.querySelector('textarea#bbsEditor');
                      if (!textarea) return {ok: false, detail: 'textarea#bbsEditor 不存在'};
                      const initialManager = window.tinymce;
                      const old = initialManager && typeof initialManager.get === 'function'
                        ? initialManager.get('bbsEditor') : null;
                      if (old && old.initialized) return {ok: true, method: 'existing'};

                      // 调用真站 1032.js 已注册的 initEditor，而不是复制一个简化配置。
                      // 这样 setContent/change/save_localstory 等页面事件仍由官方模块绑定，
                      // 最终点击“立即发布”时 React state 与 TinyMCE 内容保持一致。
                      const chunks = window.webpackChunk_ali_tb_pc_page_tb_bbs_ssr;
                      if (!chunks || typeof chunks.push !== 'function') {
                        return {ok: false, detail: 'webpack chunk runtime 不存在'};
                      }
                      let webpackRequire;
                      const probeId = 'geo_tinymce_' + Date.now();
                      chunks.push([[probeId], {}, require => { webpackRequire = require; }]);
                      if (!webpackRequire) return {ok: false, detail: '无法取得 webpack require'};

                      const editorModule = webpackRequire(81667);
                      if (!editorModule || typeof editorModule.initEditor !== 'function') {
                        return {ok: false, detail: '官方 initEditor 模块不可用'};
                      }
                      let permissions = {};
                      try {
                        const apiModule = webpackRequire(31434);
                        const response = apiModule && typeof apiModule.E4 === 'function'
                          ? await apiModule.E4() : null;
                        if (response && response.data && Number(response.data.code) === 200) {
                          permissions = response.data.data || {};
                        }
                      } catch (_) {}
                      await editorModule.initEditor('#bbsEditor', {
                        allowPubLive: !!permissions.allowPubLive,
                        allowPubVideo: !!permissions.allowPubVideo,
                        allowPubItem: !!permissions.allowPubItem,
                        liveInfo: null,
                        voteInfo: null
                      });
                      for (let i = 0; i < 40; i++) {
                        const editor = window.tinymce && window.tinymce.get('bbsEditor');
                        if (editor && editor.initialized) {
                          const skeleton = document.querySelector('#SkeletonScreen');
                          if (skeleton) skeleton.style.display = 'none';
                          return {ok: true, method: 'official-module'};
                        }
                        await new Promise(resolve => setTimeout(resolve, 250));
                      }

                      // 真站偶发可进入编辑页但官方初始化链未创建 iframe。
                      // 清理半初始化实例后用同版 TinyMCE 做最小化初始化；
                      // 页面提交依然读取 tinyMCE.activeEditor，不绕过官方提交逻辑。
                      try {
                        const stale = window.tinymce && window.tinymce.get('bbsEditor');
                        if (stale) window.tinymce.remove(stale);
                      } catch (_) {}
                      textarea.style.display = '';
                      const directManager = window.tinymce;
                      if (!directManager || typeof directManager.init !== 'function') {
                        return {ok: false, detail: 'TinyMCE manager 未加载'};
                      }
                      await directManager.init({
                        target: textarea,
                        base_url: 'https://g.alicdn.com/tb-pc-page/bbs-assets/1.0.38/tinymce',
                        suffix: '.min',
                        menubar: false,
                        statusbar: false,
                        toolbar: 'undo redo | bold italic underline | bullist numlist | link table',
                        plugins: 'link lists advlist table wordcount autoresize',
                        min_height: Math.max(document.body.offsetHeight - 300, 1000),
                        max_height: 100000,
                        relative_urls: false,
                        convert_urls: false,
                        setup: editor => {
                          editor.on('init', () => {
                            const skeleton = document.querySelector('#SkeletonScreen');
                            if (skeleton) skeleton.style.display = 'none';
                          });
                        }
                      });
                      for (let i = 0; i < 40; i++) {
                        const editor = window.tinymce && window.tinymce.get('bbsEditor');
                        if (editor && editor.initialized) {
                          const skeleton = document.querySelector('#SkeletonScreen');
                          if (skeleton) skeleton.style.display = 'none';
                          return {ok: true, method: 'minimal-direct'};
                        }
                        await new Promise(resolve => setTimeout(resolve, 250));
                      }

                      // 在池化 Chromium 中少数上下文会让 TinyMCE 7 对已在 DOM
                      // 的 textarea 直接返回空 editors。给官方发布处理器提供它真正
                      // 依赖的最小 Editor API：提交按钮仍经 React St -> gN -> mtop，
                      // 这里只代替失效的富文本容器。
                      const host = document.createElement('div');
                      host.id = 'geo-bbsEditor-body';
                      host.contentEditable = 'true';
                      host.style.cssText = 'min-height:1000px;padding:16px;background:#fff;outline:none;';
                      textarea.insertAdjacentElement('afterend', host);
                      textarea.style.display = 'none';
                      const dom = {
                        select: (selector, scope) => Array.from((scope || host).querySelectorAll(selector)),
                        createHTML: (name, attrs) => {
                          const node = document.createElement(name);
                          Object.entries(attrs || {}).forEach(([key, value]) => node.setAttribute(key, value));
                          return node.outerHTML;
                        }
                      };
                      const selection = {
                        setContent: value => host.insertAdjacentHTML('beforeend', String(value || '')),
                        getNode: () => host
                      };
                      const adapter = {
                        id: 'bbsEditor', initialized: true, removed: false, dom, selection,
                        setContent: value => { host.innerHTML = String(value || ''); },
                        insertContent: value => host.insertAdjacentHTML('beforeend', String(value || '')),
                        getContent: options => options && options.format === 'text'
                          ? (host.innerText || host.textContent || '') : host.innerHTML,
                        getBody: () => host,
                        fire: () => {},
                        save: () => { textarea.value = host.innerHTML; },
                        focus: () => host.focus()
                      };
                      const manager = window.tinymce;
                      if (!manager || typeof manager.get !== 'function') {
                        return {ok: false, detail: 'TinyMCE manager 不可用'};
                      }
                      const originalGet = typeof manager.get === 'function' ? manager.get.bind(manager) : null;
                      manager.get = id => id === 'bbsEditor' ? adapter : (originalGet ? originalGet(id) : null);
                      try {
                        Object.defineProperty(manager, 'activeEditor', {
                          configurable: true, get: () => adapter, set: () => {}
                        });
                      } catch (_) {
                        manager.activeEditor = adapter;
                      }
                      window.tinyMCE = manager;
                      if (manager.get('bbsEditor') !== adapter || manager.activeEditor !== adapter) {
                        return {ok: false, detail: '富文本适配器未能接管 activeEditor'};
                      }
                      const skeleton = document.querySelector('#SkeletonScreen');
                      if (skeleton) skeleton.style.display = 'none';
                      return {ok: true, method: 'dom-adapter'};
                    }"""
                ),
                timeout=45,
            )
            if not result or not result.get("ok"):
                detail = result.get("detail", "未知原因") if isinstance(result, dict) else str(result)
                raise RuntimeError(detail)
            await page.locator("iframe#bbsEditor_ifr, #geo-bbsEditor-body").first.wait_for(
                state="visible", timeout=10000
            )
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("淘江湖 TinyMCE 兜底初始化失败", detail=str(exc)) from exc

    async def _upload_images(self, page: "Page", paths: list[str]) -> None:
        """调用普通帖编辑器自带的 taojianghu_pic_upload，再插入正文。

        页面常驻的 ``#picture`` 实际属于隐藏的返利文章表单，普通帖
        不会读取它。普通编辑器工具栏使用 webpack 55162.og(File)；
        这里用临时 file input 把 Playwright 本地文件交给同一官方上传器。
        """
        try:
            await self._dismiss_notification_prompt(page)
            await page.evaluate(
                """() => {
                  const old = document.querySelector('#geo-taojianghu-upload');
                  if (old) old.remove();
                  const input = document.createElement('input');
                  input.id = 'geo-taojianghu-upload';
                  input.type = 'file';
                  input.multiple = true;
                  input.accept = 'image/*';
                  input.style.display = 'none';
                  document.body.appendChild(input);
                  window.__geoTaoUpload = {status: 'waiting', urls: [], error: ''};
                  input.addEventListener('change', async () => {
                    try {
                      const chunks = window.webpackChunk_ali_tb_pc_page_tb_bbs_ssr;
                      let webpackRequire;
                      chunks.push([['geo_upload_' + Date.now()], {}, require => { webpackRequire = require; }]);
                      const uploader = webpackRequire(55162);
                      if (!uploader || typeof uploader.og !== 'function') throw new Error('官方图片上传模块不可用');
                      window.__geoTaoUpload.status = 'uploading';
                      const urls = [];
                      for (const file of Array.from(input.files || [])) {
                        const url = await uploader.og(file);
                        if (!url) throw new Error('图片空间未返回地址');
                        urls.push(url);
                      }
                      window.__geoTaoUpload = {status: 'done', urls, error: ''};
                    } catch (error) {
                      window.__geoTaoUpload = {status: 'error', urls: [], error: String(error)};
                    }
                  }, {once: true});
                }"""
            )
            control = page.locator("#geo-taojianghu-upload").first
            await control.set_input_files(paths)
            state: dict = {}
            for _ in range(180):
                await self._dismiss_notification_prompt(page)
                state = await page.evaluate("() => window.__geoTaoUpload || {}")
                if state.get("status") in ("done", "error"):
                    break
                await asyncio.sleep(0.5)
            urls = state.get("urls") or []
            if state.get("status") == "error":
                raise RuntimeError(state.get("error") or "图片空间返回上传失败")
            if len(urls) < len(paths):
                raise RuntimeError("图片上传超时或未取得远端地址")
            await page.evaluate(
                """urls => {
                  const ed = window.tinymce && window.tinymce.get('bbsEditor');
                  if (!ed || !ed.initialized) throw new Error('TinyMCE 未就绪');
                  const body = ed.getBody();
                  if (!body) throw new Error('TinyMCE 正文节点不可用');
                  const fragment = document.createDocumentFragment();
                  for (const url of urls) {
                    const p = document.createElement('p');
                    const img = document.createElement('img');
                    img.src = url;
                    p.appendChild(img);
                    fragment.appendChild(p);
                  }
                  body.insertBefore(fragment, body.firstChild);
                  ed.fire('input'); ed.fire('change'); ed.save();
                }""",
                urls,
            )
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("上传帖子图片失败", detail=str(exc)) from exc

    async def _dismiss_notification_prompt(self, page: "Page") -> None:
        """关闭淘宝全局通知订阅弹层；它会覆盖编辑器并干扰图片空间 SDK。"""
        try:
            deny = page.locator("#nua-deny").first
            if await deny.count() and await deny.is_visible():
                await deny.click(timeout=3000)
        except Exception:  # noqa: BLE001 弹层可能正好自行消失，不影响主流程
            pass

    async def _fill_tags(self, page: "Page", tags: list[str]) -> None:
        """淘江湖标签弹层最多 5 个、单个最多 8 字；逐个 Enter 后点击“完成”。"""
        clean: list[str] = []
        for raw in tags:
            tag = str(raw or "").strip()[:8]
            if tag and not tag.isdigit() and tag not in clean:
                clean.append(tag)
        if not clean:
            return
        try:
            await page.locator(".tag-item-btn:not(.disabled)").first.click(timeout=8000)
            # 真站是 Ant Select tags 模式：占位文案在 span 上，实际可输入控件没有
            # placeholder 属性，必须定位 selection-search-input。
            control = page.locator(".modal .ant-select-selection-search-input").first
            await control.wait_for(state="visible", timeout=8000)
            for tag in clean[:5]:
                await control.fill(tag)
                await control.press("Enter")
                await asyncio.sleep(0.2)
            save = page.locator(".modal .btn.save").first
            await save.click(timeout=8000)
            await page.locator(".modal").wait_for(state="hidden", timeout=8000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("填写淘江湖话题标签失败", detail=str(exc)) from exc


registry.register(CODE, TaojianghuPublisher)


def _post_receipt_accepted(body: str) -> bool:
    """Only an explicit content.post business success confirms this attempt."""
    try:
        data = json.loads(body)
    except (TypeError, ValueError):
        return False
    if not isinstance(data, dict):
        return False
    ret = data.get("ret")
    if isinstance(ret, list):
        return bool(ret) and str(ret[0]).upper().startswith("SUCCESS")
    if data.get("success") is True:
        return True
    return data.get("code") in (0, "0")
