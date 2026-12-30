"""今日头条(头条号)自媒体浏览器发文 publisher(逐字节移植自 Go
internal/domain/platform/toutiao/publisher.go)。

平台命门(高难度,务必先读 Go 主文件注释,这里只摘核心):

 1. 标题:textarea[placeholder*="标题"],硬限 2~30 字(超长截到 28+「…」)。React 受控组件,
    必须用**原生 value setter + dispatch input/change**(真键盘 type 在中英边界丢字)。

 2. 正文:ProseMirror(.ProseMirror contenteditable)。innerHTML 注入不认,用**合成
    ClipboardEvent('paste') 带 text/html** 让 ProseMirror 自己解析灌入。正文按「文字块 /
    独立图片行」**分段顺序**处理:文字块渲染干净 HTML 合成 paste;图片块走工具栏上传(原位保序)。
    每段 paste 后**轮询纯文本真增长**才算灌进去(对抗"保存失败/失焦"静默吞段 → 3000 字只进 699)。

 3. 插图:工具栏「图片」按钮(.syl-toolbar-button 里 SVG path d 起首指纹识别)→ 开 modal →
    隐藏 input[type=file] 直接 SetFiles → 等头条 CDN 预览 → 点「确定」让 ProseMirror commit 真 <img>
    (头条不渲染 markdown ![](),只有 commit 才出真图);commit 后验证 <img> 数增长,否则跳过该图。

 4. 封面顺序陷阱(命门):**封面必须在 fillBody 灌正文图之前设好**。先灌图头条会自动生成 3 张
    重复封面、被「请勿选择重复的封面」拦死且清不掉;先设单独封面头条才尊重、coverCount=1 顺利发。
    封面回落:**按正文出现顺序**取第一张能解析到本地文件的图(绝不 map 随机取,避免每次换图)。

 5. ⭐发布判定三套 + CDP 监听(最关键):头条 /article/publish 是 **auto-save 与真发布共用端点**,
    HTTP 恒 200,真成败在 body 的 code 里。旧版正式发布带 **_signature**;新版正式发布是带
    **msToken+a_bogus** 的 fetch。相同 URL 的 XHR auto-save 可能返 **7050「保存失败」=噪音**,
    绝不当发布失败。只认正式发布回执的 code==0 为成功(权威信号,比抓 DOM 文案可靠)。DOM
    文案只用来提前捕获失败/限频。检测循环 120s,给异步回执和瞬时失败充分处理时间。

 6. counter 稳定防发残文:头条无「已保存」稳态,唯一可靠的"内容真同步到云端"信号 = 底部「共 N 字」
    counter。灌完等 counter 稳定;发布前校验 counter 达 DOM 文字数的合理比例(<0.7 判云端没追平),
    不足则自救一次(nudge 触发全新 autosave),仍不足报错不发(绝不发残文)。

 7. 字节系 isTrusted 播种(warmupRealInput):用裸 CDP 鼠标移动(page.mouse.move,无点击无副作用)
    给风控真实输入熵池播种,防御纵深(非"保存失败"的修复,真因是 7050+早停)。

注:cookies/UA/14 段指纹/Client Hints 已由常驻池在 context 级注入,本 publisher **不重复注入**
cookie/指纹,直接驱动页面(故 Go 里的 ApplyCookies / checkRequiredCookies 生产入口校验在此省略,
由框架层承担;登录态失效仍由 classifyPage 重定向检测兜住 → LoginRequired)。
"""

from __future__ import annotations

import asyncio
from collections import Counter
from dataclasses import replace
from html.parser import HTMLParser

from ..intervention import same_target
import inspect
from io import BytesIO
import json
import math
from pathlib import Path
import re
import secrets
from datetime import datetime, timezone
from typing import TYPE_CHECKING, Any, Awaitable, Callable
from urllib.parse import parse_qs, urljoin, urlsplit, urlunsplit

from PIL import Image, ImageOps

from ..errors import (
    AccountBannedError,
    CaptchaError,
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    PyBrowserError,
    RateLimitError,
    UnknownError,
)
from ..logging import get_logger
from ..publish_protocol import SUBMIT_STATE_FINAL_STARTED
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..toutiao_subject import hash_toutiao_subject, read_toutiao_editor_subject
from ..toutiao_postsubmit import classify_first_page
from . import browserkit as bk
from . import formkit as fk
from . import registry
from .base import OnStep, Publisher, desktop_editor_prepared
from .healthcheck import check_authenticated_shell
from .page_rules import load_toutiao_page_rules
from .platform_rules_v2 import is_v2_rules_version, load_platform_rules_v2
from .toutiao_candidate_upload import CandidateUploadSurface

if TYPE_CHECKING:
    from playwright.async_api import Page

_log = get_logger("publishers.toutiao")

_COVER_BLOCKER_REGIONS = frozenset({
    "fixed_footer", "fixed_header", "overlay", "offscreen", "zero_rect", "other",
})


async def _prepare_candidate_cover_add_click(
    add: Any,
) -> tuple[dict[str, float] | None, str]:
    """Expose a real hit target without bypassing Playwright actionability checks."""
    if not hasattr(add, "evaluate"):
        return None, ""
    try:
        result = await add.evaluate(
            r"""
            el => {
              const viewportWidth = window.innerWidth;
              const viewportHeight = window.innerHeight;
              const pointGrid = [
                [0.5, 0.22], [0.5, 0.14], [0.3, 0.22], [0.7, 0.22],
                [0.5, 0.35], [0.5, 0.78], [0.5, 0.86], [0.22, 0.5],
                [0.78, 0.5], [0.22, 0.22], [0.78, 0.78],
              ];
              const insideViewport = (x, y) => (
                x >= 1 && x < viewportWidth - 1 &&
                y >= 1 && y < viewportHeight - 1
              );
              const probe = (relativeX, relativeY) => {
                const rect = el.getBoundingClientRect();
                if (rect.width <= 8 || rect.height <= 8) return {clear: false};
                const x = rect.left + Math.min(
                  rect.width - 4, Math.max(4, rect.width * relativeX),
                );
                const y = rect.top + Math.min(
                  rect.height - 4, Math.max(4, rect.height * relativeY),
                );
                if (!insideViewport(x, y)) return {clear: false};
                const hit = document.elementFromPoint(x, y);
                return {
                  clear: Boolean(hit && (hit === el || el.contains(hit))),
                  x: x - rect.left,
                  y: y - rect.top,
                };
              };
              const centerProbe = () => {
                const rect = el.getBoundingClientRect();
                if (rect.width <= 0 || rect.height <= 0) {
                  return {clear: false, inside: false, rect};
                }
                const x = rect.left + rect.width * 0.5;
                const y = rect.top + rect.height * 0.5;
                const inside = insideViewport(x, y);
                const hit = inside ? document.elementFromPoint(x, y) : null;
                return {
                  clear: Boolean(hit && (hit === el || el.contains(hit))),
                  inside,
                  hit,
                  rect,
                  x,
                  y,
                };
              };

              el.scrollIntoView({block: "center", inline: "nearest"});
              if (centerProbe().clear) return {mode: "center"};

              const scrollers = [];
              const rootScroller = document.scrollingElement;
              if (rootScroller) scrollers.push(rootScroller);
              let ancestor = el.parentElement;
              for (let depth = 0; ancestor && depth < 32; depth += 1) {
                const style = getComputedStyle(ancestor);
                if (
                  (style.overflowY === "auto" || style.overflowY === "scroll") &&
                  ancestor.scrollHeight > ancestor.clientHeight &&
                  !scrollers.includes(ancestor)
                ) {
                  scrollers.push(ancestor);
                }
                ancestor = ancestor.parentElement;
              }
              const snapshot = () => scrollers.map(node => node.scrollTop);
              const restore = positions => {
                positions.forEach((top, index) => {
                  scrollers[index].scrollTop = top;
                });
              };
              const scoreState = () => {
                const rect = el.getBoundingClientRect();
                const visibleWidth = Math.max(
                  0, Math.min(rect.right, viewportWidth) - Math.max(rect.left, 0),
                );
                const visibleHeight = Math.max(
                  0, Math.min(rect.bottom, viewportHeight) - Math.max(rect.top, 0),
                );
                let clearPoints = 0;
                for (const [relativeX, relativeY] of pointGrid) {
                  if (probe(relativeX, relativeY).clear) clearPoints += 1;
                }
                return clearPoints * (viewportWidth * viewportHeight + 1) +
                  visibleWidth * visibleHeight;
              };
              const initialPositions = snapshot();
              let bestPositions = initialPositions.slice();
              let bestScore = scoreState();
              const recordBest = () => {
                const score = scoreState();
                if (score > bestScore) {
                  bestScore = score;
                  bestPositions = snapshot();
                }
              };
              const checkAdjustedState = () => {
                if (centerProbe().clear) return true;
                recordBest();
                return false;
              };

              for (let index = 0; index < scrollers.length; index += 1) {
                for (const target of ["upper", "start", "end"]) {
                  restore(initialPositions);
                  const rect = el.getBoundingClientRect();
                  let delta = 0;
                  if (target === "upper") {
                    delta = rect.top + rect.height * 0.5 - viewportHeight * 0.32;
                  } else if (target === "start") {
                    delta = rect.top - 4;
                  } else {
                    delta = rect.bottom - (viewportHeight - 4);
                  }
                  scrollers[index].scrollTop += delta;
                  if (checkAdjustedState()) return {mode: "center"};
                }
              }
              restore(initialPositions);
              el.scrollIntoView({block: "start", inline: "nearest"});
              if (checkAdjustedState()) return {mode: "center"};
              restore(initialPositions);
              el.scrollIntoView({block: "end", inline: "nearest"});
              if (checkAdjustedState()) return {mode: "center"};

              restore(bestPositions);
              for (const [relativeX, relativeY] of pointGrid) {
                const point = probe(relativeX, relativeY);
                if (point.clear) {
                  return {mode: "offset", x: point.x, y: point.y};
                }
              }

              const center = centerProbe();
              let blocker = "other";
              if (center.rect.width <= 0 || center.rect.height <= 0) {
                blocker = "zero_rect";
              } else if (!center.inside) {
                blocker = "offscreen";
              } else if (center.hit && !(center.hit === el || el.contains(center.hit))) {
                let fixedBlocker = null;
                let node = center.hit.nodeType === Node.ELEMENT_NODE ? center.hit : null;
                for (let depth = 0; node && depth < 24; depth += 1) {
                  const position = getComputedStyle(node).position;
                  if (position === "fixed" || position === "sticky") {
                    fixedBlocker = node;
                    break;
                  }
                  node = node.parentElement;
                }
                if (fixedBlocker) {
                  const blockerRect = fixedBlocker.getBoundingClientRect();
                  const coversMostViewport = (
                    blockerRect.width >= viewportWidth * 0.8 &&
                    blockerRect.height >= viewportHeight * 0.5
                  );
                  if (coversMostViewport) {
                    blocker = "overlay";
                  } else if (
                    blockerRect.bottom >= viewportHeight - 1 &&
                    blockerRect.top >= viewportHeight * 0.5
                  ) {
                    blocker = "fixed_footer";
                  } else if (
                    blockerRect.top <= 1 &&
                    blockerRect.bottom <= viewportHeight * 0.5
                  ) {
                    blocker = "fixed_header";
                  } else {
                    blocker = "overlay";
                  }
                } else {
                  blocker = "overlay";
                }
              }
              return {mode: "blocked", blocker};
            }
            """
        )
    except Exception:  # noqa: BLE001 best-effort viewport clearance
        return None, ""
    if not isinstance(result, dict):
        return None, ""
    if result.get("mode") == "offset":
        x = result.get("x")
        y = result.get("y")
        if (
            isinstance(x, (int, float))
            and not isinstance(x, bool)
            and math.isfinite(float(x))
            and float(x) > 0
            and isinstance(y, (int, float))
            and not isinstance(y, bool)
            and math.isfinite(float(y))
            and float(y) > 0
        ):
            return {"x": float(x), "y": float(y)}, ""
    if result.get("mode") == "blocked":
        blocker = result.get("blocker")
        if isinstance(blocker, str) and blocker in _COVER_BLOCKER_REGIONS:
            return None, blocker
        return None, "other"
    return None, ""


_COVER_DIAGNOSTIC_STAGES = frozenset({
    "single_not_requested", "single_radio", "single_drawer_open",
    "single_file_input", "single_file_dispatch", "single_upload_ack",
    "single_drawer_confirm", "single_commit_thumbnail",
    "no_cover_select", "no_cover_recheck", "pre_submit_cover",
})
_COVER_TERMINAL_SUBSTAGES = {
    "single_not_requested": "toutiao_cover_not_requested",
    "single_radio": "toutiao_cover_radio",
    "single_drawer_open": "toutiao_cover_drawer_open",
    "single_file_input": "toutiao_cover_file_input",
    "single_file_dispatch": "toutiao_cover_file_dispatch",
    "single_upload_ack": "toutiao_cover_upload_ack",
    "single_drawer_confirm": "toutiao_cover_commit",
    "single_commit_thumbnail": "toutiao_cover_commit",
    "no_cover_select": "toutiao_cover_recheck",
    "no_cover_recheck": "toutiao_cover_recheck",
    "pre_submit_cover": "toutiao_cover_recheck",
}
_COVER_PRECHECK_SUBSTAGES = frozenset({
    "toutiao_cover_existing_thumbnail",
    "toutiao_cover_overlay_present",
})
_COVER_ACCOUNT_SIGNALS = frozenset({
    "no_strong_signal", "login", "bind_mobile", "register", "captcha",
    "ban", "no_creator", "probe_error", "other",
})
_COVER_READBACK_SUBSTAGES = {
    "missing": "toutiao_cover_thumbnail_missing",
    "ambiguous": "toutiao_cover_thumbnail_ambiguous",
    "mismatch": "toutiao_cover_thumbnail_mismatch",
    "unreadable": "toutiao_cover_thumbnail_unreadable",
    "unstable": "toutiao_cover_thumbnail_unstable",
}
_COVER_RECHECK_SUBSTAGES = {
    "group": "toutiao_cover_recheck_group",
    "group_missing": "toutiao_cover_recheck_group_missing",
    "group_multiple": "toutiao_cover_recheck_group_multiple",
    "group_hidden": "toutiao_cover_recheck_group_hidden",
    "group_probe": "toutiao_cover_recheck_group_probe",
    "label": "toutiao_cover_recheck_label",
    "click": "toutiao_cover_recheck_click",
    "readback": "toutiao_cover_recheck_readback",
}
_BODY_WRITE_DIAGNOSTIC_STAGES = frozenset({
    "body_write", "image_mapping", "image_upload", "image_commit",
    "image_focus", "image_toolbar", "image_file_input",
    "image_file_dispatch", "image_preview",
    "html_paste_prepare", "html_paste_dispatch", "html_paste_readback",
    "html_paste_route_changed", "html_paste_marker_missing", "html_paste_unaccepted",
})


def _record_body_write_failure(stage: str, exc: BaseException | None = None) -> None:
    """Attach and log only bounded labels; exception text can contain content."""
    if stage not in _BODY_WRITE_DIAGNOSTIC_STAGES:
        stage = "body_write"
    if exc is not None:
        try:
            setattr(exc, "body_write_substage", stage)
        except Exception:  # noqa: BLE001 - diagnostics must not hide the original failure
            pass
    name = type(exc).__name__ if exc is not None else "OtherError"
    kind = name if name in bk.DIAGNOSTIC_ERROR_TYPES else "OtherError"
    _log.warning("头条正文写入失败", extra={"fields": {
        "platform": CODE, "body_write_substage": stage, "exception_type": kind,
    }})


def _toutiao_readback_failure_stage(
    state: str, actual: bk.StructureSummary,
) -> str:
    """Keep DOM readback reasons fixed and free of article text or page data."""
    if state == "route_changed":
        return "readback.toutiao.route_changed"
    if state == "marker_replaced":
        return "readback.toutiao.marker_replaced"
    if state == "editor_missing":
        return "readback.toutiao.editor_missing"
    if state == "unreadable":
        return "readback.toutiao.unreadable"
    if not actual.text_length:
        return "readback.toutiao.empty"
    return "readback.toutiao.text_mismatch"


def _toutiao_structure_mismatch_stage(
    expected: bk.StructureSummary, actual: bk.StructureSummary,
    *, relax_heading_scope: bool = False, relax_table_cell_kind: bool = False,
) -> str:
    """Name the first structural difference without persisting article text."""
    if (expected.text_length != actual.text_length
            or expected.text_fingerprint != actual.text_fingerprint):
        return "readback.toutiao.text_mismatch"
    if expected.heading != actual.heading:
        return "readback.toutiao.heading_count_mismatch"
    if not relax_heading_scope and expected.heading_text_fingerprint != actual.heading_text_fingerprint:
        return "readback.toutiao.heading_text_scope_mismatch"
    if not relax_heading_scope and expected.heading_level_fingerprint != actual.heading_level_fingerprint:
        return "readback.toutiao.heading_level_mismatch"
    if not relax_heading_scope and expected.heading_fingerprint != actual.heading_fingerprint:
        return "readback.toutiao.heading_text_scope_mismatch"
    if expected.table != actual.table:
        return "readback.toutiao.table_count_mismatch"
    if expected.table_shape_fingerprint != actual.table_shape_fingerprint:
        return "readback.toutiao.table_shape_mismatch"
    if expected.table_cell_text_fingerprint != actual.table_cell_text_fingerprint:
        return "readback.toutiao.table_cell_text_mismatch"
    table_kind_only = _toutiao_table_cell_kind_only(expected, actual)
    if (expected.table_cell_kind_fingerprint != actual.table_cell_kind_fingerprint
            and not (relax_table_cell_kind and table_kind_only)):
        return "readback.toutiao.table_cell_kind_mismatch"
    if relax_table_cell_kind and table_kind_only:
        actual = replace(actual, table_fingerprint=expected.table_fingerprint)
    # Toutiao's ProseMirror editor strips <em>/<i> italic marks to plain text on
    # paste while preserving exact characters and every other rich structure.
    if (relax_table_cell_kind and expected.italic > 0 and actual.italic == 0
            and not actual.italic_fingerprint):
        actual = replace(
            actual,
            italic=expected.italic,
            italic_fingerprint=expected.italic_fingerprint,
        )
    groups = (
        ("paragraph", ("paragraph", "paragraph_fingerprint")),
        ("bold", ("bold", "bold_fingerprint")),
        ("list", ("list_item", "list_fingerprint")),
        ("table", ("table", "table_fingerprint")),
        ("image", ("image", "image_order_fingerprint", "image_anchor_fingerprint")),
        ("link", ("link", "link_fingerprint", "link_target_fingerprint")),
        ("blockquote", ("blockquote", "blockquote_fingerprint")),
        ("code", ("code", "code_fingerprint")),
        ("italic", ("italic", "italic_fingerprint")),
    )
    for category, fields in groups:
        if any(getattr(expected, field) != getattr(actual, field) for field in fields):
            return f"readback.toutiao.{category}_mismatch"
    return "readback.toutiao.structure_mismatch"


def _toutiao_structure_preserved(
    expected: bk.StructureSummary, actual: bk.StructureSummary,
    *, relax_heading_scope: bool = False, relax_table_cell_kind: bool = False,
) -> bool:
    """Allow only reviewed rendering changes after exact text and cell checks."""
    if bk.format_structure_preserved(expected, actual, "rich"):
        return True
    if not (expected.text_fingerprint and actual.text_fingerprint == expected.text_fingerprint
            and expected.text_length == actual.text_length):
        return False
    aligned = actual
    if (expected.heading_level_fingerprint != actual.heading_level_fingerprint
            or expected.heading_fingerprint != actual.heading_fingerprint):
        if not (
            expected.heading > 0 and actual.heading == expected.heading
            and (expected.heading_level_fingerprint != actual.heading_level_fingerprint
                 or (relax_heading_scope and
                     expected.heading_text_fingerprint != actual.heading_text_fingerprint))
            and (relax_heading_scope or (
                expected.heading_text_fingerprint
                and actual.heading_text_fingerprint == expected.heading_text_fingerprint
            ))
        ):
            return False
        aligned = replace(
            aligned,
            heading_level_fingerprint=expected.heading_level_fingerprint,
            heading_fingerprint=expected.heading_fingerprint,
            heading_text_fingerprint=(
                expected.heading_text_fingerprint if relax_heading_scope
                else actual.heading_text_fingerprint
            ),
        )
    if expected.table_fingerprint != actual.table_fingerprint:
        if not (relax_table_cell_kind and _toutiao_table_cell_kind_only(expected, actual)):
            return False
        aligned = replace(aligned, table_fingerprint=expected.table_fingerprint)
    if (relax_table_cell_kind and expected.italic > 0 and aligned.italic == 0
            and not aligned.italic_fingerprint):
        aligned = replace(
            aligned,
            italic=expected.italic,
            italic_fingerprint=expected.italic_fingerprint,
        )
    return bk.format_structure_preserved(expected, aligned, "rich")


def _toutiao_table_cell_kind_only(
    expected: bk.StructureSummary, actual: bk.StructureSummary,
) -> bool:
    return bool(
        expected.table > 0 and actual.table == expected.table
        and expected.table_shape_fingerprint
        and actual.table_shape_fingerprint == expected.table_shape_fingerprint
        and expected.table_cell_text_fingerprint
        and actual.table_cell_text_fingerprint == expected.table_cell_text_fingerprint
        and expected.table_cell_kind_fingerprint
        and actual.table_cell_kind_fingerprint != expected.table_cell_kind_fingerprint
    )


class _QuoteWrapperProbe(HTMLParser):
    """Recognize only one direct paragraph wrapper per ProseMirror quote."""

    _VOID = frozenset({"area", "base", "br", "col", "embed", "hr", "img",
                       "input", "link", "meta", "param", "source", "track", "wbr"})

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.tags: list[str] = []
        self.quote_paragraphs: list[int] = []
        self.invalid = False

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        tag = tag.lower()
        parent = self.tags[-1] if self.tags else ""
        inside_quote = "blockquote" in self.tags
        if tag == "blockquote":
            if inside_quote:
                self.invalid = True
            self.quote_paragraphs.append(0)
        elif inside_quote:
            if tag == "p":
                if parent != "blockquote":
                    self.invalid = True
                self.quote_paragraphs[-1] += 1
            elif parent == "blockquote":
                self.invalid = True
        if tag not in self._VOID:
            self.tags.append(tag)

    def handle_startendtag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self.handle_starttag(tag, attrs)
        if tag.lower() not in self._VOID:
            self.handle_endtag(tag)

    def handle_endtag(self, tag: str) -> None:
        tag = tag.lower()
        if tag in self._VOID:
            return
        if not self.tags or self.tags[-1] != tag:
            self.invalid = True
            return
        self.tags.pop()

    def handle_data(self, data: str) -> None:
        if "blockquote" in self.tags and "p" not in self.tags and data.strip():
            self.invalid = True

    def exactly_one_paragraph_per_quote(self, expected_quotes: int) -> bool:
        return (
            not self.invalid and not self.tags
            and len(self.quote_paragraphs) == expected_quotes
            and all(count == 1 for count in self.quote_paragraphs)
        )


def _toutiao_single_quote_wrapper_preserved(
    expected: bk.StructureSummary, actual: bk.StructureSummary,
    html: str, source_map: dict[str, str], *,
    relax_heading_scope: bool, relax_table_cell_kind: bool,
) -> bool:
    """Accept a quote's single <p> only after every other structure agrees."""
    if (expected.blockquote <= 0 or actual.blockquote != expected.blockquote
            or actual.paragraph != expected.paragraph + expected.blockquote
            or _toutiao_structure_mismatch_stage(
                expected, actual, relax_heading_scope=relax_heading_scope,
                relax_table_cell_kind=relax_table_cell_kind,
            ) != "readback.toutiao.paragraph_mismatch"):
        return False
    probe = _QuoteWrapperProbe()
    try:
        probe.feed(html)
        probe.close()
    except Exception:  # noqa: BLE001 malformed editor HTML cannot prove equivalence
        return False
    if not probe.exactly_one_paragraph_per_quote(expected.blockquote):
        return False
    normalized = _summarize_mapped_body(
        html, source_map, normalize_single_container_paragraphs=True,
        normalize_quote_paragraphs=True,
    )
    return _toutiao_structure_preserved(
        expected, normalized, relax_heading_scope=relax_heading_scope,
        relax_table_cell_kind=relax_table_cell_kind,
    )


def _cover_exception_type(exc: BaseException | None) -> str:
    if exc is None:
        return ""
    name = type(exc).__name__
    return name if name in bk.DIAGNOSTIC_ERROR_TYPES else "OtherError"


def _rgb_on_white(image: Image.Image) -> Image.Image:
    """Composite transparent inputs over white to match Chromium img rendering."""
    if image.mode in ("RGBA", "LA") or (
        image.mode == "P" and "transparency" in image.info
    ):
        rgba = image.convert("RGBA")
        canvas = Image.new("RGBA", rgba.size, (255, 255, 255, 255))
        canvas.alpha_composite(rgba)
        return canvas.convert("RGB")
    return image.convert("RGB")


def _structural_cover_match(original: Image.Image, target: Image.Image) -> bool:
    """Match a real textured cover across Toutiao crop/aspect/scrim transforms.

    Rejects blank, solid-color, placeholder, color-swapped, and unrelated covers
    by requiring spatial texture in both images, high global RGB + spatial ZNCC,
    bounded positive contrast gain, and low shared-scalar neutral-scrim MAE.
    """
    tw, th = target.size
    sw, sh = original.size
    if tw < 32 or th < 32 or sw < 16 or sh < 16:
        return False
    scale = min(1.0, max((tw * 3) / sw, (th * 3) / sh))
    working = (
        original.resize(
            (max(32, int(sw * scale)), max(32, int(sh * scale))),
            Image.Resampling.BILINEAR,
        )
        if scale < 1.0 else original
    )
    ww, wh = working.size

    target_ratio = tw / th
    working_ratio = ww / wh
    boxes = (
        (int(tw * 0.08), int(th * 0.08), int(tw * 0.80), int(th * 0.58)),
        (int(tw * 0.08), int(th * 0.22), int(tw * 0.92), int(th * 0.62)),
        (int(tw * 0.10), int(th * 0.10), int(tw * 0.90), int(th * 0.72)),
        (int(tw * 0.10), int(th * 0.06), int(tw * 0.90), int(th * 0.50)),
    )
    target_patches = []
    for box in boxes:
        if box[2] - box[0] < 16 or box[3] - box[1] < 12:
            continue
        t_px = list(target.crop(box).resize((12, 12), Image.Resampling.BOX).getdata())
        t_vals = [float(v) for pixel in t_px for v in pixel]
        t_ch_means = [sum(pixel[c] for pixel in t_px) / 144.0 for c in range(3)]
        t_sp_dt = [pixel[c] - t_ch_means[c] for pixel in t_px for c in range(3)]
        t_sp_sq = sum(v * v for v in t_sp_dt)
        if math.sqrt(t_sp_sq / 432.0) < 2.5:
            continue
        t_mean = sum(t_vals) / 432.0
        t_dt = [v - t_mean for v in t_vals]
        t_sq = sum(v * v for v in t_dt)
        if t_sq < 1e-6 or t_sp_sq < 1e-6:
            continue
        t_norm = math.sqrt(t_sq)
        t_sp_norm = math.sqrt(t_sp_sq)
        target_patches.append(
            (box, t_vals, t_dt, t_sp_dt, t_mean, t_norm, t_sp_norm)
        )
    if not target_patches:
        return False

    fine_centers = tuple(i / 20.0 for i in range(21))
    zoom_centers = tuple(i / 10.0 for i in range(11))
    fine_search_centers = (
        0.0, 0.25, 0.5, 0.75, 1.0,
        *(center for center in fine_centers
          if center not in {0.0, 0.25, 0.5, 0.75, 1.0}),
    )
    zoom_search_centers = (
        0.0, 0.5, 1.0,
        *(center for center in zoom_centers if center not in {0.0, 0.5, 1.0}),
    )

    def candidates():
        yield working.resize((tw, th), Image.Resampling.BICUBIC)
        yield ImageOps.pad(
            working, (tw, th), method=Image.Resampling.BICUBIC,
            color=(255, 255, 255),
        )

        # Sparse horizontal or vertical details need a fine crop-position
        # search. Keep the 88% cropper-zoom search smaller to bound latency.
        for zoom, positions in (
            (1.0, fine_search_centers), (0.88, zoom_search_centers),
        ):
            zw, zh = max(16, int(ww * zoom)), max(16, int(wh * zoom))
            if working_ratio < target_ratio:
                for cy in positions:
                    left = int(round((ww - zw) * 0.5))
                    top = int(round((wh - zh) * cy))
                    sub = working.crop((left, top, left + zw, top + zh))
                    yield ImageOps.fit(
                        sub, (tw, th), method=Image.Resampling.BILINEAR,
                        centering=(0.5, cy),
                    )
            elif working_ratio > target_ratio:
                for cx in positions:
                    left = int(round((ww - zw) * cx))
                    top = int(round((wh - zh) * 0.5))
                    sub = working.crop((left, top, left + zw, top + zh))
                    yield ImageOps.fit(
                        sub, (tw, th), method=Image.Resampling.BILINEAR,
                        centering=(cx, 0.5),
                    )
            else:
                yield working.resize((tw, th), Image.Resampling.BILINEAR)

        # The drawer first crops to a platform aspect ratio, then either
        # stretches or fits that crop into the rendered thumbnail.
        drawer_ratios = (16 / 9, 3 / 2, 4 / 3)
        for position in fine_search_centers:
            for ratio in drawer_ratios:
                cw = min(ww, int(round(wh * ratio)))
                ch = min(wh, int(round(cw / ratio)))
                if cw < 16 or ch < 16:
                    continue
                if working_ratio < ratio:
                    center = (0.5, position)
                elif working_ratio > ratio:
                    center = (position, 0.5)
                elif position == 0.5:
                    center = (0.5, 0.5)
                else:
                    continue
                cropped = ImageOps.fit(
                    working, (cw, ch), method=Image.Resampling.BILINEAR,
                    centering=center,
                )
                yield cropped.resize((tw, th), Image.Resampling.BILINEAR)
                if not math.isclose(
                    ratio, target_ratio, rel_tol=0.0, abs_tol=1e-6,
                ):
                    yield ImageOps.fit(
                        cropped, (tw, th), method=Image.Resampling.BILINEAR,
                    )

    for candidate in candidates():
        for (
            box, t_vals, t_dt, t_sp_dt, t_mean, t_norm, t_sp_norm,
        ) in target_patches:
            s_px = list(
                candidate.crop(box).resize((12, 12), Image.Resampling.BOX).getdata()
            )
            s_vals = [float(v) for pixel in s_px for v in pixel]
            s_ch_means = [sum(pixel[c] for pixel in s_px) / 144.0 for c in range(3)]
            s_sp_ds = [pixel[c] - s_ch_means[c] for pixel in s_px for c in range(3)]
            s_sp_sq = sum(v * v for v in s_sp_ds)
            if math.sqrt(s_sp_sq / 432.0) < 3.5:
                continue
            s_mean = sum(s_vals) / 432.0
            s_ds = [v - s_mean for v in s_vals]
            s_sq = sum(v * v for v in s_ds)
            if s_sq < 1e-6 or s_sp_sq < 1e-6:
                continue
            dot = sum(a * b for a, b in zip(s_ds, t_dt))
            corr = dot / (math.sqrt(s_sq) * t_norm)
            if corr < 0.85:
                continue
            scorr = sum(a * b for a, b in zip(s_sp_ds, t_sp_dt)) / (
                math.sqrt(s_sp_sq) * t_sp_norm
            )
            if scorr < 0.83:
                continue
            gain = dot / s_sq
            if not 0.35 <= gain <= 1.45:
                continue
            offset = t_mean - gain * s_mean
            mae = (
                sum(abs(tv - (gain * sv + offset)) for sv, tv in zip(s_vals, t_vals))
                / 432.0
            )
            if mae <= 22.0:
                return True
    return False


def _same_rendered_image(
    preview: bytes, thumbnail: bytes, reference: bytes | None = None,
) -> bool:
    """Compare in-memory rendered pictures when Toutiao rewrites the CDN key."""
    try:
        with Image.open(BytesIO(preview)) as source, Image.open(BytesIO(thumbnail)) as target:
            source_rgb = _rgb_on_white(source)
            target_rgb = _rgb_on_white(target)

            def center_grid(image):
                image = _rgb_on_white(image)
                width, height = image.size
                if width < 1 or height < 1:
                    raise ValueError("empty screenshot")
                margin_x, margin_y = width // 8, height // 8
                image = image.crop((
                    margin_x, margin_y, width - margin_x, height - margin_y,
                ))
                return image.resize((16, 16), Image.Resampling.BILINEAR)

            left = center_grid(source_rgb)
            right = center_grid(target_rgb)
            left_pixels = list(left.getdata())
            right_pixels = list(right.getdata())
            differences = [
                max(abs(a - b) for a, b in zip(first, second))
                for first, second in zip(left_pixels, right_pixels)
            ]
            if sum(differences) / len(differences) <= 24 and sum(
                difference <= 40 for difference in differences
            ) >= 224:
                def spatial_delta(pixels) -> tuple[list[float], float]:
                    means = [
                        sum(pixel[channel] for pixel in pixels) / len(pixels)
                        for channel in range(3)
                    ]
                    delta = [
                        pixel[channel] - means[channel]
                        for pixel in pixels for channel in range(3)
                    ]
                    return delta, math.sqrt(
                        sum(value * value for value in delta)
                    )

                # A pale, sparse certificate can be close in mean color to a
                # blank or generic icon placeholder. When a reference exists,
                # textured inputs must retain the same spatial pattern or fall
                # through to the crop-aware structural comparison below.
                left_spatial, left_spatial_norm = spatial_delta(left_pixels)
                right_spatial, right_spatial_norm = spatial_delta(right_pixels)
                left_spatial_std = left_spatial_norm / math.sqrt(768.0)
                right_spatial_std = right_spatial_norm / math.sqrt(768.0)
                spatial_corr = (
                    sum(a * b for a, b in zip(left_spatial, right_spatial))
                    / (left_spatial_norm * right_spatial_norm)
                    if left_spatial_norm > 1e-6 and right_spatial_norm > 1e-6
                    else 0.0
                )
                if (
                    reference is None
                    or (
                        left_spatial_std >= 3.5
                        and right_spatial_std >= 2.5
                        and spatial_corr >= 0.83
                    )
                ):
                    return True
            # The local solid-color sample can be checked against its original
            # file even when the page adds chrome around preview/thumbnail.
            if reference is None:
                return False
            with Image.open(BytesIO(reference)) as original_raw:
                original = _rgb_on_white(ImageOps.exif_transpose(original_raw))
                orig_extrema = original.getextrema()
                original_is_solid = max(hi - lo for lo, hi in orig_extrema) <= 10
                # Toutiao may center-crop a 16:9 upload into a narrower cover
                # thumbnail. The thumbnail element screenshot can include a
                # full-width bottom "edit/replace" action bar, rounded corners,
                # and a top corner badge/delete icon. Compare uncovered
                # interior bands after the same crop while keeping strict
                # per-pixel agreement so blank/wrong thumbnails fail closed.
                fitted = ImageOps.fit(
                    original, target_rgb.size, method=Image.Resampling.BICUBIC,
                )

                def region_matches(box, *, mean_limit: float) -> bool:
                    left_x, top_y, right_x, bottom_y = box
                    if right_x - left_x < 16 or bottom_y - top_y < 12:
                        return False
                    target_crop = target_rgb.crop(box)
                    if not original_is_solid and max(
                        hi - lo for lo, hi in target_crop.getextrema()
                    ) <= 10:
                        return False
                    source_pixels = list(
                        fitted.crop(box).resize(
                            (16, 16), Image.Resampling.BILINEAR,
                        ).getdata()
                    )
                    target_pixels = list(
                        target_crop.resize(
                            (16, 16), Image.Resampling.BILINEAR,
                        ).getdata()
                    )
                    differences = [
                        max(abs(a - b) for a, b in zip(left, right))
                        for left, right in zip(source_pixels, target_pixels)
                    ]
                    return (
                        sum(differences) / 256 <= mean_limit
                        and sum(diff <= 40 for diff in differences) >= 240
                    )

                width, height = target_rgb.size
                if width >= 32 and height >= 32 and (
                    region_matches(
                        (
                            int(width * 0.08),
                            int(height * 0.08),
                            int(width * 0.80),
                            int(height * 0.58),
                        ),
                        mean_limit=18,
                    )
                    or region_matches(
                        (
                            int(width * 0.08),
                            int(height * 0.24),
                            int(width * 0.92),
                            int(height * 0.60),
                        ),
                        mean_limit=18,
                    )
                    or _structural_cover_match(original, target_rgb)
                ):
                    return True

                if not original_is_solid:
                    return False
                original_pixels = list(center_grid(original).getdata())
            original_means = [sum(pixel[channel] for pixel in original_pixels) / 256
                              for channel in range(3)]
            if sum(
                max(abs(pixel[channel] - original_means[channel])
                    for channel in range(3)) <= 5
                for pixel in original_pixels
            ) < 248:
                return False
            left_means = [sum(pixel[channel] for pixel in left_pixels) / 256
                          for channel in range(3)]
            right_means = [sum(pixel[channel] for pixel in right_pixels) / 256
                           for channel in range(3)]
            return (
                max(abs(a - b) for a, b in zip(left_means, original_means)) <= 12
                and max(abs(a - b) for a, b in zip(right_means, original_means)) <= 40
            )
    except Exception:
        return False


def _record_cover_failure(
    stage: str, exc: BaseException | None = None, *, error_type: str = "",
    account_signal: str = "", readback_state: str = "",
) -> None:
    """Log only bounded stage and exception labels; never body, URL or path."""
    if stage not in _COVER_DIAGNOSTIC_STAGES:
        stage = "single_not_requested"
    kind = _cover_exception_type(exc) or (
        error_type if error_type in bk.DIAGNOSTIC_ERROR_TYPES else ""
    )
    fields = {"cover_stage": stage, "exception_type": kind}
    if account_signal in _COVER_ACCOUNT_SIGNALS:
        fields["cover_account_signal"] = account_signal
    if readback_state in _COVER_READBACK_SUBSTAGES:
        fields["cover_readback_state"] = readback_state
    _log.warning("头条封面准备失败", extra={"fields": fields})


def _mark_terminal_cover_failure(stage: str) -> None:
    """Persist only a fixed cover substage when publishing must stop."""
    bk.mark_failure_substage(
        _COVER_TERMINAL_SUBSTAGES.get(stage, "toutiao_cover_entry")
    )

CODE = "toutiao"


# 默认线上 URL(测试可通过实例字段覆盖指向本地假编辑器)。
_DEFAULT_HOME_URL = "https://mp.toutiao.com/"
_DEFAULT_EDITOR_URL = "https://mp.toutiao.com/profile_v4/graphic/publish"
_DEFAULT_ARTICLES_URL = "https://mp.toutiao.com/profile_v4/graphic/articles"
_POST_ACCEPT_NATURAL_REDIRECT_WAIT_S = 5.0
# 文章公开链接格式:item/<pgc_id>/(审核中文章拿到的也是这个 pgc_id,审核通过后可访问)。
_ARTICLE_URL_PREFIX = "https://www.toutiao.com/item/"

# 头条图文发布表单当前把「作品声明」作为必填项。普通企业稿统一选择这个平台
# 提供的中性声明；未选时最终按钮会被前端校验拦截，却不一定产生可识别的 toast。
_PERSONAL_OPINION_DECLARATION = "个人观点，仅供参考"


def _declaration_click_failure(exc: Exception) -> str:
    """Classify the single attempted click without retaining browser text."""
    detail = str(exc).lower()
    if "intercept" in detail and "pointer" in detail:
        return "intercepted"
    if "detached" in detail or "not attached" in detail:
        return "detached"
    if "disabled" in detail or "not enabled" in detail:
        return "disabled"
    if type(exc).__name__ == "TimeoutError":
        return "timeout"
    return "other"


def _declaration_count_bucket(value: int) -> str:
    return "2_plus" if value >= 2 else str(value)


def _declaration_bool_state(value: bool | None) -> str:
    return "unobserved" if value is None else "yes" if value else "no"


def _empty_declaration_probe() -> dict[str, str]:
    return {
        "visible_matches": "unobserved", "owners": "unobserved",
        "attached": "unobserved", "visible": "unobserved",
        "enabled": "unobserved", "occlusion": "unobserved",
        "checked_before": "unobserved", "checked_after": "unobserved",
    }


async def _declaration_owner_structure(owner) -> dict[str, str]:
    """Read fixed hit-test categories only; never return DOM or page text."""
    try:
        observed = await asyncio.wait_for(owner.evaluate("""el => {
            const attached = el.isConnected ? 'yes' : 'no';
            const rect = el.getBoundingClientRect();
            const style = getComputedStyle(el);
            const visible = rect.width > 0 && rect.height > 0 &&
                style.display !== 'none' && style.visibility !== 'hidden';
            const enabled = !el.matches(':disabled') &&
                !el.closest('[aria-disabled="true"],[inert]');
            let occlusion = 'unobserved';
            if (visible) {
                const x = rect.left + rect.width / 2;
                const y = rect.top + rect.height / 2;
                if (x < 0 || y < 0 || x >= innerWidth || y >= innerHeight)
                    occlusion = 'offscreen';
                else {
                    const hit = document.elementFromPoint(x, y);
                    occlusion = hit && (hit === el || el.contains(hit))
                        ? 'clear' : 'blocked';
                }
            }
            return {attached, visible: visible ? 'yes' : 'no',
                enabled: enabled ? 'yes' : 'no', occlusion};
        }"""), timeout=1.5)
    except Exception:  # noqa: BLE001 - a stale owner is a bounded unknown
        return {}
    allowed = {
        "attached": {"yes", "no"}, "visible": {"yes", "no"},
        "enabled": {"yes", "no"},
        "occlusion": {"clear", "blocked", "offscreen", "unobserved"},
    }
    if not isinstance(observed, dict) or any(
        observed.get(key) not in values for key, values in allowed.items()
    ):
        return {}
    return {key: observed[key] for key in allowed}


# 工具栏「图片」按钮的 SVG path d 起首指纹(山形 icon)。index 随改版漂移,用 SVG path 更稳。
_IMAGE_BTN_SVG_PATH_PREFIX = "M1 12.5l7.921"
_IMAGE_TOOLBAR_READY_TIMEOUT_S = 12.0
_IMAGE_COMMIT_TIMEOUT_S = 15.0
_IMAGE_OUTER_TOOLBAR_MAX_DEPTH = 6
_IMAGE_OUTER_TOOLBAR_MAX_CONTROLS = 32
_IMAGE_TOOLBAR_DIAGNOSTIC_REASONS = frozenset({
    "editor_missing", "editor_ambiguous", "no_toolbar_scope",
    "semantic_only", "hidden_toolbar", "multiple_svg",
    "multiple_labels", "icon_unmatched", "probe_inconsistent", "probe_error",
    "outer_absent", "outer_unique", "outer_ambiguous", "outer_disabled",
    "outer_scope_wide",
})

_BODY_SELECTORS = (".ProseMirror",)
_BODY_MARKER = "data-geo-toutiao-body"
_MARKED_BODY_SELECTOR = f'[{_BODY_MARKER}="1"]'

# Native clipboard belongs to the browser process, not to a page. Serialize
# Toutiao writes so two accounts cannot paste each other's drafts.
_NATIVE_CLIPBOARD_LOCK = asyncio.Lock()

# 头条标题硬限。
_TITLE_MAX_RUNES = 30
_TITLE_MIN_RUNES = 2
_DRAFT_CLEAR_POLL_S = 0.2
_DRAFT_CLEAR_MAX_POLLS = 16
_DRAFT_CLEAR_STABLE_POLLS = 8

# 头条编辑器的主体由异步微前端 chunk 挂载。节点/CDN 的单个请求挂起时，页面会一直
# 留在 ``.editor-loading``，但标题、封面和发布按钮等外壳已经渲染出来；这种状态不能
# 直接进入正文步骤，也不能靠重复点击发布按钮自救。打开编辑器阶段最多冷加载两次，
# 每次都重新建立静态资源请求；进入正文后不再 reload，避免丢失已经灌入的内容。
_EDITOR_READY_TIMEOUT_S = 20.0
_EDITOR_RECOVERY_RELOADS = 2
_EDITOR_NAVIGATION_ATTEMPTS = 2
_EDITOR_NAVIGATION_TIMEOUT_MS = 30_000

# 图文子应用初始化会额外读取一份可选的 TCC 配置。部分出口上该请求既不返回也不
# 失败，导致官方页面自己的 ``Promise.all`` 永远 pending，``.editor-loading`` 就
# 永远不会被移除。该配置只影响少数扩展权限，不影响标题/正文/发布；在导航前拦截
# 这条可选请求并让它快速失败，页面会走官方 catch 分支继续挂载编辑器。
_EDITOR_OPTIONAL_CONFIG_RE = re.compile(
    r"^https?://lf(?:3|6|9)-config\.bytetcc\.com/obj/tcc-config-web/"
    r"tcc-v2-data-toutiao\.pgcfe\.custom_data_server-default(?:\?.*)?$",
    re.IGNORECASE,
)

# 草稿/发布相关写接口的 URL 特征(用于旁路诊断)。⚠精确匹配,别用宽泛 pgc/article 误中图片素材端点。
_DRAFT_API_FAIL_RE = re.compile(
    r"(?i)(/article/publish|/article/save|/article/draft|auto_?save|save_article)"
)

# 独立成行的图片(整行只有一个 ![alt](url)),按图片块单独走工具栏上传保序。
_STANDALONE_IMG_RE = re.compile(r"^\s*!\[[^\]]*\]\(\s*([^)\s]+)[^)]*\)\s*$")
# HTML 里的 <img> 标签(剥掉文字块里残留的内联图)。
_HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")

# markdown 图片 ![alt](url) / html <img src="url">(对齐 Go images.go 的 mdImageRE/htmlImageRE)。
_MD_IMAGE_RE = re.compile(r"!\[[^\]]*\]\(([^)]+)\)")
_HTML_IMAGE_SRC_RE = re.compile(r"""(?i)<img[^>]+src=["']([^"']+)["'][^>]*>""")


def _format_image_toolbar_diagnostic(value: Any) -> str:
    """Keep only fixed labels and 0/1/2+ buckets from a read-only DOM probe."""
    if not isinstance(value, dict):
        return "probe_error"
    reason = value.get("reason")
    if not isinstance(reason, str) or reason not in _IMAGE_TOOLBAR_DIAGNOSTIC_REASONS:
        return "probe_error"
    fields = []
    for key in ("editors", "buttons", "visible", "svg", "labels", "outer"):
        count = value.get(key)
        if not isinstance(count, int) or isinstance(count, bool) or count < 0:
            return "probe_error"
        fields.append(f"{key}={'2+' if count >= 2 else count}")
    if reason == "outer_absent":
        for key in (
            "unlabeled", "child_label", "input_link", "outside_toolbar",
            "editor_focused", "selection_inside", "text_image", "icon_only",
            "outside_named", "outside_scan_wide",
        ):
            count = value.get(key)
            if not isinstance(count, int) or isinstance(count, bool) or count < 0:
                return "probe_error"
            fields.append(f"{key}={'2+' if count >= 2 else count}")
    return f"{reason};" + ";".join(fields)


def _image_toolbar_failure_substage(diagnostic: str) -> str:
    """Map a bounded probe reason to a durable, content-free failure category."""
    reason = diagnostic.split(";", 1)[0]
    if reason in {
        "editor_ambiguous", "multiple_svg", "multiple_labels",
        "outer_ambiguous", "outer_scope_wide",
    }:
        return "image_toolbar_ambiguous"
    if reason in {"hidden_toolbar", "outer_disabled", "probe_inconsistent"}:
        return "image_toolbar_unavailable"
    return "image_toolbar_missing"


def _mark_image_toolbar_failure(result: str, diagnostic: str = "") -> None:
    """Persist only fixed probe labels and 0/1/2+ counts."""
    parts = diagnostic.split(";")
    reason = parts[0] if parts[0] in bk.IMAGE_TOOLBAR_REASONS else "unobserved"
    counts: dict[str, str] = {}
    for item in parts[1:]:
        key, _, value = item.partition("=")
        if key in {"editors", "buttons", "visible"} and value in {"0", "1", "2+"}:
            counts[key] = "2_plus" if value == "2+" else value
    bk.mark_toutiao_image_toolbar_probe(
        result, reason=reason,
        editor_bucket=counts.get("editors", "unobserved"),
        button_bucket=counts.get("buttons", "unobserved"),
        visible_bucket=counts.get("visible", "unobserved"),
    )


def _image_toolbar_probe_result(diagnostic: str) -> str:
    reason = diagnostic.split(";", 1)[0]
    if reason not in bk.IMAGE_TOOLBAR_REASONS or reason in {"probe_error", "outer_unique"}:
        return "probe_unknown"
    substage = _image_toolbar_failure_substage(diagnostic)
    if substage == "image_toolbar_ambiguous":
        return "probe_ambiguous"
    if substage == "image_toolbar_unavailable":
        return "probe_unavailable"
    return "probe_missing"


# The read and click modes share one resolver.  The click mode rechecks the
# marked editor, hidden native toolbar, bounded ancestor scope, candidate
# uniqueness, enabled state and discovery depth immediately before one click.
_OUTER_IMAGE_TOOLBAR_JS = """({selector,value:{mode,expectedDepth,maxDepth,maxControls}}) => {
    const visible = el => !!el && el.getClientRects().length > 0 &&
        getComputedStyle(el).visibility !== 'hidden' &&
        getComputedStyle(el).display !== 'none';
    const editors = [...document.querySelectorAll('.ProseMirror')]
        .filter(el => visible(el) && el.isContentEditable);
    const marked = [...document.querySelectorAll(selector)];
    if (marked.length !== 1 || editors.length !== 1 || editors[0] !== marked[0])
        return mode === 'click' ? false : '';
    const editor = marked[0];
    let nativeScope = editor.parentElement, nativeDepth = 1;
    while (nativeScope && nativeScope !== document.body &&
           nativeScope !== document.documentElement &&
           !nativeScope.querySelector('.syl-toolbar-button')) {
        nativeScope = nativeScope.parentElement;
        nativeDepth++;
    }
    if (!nativeScope || nativeScope === document.body ||
        nativeScope === document.documentElement || nativeDepth > maxDepth)
        return mode === 'click' ? false : '';
    const nativeButtons = [...nativeScope.querySelectorAll('.syl-toolbar-button')];
    if (!nativeButtons.length || nativeButtons.some(visible))
        return mode === 'click' ? false : '';
    const semantic = el => /图片|图像|插图|image/i.test(
        (el.getAttribute('title') || '') + '|' +
        (el.getAttribute('aria-label') || ''));
    const candidate = el => visible(el) && semantic(el) &&
        !!el.closest('[class*="toolbar"],[class*="Toolbar"]');
    let firstDepth = 0, candidates = [];
    let node = nativeScope, depth = nativeDepth;
    while (node && node !== document.body &&
           node !== document.documentElement && depth <= maxDepth) {
        if (node.querySelectorAll('button,[role="button"]').length > maxControls)
            return mode === 'click' ? false : '';
        candidates = [...node.querySelectorAll('button,[role="button"]')]
            .filter(candidate);
        if (!firstDepth && candidates.length) firstDepth = depth;
        node = node.parentElement;
        depth++;
    }
    if (candidates.length !== 1 || !firstDepth)
        return mode === 'click' ? false : '';
    const button = candidates[0];
    if (button.matches(':disabled') ||
        button.closest('[aria-disabled="true"],[inert]') ||
        getComputedStyle(button).pointerEvents === 'none')
        return mode === 'click' ? false : '';
    if (mode === 'probe') return 'outer_label:' + firstDepth;
    if (mode !== 'click' || firstDepth !== expectedDepth) return false;
    button.click();
    return true;
}"""


# Resolve the nearest visible native image control belonging to the marked
# editor. Probe, desktop rebind and synthetic click use the same rules.
_NATIVE_IMAGE_TOOLBAR_JS = """({selector,value:{mode,prefix,expected,maxControls}}) => {
    const visible = el => !!el && el.getClientRects().length > 0 &&
        getComputedStyle(el).visibility !== 'hidden' &&
        getComputedStyle(el).display !== 'none';
    const editors = [...document.querySelectorAll('.ProseMirror')]
        .filter(el => visible(el) && el.isContentEditable);
    const marked = [...document.querySelectorAll(selector)];
    if (marked.length !== 1 || editors.length !== 1 || editors[0] !== marked[0])
        return mode === 'click' ? false : '';
    const svg = el => [...el.querySelectorAll('svg path')]
        .some(path => (path.getAttribute('d') || '').startsWith(prefix));
    const named = el => /图片|图像|插图|image/i.test(
        (el.getAttribute('title') || '') + '|' + (el.getAttribute('aria-label') || ''));
    const eligible = el => el.matches('.syl-toolbar-button') && visible(el) &&
        (svg(el) || named(el));
    const enabled = el => !el.matches(':disabled') &&
        !el.closest('[aria-disabled="true"],[inert]') &&
        getComputedStyle(el).pointerEvents !== 'none';
    let node = marked[0].parentElement;
    for (let depth = 1; node && depth <= 6 && node !== document.body &&
         node !== document.documentElement; node = node.parentElement, depth++) {
        if (node.querySelectorAll('button,[role="button"]').length > maxControls)
            return mode === 'click' ? false : '';
        const buttons = [...node.querySelectorAll('.syl-toolbar-button')].filter(eligible);
        if (!buttons.length) continue;
        if (buttons.length !== 1 || !enabled(buttons[0]))
            return mode === 'click' ? false : '';
        const kind = svg(buttons[0]) ? 'svg' : 'label';
        const result = kind + ':' + depth;
        if (mode === 'probe' || mode === 'rebind') return result;
        if (mode !== 'click' || expected !== result) return false;
        buttons[0].click();
        return true;
    }
    return mode === 'click' ? false : '';
}"""


def _normalize_publish_feedback(text: str) -> str:
    """规整发布反馈文案，供“本次新出现的可见反馈”去重与分类。"""
    return re.sub(r"\s+", "", text or "").strip()


def _classify_publish_feedback(
    texts: list[str], baseline: set[str] | None = None
) -> tuple[str, str]:
    """分类本次发布后新出现的可见 Toast/Alert/Dialog 文案。

    返回 (kind, keyword)，kind 为 ``rate`` / ``fail`` / 空串。
    ``审核未通过`` 是文章已提交后的审核状态，不代表本次发布请求失败，绝不能在这里判错。
    """
    before = {_normalize_publish_feedback(v) for v in (baseline or set()) if v}
    rate_words = ("操作过于频繁", "请求过于频繁", "发布过于频繁")
    fail_words = (
        "发布失败",
        "敏感词",
        "存在违规",
        "请填写",
        "请输入",
        "已达上限",
        "内容过短",
        "标题过短",
        "请上传封面",
        "请设置封面",
        "封面不能为空",
        "请添加封面",
        "请选择封面",
    )
    for raw in texts:
        text = _normalize_publish_feedback(raw)
        if not text or text in before:
            continue
        for word in rate_words:
            if word in text:
                return "rate", word
        for word in fail_words:
            if word in text:
                return "fail", word
    return "", ""


def _authoritative_content_rejection(out: dict[str, Any] | None) -> bool:
    """Only a signed final-publish response with a specific content refusal counts."""
    if not out or out.get("code") in (None, 0):
        return False
    message = _normalize_publish_feedback(str(out.get("msg") or ""))
    return any(term in message for term in (
        "敏感词", "违规内容", "内容违规", "内容不符合", "内容过短", "标题过短",
    ))


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


def _post_id_from_url(url: str) -> str:
    match = re.search(r"(?:toutiao\.com/item/|[?&]pgc_id=)(\d+)", url or "")
    return match.group(1) if match else ""


def _loop_now() -> float:
    return asyncio.get_event_loop().time()


def _word_sync_state(counter: object, body_chars: int) -> str:
    """Classify a read-only editor counter without persisting either count."""
    if type(counter) is not int or counter < 0 or body_chars <= 0:
        return "unobserved"
    return "low" if counter * 10 < body_chars * 7 else "aligned"


async def _eval(page: "Page", js: str, arg: Any = None, default: Any = None) -> Any:
    """page.evaluate 包装:异常吞掉返 default(对齐 Go `if err==nil && res!=nil`)。

    js 形如 `(arg) => {...}` 或 `() => {...}`;Playwright evaluate 单实参,arg 直接透传。
    """
    return await bk.eval_script(page, None, default=default, _func=js, _arg=arg)


# ── CDP 网络旁路监听:草稿/发布接口业务码(发布成败的权威信号)─────────────────


def _is_authoritative_publish_request(url: str, resource_type: str = "") -> bool:
    """Classify a signed publish-shaped request, without inferring its UI phase."""
    if "/article/publish" not in url:
        return False
    try:
        query = parse_qs(urlsplit(url).query, keep_blank_values=True)
    except (TypeError, ValueError):
        return False
    if "_signature" in query:
        return True
    return (
        resource_type.lower() == "fetch" and "msToken" in query and "a_bogus" in query
    )


def _post_submit_route_class(url: str) -> str:
    """Return a route label without retaining the URL or query."""
    try:
        parsed = urlsplit(url or "")
    except (TypeError, ValueError):
        return "probe_error"
    if not parsed.hostname:
        return "probe_error"
    if parsed.hostname != "mp.toutiao.com":
        return "other"
    path = parsed.path.rstrip("/")
    if path == "/profile_v4/graphic/publish":
        return "editor"
    if path == "/profile_v4/graphic/articles":
        return "content_list"
    return "other"


def _response_resource_type(resp: Any) -> str:
    try:
        return str(resp.request.resource_type or "")
    except Exception:  # noqa: BLE001 测试桩或浏览器释放后可能取不到 request
        return ""


class _DraftAPIWatcher:
    """旁路订阅草稿/发布相关响应,记「保存失败」真因 + 解析真发布业务码。

    对齐 Go watchDraftAPI(go-rod EachEvent → Playwright page.on)。只观察不拦截。
    ⭐命门:/article/publish 是 auto-save 与真发布共用端点。旧版正式发布带 _signature;
    新版正式发布带 msToken+a_bogus 且资源类型为 fetch。XHR auto-save 不是
    正式发布结果，但其业务失败必须单独记录：页面会实际弹出“保存失败”，
    丢弃该信号会让未落云端的正文进入最终提交。
    """

    def __init__(self, page: "Page") -> None:
        self._page = page
        self.last_fail: str = ""  # 最近一次草稿接口失败摘要("<path> → ...")
        self.last_autosave_fail: str = ""
        self.autosave_revision: int = 0
        self.autosave_success_revision: int = 0
        self.autosave_failure_revision: int = 0
        self.publish_last: dict | None = None  # {code,msg,pgc_id} 最近一次正式发布结果
        self.publish_calls: int = 0  # 正式发布被调用次数
        self._tasks: set[asyncio.Task] = set()
        # response 回调会另起 task 读 body；检测循环必须能短暂等待该 task，避免成功回执尚未
        # 写入 publish_last 时先被页面残留文案抢跑判失败。
        self._publish_outcome_ready = asyncio.Event()
        self._publish_outcome_pending = 0
        self._autosave_changed = asyncio.Event()
        self._final_armed = False
        self._final_generation = 0
        self._final_phase = "none"
        self._final_requests: dict[object, int] = {}
        self._final_request_state = "none"
        self._final_business_state = "none"

    def start(self) -> None:
        self._page.on("request", self._on_request)
        self._page.on("response", self._on_response)
        self._page.on("requestfailed", self._on_request_failed)

    def stop(self) -> None:
        for event, callback in (
            ("request", self._on_request),
            ("response", self._on_response),
            ("requestfailed", self._on_request_failed),
        ):
            try:
                self._page.remove_listener(event, callback)
            except Exception:  # noqa: BLE001 cleanup cannot mask publication result
                pass

    def arm_final_submit(self, phase: str = "preview") -> None:
        """Bind receipts to one irreversible click generation.

        The watcher is first armed before the preview control. Rearming before
        inline confirmation keeps any earlier response from being consumed as
        a causally bound confirmation receipt.
        """
        if phase not in {"preview", "confirmation"}:
            raise ValueError("invalid Toutiao final-submit phase")
        self._final_armed = True
        self._final_generation += 1
        self._final_phase = phase
        self._final_requests.clear()
        # A receipt observed while preparing the editor belongs to an earlier
        # request. Only the request sent by this final click may decide success.
        self.publish_last = None
        self.publish_calls = 0
        self._final_request_state = "none"
        self._final_business_state = "none"
        self._publish_outcome_pending = 0
        self._publish_outcome_ready.clear()

    def _on_request(self, req) -> None:
        if not self._final_armed:
            return
        try:
            if not _is_authoritative_publish_request(
                req.url or "", str(req.resource_type or "")
            ):
                return
        except Exception:  # noqa: BLE001 detached request cannot become evidence
            return
        self._final_requests[req] = self._final_generation
        self._final_request_state = (
            "multiple_requests" if len(self._final_requests) > 1 else "sent_no_response"
        )

    def final_submit_diagnostic(self) -> tuple[str, str]:
        if len(self._final_requests) > 1:
            return "multiple_requests", "multiple_requests"
        return self._final_request_state, self._final_business_state

    @property
    def final_submit_phase(self) -> str:
        return self._final_phase

    def _on_response(self, resp) -> None:
        try:
            url = resp.url or ""
        except Exception:  # noqa: BLE001
            return
        if not _DRAFT_API_FAIL_RE.search(url):
            return
        task = asyncio.ensure_future(self._handle_response(resp))
        self._tasks.add(task)
        task.add_done_callback(self._tasks.discard)

    async def _handle_response(self, resp) -> None:
        try:
            url = resp.url or ""
            status = int(resp.status)
        except Exception:  # noqa: BLE001
            return
        try:
            request_generation = self._final_requests.get(resp.request, 0)
        except Exception:  # noqa: BLE001 detached response is not this attempt's evidence
            request_generation = 0
        tracked_final = (
            request_generation != 0
            and request_generation == self._final_generation
        )
        authoritative_publish = _is_authoritative_publish_request(
            url, _response_resource_type(resp)
        )
        pending_counted = authoritative_publish and (
            not self._final_armed or tracked_final
        )
        if pending_counted:
            self._publish_outcome_pending += 1
            self._publish_outcome_ready.clear()
        try:
            clean = _clean_url(url)
            if status >= 400:
                if tracked_final:
                    self._final_request_state = "response_non2xx"
                    self._final_business_state = "http_failure"
                note = f"{clean} → HTTP {status}"
                self.last_fail = note
                if not authoritative_publish:
                    self._record_autosave(False, note)
                return
            # 2xx:读 body 解析业务码(字节系 200+错误码常态)。
            try:
                body = await resp.text()
            except Exception:  # noqa: BLE001 导航/释放后 body 可能取不到
                body = ""
                tracked_final = (
                    request_generation != 0
                    and request_generation == self._final_generation
                )
                if tracked_final:
                    self._final_request_state = "response_2xx"
                    self._final_business_state = "read_failed"
            else:
                # Reading a large response yields to the event loop. The inline
                # confirmation may have rearmed the watcher meanwhile, so an
                # older preview body must be checked against the generation
                # again before it can mutate the current receipt.
                tracked_final = (
                    request_generation != 0
                    and request_generation == self._final_generation
                )
            if tracked_final and self._final_business_state != "read_failed":
                self._final_request_state = "response_2xx"
                self._final_business_state = "unrecognized"
            if "/article/publish" in url:
                if authoritative_publish:
                    out = _parse_publish_outcome(body)
                    if tracked_final:
                        self._final_request_state = "response_2xx"
                        if self._final_business_state != "read_failed":
                            self._final_business_state = (
                                "unrecognized" if out is None else
                                "accepted" if out.get("code") == 0 else "rejected"
                            )
                    if out is not None and (not self._final_armed or tracked_final):
                        self.publish_last = out
                        self.publish_calls += 1
                        _log.info(
                            "头条正式发布回执",
                            extra={
                                "fields": {
                                    "code": out.get("code"),
                                    "pgc_id": out.get("pgc_id") or "",
                                    "publish_calls": self.publish_calls,
                                }
                            },
                        )
                else:
                    ok, note = _parse_draft_outcome(clean, body)
                    if ok is not None:
                        self._record_autosave(ok, note)
                return
            ok, note = _parse_draft_outcome(clean, body)
            if ok is not None:
                self._record_autosave(ok, note)
        finally:
            if pending_counted and request_generation == self._final_generation:
                self._publish_outcome_pending = max(
                    0, self._publish_outcome_pending - 1
                )
                if self._publish_outcome_pending == 0:
                    self._publish_outcome_ready.set()

    def _on_request_failed(self, req) -> None:
        try:
            url = req.url or ""
        except Exception:  # noqa: BLE001
            return
        if not _DRAFT_API_FAIL_RE.search(url):
            return
        try:
            failure = req.failure
        except Exception:  # noqa: BLE001
            failure = None
        reason = (failure or "").strip()
        if self._final_requests.get(req) == self._final_generation:
            self._final_request_state = (
                "request_aborted" if "ERR_ABORTED" in reason else "request_failed"
            )
        # net::ERR_ABORTED ≈ go-rod 的 Canceled:多是正常导航打断(抓链接离开编辑器),不算失败。
        if "ERR_ABORTED" in reason:
            return
        if not reason:
            reason = "请求未完成(无响应)"
        note = f"{_clean_url(url)} → 请求失败 {reason}"
        self.last_fail = note
        resource_type = ""
        try:
            resource_type = str(req.resource_type or "")
        except Exception:  # noqa: BLE001
            pass
        if not _is_authoritative_publish_request(url, resource_type):
            self._record_autosave(False, note)

    def _record_autosave(self, ok: bool, note: str = "") -> None:
        self.autosave_revision += 1
        if ok:
            self.autosave_success_revision = self.autosave_revision
            self.last_autosave_fail = ""
        else:
            self.autosave_failure_revision = self.autosave_revision
            self.last_autosave_fail = note or "草稿自动保存失败"
            self.last_fail = self.last_autosave_fail
        self._autosave_changed.set()

    def autosave_state_after(self, boundary: int) -> str:
        """返回 boundary 之后最新草稿回执状态，success/failed/空。"""
        latest = max(self.autosave_success_revision, self.autosave_failure_revision)
        if latest <= boundary:
            return ""
        if self.autosave_success_revision > self.autosave_failure_revision:
            return "success"
        return "failed"

    async def wait_for_autosave_after(self, boundary: int, timeout: float) -> str:
        deadline = _loop_now() + max(0.0, timeout)
        while True:
            state = self.autosave_state_after(boundary)
            if state:
                return state
            remaining = deadline - _loop_now()
            if remaining <= 0:
                return ""
            self._autosave_changed.clear()
            # 防止“读状态—clear—wait”之间刚好落入响应而丢唤醒。
            state = self.autosave_state_after(boundary)
            if state:
                return state
            try:
                await asyncio.wait_for(
                    self._autosave_changed.wait(), timeout=min(remaining, 0.5)
                )
            except asyncio.TimeoutError:
                pass

    async def wait_for_publish_outcome(self, timeout: float) -> dict | None:
        """短暂等待异步 response body 解析完成；超时只表示本轮暂无回执。"""
        try:
            await asyncio.wait_for(self._publish_outcome_ready.wait(), timeout=timeout)
        except asyncio.TimeoutError:
            return self.publish_last
        return self.publish_last


# ── Publisher ────────────────────────────────────────────────────────────────


class ToutiaoPublisher(Publisher):
    """今日头条适配器。"""

    code = CODE


    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Classify only this attempt's loaded article or exact first-page row."""
        title = self._truncate_title(article.title)
        article_kind = await bk.classify_loaded_article_page(page, title, CODE)
        if article_kind:
            return article_kind
        if (not self._online_rules_enabled
                or self._submission_receipt != "publish_api_accepted"
                or not self._accepted_post_id):
            return None
        if await classify_first_page(
            page, subject_hash=self._expected_candidate_subject_hash,
            post_id=self._accepted_post_id, title=title,
            v2_rules=self._candidate_page_rules if self._v2_rules_enabled else None,
        ):
            return "submitted_list"
        return None
    def __init__(self) -> None:
        # 默认线上;测试覆盖成本地假编辑器服务地址。
        self.home_url = _DEFAULT_HOME_URL
        self.editor_url = _DEFAULT_EDITOR_URL
        self.articles_url = _DEFAULT_ARTICLES_URL
        self._watcher: _DraftAPIWatcher | None = None
        self._content_autosave_boundary = 0
        self._autosave_toast_guard_installed = False
        self._candidate_page_rules: dict[str, Any] | None = None
        self._candidate_rules_version = ""
        self._expected_candidate_account = ""
        self._expected_candidate_subject_hash = ""
        self._online_rules_enabled = False
        self._v2_rules_enabled = False
        self._accepted_post_id = ""
        self._submission_receipt = None
        self._final_expected_title: str | None = None
        self._deferred_cover_readback: tuple[str, bytes | None, bytes] | None = None
        self._cover_radio_failure_category = ""
        self._frozen_body_node_token = ""
        self._fallback_body_node_token = ""
        self._final_body_guard_token = ""
        self._final_body_summary: bk.StructureSummary | None = None
        self._publish_confirm_target_state = "not_attempted"

    def _v2_selectors(self, name: str) -> tuple[str, ...]:
        if not self._v2_rules_enabled or not self._candidate_page_rules:
            return ()
        values = self._candidate_page_rules.get("selectors", {}).get(name, [])
        return tuple(value for value in values if isinstance(value, str) and value)

    def _v2_labels(self, name: str) -> tuple[str, ...]:
        if not self._v2_rules_enabled or not self._candidate_page_rules:
            return ()
        values = self._candidate_page_rules.get("labels", {}).get(name, [])
        return tuple(value for value in values if isinstance(value, str) and value)

    def _v2_policy(self, name: str, default: bool = False) -> bool:
        if not self._v2_rules_enabled or not self._candidate_page_rules:
            return default
        value = self._candidate_page_rules.get("policies", {}).get(name, default)
        return value if type(value) is bool else default

    def _v2_platform_value(self, name: str, default: Any = None) -> Any:
        if not self._v2_rules_enabled or not self._candidate_page_rules:
            return default
        return self._candidate_page_rules.get("platform_specific", {}).get(name, default)

    def _v2_timeout(self, name: str, default: float) -> float:
        if not self._v2_rules_enabled or not self._candidate_page_rules:
            return default
        value = self._candidate_page_rules.get("timeouts", {}).get(name, default)
        return float(value) if type(value) in {int, float} else default

    def _title_limits(self) -> tuple[int, int]:
        minimum = self._v2_platform_value("title_min_len", _TITLE_MIN_RUNES)
        maximum = self._v2_platform_value("title_max_len", _TITLE_MAX_RUNES)
        return (
            minimum if type(minimum) is int and minimum > 0 else _TITLE_MIN_RUNES,
            maximum if type(maximum) is int and maximum > 1 else _TITLE_MAX_RUNES,
        )

    def _truncate_title(self, raw: str) -> str:
        if not self._v2_rules_enabled:
            return _truncate_toutiao_title(raw)
        _minimum, maximum = self._title_limits()
        title = (raw or "").strip()
        if len(title) <= maximum:
            return title
        return title[: maximum - 2].rstrip("，。！？、,.;:; ") + "…"

    def _declaration_label(self, kind: str) -> str:
        if self._v2_rules_enabled:
            labels = self._v2_labels("declarations")
            if kind == "personal":
                return next((label for label in labels if "个人观点" in label), _PERSONAL_OPINION_DECLARATION)
            return next((label for label in labels if "AI" in label.upper()), "引用AI")
        rules = self._candidate_page_rules
        if rules is None:
            return _PERSONAL_OPINION_DECLARATION if kind == "personal" else "引用AI"
        key = "personal_opinion_label" if kind == "personal" else "ai_label"
        return rules["fields"]["declarations"][key]

    def _body_selectors(self) -> tuple[str, ...]:
        if self._v2_rules_enabled:
            return self._v2_selectors("body") or _BODY_SELECTORS
        if self._candidate_page_rules is not None:
            return (self._candidate_page_rules["fields"]["body"]["locator"],)
        return _BODY_SELECTORS

    def _title_selectors(self, *, visible: bool = False) -> tuple[str, ...]:
        if self._v2_rules_enabled:
            return self._v2_selectors("title") or (
                'textarea[placeholder*="标题"]:visible',
            )
        if self._candidate_page_rules is not None:
            return (self._candidate_page_rules["fields"]["title"]["locator"],)
        return ('textarea[placeholder*="标题"]:visible' if visible else 'textarea[placeholder*="标题"]',)

    async def _first_unique_visible_selector(
        self, page: "Page", selectors: tuple[str, ...],
    ) -> str:
        for selector in selectors:
            locator = page.locator(selector)
            if await locator.count() == 1 and await locator.is_visible():
                return selector
        return selectors[0]

    def _relaxed_structure_readback(
        self, expected: bk.StructureSummary, actual: bk.StructureSummary,
    ) -> bool:
        return bool(
            self._v2_rules_enabled
            and not self._v2_policy("strict_structure_readback", True)
            and expected.text_length > 0
            and bk.text_coverage(expected, actual) == 1.0
            and actual.image >= expected.image
        )

    async def _read_v2_editor_subject(self, page: "Page") -> str:
        """Allow duplicate visible profile links only when all name one subject."""
        try:
            parsed_page = urlsplit(str(page.url))
            if (
                parsed_page.scheme != "https"
                or parsed_page.netloc != "mp.toutiao.com"
                or parsed_page.path != self._candidate_page_rules["routes"]["editor_path"]
            ):
                return ""
            links = page.locator("a[href*='/c/user/']")
            subjects: set[str] = set()
            for index in range(await links.count()):
                link = links.nth(index)
                if not await link.is_visible():
                    continue
                href = await link.get_attribute("href")
                target = urlsplit(urljoin(str(page.url), str(href or "")))
                match = re.fullmatch(r"/c/user/([1-9][0-9]{0,31})/?", target.path)
                if target.scheme == "https" and target.netloc in {
                    "toutiao.com", "www.toutiao.com",
                } and match:
                    subjects.add(match.group(1))
            return next(iter(subjects)) if len(subjects) == 1 else ""
        except Exception:
            return ""

    def _relax_heading_scope(self) -> bool:
        if self._v2_rules_enabled:
            return not self._v2_policy("strict_structure_readback", True)
        rules = self._candidate_page_rules
        return bool(
            rules and rules.get("fields", {}).get("body", {}).get("readback")
            in {"ordered_text_images_nonheading_format",
                "ordered_text_images_nonheading_table_cell_kind"}
        )

    def _relax_table_cell_kind(self) -> bool:
        if self._v2_rules_enabled:
            return not self._v2_policy("strict_structure_readback", True)
        rules = self._candidate_page_rules
        return bool(
            rules and rules.get("fields", {}).get("body", {}).get("readback")
            == "ordered_text_images_nonheading_table_cell_kind"
        )

    def _strict_quote_wrapper_enabled(self) -> bool:
        if self._v2_rules_enabled:
            return False
        rules = self._candidate_page_rules
        return bool(
            rules and rules.get("fields", {}).get("body", {}).get("quote_wrapper_policy")
            == "single_direct_paragraph_strict"
        )

    # ── 保活检测(对齐 Go CheckHealth)──────────────────────────────────────
    async def check_health(self, page: "Page", account: Account) -> bool:
        try:
            response = await page.goto(self.home_url, wait_until="commit", timeout=25000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开首页失败", detail=str(exc)) from exc
        if response is not None and response.status >= 400:
            raise PlatformDownError("头条号后台暂不可用", detail=f"status={response.status}")
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        signal, fatal = await self._classify_page(page)
        if fatal is not None:
            if isinstance(fatal, LoginRequiredError):
                return False
            raise fatal
        if signal.startswith("no_creator"):
            raise AccountBannedError("账号尚未开通头条号创作者权限")
        return await check_authenticated_shell(
            page, url=self.home_url, platform_name="今日头条",
            auth_cookie_names=("sessionid", "sid_tt"),
            login_url_markers=("sso.toutiao.com", "passport", "/login"),
            login_texts=("扫码登录", "手机号登录", "请先登录"),
            shell_selectors=("a[href*='/profile_v4/']", "[class*='account-info']", "[class*='user-info']"),
            shell_texts=("内容管理", "作品管理"),
            challenge_texts=("安全验证", "拖动滑块", "环境异常"),
            navigate=False,
        )

    # ── 发布主流程(对齐 Go Run)────────────────────────────────────────────
    async def publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        self._desktop_execution = opts.desktop_execution
        self._deferred_cover_readback = None
        self._body_readback_reacquired = False
        self._final_expected_title = None
        use_rules = bool(opts.page_rules_version) and not opts.desktop_execution
        self._expected_candidate_account = (
            account.account_name.strip()
            if use_rules or (opts.desktop_execution and opts.dry_run) else ""
        )
        self._expected_candidate_subject_hash = (
            account.platform_subject_hash.strip()
            if use_rules or (opts.desktop_execution and opts.dry_run) else ""
        )
        # 旁路监听草稿/发布接口:「保存失败」真实败因 + 真发布业务码全在 HTTP 响应里。
        watcher = _DraftAPIWatcher(page)
        watcher.start()
        self._watcher = watcher
        try:
            if not opts.desktop_execution:
                await self._install_autosave_toast_guard(page)
            return await self._run(page, article, opts, on_step)
        finally:
            await self._remove_autosave_toast_guard(page)
            watcher.stop()

    @staticmethod
    async def _emit(on_step: "OnStep | None", step: str, detail: str = "") -> None:
        """安全发一条进度(钩子缺省/抛错都不影响发文)。current_step=step,前端展示该文案。"""
        if on_step is None:
            return
        try:
            await on_step(step, detail)
        except Exception:  # noqa: BLE001 进度回调绝不拖垮发文
            pass

    async def _run(
        self,
        page: "Page",
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        self._desktop_execution = opts.desktop_execution
        # Only an exact, claim-bound version enables the new online path.
        # Empty preserves the legacy online behavior.
        self._candidate_page_rules = None
        self._v2_rules_enabled = False
        self.editor_url = _DEFAULT_EDITOR_URL
        self.articles_url = _DEFAULT_ARTICLES_URL
        self._fallback_body_node_token = ""
        self._final_body_guard_token = ""
        self._final_body_summary = None
        self._online_rules_enabled = (
            bool(opts.page_rules_version) and not opts.desktop_execution
        )
        if opts.page_rules_version and not self._online_rules_enabled:
            raise PlatformDownError("头条页面规则与执行模式不匹配，已停止")
        if self._online_rules_enabled or (opts.desktop_execution and opts.dry_run):
            try:
                if (
                    self._online_rules_enabled
                    and is_v2_rules_version(opts.page_rules_version)
                ):
                    self._candidate_page_rules = load_platform_rules_v2(
                        "toutiao", version=opts.page_rules_version,
                    )
                    self._v2_rules_enabled = True
                    self.editor_url = (
                        "https://mp.toutiao.com"
                        + self._candidate_page_rules["routes"]["editor_path"]
                    )
                    self.articles_url = (
                        "https://mp.toutiao.com"
                        + self._candidate_page_rules["routes"]["articles_path"]
                    )
                else:
                    self._candidate_page_rules = load_toutiao_page_rules(
                        version=opts.page_rules_version if self._online_rules_enabled
                        else "2026-12-06.1"
                    )
            except ValueError:
                detail = (
                    "头条页面规则不可用，已停止"
                    if self._online_rules_enabled else
                    "头条候选页面规则不可用，已停止预提交测试"
                )
                raise PlatformDownError(detail) from None
        if self._online_rules_enabled and (
            opts.page_rules_version != self._candidate_page_rules["rules_version"]
            or (
                self._expected_candidate_subject_hash
                and not re.fullmatch(r"[0-9a-f]{64}", self._expected_candidate_subject_hash)
            )
        ):
            raise PlatformDownError("头条页面规则或账号主体证据无效，已停止")
        self._candidate_rules_version = (
            self._candidate_page_rules["rules_version"]
            if self._candidate_page_rules is not None else ""
        )
        if self._candidate_page_rules is not None and not self._expected_candidate_account:
            raise PlatformDownError("头条候选账号未绑定，已停止预提交测试")
        # 1) 打开编辑器(cookie 已 context 级注入,不重复注入)。
        bk.mark_pre_submit_stage("editor_navigation")
        await self._emit(on_step, "打开编辑器")
        # 注册在导航前完成：官方页面初始化阶段会立刻发起 TCC 配置请求。
        try:
            config_guard = await self._install_editor_optional_config_guard(page)
        except Exception:
            bk.mark_failure_substage("toutiao_editor_guard")
            raise
        try:
            if not desktop_editor_prepared(page):
                try:
                    await self._open_editor(page)
                except Exception:
                    bk.mark_failure_substage("toutiao_editor_open")
                    raise
            # SPA 导航后常再客户端重定向;容忍 load 报错,真正"加载好"以关键元素出现为准。
            try:
                await page.wait_for_load_state("load", timeout=25000)
            except Exception:  # noqa: BLE001
                pass

            # 2) 强信号风控:登录失效 / 绑定手机 / 未开通 / 验证码 / 封号(绝不模拟验证码拖拽)。
            # 保留 _classify_page 给出的**确切原因**(如「账号需先绑定手机号…」),只把信号名作上下文后缀,
            # 绝不用笼统的「命中风控信号」覆盖精确提示。
            try:
                signal, fatal = await self._classify_page(page)
            except Exception:
                bk.mark_failure_substage("toutiao_editor_classify")
                raise
            if fatal is not None:
                bk.mark_failure_substage("toutiao_editor_classify")
                fatal.message = f"{fatal.message}(打开编辑器即命中 {signal})"
                raise fatal

            # 2.5) 给字节系风控真实输入熵池播种(isTrusted 鼠标移动),best-effort、无副作用。
            await self._warmup_real_input(page)

            # 编辑器主体是异步 chunk。若它卡在加载层，标题/发布按钮仍可能存在，旧流程会
            # 误以为页面可用，直到填写正文时报「ProseMirror 未出现」。在写入标题/封面前
            # 先做一次就绪探测；仅对明确的加载停滞执行有限冷加载，避免丢掉已写入的正文。
            try:
                await self._wait_for_editor_ready(
                    page,
                    timeout=self._v2_timeout("field_s", _EDITOR_READY_TIMEOUT_S),
                    reload_attempts=_EDITOR_RECOVERY_RELOADS,
                )
            except Exception:
                bk.mark_failure_substage("toutiao_editor_ready_wait")
                raise
            bk.mark_pre_submit_stage("editor_prepare")
            # 头条在窄视口/无障碍模式下可能异步弹出“为了更好的体验，请使用电脑访问”
            # 的 byte-modal。它带 mask 且 aria-hidden 仍为 true，合成点击会全部落在
            # 遮罩上；必须按文案精确关闭，不能把全页面“确定”误当成发布确认。
            try:
                await self._dismiss_desktop_notice_and_recover_editor(page)
            except Exception:
                bk.mark_failure_substage("toutiao_notice_recovery")
                raise
        finally:
            # 编辑器已经挂载后不再保留该临时拦截，避免影响后续可选功能请求。
            await self._remove_editor_optional_config_guard(page, config_guard)

        # 新开的桌面编辑器直接填写。清空动作会误碰平台异步加载的空态，
        # 并在空白页面上造成“旧草稿清空失败”。正文回读仍负责拦截错稿。
        try:
            await self._dismiss_draft_recovery(page)
        except Exception:
            bk.mark_failure_substage("toutiao_draft_recovery")
            raise
        try:
            await self._dismiss_toasts(page)
        except Exception:
            bk.mark_failure_substage("toutiao_editor_prewrite_toasts")
            raise
        if not opts.desktop_execution:
            # Draft hydration or the desktop notice can replace the editor
            # after the initial ready signal. Resolve its unique live marker
            # before any key event mutates a draft.
            try:
                await self._ensure_body_editor_ready(page)
            except Exception:
                trace = bk.current_pre_submit_trace()
                if trace is None or not trace.failure_substage:
                    bk.mark_failure_substage("toutiao_editor_prewrite_body")
                raise
            try:
                await self._clear_editor_draft(page, allow_reacquire=True)
            except Exception:
                trace = bk.current_pre_submit_trace()
                if trace is None or not trace.failure_substage.startswith("toutiao_draft_clear_"):
                    bk.mark_failure_substage("toutiao_draft_clear")
                raise

        # A draft-recovery strip or a late hydration may replace the editor.
        # Recheck account, route, unique controls and stable blank content at
        # the final boundary before the first local title key event.
        if self._candidate_page_rules is not None:
            try:
                await self._check_candidate_editor_controls(page)
            except Exception:
                trace = bk.current_pre_submit_trace()
                if trace is None or not trace.failure_substage:
                    bk.mark_failure_substage("toutiao_editor_prewrite_controls")
                raise
            try:
                await self._bind_candidate_subject(opts)
            except Exception:
                bk.mark_failure_substage("toutiao_editor_subject_bind")
                raise

        # 3) 标题(textarea,原生 setter + input;硬限 2~30 字,超长截断)。
        bk.mark_pre_submit_stage("title_input")
        await self._emit(on_step, "填写标题")
        await self._fill_title(page, article.title, trusted_input=opts.desktop_execution)
        self._final_expected_title = self._truncate_title(article.title)

        # 4) 封面前置(必须在灌正文图之前!见 setupCover 命门)。封面回落:按正文出现顺序取
        bk.mark_pre_submit_stage("cover_media")
        #    第一张能解析到本地文件的图(绝不 map 随机取)。
        await self._emit(on_step, "上传封面")
        cover_local = (article.cover_local_path or "").strip()
        if not cover_local:
            for ref in _extract_image_refs(article.content or ""):
                lp = _resolve_inline_local(ref, article.inline_images or {})
                if lp.strip():
                    cover_local = lp
                    break
        await self._setup_cover(page, cover_local, on_step)

        # 5) 正文 + 内嵌图(ProseMirror:文字块 paste、图片块工具栏上传,顺序保留)。
        bk.mark_pre_submit_stage("body_editor")
        await self._emit(on_step, "填写正文")
        if opts.desktop_execution:
            await self._fill_body(page, article, trusted_input=True)
        else:
            await self._fill_body(page, article)
        await self._recheck_deferred_cover(page)
        bk.mark_pre_submit_stage("post_body_fields")

        # 没有可用封面图时，头条会在正文灌入/编辑器重渲染后把封面选项恢复为
        # 默认的「单图」。这不会弹出校验提示，但会让最终「预览并发布」静默无效。
        # 因此在正文完成后再复核一次「无封面」，确保提交前的真实表单状态正确。
        if not cover_local:
            no_cover_selected = False
            try:
                no_cover_selected = await self._select_cover_radio(
                    page, self._candidate_cover_label("none"), 30.0
                )
            except Exception as exc:  # noqa: BLE001 bounded fallback only
                bk.mark_failure_substage(_COVER_RECHECK_SUBSTAGES.get(
                    self._cover_radio_failure_category, "toutiao_cover_recheck",
                ))
                _record_cover_failure(
                    "no_cover_recheck", exc,
                    account_signal=await self._cover_account_signal(page),
                )
                if not self._online_rules_enabled:
                    raise
            if not no_cover_selected:
                account_signal, account_error = await self._cover_account_state(page)
                if account_error is not None:
                    raise account_error
                # A fully loaded existing cover satisfies the required cover
                # field even when replacing it with "no cover" failed. The
                # final form readback still checks the actual submitted state.
                if (
                    self._online_rules_enabled
                    and await self._cover_thumbnail_present(page)
                ):
                    await self._emit(on_step, "封面复核", "existing_cover")
                else:
                    bk.mark_failure_substage(_COVER_RECHECK_SUBSTAGES.get(
                        self._cover_radio_failure_category, "toutiao_cover_recheck",
                    ))
                    _record_cover_failure(
                        "no_cover_recheck", account_signal=account_signal,
                    )
                    raise PlatformDownError(
                        "封面设置失败(既无可用封面也未选中无封面)"
                    )

        # 清理非阻断提示；平台自动草稿状态不参与直接发布门禁。
        await self._dismiss_toasts(page)

        # 5.5) AI 生成内容声明(opts.declare_ai_generated 时勾「作品声明→引用AI」)。隔离 + 非阻断。
        decl_step_mode = self._v2_step_mode("declarations") if self._v2_rules_enabled else "default"
        if decl_step_mode != "skip":
            await self._declare_ai(page, opts, on_step)

            # A declaration is an optional enhancement in the versioned online
            # route. Attempt it once, then let the platform's actual actionable
            # submit control decide whether the form can advance. Local dry-runs
            # remain strict so they can reveal a changed declaration layout.
            if self._online_rules_enabled:
                try:
                    await self._select_personal_opinion_declaration(page, on_step)
                except PlatformDownError:
                    if (
                        self._v2_rules_enabled
                        and (
                            decl_step_mode == "required"
                            or (
                                decl_step_mode == "optional"
                                and self._v2_optional_failure_action() == "fail"
                            )
                        )
                    ):
                        raise
                    await self._emit(on_step, "作品声明", "unverified")
            else:
                await self._select_personal_opinion_declaration(page, on_step)

        # dry-run 与真发共用最终表单校验。
        bk.mark_pre_submit_stage("publish_control")
        await self._emit(on_step, "校验发布表单")
        await self._validate_pre_submit(page)

        # dry-run 到此为止:只验证「预览并发布」按钮还在(校准 selector),不真发。
        if opts.dry_run:
            if not await self._has_publish_button(page, 15.0):
                raise PlatformDownError("dry-run 未找到「预览并发布」按钮")
            return PublishResult(platform_post_id="dry-run")

        # 6) 发布并抓链接(封面已前置设好,这里只发布)。
        await self._emit(on_step, "提交发布")
        url = await self._click_publish_and_extract(page, article.title, on_step)
        return PublishResult(
            url=url,
            platform_post_id=_post_id_from_url(url),
            published_at=_now_iso(),
            submission_receipt=getattr(self, "_submission_receipt", None),
        )

    async def _open_editor(self, page: "Page") -> None:
        """打开头条编辑器；只对完全未提交的导航做一次有限重试。

        真站偶发在建立首个响应前超时，此时页面仍是 ``about:blank``、网络监听也
        没有任何请求。该状态尚未载入平台页面，更没有写入标题/正文，因此可以安全
        重试一次。只要 URL 已离开空白页，就视为导航已经提交，交给后续页面分类和
        编辑器就绪检查处理，绝不通过重新导航掩盖登录页、风控页或半成品表单。
        """
        last_exc: Exception | None = None
        for attempt in range(1, _EDITOR_NAVIGATION_ATTEMPTS + 1):
            try:
                await page.goto(
                    self.editor_url,
                    wait_until="commit",
                    timeout=int(
                        self._v2_timeout(
                            "navigation_s", _EDITOR_NAVIGATION_TIMEOUT_MS / 1000,
                        ) * 1000
                    ),
                )
                return
            except Exception as exc:  # noqa: BLE001
                last_exc = exc
                current_url = str(getattr(page, "url", "") or "").strip()
                # URL 改变说明主文档已经提交；继续走页面分类，避免重复导航。
                if current_url and current_url != "about:blank":
                    _log.warning(
                        "头条编辑器导航等待报错但页面已提交,继续检查",
                        extra={"fields": {"url": current_url, "attempt": attempt}},
                    )
                    return
                if attempt >= _EDITOR_NAVIGATION_ATTEMPTS:
                    break
                _log.warning(
                    "头条编辑器导航未提交,安全重试一次",
                    extra={"fields": {"attempt": attempt}},
                )
                await asyncio.sleep(0.5)

        bk.mark_editor_navigation_result("navigation_error")
        raise PlatformDownError(
            f"打开编辑器失败(页面始终未离开空白页,已尝试 {_EDITOR_NAVIGATION_ATTEMPTS} 次)",
            detail=str(last_exc or "unknown navigation error"),
        ) from last_exc

    # ── AI 生成内容声明(作品声明→引用AI)──────────────────────────────────────
    async def _select_candidate_declaration(
        self, page: "Page", label: str
    ) -> None:
        """Select one visible checkbox owner and prove its checked state once."""
        rules = self._candidate_page_rules
        allowed = (
            set(self._v2_labels("declarations"))
            if self._v2_rules_enabled else
            {
                rules["fields"]["declarations"]["personal_opinion_label"],
                rules["fields"]["declarations"]["ai_label"],
            }
            if rules is not None else set()
        )
        if rules is None or label not in allowed:
            raise PlatformDownError("头条候选作品声明标签不匹配，已停止预提交测试")
        substage = "toutiao_declaration_locator"
        try:
            candidates = page.get_by_text(label, exact=True)
            visible = []
            for index in range(await candidates.count()):
                candidate = candidates.nth(index)
                if await candidate.is_visible():
                    visible.append(candidate)
            if not visible and self._v2_rules_enabled:
                settings = page.get_by_text("发文设置", exact=True).first
                if await settings.count() and await settings.is_visible():
                    await settings.click(timeout=4000)
                    await asyncio.sleep(0.3)
                    candidates = page.get_by_text(label, exact=True)
                    for index in range(await candidates.count()):
                        candidate = candidates.nth(index)
                        if await candidate.is_visible():
                            visible.append(candidate)
            if len(visible) != 1:
                raise PlatformDownError("头条候选作品声明目标不唯一，已停止预提交测试")
            owner = visible[0].locator(
                "xpath=ancestor-or-self::*[self::label or @role='checkbox' "
                "or contains(concat(' ', normalize-space(@class), ' '), ' byte-checkbox ')][1]"
            )
            if await owner.count() != 1 or not await owner.is_visible() or not await owner.is_enabled():
                raise PlatformDownError("头条候选作品声明控件不唯一，已停止预提交测试")
            selected_js = r"""el => {
                const input = el.matches('input[type="checkbox"]')
                    ? el : el.querySelector('input[type="checkbox"]');
                if (input && input.checked) return true;
                if (el.getAttribute('aria-checked') === 'true') return true;
                const nodes = [el, ...el.querySelectorAll('.byte-checkbox-inner,[aria-checked]')];
                return nodes.some(node => node.getAttribute('aria-checked') === 'true'
                    || /(^|[\s_-])(checked|selected|active)([\s_-]|$)/i.test(
                        String(node.className || '')));
            }"""
            substage = "toutiao_declaration_readback"
            if await owner.evaluate(selected_js) is True:
                return
            substage = "toutiao_declaration_click"
            await owner.click(timeout=5000)
            substage = "toutiao_declaration_readback"
            deadline = _loop_now() + 3.0
            while _loop_now() < deadline:
                if await owner.evaluate(selected_js) is True:
                    return
                await asyncio.sleep(0.15)
            raise PlatformDownError("头条候选作品声明选中态未回读，已停止预提交测试")
        except PlatformDownError:
            bk.mark_failure_substage(substage)
            raise
        except Exception:  # noqa: BLE001 - bounded labels, no raw page content
            bk.mark_failure_substage(substage)
            raise PlatformDownError("头条候选作品声明未确认，已停止预提交测试") from None

    async def _declare_ai(
        self, page: "Page", opts: PublishOpts, on_step: "OnStep | None"
    ) -> None:
        """opts.declare_ai_generated 时勾「发文设置→作品声明→引用AI」(byte-checkbox)。

        真站校准:作品声明是 ByteDance byte-checkbox 多选(取材网络/引用站内/引用AI/虚构演绎);
        AI 声明=勾「引用AI」。byte-checkbox 是框架绑定元素,合成事件不一定触发,用 Playwright 真实
        click。整体 best-effort:找不到/点不上只记日志,绝不抛错挡发文(对齐 AI 声明 opt-in 语义)。
        """
        if not opts.declare_ai_generated:
            return
        if self._candidate_page_rules is not None:
            label = self._declaration_label("ai")
            try:
                await self._select_candidate_declaration(page, label)
            except PlatformDownError:
                if not self._online_rules_enabled:
                    raise
                await self._emit(on_step, "AI生成声明", "unverified")
                return
            await self._emit(on_step, "AI生成声明", "selected")
            return
        res = "skip"
        try:
            # 发文设置可能折叠,先 best-effort 展开(已展开则点了无副作用/抛错被吞)。
            try:
                await page.get_by_text("发文设置", exact=True).first.click(timeout=4000)
                await asyncio.sleep(1.0)
            except Exception:  # noqa: BLE001
                pass
            await page.get_by_text("引用AI", exact=True).first.click(timeout=5000)
            res = "clicked:引用AI"
        except Exception as exc:  # noqa: BLE001 AI 声明失败绝不挡发文
            res = f"err:{type(exc).__name__}"
            _log.warning("头条 AI 声明失败", extra={"fields": {"err": str(exc)}})
        _log.info("头条 AI 声明", extra={"fields": {"result": res}})
        await self._emit(on_step, "AI生成声明", res)

    async def _select_personal_opinion_declaration(
        self, page: "Page", on_step: "OnStep | None"
    ) -> None:
        """严格选择必填的「作品声明→个人观点，仅供参考」。

        头条当前使用 byte-checkbox，文字通常位于 label 的子 span 中。Playwright
        的 locator.click 会产生可信指针事件；点击后同时检查原生 input、ARIA 和
        ByteDesign 的 checked/selected 类，不能只凭“点过了”继续最终提交。
        """

        if self._candidate_page_rules is not None:
            label = self._declaration_label("personal")
            try:
                await self._select_candidate_declaration(page, label)
            except PlatformDownError:
                if not self._online_rules_enabled:
                    raise
                await self._emit(on_step, "作品声明", "unverified")
                return
            await self._emit(on_step, "作品声明", "selected")
            return

        label = _PERSONAL_OPINION_DECLARATION
        failure_substage = "toutiao_declaration_locator"
        probe = _empty_declaration_probe()
        owner = None

        async def find_visible():
            candidates = page.get_by_text(label, exact=True)
            target = None
            visible_count = 0
            for index in range(await candidates.count()):
                candidate = candidates.nth(index)
                if await candidate.is_visible():
                    if target is None:
                        target = candidate
                    visible_count += 1
            probe["visible_matches"] = _declaration_count_bucket(visible_count)
            return target

        try:
            target = await find_visible()
            if target is None:
                # 作品声明可能收在「发文设置」折叠区。仅在目标不可见时展开，避免
                # 已展开状态被再次点击而折叠。
                settings = page.get_by_text("发文设置", exact=True).first
                if await settings.count() and await settings.is_visible():
                    await settings.click(timeout=4000)
                    await asyncio.sleep(0.3)
                target = await find_visible()
            if target is None:
                bk.mark_failure_substage(failure_substage)
                raise PlatformDownError(
                    f"今日头条未找到必填作品声明“{label}”，已停止发布"
                )

            owners = target.locator(
                "xpath=ancestor-or-self::*[self::label or @role='checkbox' "
                "or contains(concat(' ', normalize-space(@class), ' '), ' byte-checkbox ')]"
            )
            owner_count = await owners.count()
            probe["owners"] = _declaration_count_bucket(owner_count)
            owner = target.locator(
                "xpath=ancestor-or-self::*[self::label or @role='checkbox' "
                "or contains(concat(' ', normalize-space(@class), ' '), ' byte-checkbox ')][1]"
            ).first
            if not owner_count:
                bk.mark_failure_substage(failure_substage)
                raise PlatformDownError(
                    f"今日头条必填作品声明“{label}”缺少可交互复选框，已停止发布"
                )

            async def selected() -> bool:
                return bool(
                    await owner.evaluate(
                        r"""el => {
                          const input = el.matches('input[type="checkbox"]')
                            ? el : el.querySelector('input[type="checkbox"]');
                          if (input && input.checked) return true;
                          if (el.getAttribute('aria-checked') === 'true') return true;
                          const nodes = [el, ...el.querySelectorAll(
                            '.byte-checkbox-inner,[aria-checked]'
                          )];
                          return nodes.some(node =>
                            node.getAttribute('aria-checked') === 'true'
                            || /(^|[\s_-])(checked|selected|active)([\s_-]|$)/i.test(
                              String(node.className || '')
                            )
                          );
                        }"""
                    )
                )

            failure_substage = "toutiao_declaration_readback"
            before_selected = await selected()
            probe["checked_before"] = _declaration_bool_state(before_selected)
            if not before_selected:
                probe.update(await _declaration_owner_structure(owner))
                failure_substage = "toutiao_declaration_click"
                await owner.click(timeout=5000)
                failure_substage = "toutiao_declaration_readback"
                deadline = asyncio.get_event_loop().time() + 3.0
                while asyncio.get_event_loop().time() < deadline:
                    if await selected():
                        break
                    await asyncio.sleep(0.15)
            after_selected = await selected()
            probe["checked_after"] = _declaration_bool_state(after_selected)
            if not after_selected:
                bk.mark_failure_substage(failure_substage)
                raise PlatformDownError(
                    f"今日头条必填作品声明“{label}”选择未生效，已停止发布"
                )
        except PlatformDownError:
            bk.mark_declaration_probe(probe)
            raise
        except Exception as exc:  # noqa: BLE001 页面改版/控件重绘必须在最终提交前失败
            if owner is not None:
                probe.update(await _declaration_owner_structure(owner))
                if probe["checked_before"] != "unobserved":
                    try:
                        probe["checked_after"] = _declaration_bool_state(
                            await asyncio.wait_for(selected(), timeout=1.5)
                        )
                    except Exception:  # noqa: BLE001 - readback is observational only
                        pass
            bk.mark_declaration_probe(probe)
            if failure_substage == "toutiao_declaration_click":
                category = _declaration_click_failure(exc)
                failure_substage = f"toutiao_declaration_click_{category}"
                detail = f"declaration_{category}"
            elif failure_substage == "toutiao_declaration_readback":
                detail = "declaration_readback_unconfirmed"
            else:
                detail = "declaration_locator_unconfirmed"
            bk.mark_failure_substage(failure_substage)
            raise PlatformDownError(
                f"今日头条必填作品声明“{label}”设置失败，已停止发布",
                detail=detail,
            ) from None

        await self._emit(on_step, "作品声明", label)

    # ── 标题 ────────────────────────────────────────────────────────────────
    async def _fill_title(
        self, page: "Page", raw_title: str, *, trusted_input: bool = False
    ) -> None:
        title = self._truncate_title(raw_title)
        title_min, _title_max = self._title_limits()
        if len(title) < title_min:
            raise ContentRejectedError(
                f"标题不足 {title_min} 字,头条拒收: {title!r}"
            )
        try:
            selectors = self._title_selectors(visible=trusted_input)
            title_selector = selectors[0]
            if self._v2_rules_enabled:
                deadline = _loop_now() + self._v2_timeout("field_s", 30.0)
                for index, candidate in enumerate(selectors):
                    try:
                        await bk.wait_visible(
                            page, "css", candidate, "",
                            max(0.05, (deadline - _loop_now()) / max(1, len(selectors) - index)),
                        )
                        title_selector = candidate
                        break
                    except Exception:
                        if index == len(selectors) - 1:
                            raise
            else:
                await bk.wait_visible(page, "css", title_selector, "", 30.0)
            if self._candidate_page_rules is not None:
                title_selector = await self._resolve_candidate_title_selector(
                    page, title_selector
                )
        except Exception as exc:  # noqa: BLE001 标题框没出现:多因等待期间被重定向到登录/绑定手机/注册/验证码页,重新分类给出确切原因
            signal, fatal = await self._classify_page(page)
            if fatal is not None:
                fatal.message = f"{fatal.message}(编辑器未加载,页面停在 {signal})"
                raise fatal from exc
            bk.mark_failure_substage("title_control_missing")
            raise PlatformDownError(
                "标题框未出现(编辑器未就绪,可能平台改版或网络异常)", detail=str(exc)
            ) from exc
        if trusted_input:
            # The creator page may keep an old, hidden textarea mounted while
            # rebuilding the editor. Never type into the first DOM match.
            locator = page.locator(title_selector)
            try:
                if await locator.count() != 1:
                    bk.mark_failure_substage("title_control_missing")
                    raise PlatformDownError("头条可见标题框不唯一，已停止填写")
                await locator.click()
                await locator.press("ControlOrMeta+A")
                await page.keyboard.insert_text(title)
                if await self._title_value_stable(locator, title):
                    return
                # A controlled textarea can ignore a single insertText while
                # its React state is still settling. Retry only the title,
                # before any cover/body write, with real browser key events.
                await locator.click()
                await locator.press("ControlOrMeta+A")
                await locator.press("Backspace")
                await locator.press_sequentially(title, delay=20)
                if await self._title_value_stable(locator, title):
                    return
            except Exception as exc:  # noqa: BLE001
                if isinstance(exc, PlatformDownError):
                    raise
                bk.mark_failure_substage("title_input_unconfirmed")
                raise PlatformDownError(
                    "头条标题原生输入失败", detail=str(exc)
                ) from exc
            bk.mark_failure_substage("title_input_unconfirmed")
            raise PlatformDownError("头条标题原生输入未完整生效")

        # 线上执行器保留既有原生 setter + input/change 行为。
        ok = await _eval(
            page,
            """({title,selector,strictCandidate}) => {
                const nodes = [...document.querySelectorAll(selector.replace(/:visible$/, ''))];
                const visible = nodes.filter(el => el.getClientRects().length > 0 &&
                    getComputedStyle(el).visibility !== 'hidden');
                const ta = strictCandidate ? (visible.length === 1 ? visible[0] : null)
                    : nodes[0];
                if (!ta) return false;
                const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value').set;
                setter.call(ta, title);
                ta.dispatchEvent(new Event('input', {bubbles: true}));
                ta.dispatchEvent(new Event('change', {bubbles: true}));
                return ta.value === title;
            }""",
            {
                "title": title,
                "selector": title_selector,
                "strictCandidate": self._candidate_page_rules is not None,
            },
            default=False,
        )
        if not ok:
            raise UnknownError("注入标题失败")

    @staticmethod
    async def _title_value_stable(locator: Any, expected: str) -> bool:
        """Require the platform-controlled title value to survive a render tick."""
        for _ in range(4):
            if str(await locator.input_value() or "") == expected:
                await asyncio.sleep(0.15)
                if str(await locator.input_value() or "") == expected:
                    return True
            await asyncio.sleep(0.15)
        return False

    # ── 正文 ────────────────────────────────────────────────────────────────
    async def _editor_loading_visible(self, page: "Page") -> bool:
        """返回头条主体编辑器是否卡在可见的异步 loading 层。"""
        return bool(
            await _eval(
                page,
                """() => {
                    if (document.querySelector('.ProseMirror')) return false;
                    const el = document.querySelector('.editor-loading');
                    if (!el) return false;
                    const st = getComputedStyle(el);
                    return st.display !== 'none' && st.visibility !== 'hidden'
                        && st.opacity !== '0';
                }""",
                default=False,
            )
        )

    async def _install_editor_optional_config_guard(self, page: "Page") -> Any:
        """让头条可选 TCC 配置请求快速失败，避免阻塞编辑器微前端挂载。

        真站图文组件在初始化时把该配置和两个权限请求放进同一个 ``Promise.all``。
        TCC 某个 CDN 节点 TCP 建连后不回包时，官方代码既收不到成功也收不到异常，
        因而永远不会执行 ``setEditorReady``。配置只用于扩展权限，拒绝它等价于官方
        请求失败分支，正文编辑与正式发布仍由核心接口负责。返回值供调用方在编辑器
        就绪后解除路由；不支持 route 的测试桩/旧驱动则静默跳过。
        """
        route_fn = getattr(page, "route", None)
        if not callable(route_fn):
            return None

        async def _abort(route: Any) -> None:
            try:
                await route.abort()
            except Exception as exc:  # noqa: BLE001 页面关闭/导航竞态时忽略
                _log.debug(
                    "头条可选 TCC 配置拦截失败",
                    extra={"fields": {"err": str(exc)}},
                )

        try:
            await route_fn(_EDITOR_OPTIONAL_CONFIG_RE, _abort)
        except Exception as exc:  # noqa: BLE001 旧驱动不支持 route 时不阻断发文
            _log.debug(
                "头条可选 TCC 配置路由注册失败",
                extra={"fields": {"err": str(exc)}},
            )
            return None
        return (_EDITOR_OPTIONAL_CONFIG_RE, _abort)

    async def _remove_editor_optional_config_guard(
        self, page: "Page", guard: Any
    ) -> None:
        """解除 ``_install_editor_optional_config_guard`` 注册的临时路由。"""
        if not guard:
            return
        unroute_fn = getattr(page, "unroute", None)
        if not callable(unroute_fn):
            return
        pattern, handler = guard
        try:
            await unroute_fn(pattern, handler)
        except Exception as exc:  # noqa: BLE001 页面关闭/驱动竞态时忽略
            _log.debug(
                "头条可选 TCC 配置路由解除失败",
                extra={"fields": {"err": str(exc)}},
            )

    async def _wait_for_editor_ready(
        self,
        page: "Page",
        *,
        timeout: float = _EDITOR_READY_TIMEOUT_S,
        reload_attempts: int = 0,
    ) -> None:
        """等待 ProseMirror；对明确的 loading 停滞做有限冷加载自救。

        头条在 ``article/edit`` 草稿请求成功后仍要异步加载编辑器 chunk。某次 CDN
        请求挂起时页面会永久保留 ``.editor-loading``，而标题和底部按钮已经可见，
        造成「填写标题」成功、随后「ProseMirror 未出现」的假平台故障。这里仅在
        该停滞态下重新导航，且只发生在发布前；调用方一旦开始灌正文，传
        ``reload_attempts=0``，绝不因慢加载而丢正文。
        """
        try:
            await bk.wait_visible(page, "css", ".ProseMirror", "", timeout)
            bk.mark_editor_navigation_result("editor_ready")
            return
        except Exception as first_exc:  # noqa: BLE001
            last_exc: Exception = first_exc

        if reload_attempts <= 0 or not await self._editor_loading_visible(page):
            bk.mark_editor_navigation_result("navigation_error")
            raise PlatformDownError(
                "ProseMirror 正文编辑器未出现(编辑器未就绪,可能平台改版或网络异常)",
                detail=str(last_exc),
            ) from last_exc

        reloads = 0
        for _ in range(reload_attempts):
            reloads += 1
            _log.warning(
                "头条编辑器停在 loading,重新导航冷加载自救",
                extra={"fields": {"attempt": reloads}},
            )
            try:
                await page.goto(self.editor_url, wait_until="commit", timeout=30000)
            except Exception as exc:  # noqa: BLE001
                last_exc = exc
                continue
            try:
                await page.wait_for_load_state("load", timeout=25000)
            except Exception:  # noqa: BLE001
                pass

            signal, fatal = await self._classify_page(page)
            if fatal is not None:
                fatal.message = f"编辑器重载后命中风控信号 {signal}"
                raise fatal

            try:
                await bk.wait_visible(
                    page, "css", ".ProseMirror", "", _EDITOR_READY_TIMEOUT_S
                )
                bk.mark_editor_navigation_result("editor_ready")
                return
            except Exception as exc:  # noqa: BLE001
                last_exc = exc
            if not await self._editor_loading_visible(page):
                break

        bk.mark_editor_navigation_result(
            "resource_stalled" if await self._editor_loading_visible(page) else "navigation_error"
        )
        raise PlatformDownError(
            "ProseMirror 正文编辑器未出现(头条编辑器持续加载中,"
            f"已自动重载 {reloads} 次;疑似静态资源/CDN或草稿请求挂起)",
            detail=str(last_exc),
        ) from last_exc

    async def _resolve_candidate_title_selector(
        self, page: "Page", base_selector: str
    ) -> str:
        """Disambiguate the article title textarea when an optional summary textarea
        (whose placeholder also mentions '标题', e.g. '好的摘要比标题更吸引读者') is visible.
        """
        if not hasattr(page, "locator"):
            return base_selector
        try:
            if await page.locator(base_selector).count() == 1:
                return base_selector
            if "," not in base_selector and ".editor-title" not in base_selector:
                scoped = f".editor-title {base_selector}"
                scoped_loc = page.locator(scoped)
                if await scoped_loc.count() == 1 and await scoped_loc.is_visible():
                    return scoped
        except Exception:  # noqa: BLE001 minimalist mock compatibility
            return base_selector
        return base_selector

    async def _check_candidate_editor_controls(self, page: "Page") -> None:
        """Fail before filling if the proposed local page identity is ambiguous."""
        rules = self._candidate_page_rules
        if rules is None:
            return
        if (
            urlsplit(str(getattr(page, "url", ""))).path
            != rules["routes"]["editor_path"]
        ):
            bk.mark_failure_substage("toutiao_editor_route_changed")
            raise PlatformDownError("头条候选编辑页路径不匹配，已停止预提交测试")
        try:
            if self._v2_rules_enabled:
                raw_subject = await self._read_v2_editor_subject(page)
            else:
                account_link = page.locator(rules["identity"]["account_link_css"])
                if await account_link.count() != 1:
                    bk.mark_failure_substage("toutiao_prewrite_account_link")
                    raise PlatformDownError("头条候选账号身份不唯一，已停止预提交测试")
                raw_subject = await read_toutiao_editor_subject(page)
            observed_subject = hash_toutiao_subject(raw_subject)
            if not re.fullmatch(r"[0-9a-f]{64}", observed_subject):
                bk.mark_failure_substage("toutiao_prewrite_subject_unverified")
                raise PlatformDownError("头条当前页面账号身份无法确认，已停止")
            if self._expected_candidate_subject_hash:
                if observed_subject != self._expected_candidate_subject_hash:
                    bk.mark_failure_substage("toutiao_prewrite_subject_mismatch")
                    raise PlatformDownError("头条发文期间账号主体已变化，已停止")
            else:
                # Existing credentials have no stored subject: freeze the
                # official creator ID seen before the first editor write.
                self._expected_candidate_subject_hash = observed_subject
            title_selector = await self._first_unique_visible_selector(
                page, self._title_selectors(),
            )
            title_selector = await self._resolve_candidate_title_selector(
                page, title_selector,
            )
            title = page.locator(title_selector)
            body_selector = await self._first_unique_visible_selector(
                page, self._body_selectors(),
            )
            body = page.locator(body_selector)
            if await title.count() != 1 or not await title.is_visible():
                bk.mark_failure_substage("toutiao_prewrite_title_control")
                raise PlatformDownError("头条候选标题控件不唯一或不可见，已停止预提交测试")
            if await body.count() != 1 or not await body.is_visible():
                bk.mark_failure_substage("toutiao_prewrite_body_control")
                raise PlatformDownError("头条候选正文控件不唯一或不可见，已停止预提交测试")
            try:
                resolved_body = await self._resolve_body_editor(page, timeout=0.5)
            except PlatformDownError:
                bk.mark_failure_substage("toutiao_prewrite_body_control")
                raise
            if resolved_body is None:
                bk.mark_failure_substage("toutiao_prewrite_body_control")
                raise PlatformDownError("头条候选正文编辑器不可写，已停止预提交测试")
            # Desktop execution never clears an existing platform draft. Wait
            # through a bounded hydration window and refuse any prior text or
            # media before the first title key event.
            empty_body_js = """el => {
                if (!el.isConnected || !el.isContentEditable) return false;
                const content = el.cloneNode(true);
                content.querySelectorAll(
                    '.syl-placeholder.ProseMirror-widget[ignoreel="true"][contenteditable="false"]'
                ).forEach(node => node.remove());
                const text = (content.textContent || '')
                    .replace(/[\u200B\u200C\u200D\uFEFF]/g, '').trim();
                return !text && !content.querySelector('img,video,iframe,table,pre,blockquote');
            }"""
            for poll in range(6):
                if (await title.input_value()).strip():
                    bk.mark_failure_substage("toutiao_prewrite_draft_title")
                    raise PlatformDownError("头条编辑页已有草稿内容，已停止预提交测试")
                if await body.evaluate(empty_body_js) is not True:
                    bk.mark_failure_substage("toutiao_prewrite_draft_body")
                    raise PlatformDownError("头条编辑页已有草稿内容，已停止预提交测试")
                if poll < 5:
                    await asyncio.sleep(0.5)
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001 - no raw DOM or URL in error
            raise PlatformDownError("头条候选页面控件未能确认，已停止预提交测试") from exc

    async def _bind_candidate_subject(self, opts: PublishOpts) -> None:
        if not self._online_rules_enabled or (
            not self._v2_rules_enabled and opts.page_rules_version not in {
            "2026-12-05.5", "2026-12-06.1", "2026-12-06.2",
            }
        ):
            return
        binder = opts._toutiao_subject_binding
        if binder is None:
            raise PlatformDownError("头条账号主体持久绑定不可用，已停止")
        try:
            await binder(self._expected_candidate_subject_hash)
        except Exception as exc:
            raise PlatformDownError("头条账号主体持久绑定未获确认，已停止") from exc

    async def _candidate_identity_current(self, page: "Page") -> bool:
        """Recheck the frozen editor subject without requiring a blank draft."""
        rules = self._candidate_page_rules
        expected = self._expected_candidate_subject_hash
        if rules is None or not re.fullmatch(r"[0-9a-f]{64}", expected):
            return False
        try:
            if urlsplit(str(getattr(page, "url", ""))).path != rules["routes"]["editor_path"]:
                return False
            if self._v2_rules_enabled:
                raw_subject = await self._read_v2_editor_subject(page)
            else:
                account_link = page.locator(rules["identity"]["account_link_css"])
                if await account_link.count() != 1:
                    return False
                raw_subject = await read_toutiao_editor_subject(page)
            observed = hash_toutiao_subject(raw_subject)
            return observed == expected
        except Exception:  # noqa: BLE001 changed page cannot authorize writing
            return False

    async def _resolve_body_editor(
        self, page: "Page", *, timeout: float = 8.0
    ) -> Any | None:
        """Resolve one safe editor, preferring Toutiao's native ProseMirror."""
        rules = self._candidate_page_rules
        selectors = self._body_selectors()
        editor = await fk.resolve_body_editor(
            page, selectors, timeout=timeout, marker=_BODY_MARKER
        )
        if rules is not None and (
            editor is None or editor.priority != "dedicated"
            or editor.frame_scope != "main"
        ):
            raise PlatformDownError("头条候选正文编辑器定位未确认，已停止预提交测试")
        self._body_editor = editor
        return editor

    def _body_target(self, page: "Page") -> tuple[Any, str]:
        """Return the current resolved root and selector.

        The unmarked fallback exists for narrow unit helpers only.  The publish
        path calls ``_ensure_body_editor_ready`` before every write sequence, so
        production mutations always use the detector-owned marker.
        """
        editor = getattr(self, "_body_editor", None)
        if editor is None:
            return page, ".ProseMirror"
        return editor.root, editor.selector

    async def _body_eval(
        self,
        page: "Page",
        js: str,
        arg: Any = None,
        *,
        default: Any = None,
    ) -> Any:
        root, selector = self._body_target(page)
        payload = {"selector": selector, "value": arg}
        if same_target(root, page):
            return await _eval(page, js, payload, default=default)
        return await bk.eval_script(
            root, None, default=default, _func=js, _arg=payload
        )

    async def _marked_body_editor_state(self, page: "Page") -> str:
        """Check whether the detector-owned marker still names one usable editor."""
        if getattr(self, "_body_editor", None) is None:
            return "unobserved"
        state = await self._body_eval(
            page,
            """({selector}) => {
                const nodes = [...document.querySelectorAll(selector)];
                if (!nodes.length) return 'missing';
                if (nodes.length !== 1) return 'unusable';
                const el = nodes[0];
                const visible = node => node.isConnected &&
                    node.getClientRects().length > 0 &&
                    getComputedStyle(node).display !== 'none' &&
                    getComputedStyle(node).visibility !== 'hidden';
                if (!visible(el) || !el.isContentEditable) return 'unusable';
                const editors = [...document.querySelectorAll('.ProseMirror')]
                    .filter(node => visible(node) && node.isContentEditable);
                if (editors.length !== 1 || editors[0] !== el)
                    return 'unusable';
                return 'present';
            }""",
            default="unknown",
        )
        return state if state in {"present", "missing", "unusable"} else "unknown"

    def _candidate_body_guard_substage(self, page: "Page") -> str:
        rules = self._candidate_page_rules
        if rules is not None and (
            urlsplit(str(getattr(page, "url", ""))).path != rules["routes"]["editor_path"]
        ):
            return "toutiao_body_route_changed"
        return "toutiao_body_marker_missing"

    async def _freeze_candidate_body_node(self, page: "Page") -> str:
        """Bind one visible writable marker to its DOM object, not its selector."""
        rules = self._candidate_page_rules
        if rules is None:
            return ""
        token = secrets.token_hex(12)
        confirmed = await self._body_eval(
            page,
            """({selector,value}) => {
                const {token,path}=value;
                const roots=[...document.querySelectorAll(selector)];
                const visible=el=>el.isConnected && el.getClientRects().length>0 &&
                    getComputedStyle(el).display!=='none' &&
                    getComputedStyle(el).visibility!=='hidden' && el.isContentEditable;
                const editors=[...document.querySelectorAll('.ProseMirror')].filter(visible);
                if(location.pathname!==path || roots.length!==1 ||
                   editors.length!==1 || roots[0]!==editors[0]) return false;
                window.__geoToutiaoFrozenBody={token,node:roots[0]};
                return true;
            }""",
            {"token": token, "path": rules["routes"]["editor_path"]},
            default=False,
        )
        if confirmed is not True:
            return ""
        self._frozen_body_node_token = token
        return token

    async def _same_frozen_body_node(self, page: "Page", token: str) -> bool:
        rules = self._candidate_page_rules
        if rules is None or not token:
            return False
        return await self._body_eval(
            page,
            """({selector,value}) => {
                const {token,path}=value;
                const roots=[...document.querySelectorAll(selector)];
                const visible=el=>el.isConnected && el.getClientRects().length>0 &&
                    getComputedStyle(el).display!=='none' &&
                    getComputedStyle(el).visibility!=='hidden' && el.isContentEditable;
                const editors=[...document.querySelectorAll('.ProseMirror')].filter(visible);
                const guard=window.__geoToutiaoFrozenBody;
                return location.pathname===path && roots.length===1 &&
                    editors.length===1 && roots[0]===editors[0] &&
                    !!guard && guard.token===token && guard.node===roots[0];
            }""",
            {"token": token, "path": rules["routes"]["editor_path"]},
            default=False,
        ) is True

    async def _fill_body(
        self, page: "Page", article: Article, *, trusted_input: bool = False
    ) -> None:
        # 正文写入只能发生在最终提交前；不触发存草稿或强制重载。
        await self._wait_for_editor_ready(
            page, timeout=_EDITOR_READY_TIMEOUT_S, reload_attempts=0
        )
        self._body_editor = None
        await self._ensure_body_editor_ready(page)
        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            raise FormatRepairExhaustedError("提交前校验失败(正文为空)")

        transaction_capability = await self._body_eval(
            page,
            """({selector}) => {
                const el=document.querySelector(selector);
                if(!el)return 'missing';
                const d=el.pmViewDesc;
                const view=el.editorView||el.__editorView||(d&&(d.view||(d.root&&d.root.view)));
                if(!view||!view.state||!view.state.tr||!view.dispatch||
                    typeof view.someProp!=='function')return 'unsupported';
                let parser=null;
                try { parser=view.someProp('clipboardParser')||view.someProp('domParser'); }
                catch(_) { return 'unsupported'; }
                return parser&&(typeof parser.parseSlice==='function'||
                    typeof parser.parse==='function')?'ready':'unsupported';
            }""",
            default="unknown",
        )
        if transaction_capability not in {"ready", "unsupported"}:
            bk.mark_failure_substage("toutiao_write_dispatch")
            raise PlatformDownError("头条正文编辑器已失效，已在写入前中止")

        write_platform_error: PlatformDownError | None = None
        self._native_paste_substage = ""
        self._body_source_map = {}

        def strategy(name: str) -> bk.BodyWriteStrategy:
            async def write(source: str) -> bool:
                nonlocal write_platform_error
                source_map: dict[str, str] = {}
                try:
                    written = await self._write_markdown_body_strategy(
                        page, article, source, name=name, source_map=source_map
                    )
                    if written:
                        self._body_source_map = source_map.copy()
                    return written
                except PlatformDownError as exc:
                    write_platform_error = exc
                    if getattr(exc, "body_write_substage", "") not in _BODY_WRITE_DIAGNOSTIC_STAGES:
                        _record_body_write_failure("body_write", exc)
                    raise

            return bk.BodyWriteStrategy(
                strategy=name,
                render=lambda source: source,
                clear=(lambda: None) if trusted_input else
                      (lambda: self._clear_editor_draft(page)),
                write=write,
                summarize_expected=lambda source: _summarize_authoritative_body(
                    source,
                    normalize_single_container_paragraphs=(
                        self._candidate_page_rules is not None
                    ),
                ),
            )

        selected = strategy(
            "html_only_paste" if trusted_input else
            ("prosemirror_transaction" if transaction_capability == "ready" else "html_only_paste")
        )
        result = await bk.execute_body_write_repair(
            authoritative_source=md,
            capability="rich",
            strategies=(selected,),
        )
        if not result.dispatched:
            if result.strategy == "html_only_paste":
                bk.mark_failure_substage({
                    "html_paste_route_changed": "toutiao_body_route_changed",
                    "html_paste_marker_missing": "toutiao_body_marker_missing",
                    "html_paste_unaccepted": "toutiao_paste_unaccepted",
                }.get(getattr(self, "_native_paste_substage", ""), "toutiao_write_dispatch"))
            if write_platform_error is not None:
                # The executor records this single failed write and does not
                # retry it. Preserve the original platform failure category.
                raise write_platform_error
            if result.strategy != "html_only_paste":
                bk.mark_failure_substage("toutiao_write_dispatch")
            raise FormatRepairExhaustedError(
                "头条正文写入未确认，已在最终提交前中止",
                detail=f"reason={result.reason};strategy={result.strategy}",
                format_validation={
                    "strategy": result.strategy,
                    "capability": result.capability,
                    "expected_structure": result.expected_structure,
                    "actual_structure": result.actual_structure,
                    "text_coverage": result.text_coverage,
                    "format_preserved": result.format_preserved,
                    "draft_reloaded": result.draft_reloaded,
                    "reason": result.reason,
                    "failure_stage": result.failure_stage,
                },
            )
        # A successful paste shortcut is not proof that the editor retained
        # the article. Observe the live editor before any final-submit action.
        expected = result.expected_structure
        self._quote_wrapper_preserved = False
        actual, readback_state, complete, stable = await self._observe_body_write(
            page, expected,
        )
        quote_wrapper_preserved = getattr(self, "_quote_wrapper_preserved", False)
        structure_preserved = (
            complete and (
                self._relaxed_structure_readback(expected, actual)
                or quote_wrapper_preserved
                or _toutiao_structure_preserved(
                    expected, actual, relax_heading_scope=self._relax_heading_scope(),
                    relax_table_cell_kind=self._relax_table_cell_kind(),
                )
            )
        )
        if self._candidate_page_rules is not None and not structure_preserved:
            coverage = bk.text_coverage(expected, actual)
            safe_empty = readback_state == "empty" and actual.text_length == 0
            safe_partial = (
                readback_state == "present" and 0 < actual.text_length < expected.text_length
                and coverage < 1.0
            )
            # A complete, ordered body with a semantic mismatch is already
            # customer content. Do not erase it merely to try another writer.
            if stable and (safe_empty or safe_partial):
                fallback_name = (
                    "prosemirror_transaction"
                    if result.strategy != "prosemirror_transaction"
                    and transaction_capability == "ready"
                    else "insert_html"
                )
                if fallback_name != result.strategy and await self._candidate_identity_current(page):
                    frozen = await self._freeze_candidate_body_node(page)
                    if not frozen:
                        bk.mark_failure_substage(self._candidate_body_guard_substage(page))
                        raise PlatformDownError("头条备用写入前正文节点无法唯一绑定")
                    self._fallback_body_node_token = frozen

                    async def clear_for_fallback() -> None:
                        if not await self._candidate_identity_current(page):
                            raise PlatformDownError("头条备用写入前账号身份已变化")
                        if not await self._same_frozen_body_node(page, frozen):
                            bk.mark_failure_substage(self._candidate_body_guard_substage(page))
                            raise PlatformDownError("头条备用清稿前正文节点已变化")
                        await self._clear_editor_draft(page, fallback_token=frozen)
                        if not await self._same_frozen_body_node(page, frozen):
                            bk.mark_failure_substage(self._candidate_body_guard_substage(page))
                            raise PlatformDownError("头条备用清稿后正文节点已变化")
                        blank, state = await self._read_candidate_body_after_write(
                            page, allow_reacquire=False,
                        )
                        if state not in {"present", "empty"} or blank is None:
                            raise PlatformDownError("头条备用写入前空白编辑器无法回读")
                        summary = bk.summarize_html_structure(blank)
                        if summary.text_length or summary.image or not await self._candidate_identity_current(page):
                            raise PlatformDownError("头条备用写入前正文清稿未确认")

                    path = strategy(fallback_name)
                    fallback_path = bk.BodyWriteStrategy(
                        strategy=path.strategy, render=path.render,
                        clear=clear_for_fallback, write=path.write,
                        summarize_expected=path.summarize_expected,
                    )
                    fallback = await bk.execute_body_write_repair(
                        authoritative_source=md, capability="rich",
                        strategies=(fallback_path,),
                    )
                    if not fallback.dispatched:
                        if write_platform_error is not None:
                            raise write_platform_error
                        trace = bk.current_pre_submit_trace()
                        if trace is None or not trace.failure_substage:
                            bk.mark_failure_substage("toutiao_write_dispatch")
                        raise FormatRepairExhaustedError(
                            "头条备用正文写入未确认，已在最终提交前中止",
                            format_validation={
                                "strategy": fallback.strategy,
                                "capability": "rich",
                                "expected_structure": expected,
                                "actual_structure": actual,
                                "text_coverage": coverage,
                                "failure_stage": fallback.failure_stage or "write",
                            },
                        )
                    result = fallback
                    self._quote_wrapper_preserved = False
                    actual, readback_state, complete, _ = await self._observe_body_write(
                        page, expected,
                    )
                    quote_wrapper_preserved = getattr(self, "_quote_wrapper_preserved", False)
                    structure_preserved = (
                        complete and (
                            self._relaxed_structure_readback(expected, actual)
                            or quote_wrapper_preserved
                            or _toutiao_structure_preserved(
                                expected, actual,
                                relax_heading_scope=self._relax_heading_scope(),
                                relax_table_cell_kind=self._relax_table_cell_kind(),
                            )
                        )
                    )
        if not complete or (self._candidate_page_rules is not None and not structure_preserved):
            bk.mark_failure_substage(
                "toutiao_body_route_changed" if readback_state == "route_changed" else
                "toutiao_body_marker_missing" if readback_state in {"editor_missing", "marker_replaced"} else
                "toutiao_image_readback" if complete and expected.image != actual.image else
                "toutiao_dom_readback"
            )
            raise FormatRepairExhaustedError(
                "头条正文未完整写入，已在最终提交前中止",
                format_validation={
                    "strategy": result.strategy,
                    "capability": "rich",
                    "expected_structure": expected,
                    "actual_structure": actual,
                    "text_coverage": bk.text_coverage(expected, actual),
                    "failure_stage": (
                        _toutiao_structure_mismatch_stage(
                            expected, actual,
                            relax_heading_scope=self._relax_heading_scope(),
                            relax_table_cell_kind=self._relax_table_cell_kind(),
                        )
                        if complete else _toutiao_readback_failure_stage(
                            readback_state, actual,
                        )
                    ),
                },
            )
        self._body_write_result = replace(
            result, actual_structure=actual, text_coverage=1.0,
            format_preserved=structure_preserved,
        )
        # The visible word counter is diagnostic, never a reason to submit.
        counter = await _eval(
            page,
            r"""() => {
                const nodes=[...document.querySelectorAll('span,div')]
                    .filter(el=>el.children.length===0 && el.offsetParent!==null
                        && /^共\s*\d{1,6}\s*字$/.test((el.textContent||'').trim()));
                if(nodes.length!==1)return -1;
                const match=(nodes[0].textContent||'').match(/\d{1,6}/);
                return match ? Math.min(Number(match[0]),100000) : -1;
            }""",
            default=-1,
        )
        bk.mark_word_sync_state(_word_sync_state(counter, actual.text_length))

    async def _candidate_readback_html(self, page: "Page") -> str | None:
        """Exclude only the observed Toutiao image mask and terminal caret block."""
        result = await self._body_eval(
            page,
            """({selector}) => {
                const roots=[...document.querySelectorAll(selector)];
                if (roots.length !== 1) return null;
                const copy=roots[0].cloneNode(true);
                const source=im=>{
                    try { const u=new URL(im.getAttribute('src')||'',location.href);
                        return u.origin+u.pathname; } catch (_) { return ''; }
                };
                for (const node of [...copy.children]) {
                    if (node.tagName !== 'DIV') continue;
                    const children=[...node.children];
                    if (children.length !== 2 ||
                        children[0].tagName.toLowerCase() !== 'templ' ||
                        children[1].tagName.toLowerCase() !== 'mask') continue;
                    const images=[...node.querySelectorAll('img')];
                    if (images.length !== 2 || !source(images[0]) ||
                        source(images[0]) !== source(images[1]) ||
                        images[0].closest('templ') !== children[0] ||
                        images[1].closest('mask') !== children[1] ||
                        children[0].textContent?.trim() ||
                        [...node.querySelectorAll('[contenteditable="true"],textarea')]
                          .some(el=>(el.value||el.textContent||'').trim())) return null;
                    const paragraph=document.createElement('p');
                    const image=document.createElement('img');
                    image.setAttribute('src',images[0].getAttribute('src')||'');
                    paragraph.appendChild(image);
                    node.replaceWith(paragraph);
                }
                const last=copy.lastElementChild;
                if (last?.tagName === 'P' && last.children.length === 1 &&
                    last.firstElementChild?.tagName === 'BR' &&
                    !last.textContent?.trim()) last.remove();
                return copy.innerHTML;
            }""",
            default=None,
        )
        return result if isinstance(result, str) else None

    async def _read_candidate_body_after_write(
        self, page: "Page", *, allow_reacquire: bool = True,
    ) -> tuple[str | None, str]:
        """Read a replaced editor once more; never redispatch article content."""
        rules = self._candidate_page_rules
        if rules is not None and (
            urlsplit(str(getattr(page, "url", ""))).path != rules["routes"]["editor_path"]
        ):
            return None, "route_changed"
        html = await self._candidate_readback_html(page)
        marker_state = await self._marked_body_editor_state(page)
        if marker_state == "present":
            return (html, "present") if html is not None else (None, "unreadable")
        if marker_state != "missing":
            return None, "unreadable"
        if not allow_reacquire or getattr(self, "_body_readback_reacquired", False):
            return None, "editor_missing"
        self._body_readback_reacquired = True
        if not await self._candidate_identity_current(page):
            return None, "editor_missing"
        try:
            if await self._resolve_body_editor(page, timeout=0.5) is None:
                return None, "editor_missing"
        except Exception:  # noqa: BLE001 ambiguous editor must fail closed
            return None, "editor_missing"
        bk.mark_editor_reacquired(True)
        html = await self._candidate_readback_html(page)
        return (html, "marker_replaced") if html is not None else (None, "unreadable")

    async def _observe_body_write(
        self, page: "Page", expected: bk.StructureSummary,
    ) -> tuple[bk.StructureSummary, str, bool, bool]:
        """Return bounded readback and whether it settled without any new write."""
        actual = bk.StructureSummary()
        state = "unreadable"
        matches = 0
        stable = 0
        quote_wrapper_preserved = False
        self._quote_wrapper_preserved = False
        previous: tuple[str, bk.StructureSummary] | None = None
        deadline = _loop_now() + min(20.0, max(3.0, expected.text_length / 400))
        while True:
            if self._candidate_page_rules is not None:
                html, state = await self._read_candidate_body_after_write(page)
            else:
                html = await self._body_eval(
                    page,
                    "({selector}) => document.querySelector(selector)?.innerHTML ?? null",
                    default=None,
                )
                state = "present" if isinstance(html, str) else "unreadable"
            if isinstance(html, str):
                actual = _summarize_mapped_body(
                    html, self._body_source_map,
                    normalize_single_container_paragraphs=(
                        self._candidate_page_rules is not None
                    ),
                )
                if not actual.text_length and state == "present":
                    state = "empty"
                quote_wrapper_preserved = bool(
                    self._strict_quote_wrapper_enabled()
                    and _toutiao_single_quote_wrapper_preserved(
                        expected, actual, html, self._body_source_map,
                        relax_heading_scope=self._relax_heading_scope(),
                        relax_table_cell_kind=self._relax_table_cell_kind(),
                    )
                )
            else:
                actual = bk.StructureSummary()
                quote_wrapper_preserved = False
            current = (state, actual)
            stable = stable + 1 if current == previous else 1
            previous = current
            images_present = (
                actual.image == 0 if expected.image == 0
                else actual.image >= expected.image
            )
            complete = bk.text_coverage(expected, actual) == 1.0 and images_present
            matches = matches + 1 if complete else 0
            if matches >= 2 or _loop_now() >= deadline:
                self._quote_wrapper_preserved = quote_wrapper_preserved
                return actual, state, matches >= 2, stable >= 2
            await asyncio.sleep(0.2)

    async def _write_markdown_body_strategy(
        self,
        page: "Page",
        article: Article,
        markdown: str,
        *,
        name: str,
        source_map: dict[str, str],
    ) -> bool:
        segs = _split_body_segments(markdown) or [(False, markdown)]
        phase = "html_paste_prepare"
        try:
            for is_image, value in segs:
                fallback_token = self._fallback_body_node_token
                if fallback_token and not await self._same_frozen_body_node(page, fallback_token):
                    bk.mark_failure_substage(self._candidate_body_guard_substage(page))
                    raise PlatformDownError("头条备用派发前正文节点已变化")
                await self._ensure_body_editor_ready(page)
                if fallback_token and not await self._same_frozen_body_node(page, fallback_token):
                    bk.mark_failure_substage(self._candidate_body_guard_substage(page))
                    raise PlatformDownError("头条备用派发前正文节点已变化")
                if is_image:
                    phase = "image_mapping"
                    local = _resolve_inline_local(value, article.inline_images or {})
                    if not local:
                        raise PlatformDownError("头条正文图片缺少可上传的本地文件")
                    phase = "image_upload"
                    cdn_src = await self._upload_inline_image(page, local)
                    phase = "image_commit"
                    cdn_key = _canonical_image_src(cdn_src)
                    source_identity = _canonical_image_src(value)
                    if not cdn_key or not source_identity:
                        _record_body_write_failure(phase)
                        return False
                    previous = source_map.get(cdn_key)
                    if previous is not None and previous != source_identity:
                        # CDN deduplication made two authoritative images
                        # indistinguishable. Position is not identity evidence.
                        _record_body_write_failure(phase)
                        return False
                    source_map[cdn_key] = source_identity
                    await self._dismiss_toasts(page)
                    continue
                phase = "html_paste_prepare"
                html = _HTML_IMG_TAG_RE.sub("", _render_markdown_to_html(value))
                if not html.strip():
                    continue
                phase = "html_paste_dispatch"
                if name == "prosemirror_transaction":
                    ok = await self._write_html_transaction(page, html)
                elif name == "html_only_paste":
                    ok = await self._write_html_native_paste(page, html)
                else:
                    ok = await self._write_html_insert_command(page, html)
                if not ok:
                    if name == "html_only_paste":
                        phase = getattr(self, "_native_paste_substage", phase)
                    _record_body_write_failure(phase)
                    return False
                await asyncio.sleep(0.2)
        except Exception as exc:
            observed = getattr(exc, "body_write_substage", phase)
            _record_body_write_failure(observed, exc)
            raise
        return True

    async def _write_html_transaction(self, page: "Page", html: str) -> bool:
        """Use an exposed ProseMirror EditorView transaction when available."""
        rules = self._candidate_page_rules
        token = self._fallback_body_node_token
        return bool(
            await self._body_eval(
                page,
                r"""({selector,value}) => {
                    const {html,token,path}=value;
                    const roots=[...document.querySelectorAll(selector)];
                    if(roots.length!==1)return false;
                    const el=roots[0];
                    if(token){
                        const visible=node=>node.isConnected && node.getClientRects().length>0 &&
                            getComputedStyle(node).display!=='none' &&
                            getComputedStyle(node).visibility!=='hidden' && node.isContentEditable;
                        const editors=[...document.querySelectorAll('.ProseMirror')].filter(visible);
                        const guard=window.__geoToutiaoFrozenBody;
                        if(location.pathname!==path || editors.length!==1 || editors[0]!==el ||
                           !guard || guard.token!==token || guard.node!==el)return false;
                    }
                    const d=el.pmViewDesc;
                    const view=el.editorView||el.__editorView||(d&&(d.view||(d.root&&d.root.view)));
                    if(!view||!view.state||!view.dispatch)return false;
                    const parser=(view.someProp&&(
                        view.someProp('clipboardParser')||view.someProp('domParser'))
                    ));
                    if(!parser||(!parser.parseSlice&&!parser.parse))return false;
                    const box=document.createElement('div'); box.innerHTML=html;
                    const slice=parser.parseSlice?parser.parseSlice(box):parser.parse(box).slice(0);
                    const tr=view.state.tr.replaceSelection(slice).scrollIntoView();
                    view.dispatch(tr); return true;
                }""",
                {"html": html, "token": token,
                 "path": rules["routes"]["editor_path"] if rules else ""},
                default=False,
            )
        )

    async def _write_html_native_paste(self, page: "Page", html: str) -> bool:
        """Attempt a real HTML paste without accepting plain-text fallback."""
        async with _NATIVE_CLIPBOARD_LOCK:
            self._native_paste_substage = "html_paste_prepare"
            try:
                before = await self._body_eval(
                    page,
                    "({selector}) => document.querySelector(selector)?.innerHTML ?? null",
                    default=None,
                )
                if not isinstance(before, str):
                    return False
                before_summary = bk.summarize_html_structure(before)
                parsed = urlsplit(page.url)
                if parsed.scheme not in {"http", "https"} or not parsed.netloc:
                    return False
                if getattr(self, "_desktop_execution", False) and (
                    parsed.scheme != "https" or parsed.hostname != "mp.toutiao.com"
                ):
                    raise PlatformDownError("头条编辑器域名变化，已阻止正文粘贴")
                await page.context.grant_permissions(
                    ["clipboard-write"],
                    origin=f"{parsed.scheme}://{parsed.netloc}",
                )
                await self._focus_editor(page)
                if self._candidate_page_rules is not None:
                    token = self._fallback_body_node_token
                    if token:
                        if not await self._same_frozen_body_node(page, token):
                            self._native_paste_substage = "html_paste_marker_missing"
                            return False
                    else:
                        token = await self._freeze_candidate_body_node(page)
                        if not token:
                            self._native_paste_substage = "html_paste_marker_missing"
                            return False
                prepared = await _eval(
                    page,
                    """async (html) => {
                        if (!navigator.clipboard?.write || !window.ClipboardItem) return false;
                        try {
                            const item = new ClipboardItem({
                                'text/html': new Blob([html], {type: 'text/html'}),
                                'text/plain': new Blob([new DOMParser().parseFromString(html,'text/html').body.textContent || ''], {type: 'text/plain'}),
                            });
                            await navigator.clipboard.write([item]);
                            return true;
                        } catch (_) { return false; }
                    }""",
                    html,
                    default=False,
                )
                if not prepared:
                    return False
                self._native_paste_substage = "html_paste_dispatch"
                if self._candidate_page_rules is not None and not await self._same_frozen_body_node(page, token):
                    self._native_paste_substage = "html_paste_marker_missing"
                    return False
                await page.keyboard.press("ControlOrMeta+v")
                self._native_paste_substage = "html_paste_readback"
                deadline = _loop_now() + min(10.0, max(2.0, len(html) / 1000))
                while True:
                    after = await self._body_eval(
                        page,
                        "({selector}) => document.querySelector(selector)?.innerHTML ?? null",
                        default=None,
                    )
                    if not isinstance(after, str):
                        self._native_paste_substage = await self._native_paste_missing_state(page)
                        return False
                    if bk.summarize_html_structure(after).text_length > before_summary.text_length:
                        return True
                    if _loop_now() >= deadline:
                        break
                    await asyncio.sleep(0.1)
                if getattr(self, "_desktop_execution", False):
                    return False
                # The paste shortcut was ignored. Only an unchanged editor may
                # use the insertHTML fallback; a partial write must stop here.
                if bk.summarize_html_structure(after) != before_summary:
                    return False
                # A fallback is safe only while the same live editor and route
                # remain; a redirected page or rebuilt marker must not receive
                # a second write in this attempt.
                unchanged_state = await self._native_paste_unchanged_state(page)
                if unchanged_state != "html_paste_unaccepted":
                    self._native_paste_substage = unchanged_state
                    return False
                if not await self._write_html_insert_command(page, html):
                    self._native_paste_substage = await self._native_paste_unchanged_state(page)
                    return False
                after = await self._body_eval(
                    page,
                    "({selector}) => document.querySelector(selector)?.innerHTML ?? null",
                    default=None,
                )
                accepted = isinstance(after, str) and (
                    bk.summarize_html_structure(after).text_length > before_summary.text_length
                )
                if not accepted:
                    self._native_paste_substage = await self._native_paste_unchanged_state(page)
                return accepted
            except Exception:  # noqa: BLE001 - executor advances to next safe path
                return False
            finally:
                # Clear article HTML before releasing the process-wide lock.
                cleared = await _eval(
                    page,
                    "async () => { try { await navigator.clipboard.writeText(''); return true; } catch (_) { return false; } }",
                    default=False,
                )
                if getattr(self, "_desktop_execution", False) and not cleared:
                    raise PlatformDownError("头条隔离会话剪贴板清理失败，已停止")

    async def _native_paste_missing_state(self, page: "Page") -> str:
        """Classify a failed read without retaining the page address or body."""
        rules = self._candidate_page_rules
        if rules is not None and (
            urlsplit(str(getattr(page, "url", ""))).path != rules["routes"]["editor_path"]
        ):
            return "html_paste_route_changed"
        marker = await self._marked_body_editor_state(page)
        if marker == "missing":
            return "html_paste_marker_missing"
        return "html_paste_readback"  # Only an exact present marker can prove nonacceptance.

    async def _native_paste_unchanged_state(self, page: "Page") -> str:
        state = await self._native_paste_missing_state(page)
        if state != "html_paste_readback":
            return state
        return (
            "html_paste_unaccepted"
            if await self._marked_body_editor_state(page) == "present"
            else "html_paste_readback"
        )

    async def _write_html_insert_command(self, page: "Page", html: str) -> bool:
        """Guard the current live node inside the same callback as insertHTML."""
        rules = self._candidate_page_rules
        token = self._fallback_body_node_token or self._frozen_body_node_token
        if rules is not None and (
            not token or not await self._same_frozen_body_node(page, token)
        ):
            return False
        await self._focus_editor(page)
        return bool(
            await self._body_eval(
                page,
                r"""({selector,value}) => {
                    const {html,strictCandidate,token,path}=value;
                    const roots=[...document.querySelectorAll(selector)];
                    if(roots.length!==1)return false;
                    const el=roots[0];
                    if(strictCandidate){
                        const visible=node=>node.isConnected && node.getClientRects().length>0 &&
                            getComputedStyle(node).display!=='none' &&
                            getComputedStyle(node).visibility!=='hidden' && node.isContentEditable;
                        const editors=[...document.querySelectorAll('.ProseMirror')].filter(visible);
                        const guard=window.__geoToutiaoFrozenBody;
                        if(location.pathname!==path || editors.length!==1 || editors[0]!==el ||
                            !guard || guard.token!==token || guard.node!==el)return false;
                    }
                    if(!el.isConnected || !el.isContentEditable)return false;
                    el.focus();
                    const s=getSelection(), r=document.createRange();
                    r.selectNodeContents(el); r.collapse(false);
                    s.removeAllRanges(); s.addRange(r);
                    try{return document.execCommand('insertHTML',false,html)===true;}catch(e){return false;}
                }""",
                {"html": html, "strictCandidate": rules is not None,
                 "token": token, "path": rules["routes"]["editor_path"] if rules else ""},
                default=False,
            )
        )

    async def _focus_editor(self, page: "Page") -> None:
        """聚焦 ProseMirror 并把光标折到正文末尾(图片按钮失焦时可能 disabled;光标在末尾保证追加)。"""
        if getattr(self, "_desktop_execution", False):
            editor_root, editor_selector = self._body_target(page)
            editor = editor_root.locator(editor_selector)
            if await editor.count() != 1:
                raise PlatformDownError("头条正文编辑器不唯一，已停止真实输入")
            await editor.click()
            if self._candidate_page_rules is not None:
                at_end = await editor.evaluate("""el => {
                    if (!el.isConnected || !el.isContentEditable ||
                        !el.getClientRects().length) return false;
                    const selection = getSelection();
                    if (!selection) return false;
                    const range = document.createRange();
                    range.selectNodeContents(el);
                    range.collapse(false);
                    selection.removeAllRanges();
                    selection.addRange(range);
                    return selection.isCollapsed && el.contains(selection.anchorNode);
                }""")
                if at_end is not True:
                    raise PlatformDownError("头条候选正文末尾光标无法确认，已停止输入")
                return
            await page.keyboard.press("ControlOrMeta+End")
            return
        await self._body_eval(
            page,
            r"""({selector}) => {
                const pm = document.querySelector(selector);
                if (!pm) return false;
                pm.focus();
                const sel = window.getSelection();
                const r = document.createRange();
                r.selectNodeContents(pm);
                r.collapse(false);
                sel.removeAllRanges();
                sel.addRange(r);
                return true;
            }""",
            default=False,
        )











    async def _body_editor_state(self, page: "Page") -> str:
        cover_state = str(
            await _eval(
                page,
                r"""() => {
                    const visible = (el) => !!el && el.offsetParent !== null && el.getClientRects().length > 0;
                    const uploadLayer = [...document.querySelectorAll(
                        '.byte-drawer,.byte-modal,.byte-dialog,[role="dialog"],[class*="Modal"]'
                    )].find((el) => visible(el) && (
                        el.querySelector('input[type="file"][accept*="image"]')
                        || /(?:上传图片|本地上传|选择图片)/.test(el.innerText || '')
                    ));
                    if (uploadLayer) return 'cover_dialog';
                    return 'clear';
                }""",
                default="unknown",
            )
        )
        if cover_state != "clear":
            return cover_state
        return str(
            await self._body_eval(
                page,
                r"""({selector}) => {
                    const visible = (el) => !!el && el.offsetParent !== null && el.getClientRects().length > 0;
                    const body = document.querySelector(selector);
                    return visible(body) && body.isContentEditable ? 'ready' : 'not_editable';
                }""",
                default="unknown",
            )
        )

    async def _ensure_body_editor_ready(self, page: "Page") -> None:
        """确保正文编辑器没有被封面弹层遮挡。"""
        deadline = _loop_now() + 15.0
        last = "unknown"
        rebuilt_seen = False
        resolved_once = False
        reacquired_once = False
        while _loop_now() < deadline:
            last = await self._body_editor_state(page)
            if last == "cover_dialog":
                raise PlatformDownError(
                    "封面上传界面尚未关闭，已阻止填写正文以避免误操作"
                )
            marker_state = await self._marked_body_editor_state(page)
            if marker_state == "missing":
                rebuilt_seen = True
            if last == "ready" and marker_state == "present":
                return
            if getattr(self, "_body_editor", None) is None and not resolved_once:
                resolved_once = True
                if await self._resolve_body_editor(page, timeout=0.5) is not None:
                    continue
            elif marker_state in {"missing", "unusable"} and not reacquired_once:
                # Only a proven detached or unusable marker permits one
                # read-only reacquisition before any body write.
                reacquired_once = True
                if await self._resolve_body_editor(page, timeout=0.5) is not None:
                    bk.mark_editor_reacquired(True)
                    continue
            await asyncio.sleep(0.4)
        bk.mark_failure_substage(
            "editor_rebuilt" if rebuilt_seen else "editor_load_timeout"
        )
        raise PlatformDownError(f"正文编辑器未就绪(状态 {last}),已在最终提交前中止")

    async def _prosemirror_img_count(self, page: "Page") -> int:
        v = await self._body_eval(
            page,
            "({selector}) => { const pm = document.querySelector(selector); return pm ? pm.querySelectorAll('img').length : -1; }",
            default=-1,
        )
        try:
            return int(v)
        except (TypeError, ValueError):
            return -1

    async def _wait_img_count_grew(
        self, page: "Page", before: int, timeout: float
    ) -> bool:
        deadline = _loop_now() + timeout
        while _loop_now() < deadline:
            if await self._prosemirror_img_count(page) > before:
                return True
            await asyncio.sleep(0.25)
        return False

    async def _clear_editor_draft(
        self, page: "Page", *, allow_reacquire: bool = False,
        fallback_token: str = "",
    ) -> None:
        """Leave a stable blank editor alone; clear a proven draft with browser keys."""
        root, selector = self._body_target(page)
        loc = root.locator(selector)
        empty_script = """el => {
            if (!el.isConnected) return false;
            // Toutiao inserts a non-editable ProseMirror placeholder inside
            // an otherwise empty editor.  Its label is not draft content.
            const content = el.cloneNode(true);
            content.querySelectorAll(
                '.syl-placeholder.ProseMirror-widget[ignoreel="true"][contenteditable="false"]'
            ).forEach(node => node.remove());
            const text = (content.textContent || '')
                .replace(/[\\u200B\\u200C\\u200D\\uFEFF]/g, '').trim();
            return !text && !content.querySelector('img,video,iframe,table,pre,blockquote');
        }"""
        try:
            count = await loc.count()
            if count == 0 and allow_reacquire:
                if await self._resolve_body_editor(page, timeout=0.5) is not None:
                    root, selector = self._body_target(page)
                    loc = root.locator(selector)
                    count = await loc.count()
                    bk.mark_editor_reacquired(True)
            if count != 1:
                bk.mark_failure_substage(
                    "toutiao_draft_clear_missing" if count == 0
                    else "toutiao_draft_clear_ambiguous"
                )
                raise PlatformDownError(
                    "头条正文编辑器不存在，已停止清稿" if count == 0
                    else "头条正文编辑器不唯一，已停止清稿"
                )
            await loc.wait_for(state="attached", timeout=8000)
            # Wait through the same stable window used after deletion.  A
            # blank editor needs no click or key event at all.
            stable_empty = 0
            for poll in range(_DRAFT_CLEAR_MAX_POLLS):
                try:
                    empty = await loc.evaluate(empty_script)
                except Exception as exc:  # noqa: BLE001
                    bk.mark_failure_substage("toutiao_draft_clear_probe")
                    raise PlatformDownError("头条正文编辑器空态无法确认") from exc
                stable_empty = stable_empty + 1 if empty else 0
                if stable_empty >= _DRAFT_CLEAR_STABLE_POLLS:
                    return
                if not empty:
                    break
                if poll + 1 < _DRAFT_CLEAR_MAX_POLLS:
                    await asyncio.sleep(_DRAFT_CLEAR_POLL_S)
            for _ in range(2):
                try:
                    if fallback_token and not await self._same_frozen_body_node(page, fallback_token):
                        raise PlatformDownError("头条备用清稿前正文节点已变化")
                    await loc.click()
                    if fallback_token and not await self._same_frozen_body_node(page, fallback_token):
                        raise PlatformDownError("头条备用清稿中正文节点已变化")
                    await loc.press("ControlOrMeta+A")
                    if fallback_token and not await self._same_frozen_body_node(page, fallback_token):
                        raise PlatformDownError("头条备用清稿中正文节点已变化")
                    await loc.press("Backspace")
                    if fallback_token and not await self._same_frozen_body_node(page, fallback_token):
                        raise PlatformDownError("头条备用清稿后正文节点已变化")
                except PlatformDownError:
                    bk.mark_failure_substage(self._candidate_body_guard_substage(page))
                    raise
                except Exception as exc:  # noqa: BLE001
                    bk.mark_failure_substage("toutiao_draft_clear_keys")
                    raise PlatformDownError("头条正文编辑器清稿按键失败") from exc
                stable_empty = 0
                for poll in range(_DRAFT_CLEAR_MAX_POLLS):
                    try:
                        empty = await loc.evaluate(empty_script)
                    except Exception as exc:  # noqa: BLE001
                        bk.mark_failure_substage("toutiao_draft_clear_verify")
                        raise PlatformDownError("头条正文编辑器清稿结果无法确认") from exc
                    stable_empty = stable_empty + 1 if empty else 0
                    if stable_empty >= _DRAFT_CLEAR_STABLE_POLLS:
                        return
                    if poll + 1 < _DRAFT_CLEAR_MAX_POLLS:
                        await asyncio.sleep(_DRAFT_CLEAR_POLL_S)
        except Exception as exc:  # noqa: BLE001
            if isinstance(exc, PlatformDownError):
                raise
            bk.mark_failure_substage("toutiao_draft_clear_probe")
            raise PlatformDownError("头条正文编辑器无法确认") from exc
        bk.mark_failure_substage("toutiao_draft_clear_nonempty")
        raise PlatformDownError("头条旧草稿清空后仍有内容，已停止")

    # ── 插图(工具栏上传)────────────────────────────────────────────────────
    def _candidate_image_svg_prefix(self) -> str:
        if self._v2_rules_enabled:
            prefixes = self._v2_platform_value("toolbar_image_svg_prefixes", [])
            return (
                prefixes[0]
                if isinstance(prefixes, list) and prefixes
                and isinstance(prefixes[0], str) else _IMAGE_BTN_SVG_PATH_PREFIX
            )
        rules = self._candidate_page_rules
        return (
            rules["fields"]["image_toolbar"]["svg_path_prefix"]
            if rules is not None else _IMAGE_BTN_SVG_PATH_PREFIX
        )

    async def _image_toolbar_diagnostic(self, page: "Page") -> str:
        """Observe only bounded toolbar structure after lookup times out."""
        try:
            observed = await self._body_eval(
                page,
                """({selector,value:{prefix,maxDepth,maxControls}}) => {
                    const visible = el => !!el && el.getClientRects().length > 0 &&
                        getComputedStyle(el).visibility !== 'hidden' &&
                        getComputedStyle(el).display !== 'none';
                    const editors = [...document.querySelectorAll('.ProseMirror')]
                        .filter(el => visible(el) && el.isContentEditable);
                    const empty = reason => ({reason, editors:editors.length,
                        buttons:0, visible:0, svg:0, labels:0, outer:0});
                    const marked = [...document.querySelectorAll(selector)];
                    if (marked.length !== 1) return empty('editor_missing');
                    const editor = marked[0];
                    if (editors.length !== 1 || editors[0] !== editor)
                        return empty('editor_ambiguous');
                    const labeled = el => /图片|图像|插图|image/i.test(
                        (el.getAttribute('title') || '') + '|' +
                        (el.getAttribute('aria-label') || ''));
                    const semanticSelector = '.syl-toolbar-button,[class*="toolbar"] button,' +
                        '[class*="Toolbar"] button,[class*="toolbar"] [role="button"]';
                    let nativeScope = null, firstNativeScope = null;
                    let semanticScope = null, nativeDepth = 0, firstNativeDepth = 0;
                    let depth = 0;
                    for (let node = editor.parentElement;
                         node && node !== document.body && node !== document.documentElement;
                         node = node.parentElement) {
                        depth++;
                        if (!firstNativeScope && node.querySelector('.syl-toolbar-button')) {
                            firstNativeScope = node;
                            firstNativeDepth = depth;
                        }
                        if (!nativeScope && [...node.querySelectorAll('.syl-toolbar-button')]
                            .some(el => visible(el) && (
                                (el.querySelector('svg path')?.getAttribute('d') || '').startsWith(prefix)
                                || labeled(el)))) {
                            nativeScope = node;
                            nativeDepth = depth;
                        }
                        if (!semanticScope && [...node.querySelectorAll(semanticSelector)]
                            .some(el => visible(el) && labeled(el)))
                            semanticScope = node;
                    }
                    if (!nativeScope) {
                        nativeScope = firstNativeScope;
                        nativeDepth = firstNativeDepth;
                    }
                    const scope = nativeScope || semanticScope;
                    if (!scope) return empty('no_toolbar_scope');
                    const buttons = [...scope.querySelectorAll('.syl-toolbar-button')];
                    const shown = buttons.filter(visible);
                    const svg = shown.filter(el => [...el.querySelectorAll('svg path')]
                        .some(path => (path.getAttribute('d') || '').startsWith(prefix)));
                    const nativeCandidates = shown.filter(el => svg.includes(el) || labeled(el));
                    const labels = [...scope.querySelectorAll(semanticSelector)]
                        .filter(el => visible(el) && labeled(el));
                    let reason = 'probe_inconsistent';
                    let outer = [];
                    let boundedRoot = nativeScope;
                    const topology = {unlabeled:0, child_label:0,
                        input_link:0, outside_toolbar:0, editor_focused:0,
                        selection_inside:0, text_image:0, icon_only:0,
                        outside_named:0, outside_scan_wide:0};
                    if (!nativeScope) reason = 'semantic_only';
                    else if (!shown.length) {
                        reason = 'outer_absent';
                        if (nativeDepth > maxDepth) reason = 'outer_scope_wide';
                        else {
                            let node = nativeScope, level = nativeDepth;
                            while (node && node !== document.body &&
                                   node !== document.documentElement && level <= maxDepth) {
                                const controls = [...node.querySelectorAll('button,[role="button"]')];
                                if (controls.length > maxControls) {
                                    reason = 'outer_scope_wide';
                                    break;
                                }
                                boundedRoot = node;
                                outer = controls.filter(el => visible(el) && labeled(el) &&
                                    !!el.closest('[class*="toolbar"],[class*="Toolbar"]'));
                                node = node.parentElement;
                                level++;
                            }
                            if (reason !== 'outer_scope_wide') {
                                if (outer.length > 1) reason = 'outer_ambiguous';
                                else if (outer.length === 1) {
                                    const el = outer[0];
                                    reason = el.matches(':disabled') ||
                                        el.closest('[aria-disabled="true"],[inert]') ||
                                        getComputedStyle(el).pointerEvents === 'none'
                                        ? 'outer_disabled' : 'outer_unique';
                                }
                                else {
                                    // Count only fixed categories. Never return DOM, text or attributes.
                                    const rootControls = [...boundedRoot.querySelectorAll(
                                        'button,[role="button"]')];
                                    const seen = new Set(rootControls);
                                    const outside = [];
                                    const toolbarControls = document.querySelectorAll(
                                        '[class*="toolbar"] button,[class*="Toolbar"] button,' +
                                        '[class*="toolbar"] [role="button"],' +
                                        '[class*="Toolbar"] [role="button"]');
                                    for (const el of toolbarControls) {
                                        if (!seen.has(el) && seen.size >= maxControls) {
                                            reason = 'outer_scope_wide';
                                            break;
                                        }
                                        seen.add(el);
                                        if (!boundedRoot.contains(el)) outside.push(el);
                                    }
                                    if (reason === 'outer_absent') {
                                        const imageInput = 'input[type="file"][accept*="image"]';
                                        const active = document.activeElement;
                                        topology.editor_focused = active &&
                                            (active === editor || editor.contains(active)) ? 1 : 0;
                                        const anchor = window.getSelection()?.anchorNode;
                                        topology.selection_inside = anchor &&
                                            editor.contains(anchor) ? 1 : 0;
                                        const exactImageText = el => {
                                            const value = (el.textContent || '').trim();
                                            return value.length <= 32 &&
                                                /^(图片|图像|插图|插入图片|上传图片)$/i.test(value);
                                        };
                                        for (const el of rootControls) {
                                            if (!visible(el)) continue;
                                            const unlabeled = !((el.getAttribute('title') || '') +
                                                (el.getAttribute('aria-label') || '')).trim();
                                            const childLabeled = [...el.querySelectorAll(
                                                '[title],[aria-label]')].some(labeled);
                                            if (unlabeled)
                                                topology.unlabeled++;
                                            if (childLabeled) topology.child_label++;
                                            if (exactImageText(el)) topology.text_image++;
                                            if (unlabeled && !childLabeled &&
                                                !(el.textContent || '').trim() &&
                                                el.querySelector('svg,img')) topology.icon_only++;
                                            const label = el.closest('label');
                                            const linked = el.querySelector(imageInput) ||
                                                (label && label.querySelector(imageInput)) ||
                                                (label && label.htmlFor && document.getElementById(
                                                    label.htmlFor)?.matches(imageInput));
                                            if (linked) topology.input_link++;
                                        }
                                        topology.outside_toolbar = outside.filter(visible).length;
                                        const pageControls = document.querySelectorAll(
                                            'button,[role="button"]');
                                        topology.outside_scan_wide =
                                            pageControls.length > maxControls ? 1 : 0;
                                        for (let index = 0;
                                             index < Math.min(pageControls.length, maxControls);
                                             index++) {
                                            const el = pageControls[index];
                                            if (boundedRoot.contains(el) || !visible(el)) continue;
                                            if (labeled(el) || exactImageText(el))
                                                topology.outside_named++;
                                        }
                                    }
                                }
                            }
                        }
                    }
                    else if (svg.length > 1) reason = 'multiple_svg';
                    else if (nativeCandidates.length > 1) reason = 'multiple_labels';
                    else if (labels.length > 1) reason = 'multiple_labels';
                    else if (!svg.length && !labels.length) reason = 'icon_unmatched';
                    return {reason, editors:editors.length, buttons:buttons.length,
                        visible:shown.length, svg:svg.length, labels:labels.length,
                        outer:outer.length, ...topology};
                }""",
                {"prefix": self._candidate_image_svg_prefix(),
                 "maxDepth": _IMAGE_OUTER_TOOLBAR_MAX_DEPTH,
                 "maxControls": _IMAGE_OUTER_TOOLBAR_MAX_CONTROLS},
                default=None,
            )
        except Exception:  # noqa: BLE001 - diagnostics cannot replace the original failure
            return "probe_error"
        return _format_image_toolbar_diagnostic(observed)

    async def _upload_inline_image(self, page: "Page", local_path: str) -> str:
        """把一张本机图经工具栏上传到头条图床,并 commit 成 ProseMirror 真 <img> 节点。"""
        click_started = False

        async def probe(stage: str, operation):
            try:
                return await operation
            except Exception as exc:
                if stage == "image_toolbar":
                    _mark_image_toolbar_failure(
                        "click_unconfirmed" if click_started else "probe_unknown"
                    )
                setattr(exc, "body_write_substage", stage)
                raise

        try:
            await self._focus_editor(page)
            before_sources = await self._prosemirror_image_sources(page)
        except Exception as exc:
            setattr(exc, "body_write_substage", "image_focus")
            raise

        # ② 只读等待工具栏挂载。第一次粘贴可能重建编辑器，等待期间绝不点击。
        hit = ""
        rebind_state = "unobserved"
        editor_rebuilt_seen = False
        toolbar_deadline = _loop_now() + _IMAGE_TOOLBAR_READY_TIMEOUT_S
        while _loop_now() < toolbar_deadline:
            if rebind_state in {"missing", "unusable", "unknown"}:
                editor_rebuilt_seen = editor_rebuilt_seen or rebind_state == "missing"
                # A ProseMirror re-render removes the detector marker. Resolve
                # the new unique editor before probing or clicking its toolbar.
                if await self._resolve_body_editor(page, timeout=0.5) is None:
                    await asyncio.sleep(0.35)
                    continue
                rebind_state = "unobserved"
            marker_state = await self._marked_body_editor_state(page)
            if marker_state in {"missing", "unusable", "unknown"}:
                rebind_state = marker_state
                editor_rebuilt_seen = editor_rebuilt_seen or marker_state == "missing"
                await asyncio.sleep(0.35)
                continue
            hit = await probe("image_toolbar", self._body_eval(
                page, _NATIVE_IMAGE_TOOLBAR_JS,
                {"mode": "probe", "prefix": self._candidate_image_svg_prefix(),
                 "expected": "", "maxControls": _IMAGE_OUTER_TOOLBAR_MAX_CONTROLS},
                default="",
            ))
            if not hit:
                hit = await probe("image_toolbar", self._body_eval(
                    page,
                    _OUTER_IMAGE_TOOLBAR_JS,
                    {"mode": "probe", "expectedDepth": 0,
                     "maxDepth": _IMAGE_OUTER_TOOLBAR_MAX_DEPTH,
                     "maxControls": _IMAGE_OUTER_TOOLBAR_MAX_CONTROLS},
                    default="",
                ))
            if not isinstance(hit, str) or not (
                re.fullmatch(r"(?:svg|label):[1-6]", hit)
                or re.fullmatch(r"outer_label:([1-6])", hit)
            ):
                hit = ""
            if hit:
                break
            rebind_state = await self._marked_body_editor_state(page)
            if rebind_state == "missing":
                editor_rebuilt_seen = True
            await asyncio.sleep(0.35)
        if not hit:
            diagnostic = await self._image_toolbar_diagnostic(page)
            final_marker_state = await self._marked_body_editor_state(page)
            _mark_image_toolbar_failure(
                "editor_invalid" if final_marker_state in {"missing", "unusable"} else
                "probe_unknown" if final_marker_state != "present" else
                _image_toolbar_probe_result(diagnostic), diagnostic,
            )
            bk.mark_failure_substage(
                "editor_rebuilt" if editor_rebuilt_seen else
                _image_toolbar_failure_substage(diagnostic)
            )
            exc = PlatformDownError(
                f"找不到工具栏图片按钮(只读诊断 {diagnostic})"
            )
            setattr(exc, "body_write_substage", "image_toolbar")
            raise exc

        # A candidate SVG rule must resolve inside the current editor scope.
        # A semantic/outer fallback is evidence of a changed layout, not
        # permission to click a different toolbar during this local survey.
        if (
            self._candidate_page_rules is not None
            and not self._v2_rules_enabled
            and not hit.startswith("svg:")
        ):
            _mark_image_toolbar_failure("probe_missing")
            bk.mark_failure_substage("image_toolbar_missing")
            exc = PlatformDownError("头条候选图片工具栏未唯一确认，已停止预提交测试")
            setattr(exc, "body_write_substage", "image_toolbar")
            raise exc

        marker_after_hit = await self._marked_body_editor_state(page)
        if marker_after_hit != "present":
            _mark_image_toolbar_failure(
                "editor_invalid" if marker_after_hit in {"missing", "unusable"}
                else "probe_unknown"
            )
            bk.mark_failure_substage("editor_rebuilt" if editor_rebuilt_seen else "image_toolbar_missing")
            exc = PlatformDownError("图片工具栏目标已失效，已在最终提交前中止")
            setattr(exc, "body_write_substage", "image_toolbar")
            raise exc

        candidate_surface = None
        if self._candidate_page_rules is not None and not self._v2_rules_enabled:
            toolbar_rules = self._candidate_page_rules["fields"]["image_toolbar"]
            candidate_surface = CandidateUploadSurface(
                page, overlay_selector=toolbar_rules["overlay_locator"],
                input_selector=toolbar_rules["file_input_locator"],
            )
            try:
                await candidate_surface.require_absent()
            except PlatformDownError as exc:
                setattr(exc, "body_write_substage", "image_toolbar")
                raise

        # 仅执行一次点击。若执行后页面切换导致结果不明，直接中止，绝不补点。
        outer_match = re.fullmatch(r"outer_label:([1-6])", hit)
        native_match = re.fullmatch(r"(svg|label):([1-6])", hit)
        if getattr(self, "_desktop_execution", False) and (native_match or outer_match):
            if native_match:
                rebound = await probe("image_toolbar", self._body_eval(
                    page, _NATIVE_IMAGE_TOOLBAR_JS,
                    {"mode": "rebind", "prefix": self._candidate_image_svg_prefix(),
                     "expected": "", "maxControls": _IMAGE_OUTER_TOOLBAR_MAX_CONTROLS},
                    default="",
                ))
            else:
                rebound = await probe("image_toolbar", self._body_eval(
                    page, _OUTER_IMAGE_TOOLBAR_JS,
                    {"mode": "probe", "expectedDepth": 0,
                     "maxDepth": _IMAGE_OUTER_TOOLBAR_MAX_DEPTH,
                     "maxControls": _IMAGE_OUTER_TOOLBAR_MAX_CONTROLS},
                    default="",
                ))
            if rebound != hit:
                _mark_image_toolbar_failure("probe_missing")
                raise PlatformDownError("头条图片按钮归属已变化，已停止真实浏览器操作")
            root, selector = self._body_target(page)
            scope = root.locator(selector)
            depth = int(native_match.group(2) if native_match else outer_match.group(1))
            for _ in range(depth):
                scope = scope.locator("xpath=..")
            if native_match and native_match.group(1) == "svg":
                toolbar = scope.locator(
                    f'.syl-toolbar-button:visible:has(svg path[d^="{self._candidate_image_svg_prefix()}"])'
                )
            elif native_match:
                toolbar = scope.locator(
                    '.syl-toolbar-button:visible:is([title*="图片"],[aria-label*="图片"],'
                    '[title*="图像"],[aria-label*="图像"],[title*="插图"],'
                    '[aria-label*="插图"],[title*="image" i],[aria-label*="image" i])'
                )
            else:
                toolbar = scope.locator(
                    ':is([class*="toolbar"],[class*="Toolbar"]) '
                    ':is(button,[role="button"]):visible:is('
                    '[title*="图片"],[aria-label*="图片"],'
                    '[title*="图像"],[aria-label*="图像"],'
                    '[title*="插图"],[aria-label*="插图"],'
                    '[title*="image" i],[aria-label*="image" i]),'
                    ':is(button,[role="button"]):visible:is('
                    '[class*="toolbar"],[class*="Toolbar"]):is('
                    '[title*="图片"],[aria-label*="图片"],'
                    '[title*="图像"],[aria-label*="图像"],'
                    '[title*="插图"],[aria-label*="插图"],'
                    '[title*="image" i],[aria-label*="image" i])'
                )
            toolbar_count = await toolbar.count()
            if toolbar_count != 1:
                _mark_image_toolbar_failure(
                    "probe_missing" if toolbar_count == 0 else "probe_ambiguous"
                )
                raise PlatformDownError("头条图片按钮不唯一，已停止真实浏览器操作")
            try:
                await toolbar.click(timeout=5000)
            except Exception:
                _mark_image_toolbar_failure("click_unconfirmed")
                raise
            clicked = True
        elif outer_match:
            click_started = True
            clicked = await probe("image_toolbar", self._body_eval(
                page,
                _OUTER_IMAGE_TOOLBAR_JS,
                {"mode": "click", "expectedDepth": int(outer_match.group(1)),
                 "maxDepth": _IMAGE_OUTER_TOOLBAR_MAX_DEPTH,
                 "maxControls": _IMAGE_OUTER_TOOLBAR_MAX_CONTROLS},
                default=False,
            ))
        elif native_match:
            click_started = True
            clicked = await probe("image_toolbar", self._body_eval(
                page, _NATIVE_IMAGE_TOOLBAR_JS,
                {"mode": "click", "prefix": self._candidate_image_svg_prefix(),
                 "expected": hit, "maxControls": _IMAGE_OUTER_TOOLBAR_MAX_CONTROLS},
                default=False,
            ))
        else:
            clicked = False
        if not clicked:
            _mark_image_toolbar_failure("click_unconfirmed")
            bk.mark_failure_substage(
                "editor_rebuilt" if editor_rebuilt_seen else "image_toolbar_missing"
            )
            exc = PlatformDownError("图片工具栏按钮点击结果未确认，已在最终提交前中止")
            setattr(exc, "body_write_substage", "image_toolbar")
            raise exc

        # ③ 本地候选锁定新弹层节点；常规发布保留既有路径。
        sel = None
        if candidate_surface is not None:
            try:
                await candidate_surface.capture()
            except PlatformDownError as exc:
                setattr(exc, "body_write_substage", "image_file_input")
                raise
        elif await probe("image_file_input", bk.has_element(
            page, "css", 'input[type="file"][accept^="image"]', "", 8.0
        )):
            sel = 'input[type="file"][accept^="image"]'
        elif await probe("image_file_input", bk.has_element(
            page, "css", 'input[type="file"][accept*="image"]', "", 4.0
        )):
            sel = 'input[type="file"][accept*="image"]'
        if candidate_surface is None and sel is None:
            _mark_image_toolbar_failure("file_input_missing")
            bk.mark_failure_substage("image_toolbar_missing")
            exc = PlatformDownError("图片上传 file input 未出现")
            setattr(exc, "body_write_substage", "image_file_input")
            raise exc
        try:
            if candidate_surface is not None:
                await candidate_surface.set_file(local_path)
            else:
                await bk.set_files_on_input(page, sel, local_path)
        except Exception as exc:  # noqa: BLE001
            unknown = UnknownError(
                "插图 SetFiles 失败",
                detail="image_file_dispatch" if self._candidate_page_rules is not None
                else str(exc),
            )
            setattr(unknown, "body_write_substage", "image_file_dispatch")
            if self._candidate_page_rules is not None:
                raise unknown from None
            raise unknown from exc

        # ④ 等 modal 预览缩略图出现头条 CDN URL(= 上传完成)。
        if candidate_surface is not None:
            try:
                candidate_preview_source = await candidate_surface.wait_preview(30.0)
            except PlatformDownError as exc:
                setattr(exc, "body_write_substage", "image_preview")
                raise
        elif not await probe("image_preview", self._wait_image_uploaded(page, 30.0)):
            bk.mark_failure_substage("image_upload_timeout")
            await self._dismiss_image_modal(page)
            exc = PlatformDownError("插图上传超时(未出现头条 CDN 预览)")
            setattr(exc, "body_write_substage", "image_preview")
            raise exc

        # ⑤ 点「确定」commit 到 ProseMirror,并验证真出了 <img>。
        return await self._commit_inline_image(
            page, before_sources, candidate_surface,
            candidate_preview_source if candidate_surface is not None else "",
        )

    async def _commit_inline_image(
        self, page: "Page", before_sources: list[str],
        candidate_surface: CandidateUploadSurface | None, candidate_preview_source: str,
    ) -> str:
        """Commit one body image and retain a fixed failure stage for each boundary."""
        substage = "toutiao_image_commit_node"
        try:
            imgs_before = await self._prosemirror_img_count(page)
            substage = "toutiao_image_commit_confirm"
            if candidate_surface is not None:
                await candidate_surface.confirm_once(candidate_preview_source)
                substage = "toutiao_image_commit_overlay"
                await candidate_surface.wait_closed(6.0)
            else:
                _, ok = await self._click_primary_by_text(page, 6.0, "确定", "确认", "插入")
                if not ok:
                    await self._dismiss_image_modal(page)
                    raise PlatformDownError("图片 modal「确定」按钮未点到")
            # SYL 每图块可渲染两个 img；总数增长只证明有新增节点。
            substage = "toutiao_image_commit_node"
            if not await self._wait_img_count_grew(page, imgs_before, _IMAGE_COMMIT_TIMEOUT_S):
                if candidate_surface is None:
                    await self._dismiss_image_modal(page)
                raise PlatformDownError("图片「确定」后未出现新 <img> 节点(疑 commit 失败)")
            substage = "toutiao_image_commit_identity"
            committed_source = await self._wait_new_editor_image_source(
                page, before_sources, _IMAGE_COMMIT_TIMEOUT_S
            )
            if candidate_surface is not None and (
                _canonical_image_src(committed_source)
                != _canonical_image_src(candidate_preview_source)
            ):
                raise PlatformDownError(
                    "头条候选正文图片与本次上传预览不匹配，已停止预提交测试"
                )
            return committed_source
        except Exception as exc:
            bk.mark_failure_substage(substage)
            try:
                setattr(exc, "body_write_substage", "image_commit")
            except Exception:  # noqa: BLE001 - preserve the upload failure
                pass
            raise

    async def _prosemirror_image_sources(self, page: "Page") -> list[str]:
        value = await self._body_eval(
            page,
            r"""({selector}) => {
                const root=document.querySelector(selector);
                if(!root)return [];
                return [...root.querySelectorAll('img')].map(im =>
                    im.getAttribute('src') || im.getAttribute('data-original') ||
                    im.getAttribute('data-actual-src') || '').filter(Boolean);
            }""",
            default=[],
        )
        return [str(src) for src in value] if isinstance(value, list) else []

    async def _wait_new_editor_image_source(
        self, page: "Page", before_sources: list[str], timeout: float
    ) -> str:
        """Return the sole newly committed CDN identity; ambiguity fails closed."""
        deadline = _loop_now() + timeout
        before = Counter(_canonical_image_src(src) for src in before_sources)
        while _loop_now() < deadline:
            remaining = before.copy()
            additions: list[str] = []
            for source in await self._prosemirror_image_sources(page):
                key = _canonical_image_src(source)
                if remaining[key] > 0:
                    remaining[key] -= 1
                elif key:
                    additions.append(source)
            unique = {_canonical_image_src(source): source for source in additions}
            if len(unique) == 1:
                return next(iter(unique.values()))
            if len(unique) > 1:
                bk.mark_failure_substage("image_identity_unconfirmed")
                raise PlatformDownError("插图提交结果不唯一，无法证明图片身份和顺序")
            await asyncio.sleep(0.2)
        bk.mark_failure_substage("image_identity_unconfirmed")
        raise PlatformDownError("插图提交后无法识别唯一 CDN 图片")

    async def _wait_image_uploaded(self, page: "Page", timeout: float) -> bool:
        """轮询图片上传 modal 的预览缩略图,直到 src 是头条 CDN URL 或超时。"""
        js = """() => {
            const sels = ['.byte-modal img','.byte-dialog img','[class*="Modal"] img','[class*="modal"] img','[class*="upload"] img','[class*="Upload"] img'];
            const re = /image-tt-private|toutiaoimg\\.com|byteimg\\.com|tos-cn-i-|p\\d+-sign|bdxiguastatic/;
            for (const s of sels) {
                for (const im of document.querySelectorAll(s)) {
                    const src = im.src || im.getAttribute('src') || '';
                    if (src && !src.startsWith('data:') && re.test(src)) return src;
                }
            }
            return '';
        }"""
        deadline = _loop_now() + timeout
        while _loop_now() < deadline:
            if await _eval(page, js, default=""):
                return True
            await asyncio.sleep(0.6)
        return False

    async def _dismiss_image_modal(self, page: "Page") -> None:
        """关闭图片上传 modal(优先点「取消」,失败点关闭按钮)。"""
        _, ok = await self._click_primary_by_text(page, 3.0, "取消")
        if ok:
            return
        if getattr(self, "_desktop_execution", False):
            close = page.locator('.byte-modal-close:visible, [class*="Modal"] [class*="close"]:visible')
            if await close.count() == 1:
                await close.click()
            return
        await _eval(
            page,
            """() => {
                const x = document.querySelector('.byte-modal-close, [class*="Modal"] [class*="close"]');
                if (x) { try { x.click(); } catch(e){} }
                return true;
            }""",
            default=True,
        )

    # ── 封面 ────────────────────────────────────────────────────────────────
    async def _dismiss_desktop_notice(self, page: "Page") -> bool:
        """关闭头条“请使用电脑访问”提示，避免遮罩吞掉后续输入/单选点击。"""
        if getattr(self, "_desktop_execution", False):
            notice = page.locator('[role="dialog"]:visible, .byte-modal-wrapper:visible, .byte-modal:visible').filter(
                has_text="电脑访问"
            )
            if await notice.count() == 0:
                return False
            confirm = notice.locator("button:visible").filter(has_text="确定")
            if await confirm.count() != 1:
                raise PlatformDownError("头条桌面提示无法唯一定位确认按钮")
            await confirm.click()
            return True
        js = """() => {
            const norm = (s) => (s || '').replace(/[\\s\\u200B\\u200C\\u200D\\uFEFF]/g, '');
            const containers = document.querySelectorAll(
                '[role="dialog"],.byte-modal-wrapper,.byte-modal'
            );
            for (const c of containers) {
                if (c.offsetParent === null) continue;
                const text = norm(c.innerText || c.textContent || '');
                if (!text.includes('温馨提示') || !text.includes('电脑访问')) continue;
                const button = [...c.querySelectorAll('button')].find((b) => {
                    return !b.disabled && norm(b.textContent) === '确定';
                });
                if (button) { try { button.click(); return 'clicked'; } catch (e) {} }
                const close = c.querySelector(
                    '.byte-modal-close-icon,[class*="close"],[aria-label*="close"]'
                );
                if (close) { try { close.click(); return 'clicked'; } catch (e) {} }
                return 'present';
            }
            return 'absent';
        }"""
        found = False
        deadline = _loop_now() + 2.0
        while _loop_now() < deadline:
            state = await _eval(page, js, default="absent")
            if state == "absent":
                return found
            found = True
            await asyncio.sleep(0.25)
        return found

    async def _dismiss_ai_assistant_drawer(self, page: "Page") -> bool:
        """Dismiss only a verified non-upload assistant drawer blocking the page."""
        if not hasattr(page, "locator"):
            return False
        selector = ".byte-drawer-wrapper.ai-assistant-drawer:visible"
        mask_selector = (
            ".byte-drawer-wrapper.ai-assistant-drawer "
            ".byte-drawer-mask:visible"
        )
        try:
            wrappers = page.locator(selector)
            wrapper_count = await wrappers.count()
        except Exception:  # noqa: BLE001 minimalist mock compatibility
            return False
        if wrapper_count == 0:
            return False

        verified: list[Any] = []
        for index in range(wrapper_count):
            try:
                wrapper = wrappers.nth(index) if hasattr(wrappers, "nth") else wrappers
                state = await wrapper.evaluate(
                    r"""
                    el => {
                      const text = el.innerText || el.textContent || '';
                      const isVisible = node => {
                        if (!node || !node.getClientRects || !node.getClientRects().length) return false;
                        const style = getComputedStyle(node);
                        return style.display !== 'none' && style.visibility !== 'hidden' && style.opacity !== '0';
                      };
                      const masks = [...el.querySelectorAll('.byte-drawer-mask')].filter(isVisible);
                      let maskCoversViewport = false;
                      if (masks.length === 1) {
                        const rect = masks[0].getBoundingClientRect();
                        maskCoversViewport = rect.width >= window.innerWidth * 0.8 &&
                          rect.height >= window.innerHeight * 0.8;
                      }
                      return {
                        fileCount: el.querySelectorAll('input[type="file"]').length,
                        uploadWording: /(?:上传图片|本地上传|选择图片|封面上传|正文上传)/.test(text),
                        maskCount: masks.length,
                        maskCoversViewport,
                      };
                    }
                    """
                )
            except Exception:  # noqa: BLE001 unverified drawers must remain untouched
                continue
            if not isinstance(state, dict):
                continue
            if state.get("fileCount") != 0 or state.get("uploadWording"):
                continue
            try:
                wrapper_mask_count = await wrapper.locator(
                    ".byte-drawer-mask:visible"
                ).count()
            except Exception:  # noqa: BLE001 require explicit visible mask proof
                wrapper_mask_count = 0
            if (
                wrapper_mask_count == 1
                and state.get("maskCount") == 1
                and state.get("maskCoversViewport") is True
            ):
                verified.append(wrapper)
        if not verified:
            return False

        async def _click(locator: Any, *, position: dict[str, int] | None = None) -> bool:
            kwargs: dict[str, Any] = {}
            try:
                params = inspect.signature(locator.click).parameters
                accepts_keyword = any(
                    param.kind == inspect.Parameter.VAR_KEYWORD
                    for param in params.values()
                )
                if "timeout" in params or accepts_keyword:
                    kwargs["timeout"] = 3000
                if position is not None and (
                    "position" in params or accepts_keyword
                ):
                    kwargs["position"] = position
            except (TypeError, ValueError):
                pass
            try:
                await locator.click(**kwargs)
                return True
            except Exception:  # noqa: BLE001 allow the genuine mask-click fallback
                return False

        close_selector = (
            ".byte-drawer-close-icon:visible, [aria-label=\"Close\"]:visible, "
            "[aria-label=\"关闭\"]:visible"
        )
        clicked = False
        for wrapper in verified:
            try:
                close = wrapper.locator(close_selector)
                if await close.count() == 1:
                    clicked = await _click(close) or clicked
            except Exception:  # noqa: BLE001 mask fallback remains available
                continue

        if clicked:
            await asyncio.sleep(0.4)
        try:
            masks = page.locator(mask_selector)
            mask_count = await masks.count()
        except Exception:  # noqa: BLE001 mock pages cannot prove a blocker remains
            return False
        if not clicked or mask_count > 0:
            if wrapper_count == 1 and len(verified) == 1 and mask_count == 1:
                clicked = await _click(
                    masks, position={"x": 24, "y": 24},
                ) or clicked
            else:
                for wrapper in verified:
                    try:
                        mask = wrapper.locator(".byte-drawer-mask:visible")
                        if await mask.count() == 1:
                            clicked = await _click(
                                mask, position={"x": 24, "y": 24},
                            ) or clicked
                    except Exception:  # noqa: BLE001 keep dismissal best-effort
                        continue

        deadline = _loop_now() + 2.5
        while True:
            try:
                if await page.locator(mask_selector).count() == 0:
                    return clicked
            except Exception:  # noqa: BLE001 an unknown state is not confirmed dismissal
                return False
            if _loop_now() >= deadline:
                return False
            await asyncio.sleep(0.1)

    async def _dismiss_desktop_notice_and_recover_editor(self, page: "Page") -> bool:
        """关闭电脑访问提示后，在写入任何内容前等编辑器重新稳定。

        真站的「确定」会触发图文微前端重新导航：标题框和底部设置仍在，
        ``.ProseMirror`` 却会短暂卸载并显示 ``.editor-loading``。不二次等待
        就会把可恢复的冷启动竞态误报为平台故障。此时尚未写标题/正文，
        因此仍可使用有界的冷加载自救。
        """
        dismissed = await self._dismiss_desktop_notice(page)
        if not dismissed:
            return False
        await self._wait_for_editor_ready(
            page,
            timeout=_EDITOR_READY_TIMEOUT_S,
            reload_attempts=_EDITOR_RECOVERY_RELOADS,
        )
        return True

    async def _setup_cover(
        self, page: "Page", cover_local: str, on_step: "OnStep | None" = None
    ) -> None:
        """在**灌正文之前**设封面:封面区为空时优先「单图」+真传封面图;失败兜底「无封面」;两路全败报错。"""
        self._cover_upload_stage = "single_not_requested"
        self._cover_upload_error_type = ""
        # 该提示可能比编辑器主体晚一拍出现，进入封面区前再做一次幂等清理。
        try:
            await self._dismiss_desktop_notice(page)
            await self._dismiss_toasts(page)
            await self._dismiss_ai_assistant_drawer(page)
        except Exception:  # noqa: BLE001 preserve the original stop reason
            bk.mark_failure_substage("toutiao_cover_entry_cleanup")
            raise
        cover_set = False
        if cover_local:
            try:
                cover_set = await self._upload_cover(page, cover_local, on_step)
            except Exception as exc:  # noqa: BLE001 preserve existing stop behavior
                specific = getattr(exc, "cover_failure_substage", "")
                if specific in _COVER_PRECHECK_SUBSTAGES | {
                    "toutiao_cover_confirm_overlay_invalid",
                    "toutiao_cover_confirm_preview_changed",
                    "toutiao_cover_confirm_button_missing",
                    "toutiao_cover_confirm_button_ambiguous",
                    "toutiao_cover_confirm_button_disabled",
                    "toutiao_cover_confirm_click_unconfirmed",
                    "toutiao_cover_confirm_overlay_not_closed",
                    "toutiao_cover_confirm_overlay_replaced",
                    "toutiao_cover_confirm_overlay_ambiguous",
                }:
                    bk.mark_failure_substage(specific)
                else:
                    _mark_terminal_cover_failure(self._cover_upload_stage)
                account_signal, account_error = await self._cover_account_state(page)
                _record_cover_failure(
                    self._cover_upload_stage, exc,
                    account_signal=account_signal,
                )
                if account_error is not None:
                    raise account_error
                if self._v2_policy("cover_fallback_to_none", False):
                    await self._dismiss_cover_drawer(page)
                    _log.warning(
                        "头条 v2 封面上传失败，回退无封面",
                        extra={"fields": {"cover_fallback": "none"}},
                    )
                    cover_set = False
                    await self._emit(on_step, "封面上传", "fallback_none")
                else:
                    if self._candidate_page_rules is not None and not isinstance(
                        exc, PyBrowserError
                    ):
                        raise PlatformDownError(
                            "头条候选封面准备未确认，已在正文写入前停止"
                        ) from exc
                    raise
        if not cover_set:
            if cover_local:
                _record_cover_failure(
                    self._cover_upload_stage,
                    error_type=self._cover_upload_error_type,
                )
                if (
                    self._candidate_page_rules is not None
                    and not self._v2_policy("cover_fallback_to_none", False)
                ):
                    _mark_terminal_cover_failure(self._cover_upload_stage)
                    raise PlatformDownError(
                        "头条候选封面上传或回读未通过，已在正文写入前停止"
                    )
            try:
                cover_set = await self._select_cover_radio(page, self._candidate_cover_label("none"), 30.0)
            except Exception as exc:  # noqa: BLE001 preserve existing stop behavior
                account_signal, account_error = await self._cover_account_state(page)
                _record_cover_failure(
                    "no_cover_select", exc,
                    account_signal=account_signal,
                )
                if account_error is not None:
                    raise account_error
                if self._online_rules_enabled and not cover_local:
                    # The editor can rerender this optional choice while the
                    # body is written. Recheck it before the submit checkpoint.
                    await self._emit(on_step, "封面复核", "deferred")
                    return
                _mark_terminal_cover_failure("no_cover_select")
                raise
        if not cover_set:
            account_signal, account_error = await self._cover_account_state(page)
            _record_cover_failure(
                "no_cover_select", account_signal=account_signal,
            )
            if account_error is not None:
                raise account_error
            if self._online_rules_enabled and not cover_local:
                await self._emit(on_step, "封面复核", "deferred")
                return
            _mark_terminal_cover_failure("no_cover_select")
            raise PlatformDownError(
                "封面设置失败(单图阶段=" + self._cover_upload_stage
                + ",无封面阶段=no_cover_select)"
            )
        await asyncio.sleep(0.5)

    async def _cover_account_signal(self, page: "Page") -> str:
        """Read one existing account guard and keep only a fixed diagnostic label."""
        signal, _ = await self._cover_account_state(page)
        return signal

    async def _cover_account_state(
        self, page: "Page"
    ) -> tuple[str, PyBrowserError | None]:
        """Use strong account evidence only when a cover failure would stop."""
        try:
            signal, fatal = await self._classify_page(page)
        except Exception:  # noqa: BLE001 diagnostics cannot replace the original failure
            return "probe_error", None
        if signal == "ok":
            label = "no_strong_signal"
        elif signal.startswith("ban:"):
            label = "ban"
        elif signal.startswith("no_creator:"):
            label = "no_creator"
        else:
            label = signal if signal in _COVER_ACCOUNT_SIGNALS else "other"
        if label not in {"login", "bind_mobile", "register", "captcha", "ban"}:
            return label, None
        return label, fatal

    def _candidate_cover_label(self, kind: str) -> str:
        index = {"single": 0, "none": 2}.get(kind)
        if index is None:
            raise ValueError("invalid Toutiao cover kind")
        rules = self._candidate_page_rules
        if rules is None:
            return "单图" if kind == "single" else "无封面"
        if self._v2_rules_enabled:
            labels = self._v2_labels("cover")
            wanted = "单图" if kind == "single" else "无封面"
            return next((label for label in labels if label == wanted), wanted)
        return rules["fields"]["cover"]["visible_labels"][index]

    async def _resolve_candidate_cover_group(
        self, page: "Page", timeout: float
    ) -> Any:
        """Resolve one visible candidate cover group without relaxing its rules."""
        rules = self._candidate_page_rules
        if rules is None:
            raise PlatformDownError("头条候选封面规则缺失，已停止预提交测试")
        cover_rules = rules["fields"]["cover"]
        visible_labels = cover_rules["visible_labels"]
        hard_timeout = max(0.0, min(float(timeout), 30.0))
        exact_labels_js = r"""(el, expectedLabels) => {
            const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
            const visible = (node) => node.isConnected
                && node.getClientRects().length > 0
                && getComputedStyle(node).display !== 'none'
                && getComputedStyle(node).visibility !== 'hidden';
            const labels = [...el.querySelectorAll('label')];
            return expectedLabels.every((expected) => labels.filter((label) =>
                visible(label) && norm(label.innerText || label.textContent)
                    === norm(expected)).length === 1);
        }"""

        async def poll() -> Any:
            deadline = _loop_now() + hard_timeout
            scrolled = False
            while True:
                try:
                    primary = page.locator(cover_rules["group_locator"])
                    primary_count = await primary.count()
                except Exception:
                    self._cover_radio_failure_category = "group_probe"
                    raise
                if primary_count > 1:
                    self._cover_radio_failure_category = "group_multiple"
                    raise PlatformDownError(
                        "头条候选封面选项组不唯一，已停止预提交测试"
                    )
                if primary_count == 1:
                    try:
                        primary_visible = await primary.is_visible()
                    except Exception:
                        self._cover_radio_failure_category = "group_probe"
                        raise
                    if not primary_visible:
                        self._cover_radio_failure_category = "group_hidden"
                        raise PlatformDownError(
                            "头条候选封面选项组不可见，已停止预提交测试"
                        )
                    return primary

                try:
                    fallbacks = page.locator(
                        '[role="radiogroup"], .byte-radio-group'
                    )
                    fallback_count = await fallbacks.count()
                    matches = []
                    for index in range(fallback_count):
                        candidate = fallbacks.nth(index)
                        if not await candidate.is_visible():
                            continue
                        if await candidate.evaluate(exact_labels_js, visible_labels):
                            matches.append(candidate)
                            if len(matches) > 1:
                                self._cover_radio_failure_category = "group_multiple"
                                raise PlatformDownError(
                                    "头条候选封面选项组不唯一，已停止预提交测试"
                                )
                except PlatformDownError:
                    raise
                except Exception:
                    self._cover_radio_failure_category = "group_probe"
                    raise
                if len(matches) == 1:
                    return matches[0]

                if _loop_now() >= deadline:
                    self._cover_radio_failure_category = "group_missing"
                    raise PlatformDownError(
                        "头条候选封面选项组缺失，已停止预提交测试"
                    )
                if not scrolled:
                    try:
                        await page.evaluate(
                            """() => {
                                const root = document.scrollingElement;
                                if (root) root.scrollTo({top: root.scrollHeight, behavior: 'instant'});
                            }"""
                        )
                    except Exception:
                        # Scrolling is a best-effort visibility aid only. The
                        # bounded selector probes remain the source of truth.
                        pass
                    scrolled = True
                await asyncio.sleep(min(0.1, max(0.0, deadline - _loop_now())))

        try:
            return await asyncio.wait_for(poll(), timeout=hard_timeout)
        except asyncio.TimeoutError:
            self._cover_radio_failure_category = "group_missing"
            raise PlatformDownError(
                "头条候选封面选项组缺失，已停止预提交测试"
            ) from None

    async def _candidate_cover_label_in_group(
        self, group: Any, want: str
    ) -> Any:
        """Return the one visible label whose normalized text is exact."""
        normalize = lambda text: re.sub(r"[\s\u200b\u200c\u200d\ufeff]", "", text)
        labels = group.locator("label")
        matches = []
        visible_texts = []
        for index in range(await labels.count()):
            label = labels.nth(index)
            if not await label.is_visible():
                continue
            text = normalize(await label.inner_text())
            visible_texts.append(text)
            if text == normalize(want):
                matches.append(label)
        if len(matches) != 1:
            if len(visible_texts) == 1:
                raise PlatformDownError(
                    "头条候选封面标签不精确，已停止预提交测试"
                )
            raise PlatformDownError("头条候选封面选项不唯一，已停止预提交测试")
        return matches[0]

    async def _select_candidate_cover_radio(
        self, page: "Page", want: str, timeout: float
    ) -> bool:
        rules = self._candidate_page_rules
        if rules is None or want not in rules["fields"]["cover"]["visible_labels"]:
            raise PlatformDownError("头条候选封面标签不匹配，已停止预提交测试")
        self._cover_radio_failure_category = "group"
        try:
            group = await self._resolve_candidate_cover_group(page, timeout)
            self._cover_radio_failure_category = "label"
            label = await self._candidate_cover_label_in_group(group, want)
            selected_js = """el => {
                const input = el.querySelector('input[type="radio"]');
                if (input && input.checked) return true;
                if (el.getAttribute('aria-checked') === 'true') return true;
                const marker = el.querySelector('.byte-radio-inner');
                const selectedClass = /(^|\\s)(?:byte-radio(?:-inner)?-)?(?:checked|active|selected)(\\s|$)/i;
                return selectedClass.test(String(el.className || ''))
                    || !!(marker && selectedClass.test(
                        String(marker.className || '')));
            }"""
            self._cover_radio_failure_category = "readback"
            if await label.evaluate(selected_js) is True:
                self._cover_radio_failure_category = ""
                return True
            self._cover_radio_failure_category = "click"
            try:
                await label.click(timeout=min(int(timeout * 1000), 5000))
            except Exception:  # noqa: BLE001 click may dispatch before a rerender
                # The old label may be detached after the event was delivered.
                # Locate the same unique option again, but never click twice.
                try:
                    fresh_group = await self._resolve_candidate_cover_group(
                        page, timeout
                    )
                    fresh_label = await self._candidate_cover_label_in_group(
                        fresh_group, want
                    )
                    if await fresh_label.evaluate(selected_js) is True:
                        self._cover_radio_failure_category = ""
                        return True
                except Exception:  # noqa: BLE001 retain the original stop reason
                    pass
                self._cover_radio_failure_category = "click"
                raise
            self._cover_radio_failure_category = "readback"
            deadline = _loop_now() + min(timeout, 3.0)
            while _loop_now() < deadline:
                try:
                    selected = await label.evaluate(selected_js) is True
                except Exception:  # noqa: BLE001 rerender may detach the old label
                    try:
                        fresh_group = await self._resolve_candidate_cover_group(
                            page, max(0.0, deadline - _loop_now())
                        )
                        label = await self._candidate_cover_label_in_group(
                            fresh_group, want
                        )
                        selected = await label.evaluate(selected_js) is True
                    except Exception:
                        self._cover_radio_failure_category = "readback"
                        selected = False
                if selected:
                    self._cover_radio_failure_category = ""
                    return True
                await asyncio.sleep(0.15)
            raise PlatformDownError("头条候选封面选中态未回读，已停止预提交测试")
        except PlatformDownError:
            raise
        except Exception:  # noqa: BLE001 - bounded failure, no raw page data
            raise PlatformDownError("头条候选封面控件未确认，已停止预提交测试") from None

    async def _select_cover_radio(
        self, page: "Page", want: str, timeout: float
    ) -> bool:
        """在发布设置面板里选中「展示封面」的单选,并验证 React 状态已切换。

        头条的 byte-radio 对合成 ``HTMLElement.click()`` 偶尔不响应:DOM 看似点击了,
        但受控 input 仍停在默认「单图」。先用 Playwright ``check`` 完成一个可审计
        的原子选中动作；组件拒绝时再回退到 label 的框架级可信点击。
        """
        self._cover_radio_failure_category = ""
        if self._v2_rules_enabled:
            deadline = _loop_now() + timeout
            selectors = self._v2_selectors("cover") or (
                ".article-cover-radio-group:visible", "label.byte-radio:visible",
            )
            while _loop_now() < deadline:
                for selector in selectors:
                    scope = page.locator(selector)
                    candidates = scope.locator("label").filter(has_text=want)
                    if await candidates.count() == 0 and selector.startswith("label"):
                        candidates = scope.filter(has_text=want)
                    if await candidates.count() != 1:
                        continue
                    target = candidates.first
                    selected = await target.evaluate(
                        """el => { const i=el.querySelector('input[type=radio]');
                        return !!(i&&i.checked)||/checked|active|selected/i.test(String(el.className)); }"""
                    )
                    if selected is True:
                        return True
                    await target.click(timeout=1000)
                    await asyncio.sleep(0.15)
                await asyncio.sleep(0.25)
            return False
        if self._candidate_page_rules is not None and not self._v2_rules_enabled:
            return await self._select_candidate_cover_radio(page, want, timeout)
        selected = """(want) => {
            const norm = (s) => (s || '').replace(/[\\s\\u200B\\u200C\\u200D\\uFEFF]/g, '');
            const input = [...document.querySelectorAll('.article-cover-radio-group input[type="radio"]')]
                .find(i => i.checked);
            if (input) {
                const label = input.closest('label');
                if (label && norm(label.textContent) === want) return true;
            }
            const label = [...document.querySelectorAll('.article-cover-radio-group label, label.byte-radio')]
                .find(l => norm(l.textContent) === want);
            const marker = label && label.querySelector('.byte-radio-inner');
            return !!(marker && /checked|active|selected/i.test(String(marker.className)));
        }"""
        deadline = _loop_now() + timeout
        while _loop_now() < deadline:
            if await _eval(page, selected, want, default=False):
                return True
            try:
                radio = (
                    page.locator(
                        ".article-cover-radio-group label.byte-radio, "
                        ".article-cover-radio-group label"
                    )
                    .filter(has_text=want)
                    .first.locator('input[type="radio"]')
                    .first
                )
                if await radio.count():
                    await radio.check(force=True, timeout=1000)
                    await asyncio.sleep(0.15)
                    if await _eval(page, selected, want, default=False):
                        return True
            except Exception as exc:  # noqa: BLE001 受控组件异常时走 label 回退
                _log.debug(
                    "头条封面单选 check 失败,尝试 label 点击",
                    extra={"fields": {
                        "cover_stage": "single_radio" if want == "单图" else "no_cover_select",
                        "exception_type": _cover_exception_type(exc),
                    }},
                )
            try:
                loc = (
                    page.locator(
                        ".article-cover-radio-group label.byte-radio, "
                        ".article-cover-radio-group label"
                    )
                    .filter(has_text=want)
                    .first
                )
                if await loc.count():
                    await loc.click(force=True, timeout=1000)
            except Exception as exc:  # noqa: BLE001
                _log.debug(
                    "头条封面单选 locator 点击失败",
                    extra={"fields": {
                        "cover_stage": "single_radio" if want == "单图" else "no_cover_select",
                        "exception_type": _cover_exception_type(exc),
                    }},
                )
            await asyncio.sleep(0.4)
        return False

    async def _upload_cover(
        self, page: "Page", local_path: str, on_step: "OnStep | None" = None
    ) -> bool:
        """上传并确认单图封面；仅明确且可安全退出的失败允许无封面回退。"""
        if not local_path:
            return False
        if self._candidate_page_rules is not None and not self._v2_rules_enabled:
            return await self._upload_cover_candidate(page, local_path, on_step)
        self._cover_upload_stage = "single_radio"
        await self._select_cover_radio(page, self._candidate_cover_label("single"), 30.0)
        # ② 点 +卡片开上传抽屉。
        self._cover_upload_stage = "single_drawer_open"
        if getattr(self, "_desktop_execution", False):
            cover_add = page.locator(".article-cover-add:visible")
            if await cover_add.count() != 1:
                return False
            await cover_add.click()
        elif not await _eval(
            page,
            "() => { const c = document.querySelector('.article-cover-add'); if (!c) return false; c.click(); return true; }",
            default=False,
        ):
            return False
        await asyncio.sleep(1.5)
        # ③ 本地候选只接受抽屉内唯一 input；常规发布保留既有兜底。
        self._cover_upload_stage = "single_file_input"
        sel = None
        upload = None
        if self._candidate_page_rules is not None and not self._v2_rules_enabled:
            sel = self._candidate_page_rules["fields"]["cover"]["file_input_locator"]
            upload = page.locator(sel)
            if await upload.count() != 1:
                sel = None
        elif await bk.has_element(
            page, "css", '.byte-drawer input[type="file"][accept*="image"]', "", 8.0
        ):
            sel = '.byte-drawer input[type="file"][accept*="image"]'
        elif await bk.has_element(
            page, "css", 'input[type="file"][accept*="image"]', "", 3.0
        ):
            sel = 'input[type="file"][accept*="image"]'
        if sel is None:
            if not await self._dismiss_cover_drawer(page):
                raise PlatformDownError("封面上传控件未找到且上传界面无法关闭")
            return False
        try:
            self._cover_upload_stage = "single_file_dispatch"
            if upload is not None:
                await upload.set_input_files(local_path)
            else:
                await bk.set_files_on_input(page, sel, local_path)
        except Exception as exc:  # noqa: BLE001
            self._cover_upload_error_type = _cover_exception_type(exc)
            if not await self._dismiss_cover_drawer(page):
                raise PlatformDownError("封面文件选择失败且上传界面无法关闭") from exc
            return False
        # ④ CDN 图可能在进度条完成前就出现。要等图片真加载、
        # 进度/旋转停止、确认按钮可点，并且连续两轮稳定。
        self._cover_upload_stage = "single_upload_ack"
        upload_state = await self._wait_cover_drawer_uploaded(
            page, self._v2_timeout("upload_s", 45.0),
        )
        if upload_state == "failed":
            if not await self._dismiss_cover_drawer(page):
                raise PlatformDownError("封面上传失败且上传界面无法关闭")
            return False
        if upload_state != "ready":
            await self._dismiss_cover_drawer(page)
            raise PlatformDownError("封面上传在限时内未完成，已在填写正文前中止")
        await self._emit(on_step, "封面上传完成")
        # ⑤ 点抽屉「确定」提交封面(必须,否则封面不 commit、抽屉挡发布)。
        self._cover_upload_stage = "single_drawer_confirm"
        if not await self._click_cover_drawer_confirm(page):
            if not await self._dismiss_cover_drawer(page):
                raise PlatformDownError("未能点击封面确认，且上传界面无法关闭")
            return False
        await self._emit(on_step, "封面确认已点击")
        # ⑥ 同时验证抽屉真关闭 + 主表单严格封面区出现 CDN 缩略图。
        self._cover_upload_stage = "single_commit_thumbnail"
        committed = await self._wait_cover_committed(page, 15.0)
        if committed:
            await self._emit(on_step, "封面已提交")
            return True
        if await self._cover_drawer_visible(page):
            raise PlatformDownError("封面确认点击后上传界面仍未关闭，已阻止填写正文")
        raise PlatformDownError(
            "封面确认点击后未在主表单检测到已提交封面，已阻止填写正文"
        )

    async def _upload_cover_candidate(
        self, page: "Page", local_path: str, on_step: "OnStep | None"
    ) -> bool:
        """Keep one local sample cover bound to its new drawer through readback."""
        rules = self._candidate_page_rules
        assert rules is not None
        if await self._cover_thumbnail_present(page):
            exc = PlatformDownError("头条候选封面区已有图片，已停止预提交测试")
            exc.cover_failure_substage = "toutiao_cover_existing_thumbnail"
            raise exc
        cover_rules = rules["fields"]["cover"]
        surface = CandidateUploadSurface(
            page, overlay_selector=cover_rules["overlay_locator"],
            input_selector=cover_rules["file_input_locator"],
        )
        await self._dismiss_ai_assistant_drawer(page)
        try:
            await surface.require_absent()
        except PlatformDownError as exc:
            exc.cover_failure_substage = "toutiao_cover_overlay_present"
            raise
        self._cover_upload_stage = "single_radio"
        await self._select_cover_radio(page, self._candidate_cover_label("single"), 30.0)
        self._cover_upload_stage = "single_drawer_open"
        add = page.locator(".article-cover-add:visible")
        async def _wait_cover_add_unique() -> None:
            deadline = _loop_now() + 5.0
            while True:
                add_count = await add.count()
                if add_count == 1:
                    return
                if add_count > 1 or _loop_now() >= deadline:
                    raise PlatformDownError("头条候选封面入口不唯一，已停止预提交测试")
                await asyncio.sleep(min(0.15, max(0.0, deadline - _loop_now())))
        try:
            await asyncio.wait_for(_wait_cover_add_unique(), timeout=5.0)
        except asyncio.TimeoutError as exc:
            raise PlatformDownError("头条候选封面入口不唯一，已停止预提交测试") from exc
        click_position, cover_blocker_region = (
            await _prepare_candidate_cover_add_click(add)
        )
        if cover_blocker_region == "overlay":
            await self._dismiss_ai_assistant_drawer(page)
            click_position, cover_blocker_region = (
                await _prepare_candidate_cover_add_click(add)
            )
        if cover_blocker_region:
            _log.warning(
                "头条候选封面入口被遮挡",
                extra={"fields": {"cover_blocker_region": cover_blocker_region}},
            )
        click_kwargs: dict[str, Any] = {}
        try:
            params = inspect.signature(add.click).parameters
            accepts_keyword = any(
                param.kind == inspect.Parameter.VAR_KEYWORD
                for param in params.values()
            )
            if "timeout" in params or accepts_keyword:
                click_kwargs["timeout"] = 8000
            if click_position is not None and (
                "position" in params or accepts_keyword
            ):
                click_kwargs["position"] = click_position
        except (TypeError, ValueError):
            pass
        try:
            await asyncio.wait_for(add.click(**click_kwargs), timeout=9.0)
        except PlatformDownError:
            raise
        except Exception as exc:
            raise PlatformDownError(
                "头条候选封面入口点击未确认，已停止预提交测试"
            ) from exc
        self._cover_upload_stage = "single_file_input"
        await surface.capture()
        self._cover_upload_stage = "single_file_dispatch"
        await surface.set_file(local_path)
        self._cover_upload_stage = "single_upload_ack"
        preview_source = await surface.wait_preview(75.0)
        preview_image = await surface.capture_preview_image(preview_source)
        await self._emit(on_step, "封面上传完成")
        self._cover_upload_stage = "single_drawer_confirm"
        try:
            await surface.confirm_once(preview_source)
        except PlatformDownError as exc:
            setattr(exc, "cover_failure_substage",
                    "toutiao_cover_confirm_" + (surface.failure_category or "overlay_invalid"))
            raise
        await self._emit(on_step, "封面确认已点击")
        self._cover_upload_stage = "single_commit_thumbnail"
        try:
            await surface.wait_closed(15.0)
        except PlatformDownError as exc:
            setattr(exc, "cover_failure_substage",
                    "toutiao_cover_confirm_" + (surface.failure_category or "overlay_invalid"))
            raise
        original_image = Path(local_path).read_bytes()
        readback = await self._candidate_cover_thumbnail_state(
            page, preview_source, preview_image, original_image,
        )
        if readback != "matched":
            _record_cover_failure(
                "single_commit_thumbnail", readback_state=readback,
            )
            if (
                self._online_rules_enabled
                and not await self._cover_drawer_visible(page)
                and await self._candidate_identity_current(page)
            ):
                # The upload has already been dispatched once and the drawer
                # closed. A delayed React thumbnail may settle while the body
                # is written. Keep the exact upload evidence and require it
                # again before any final-submit checkpoint.
                self._deferred_cover_readback = (
                    preview_source, preview_image, original_image,
                )
                await self._emit(on_step, "封面复核", "deferred")
                return True
            raise PlatformDownError(
                "头条候选封面缩略图或账号身份未确认，已在正文写入前停止"
            )
        await self._emit(on_step, "封面已提交")
        return True

    async def _recheck_deferred_cover(self, page: "Page") -> None:
        evidence = self._deferred_cover_readback
        if evidence is None:
            return
        if (
            await self._cover_drawer_visible(page)
            or not await self._candidate_identity_current(page)
        ):
            bk.mark_failure_substage("toutiao_cover_recheck")
            raise PlatformDownError("头条封面复核时编辑页或账号身份已变化")
        readback = await self._candidate_cover_thumbnail_state(page, *evidence)
        if readback != "matched":
            bk.mark_failure_substage(
                _COVER_READBACK_SUBSTAGES.get(
                    readback, "toutiao_cover_thumbnail_unreadable",
                )
            )
            _record_cover_failure(
                "pre_submit_cover", readback_state=readback,
                account_signal=await self._cover_account_signal(page),
            )
            raise PlatformDownError(
                "头条封面未与本次上传一致，已在最终提交前停止"
            )
        if (
            await self._cover_drawer_visible(page)
            or not await self._candidate_identity_current(page)
        ):
            bk.mark_failure_substage("toutiao_cover_recheck")
            raise PlatformDownError("头条封面回读后编辑页或账号身份已变化")
        self._deferred_cover_readback = None

    async def _candidate_cover_thumbnail_matches(
        self, page: "Page", preview_source: str, preview_image: bytes | None = None,
        original_image: bytes | None = None,
    ) -> bool:
        return (
            await self._candidate_cover_thumbnail_state(
                page, preview_source, preview_image, original_image,
            )
        ) == "matched"

    async def _candidate_cover_thumbnail_state(
        self, page: "Page", preview_source: str, preview_image: bytes | None = None,
        original_image: bytes | None = None,
    ) -> str:
        """Classify one cover's readback without exposing image data or URLs."""
        rules = self._candidate_page_rules or {}
        policy = (rules.get("fields") or {}).get("cover", {}).get("readback_stability")
        if policy is not None:
            return await self._stable_candidate_cover_thumbnail_state(
                page, preview_source, preview_image, original_image, policy,
            )
        expected = _canonical_image_src(preview_source)
        if not expected:
            return "unreadable"
        deadline = _loop_now() + 15.0
        while _loop_now() < deadline:
            try:
                images = page.locator(
                    ".article-cover-images img, .article-cover img"
                )
                visible_sources: list[str] = []
                visible_images = []
                for index in range(await images.count()):
                    image = images.nth(index)
                    if not await image.is_visible():
                        continue
                    source = await image.evaluate(
                        "el => el.complete && el.naturalWidth > 0 ? "
                        "(el.currentSrc || el.src || '') : ''"
                    )
                    if isinstance(source, str) and source:
                        visible_sources.append(_canonical_image_src(source))
                        visible_images.append(image)
            except Exception:  # noqa: BLE001 changed editor is not proof
                return "unreadable"
            if visible_sources:
                if visible_sources == [expected]:
                    return "matched"
                if len(visible_sources) != 1:
                    return "ambiguous"
                if preview_image is None:
                    return "unreadable"
                try:
                    try:
                        await visible_images[0].evaluate(
                            "el => { if (el.scrollIntoView) "
                            "el.scrollIntoView({block: 'center', inline: 'nearest'}); "
                            "return ''; }"
                        )
                    except Exception:  # noqa: BLE001 best-effort footer clearance
                        pass
                    thumbnail_image = await visible_images[0].screenshot(timeout=5000)
                except Exception:
                    return "unreadable"
                return (
                    "matched" if _same_rendered_image(
                        preview_image, thumbnail_image, original_image,
                    ) else "mismatch"
                )
            await asyncio.sleep(0.3)
        return "missing"

    async def _stable_candidate_cover_thumbnail_state(
        self, page: "Page", preview_source: str, preview_image: bytes | None,
        original_image: bytes | None, policy: dict[str, Any],
    ) -> str:
        """Wait for one persistent uploaded cover; changed states never prove identity."""
        expected = _canonical_image_src(preview_source)
        if not expected:
            return "unreadable"
        deadline = _loop_now() + policy["timeout_seconds"]
        needed = policy["required_consecutive_matches"]
        matched_in_a_row = 0
        matched_source = ""
        observed: set[str] = set()
        mismatch_sources: set[str] = set()
        while True:
            state = "missing"
            source_key = ""
            try:
                images = page.locator(
                    ".article-cover-images img, .article-cover img"
                )
                visible = []
                for index in range(await images.count()):
                    image = images.nth(index)
                    if not await image.is_visible():
                        continue
                    source = await image.evaluate(
                        "el => el.complete && el.naturalWidth > 0 ? "
                        "(el.currentSrc || el.src || '') : ''"
                    )
                    if isinstance(source, str) and source:
                        visible.append((_canonical_image_src(source), image))
                if len(visible) > 1:
                    state = "ambiguous"
                elif len(visible) == 1:
                    source_key, image = visible[0]
                    if source_key == expected:
                        state = "matched"
                    elif preview_image is None:
                        state = "unreadable"
                    else:
                        try:
                            await image.evaluate(
                                "el => { if (el.scrollIntoView) "
                                "el.scrollIntoView({block: 'center', inline: 'nearest'}); "
                                "return ''; }"
                            )
                        except Exception:  # noqa: BLE001 best-effort footer clearance
                            pass
                        thumbnail_image = await image.screenshot(timeout=5000)
                        state = (
                            "matched" if _same_rendered_image(
                                preview_image, thumbnail_image, original_image,
                            ) else "mismatch"
                        )
            except Exception:  # noqa: BLE001 DOM may be rebuilding
                state = "unreadable"
            if state == "matched":
                matched_in_a_row = matched_in_a_row + 1 if source_key == matched_source else 1
                matched_source = source_key
                if matched_in_a_row >= needed:
                    if observed - {"matched"}:
                        _log.info(
                            "头条封面暂态回读后已稳定",
                            extra={"fields": {"cover_readback_transition": "recovered"}},
                        )
                    return "matched"
            else:
                matched_in_a_row = 0
                matched_source = ""
            observed.add(state)
            if state == "mismatch":
                mismatch_sources.add(source_key)
            if _loop_now() >= deadline:
                break
            await asyncio.sleep(0.3)
        if len(observed) > 1 or len(mismatch_sources) > 1 or matched_in_a_row:
            return "unstable"
        return next(iter(observed), "unreadable")


    async def _cover_drawer_upload_state(self, page: "Page") -> str:
        return str(
            await _eval(
                page,
                r"""() => {
                    const visible = (el) => !!el && el.offsetParent !== null && el.getClientRects().length > 0;
                    const containers = [...document.querySelectorAll(
                        '.byte-drawer,.byte-modal,.byte-dialog,[role="dialog"],[class*="Modal"]'
                    )];
                    const c = containers.find((el) => visible(el) && (
                        el.querySelector('input[type="file"][accept*="image"]')
                        || /(?:上传图片|本地上传|选择图片)/.test(el.innerText || '')
                    ));
                    if (!c) return 'closed';
                    const text = (c.innerText || '').replace(/\s+/g, '');
                    if (/(?:图片|文件)?上传失败/.test(text)) return 'failed';
                    const re = /image-tt-private|toutiaoimg\.com|byteimg\.com|tos-cn-i-|p\d+-sign|bdxiguastatic/;
                    const imageReady = [...c.querySelectorAll('img')].some((im) => {
                        const src = im.currentSrc || im.src || im.getAttribute('src') || '';
                        return visible(im) && !src.startsWith('data:') && re.test(src)
                            && im.complete && im.naturalWidth > 0;
                    });
                    if (!imageReady) return 'uploading';
                    for (const el of c.querySelectorAll(
                        '[role="progressbar"],progress,.byte-spin-spinning,[class*="uploading"],[class*="Uploading"],[class*="loading"],[class*="Loading"]'
                    )) {
                        if (!visible(el)) continue;
                        const raw = el.getAttribute('aria-valuenow') || el.value || '';
                        const value = Number(raw);
                        if (el.matches('[role="progressbar"],progress') && Number.isFinite(value) && value >= 100) continue;
                        return 'uploading';
                    }
                    const norm = (s) => (s || '').replace(/\s+/g, '');
                    const confirm = [...c.querySelectorAll('button,[role="button"]')].find((b) =>
                        visible(b) && /^(?:确定|确认|完成)$/.test(norm(b.textContent))
                    );
                    if (!confirm || confirm.disabled || confirm.getAttribute('aria-disabled') === 'true'
                        || /disabled|loading/i.test(String(confirm.className || ''))
                        || getComputedStyle(confirm).pointerEvents === 'none') return 'uploading';
                    return 'ready';
                }""",
                default="unknown",
            )
        )

    async def _wait_cover_drawer_uploaded(self, page: "Page", timeout: float) -> str:
        deadline = _loop_now() + timeout
        ready_streak = 0
        while _loop_now() < deadline:
            state = await self._cover_drawer_upload_state(page)
            if state == "failed":
                return state
            if state == "ready":
                ready_streak += 1
                if ready_streak >= 2:
                    return "ready"
            else:
                ready_streak = 0
                if state == "closed":
                    return "closed"
            await asyncio.sleep(0.5)
        return "timeout"

    async def _click_cover_drawer_confirm(self, page: "Page") -> bool:
        """用可信指针点一次封面抽屉的「确定」。"""
        js = """() => {
            const norm = (s) => (s || '').replace(/\\s+/g, '');
            for (const c of document.querySelectorAll('.byte-drawer,.byte-modal,.byte-dialog,[role="dialog"],[class*="Modal"]')) {
                if (c.offsetParent === null) continue;
                if (!c.querySelector('input[type="file"][accept*="image"]')
                    && !/(?:上传图片|本地上传|选择图片)/.test(c.innerText || '')) continue;
                const btns = [...c.querySelectorAll('button,[role="button"]')].filter(b =>
                    b.offsetParent !== null && !b.disabled && b.getAttribute('aria-disabled') !== 'true'
                    && !/disabled|loading/i.test(String(b.className || ''))
                    && getComputedStyle(b).pointerEvents !== 'none'
                );
                let hit = btns.find(b => /byte-btn-primary/.test(String(b.className)) && /^(确定|确认|完成)$/.test(norm(b.textContent)));
                if (!hit) hit = btns.find(b => /^(确定|确认|完成)$/.test(norm(b.textContent)));
                if (!hit) continue;
                hit.scrollIntoView({block:'center',inline:'center'});
                const r = hit.getBoundingClientRect();
                if (r.width <= 0 || r.height <= 0) continue;
                const x = r.left + r.width / 2, y = r.top + r.height / 2;
                const top = document.elementFromPoint(x, y);
                if (!top || (top !== hit && !hit.contains(top))) continue;
                return {x, y};
            }
            return null;
        }"""
        deadline = _loop_now() + 8.0
        while _loop_now() < deadline:
            point = await _eval(page, js, default=None)
            if isinstance(point, dict):
                try:
                    await page.mouse.move(float(point["x"]), float(point["y"]))
                    await page.mouse.down()
                    await page.mouse.up()
                    return True
                except Exception as exc:  # noqa: BLE001 可能已派发，不得在本次流程重点
                    raise PlatformDownError(
                        "封面确认点击结果不确定，已阻止继续填写正文"
                    ) from exc
            await asyncio.sleep(0.4)
        return False

    async def _cover_drawer_visible(self, page: "Page") -> bool:
        return bool(
            await _eval(
                page,
                """() => [...document.querySelectorAll('.byte-drawer,.byte-modal,.byte-dialog,[role="dialog"],[class*="Modal"]')]
                    .some((c) => c.offsetParent !== null && c.getClientRects().length > 0 && (
                        c.querySelector('input[type="file"][accept*="image"]')
                        || /(?:上传图片|本地上传|选择图片)/.test(c.innerText || '')
                    ))""",
                default=False,
            )
        )

    async def _dismiss_cover_drawer(self, page: "Page") -> bool:
        """关封面上传抽屉(取消/关闭按钮;失败按 Escape)。"""
        if getattr(self, "_desktop_execution", False):
            drawer = page.locator(".byte-drawer:visible, .byte-modal:visible, [role='dialog']:visible")
            close = drawer.locator("button:visible").filter(has_text=re.compile(r"^(取消|关闭)$"))
            if await close.count() == 1:
                await close.click()
            else:
                await page.keyboard.press("Escape")
            return not await self._cover_drawer_visible(page)
        ok = await _eval(
            page,
            """() => {
                for (const c of document.querySelectorAll('.byte-drawer,.byte-modal,[role="dialog"]')) {
                    if (c.offsetParent === null) continue;
                    const cancel = [...c.querySelectorAll('button')].find(b => /^(取消|关闭)$/.test((b.textContent || '').replace(/\\s+/g, '')));
                    if (cancel) { try { cancel.click(); return true; } catch (e) {} }
                    const x = c.querySelector('[class*="close"],[aria-label*="close"]');
                    if (x) { try { x.click(); return true; } catch (e) {} }
                }
                return false;
            }""",
            default=False,
        )
        if not ok:
            try:
                await page.keyboard.press("Escape")
            except Exception:  # noqa: BLE001
                pass
        deadline = _loop_now() + 4.0
        while _loop_now() < deadline:
            if not await self._cover_drawer_visible(page):
                return True
            await asyncio.sleep(0.2)
        return False

    async def _wait_cover_committed(self, page: "Page", timeout: float) -> bool:
        deadline = _loop_now() + timeout
        while _loop_now() < deadline:
            if not await self._cover_drawer_visible(
                page
            ) and await self._cover_thumbnail_present(page):
                return True
            await asyncio.sleep(0.3)
        return False

    async def _cover_thumbnail_present(self, page: "Page") -> bool:
        """封面区是否已 commit 可见缩略图(头条 CDN 图;只看封面区不看上传抽屉,排除 blob)。"""
        return bool(
            await _eval(
                page,
                """() => {
                    const re = /image-tt-private|toutiaoimg\\.com|byteimg\\.com|tos-cn-i-|p\\d+-sign|bdxiguastatic/;
                    for (const im of document.querySelectorAll('.article-cover-images img,.article-cover img')) {
                        if (im.offsetParent === null) continue;
                        const src = im.currentSrc || im.src || '';
                        if (src && !src.startsWith('data:') && re.test(src)
                            && im.complete && im.naturalWidth > 0) return true;
                    }
                    return false;
                }""",
                default=False,
            )
        )

    # ── 发布 ────────────────────────────────────────────────────────────────
    async def _has_publish_button(self, page: "Page", timeout: float) -> bool:
        """Read the first possible submit control; a dry-run never clicks it."""
        if self._v2_rules_enabled:
            labels = self._v2_labels("submit") or ("预览并发布",)
            deadline = _loop_now() + timeout
            while _loop_now() < deadline:
                for selector in self._v2_selectors("submit"):
                    button = page.locator(selector)
                    try:
                        if (await button.count() == 1 and await button.is_visible()
                                and await button.is_enabled()
                                and re.sub(r"\s+", "", await button.inner_text())
                                in {re.sub(r"\s+", "", label) for label in labels}):
                            return True
                    except Exception:
                        continue
                await asyncio.sleep(0.25)
            return False
        if self._candidate_page_rules is not None:
            boundary = self._candidate_page_rules["submit_boundary"]
            label = boundary["label"]
            role = boundary.get("role", "button")
            deadline = _loop_now() + timeout
            while _loop_now() < deadline:
                try:
                    button = page.get_by_role(role, name=label, exact=True)
                    count = await button.count()
                    if count > 1:
                        return False
                    if (
                        count == 1 and await button.is_visible()
                        and await button.is_enabled()
                    ):
                        return True
                except Exception:  # noqa: BLE001 - ambiguous/unstable control fails closed
                    return False
                await asyncio.sleep(0.5)
            return False
        js = "() => [...document.querySelectorAll('button')].some(b => b.offsetParent !== null && (b.textContent||'').trim().startsWith('预览并发布'))"
        deadline = _loop_now() + timeout
        while _loop_now() < deadline:
            if await _eval(page, js, default=False):
                return True
            await asyncio.sleep(0.5)
        return False

    async def _require_frozen_body_before_submit(self, page: "Page", token: str) -> None:
        if (
            self._v2_rules_enabled
            and not self._v2_policy("strict_structure_readback", True)
        ):
            if await self._candidate_identity_current(page):
                try:
                    if await self._resolve_body_editor(page, timeout=0.5) is not None:
                        return
                except Exception:
                    pass
            bk.mark_failure_substage("toutiao_body_marker_missing")
            raise FormatRepairExhaustedError(
                "头条提交前当前正文编辑器或账号身份无法确认"
            )
        if not await self._same_frozen_body_node(page, token):
            bk.mark_failure_substage(self._candidate_body_guard_substage(page))
            raise FormatRepairExhaustedError(
                "头条提交前正文节点或页面已变化，完整回读证据失效"
            )

    async def _validate_pre_submit(self, page: "Page") -> None:
        """验证最终表单完整且发布按钮未被遮挡；失败时绝不进入提交检查点。"""
        await self._dismiss_desktop_notice(page)
        preliminary = await _eval(
            page,
            r"""() => {
                const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
                const dialog = [...document.querySelectorAll('[role="dialog"],.byte-modal-wrapper,.byte-modal')]
                    .find((c) => c.offsetParent !== null && norm(c.innerText || c.textContent).includes('电脑访问'));
                return dialog ? 'desktop_notice' : 'clear';
            }""",
            default="unknown",
        )
        if preliminary == "desktop_notice":
            raise PlatformDownError("头条“请使用电脑访问”遮罩未能关闭")

        if self._online_rules_enabled:
            # Cover and declaration controls may rerender ProseMirror after
            # _fill_body verified it. Recheck the complete ordered article
            # immediately before the final form can reach the checkpoint.
            result = getattr(self, "_body_write_result", None)
            if not isinstance(result, bk.BodyWriteResult) or not result.dispatched:
                bk.mark_failure_substage("toutiao_dom_readback")
                raise FormatRepairExhaustedError("头条提交前缺少正文完整回读证据")
            expected = result.expected_structure
            frozen = await self._freeze_candidate_body_node(page)
            if not frozen:
                bk.mark_failure_substage(self._candidate_body_guard_substage(page))
                raise FormatRepairExhaustedError("头条提交前活跃正文节点不唯一")
            actual = bk.StructureSummary()
            consecutive_matches = 0
            deadline = _loop_now() + 5.0
            while True:
                await self._require_frozen_body_before_submit(page, frozen)
                html, readback_state = await self._read_candidate_body_after_write(
                    page, allow_reacquire=False,
                )
                await self._require_frozen_body_before_submit(page, frozen)
                if readback_state != "present":
                    html = None
                if html is not None:
                    actual = _summarize_mapped_body(
                        html, getattr(self, "_body_source_map", {}),
                        normalize_single_container_paragraphs=True,
                    )
                    if not actual.text_length:
                        readback_state = "empty"
                else:
                    actual = bk.StructureSummary()
                complete = (
                    bk.text_coverage(expected, actual) == 1.0
                    and (
                        self._relaxed_structure_readback(expected, actual)
                        or _toutiao_structure_preserved(
                            expected, actual, relax_heading_scope=self._relax_heading_scope(),
                            relax_table_cell_kind=self._relax_table_cell_kind(),
                        ) or bool(
                            self._strict_quote_wrapper_enabled()
                            and html is not None
                            and _toutiao_single_quote_wrapper_preserved(
                                expected, actual, html,
                                getattr(self, "_body_source_map", {}),
                                relax_heading_scope=self._relax_heading_scope(),
                                relax_table_cell_kind=self._relax_table_cell_kind(),
                            )
                        )
                    )
                )
                consecutive_matches = consecutive_matches + 1 if complete else 0
                if consecutive_matches >= 2:
                    await self._require_frozen_body_before_submit(page, frozen)
                    break
                if _loop_now() >= deadline:
                    image_changed = (
                        expected.image != actual.image
                        or expected.image_order_fingerprint
                        != actual.image_order_fingerprint
                        or expected.image_anchor_fingerprint
                        != actual.image_anchor_fingerprint
                    )
                    bk.mark_failure_substage(
                        "toutiao_image_readback" if image_changed
                        else "toutiao_dom_readback"
                    )
                    raise FormatRepairExhaustedError(
                        "头条提交前正文已变化，完整回读未通过",
                        format_validation={
                            "strategy": result.strategy,
                            "expected_structure": expected,
                            "actual_structure": actual,
                            "text_coverage": bk.text_coverage(expected, actual),
                            "failure_stage": (
                                _toutiao_structure_mismatch_stage(
                                    expected, actual,
                                    relax_heading_scope=self._relax_heading_scope(),
                                    relax_table_cell_kind=self._relax_table_cell_kind(),
                                )
                                if bk.text_coverage(expected, actual) == 1.0
                                else _toutiao_readback_failure_stage(readback_state, actual)
                            ),
                        },
                    )
                await asyncio.sleep(0.2)

        rules = self._candidate_page_rules
        declaration_label = (
            self._declaration_label("personal")
            if rules is not None else _PERSONAL_OPINION_DECLARATION
        )
        no_cover_label = self._candidate_cover_label("none")
        publish_label = (
            (self._v2_labels("submit") or ("预览并发布",))[0]
            if self._v2_rules_enabled else
            rules["submit_boundary"]["label"] if rules is not None else "预览并发布"
        )
        cover_group_selector = (
            (self._v2_selectors("cover") or (".article-cover-radio-group",))[0]
            if self._v2_rules_enabled else
            rules["fields"]["cover"]["group_locator"]
            if rules is not None else ".article-cover-radio-group"
        )
        cover_visible_labels = (
            list(self._v2_labels("cover"))
            if self._v2_rules_enabled else
            rules["fields"]["cover"]["visible_labels"]
            if rules is not None else ["单图", "三图", "无封面"]
        )
        expected_title = self._final_expected_title if rules is not None else None
        title_selector = (
            self._title_selectors()[0] if rules is not None
            else 'textarea[placeholder*="标题"]'
        )
        if rules is not None:
            title_selector = await self._resolve_candidate_title_selector(
                page, title_selector
            )
        eval_arg = {
            "declarationText": declaration_label,
            "noCoverText": no_cover_label,
            "publishText": publish_label,
            "coverGroupSelector": cover_group_selector,
            "coverVisibleLabels": cover_visible_labels,
            "strictCandidate": rules is not None,
            "optionalDeclarations": self._online_rules_enabled,
            "expectedTitle": expected_title,
            "titleSelector": title_selector,
        }
        if self._v2_rules_enabled:
            eval_arg["titleMin"] = self._title_limits()[0]
        state = await _eval(
            page,
            r"""({declarationText,noCoverText,publishText,coverGroupSelector,coverVisibleLabels,strictCandidate,optionalDeclarations,expectedTitle,titleSelector,titleMin}) => {
                const minLen = Number.isInteger(titleMin) && titleMin > 0 ? titleMin : 2;
                const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
                const visible = (node) => node.isConnected
                    && node.getClientRects().length > 0
                    && getComputedStyle(node).display !== 'none'
                    && getComputedStyle(node).visibility !== 'hidden';
                const dialog = [...document.querySelectorAll('[role="dialog"],.byte-modal-wrapper,.byte-modal')]
                    .find((c) => c.offsetParent !== null && norm(c.innerText || c.textContent).includes('电脑访问'));
                if (dialog) return 'desktop_notice';
                const titleNodes = [...document.querySelectorAll(titleSelector.replace(/:visible$/, ''))];
                const visibleTitles = titleNodes.filter(el => el.getClientRects().length > 0
                    && getComputedStyle(el).visibility !== 'hidden');
                const title = strictCandidate
                    ? (visibleTitles.length === 1 ? visibleTitles[0] : null)
                    : titleNodes[0];
                if (!title || norm(title.value).length < minLen) return 'title';
                if (strictCandidate && (typeof expectedTitle !== 'string'
                    || title.value !== expectedTitle)) return 'title';
                const candidateBodies = [...document.querySelectorAll('[data-geo-toutiao-body="1"]')]
                    .filter(el => el.isConnected && el.isContentEditable &&
                        el.getClientRects().length > 0 &&
                        getComputedStyle(el).display !== 'none' &&
                        getComputedStyle(el).visibility !== 'hidden');
                const body = strictCandidate
                    ? (candidateBodies.length === 1 ? candidateBodies[0] : null)
                    : document.querySelector('.ProseMirror');
                if (!body || (!norm(body.innerText || body.textContent) &&
                    !body.querySelector('img'))) return 'body';
                const declarations = [...document.querySelectorAll('label,[role="checkbox"],.byte-checkbox')]
                    .filter((node) => norm(node.textContent) === norm(declarationText));
                const owners = declarations.filter((node) => !declarations.some(
                    (other) => other !== node && other.contains(node)));
                if (!optionalDeclarations) {
                    if (!declarations.length || (strictCandidate && owners.length !== 1))
                        return 'declaration';
                    const declaration = strictCandidate ? owners[0] : declarations[0];
                    const declarationInput = declaration.matches('input[type="checkbox"]')
                        ? declaration : declaration.querySelector('input[type="checkbox"]');
                    const declarationNodes = [declaration, ...declaration.querySelectorAll(
                        '.byte-checkbox-inner,[aria-checked]'
                    )];
                    const declarationChecked = !!(declarationInput && declarationInput.checked)
                        || declarationNodes.some((node) => node.getAttribute('aria-checked') === 'true'
                            || /(^|[\s_-])(checked|selected|active)([\s_-]|$)/i.test(String(node.className || '')));
                    if (!declarationChecked) return 'declaration';
                }
                const coverGroups = [...document.querySelectorAll(coverGroupSelector)];
                let coverScope = document;
                if (strictCandidate) {
                    if (coverGroups.length > 1) return 'cover';
                    if (coverGroups.length === 1) {
                        if (!visible(coverGroups[0])) return 'cover';
                        coverScope = coverGroups[0];
                    } else {
                        const fallbackGroups = [...document.querySelectorAll(
                            '[role="radiogroup"], .byte-radio-group'
                        )].filter((group) => visible(group)
                            && coverVisibleLabels.every((expected) =>
                                [...group.querySelectorAll('label')].filter((label) =>
                                    visible(label)
                                    && norm(label.innerText || label.textContent)
                                        === norm(expected)).length === 1));
                        if (fallbackGroups.length !== 1) return 'cover';
                        coverScope = fallbackGroups[0];
                    }
                }
                const coverLabels = strictCandidate ? 'label' :
                    '.article-cover-radio-group label,label.byte-radio';
                const noCoverLabels = [...coverScope.querySelectorAll(coverLabels)]
                    .filter((label) => visible(label)
                        && norm(label.innerText || label.textContent) === norm(noCoverText));
                if (strictCandidate && noCoverLabels.length !== 1) return 'cover';
                const noCover = noCoverLabels.some((label) => {
                    const input = label.querySelector('input[type="radio"]');
                    const marker = label.querySelector('.byte-radio-inner');
                    const selectedClass = /(^|\s)(?:byte-radio(?:-inner)?-)?(?:checked|active|selected)(\s|$)/i;
                    return !!(input && input.checked)
                        || !!(marker && selectedClass.test(String(marker.className)))
                        || selectedClass.test(String(label.className));
                });
                const coverRe = /image-tt-private|toutiaoimg\.com|byteimg\.com|tos-cn-i-|p\d+-sign|bdxiguastatic|^blob:/;
                const hasCover = [...document.querySelectorAll('.article-cover-images img,.article-cover img,[class*="cover"] img,[class*="Cover"] img')]
                    .some((img) => img.offsetParent !== null && coverRe.test(img.src || ''));
                if (!noCover && !hasCover) return 'cover';
                const buttons = [...document.querySelectorAll('button,[role="button"]')]
                    .filter((b) => b.offsetParent !== null && !b.disabled
                        && b.getAttribute('aria-disabled') !== 'true'
                        && norm(b.textContent).startsWith(norm(publishText)));
                if (!buttons.length || (strictCandidate && buttons.length !== 1))
                    return 'publish_button';
                const button = buttons[0];
                const r = button.getBoundingClientRect();
                if (r.width <= 0 || r.height <= 0) return 'publish_button';
                const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
                if (!hit || (hit !== button && !button.contains(hit))) return 'button_blocked';
                return 'ok';
            }""",
            eval_arg,
            default="unknown",
        )
        if state == "ok":
            if self._online_rules_enabled:
                await self._require_frozen_body_before_submit(page, frozen)
                self._final_body_guard_token = frozen
                self._final_body_summary = actual
            return
        if state == "desktop_notice":
            raise PlatformDownError("头条“请使用电脑访问”遮罩未能关闭")
        if state == "button_blocked":
            raise PlatformDownError("头条发布按钮被页面遮罩挡住")
        if state == "cover":
            account_signal, account_error = await self._cover_account_state(page)
            _record_cover_failure(
                "pre_submit_cover",
                account_signal=account_signal,
            )
            if account_error is not None:
                raise account_error
        labels = {
            "title": "标题未正确写入",
            "body": "正文未正确写入",
            "declaration": "必填作品声明未保持选中",
            "cover": "封面未设置(既无已提交单图，也未选中无封面)",
            "publish_button": "未找到可用的预览并发布按钮",
        }
        if state == "body":
            bk.mark_failure_substage("toutiao_form_body")
            raise FormatRepairExhaustedError(f"提交前校验失败({labels[state]})")
        if state in labels:
            raise PlatformDownError(f"提交前校验失败({labels[state]})")
        raise PlatformDownError("无法确认头条提交前表单状态")

    async def _click_publish_and_extract(
        self, page: "Page", title: str, on_step: "OnStep | None" = None
    ) -> str:
        """点「预览并发布」(= 最终发布)→ 二次确认 → 检测 → 抓链接。封面已前置设好,这里不碰封面。

        命门:头条**不是两段式**。「预览并发布」是最终发布动作、触发封面等必填校验 —— 封面没设好点它
        会被静默拦下(页面纹丝不动、URL 不变)。故封面必须在点发布前(且 fillBody 灌图前)就设好。
        """
        self._submission_receipt = None
        self._accepted_post_id = ""
        self._publish_confirm_target_state = "not_attempted"
        await self._dismiss_draft_recovery(page)

        # 自动保存与最终发布复用同一接口。自动草稿的反馈不参与正式提交门禁。
        await self._dismiss_toasts(page)

        # 只把本次点击后新出现的可见反馈视为即时错误；历史审核状态/旧 Toast 不参与判定。
        baseline_feedback = set(await self._visible_publish_feedback_texts(page))

        # ③ 这是一次真实提交动作:必须使用可信指针事件,不能用 HTMLElement.click()。
        #    头条会在这里异步打开确认面板或直接发起正式请求;两种形态都交给后续检测处理。
        checkpoint_started = False

        async def checkpoint() -> None:
            nonlocal checkpoint_started
            if self._online_rules_enabled:
                token = self._final_body_guard_token
                expected_summary = self._final_body_summary
                if not token or expected_summary is None:
                    bk.mark_failure_substage("toutiao_dom_readback")
                    raise FormatRepairExhaustedError("头条提交检查点前缺少正文回读证据")
                await self._require_frozen_body_before_submit(page, token)
                html, state = await self._read_candidate_body_after_write(
                    page, allow_reacquire=False,
                )
                await self._require_frozen_body_before_submit(page, token)
                if state != "present" or html is None or _summarize_mapped_body(
                    html, getattr(self, "_body_source_map", {}),
                    normalize_single_container_paragraphs=True,
                ) != expected_summary and not self._relaxed_structure_readback(
                    expected_summary,
                    _summarize_mapped_body(
                        html or "", getattr(self, "_body_source_map", {}),
                        normalize_single_container_paragraphs=True,
                    ),
                ):
                    bk.mark_failure_substage("toutiao_dom_readback")
                    raise FormatRepairExhaustedError("头条提交检查点前正文已变化")
            if on_step is None:
                raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
            # 保留主 Agent 给出的精确失败（页面校验、账号变化、检查点
            # 持久化等）。旧代码将所有异常都改写为“检查点未持久化”，
            # 即使事实上连 checkpoint_request 都没有发出，会误导排障。
            await on_step("提交今日头条最终发布", SUBMIT_STATE_FINAL_STARTED)
            checkpoint_started = True
            if isinstance(self._watcher, _DraftAPIWatcher):
                self._watcher.arm_final_submit("preview")
            # 检查点已持久化后，关闭仅针对自动保存 toast 的视觉过滤。
            # 从这一刻开始平台返回的正式发布反馈必须对人工可见。
            await self._remove_autosave_toast_guard(page)

        try:
            submit_text = (
                (self._v2_labels("submit") or ("预览并发布",))[0]
                if self._v2_rules_enabled else "预览并发布"
            )
            ok = await self._real_click_button(
                page, submit_text, self._v2_timeout("field_s", 15.0),
                before_click=checkpoint,
            )
            if not ok:
                raise PlatformDownError("找不到「预览并发布」按钮")
            if self._publish_confirmation_required():
                bk.require_publish_confirmation()

            # ④⑤ 检测结果 + 抓链接(二次确认弹窗的真实点击并入检测循环,接得住长文慢弹)。
            await self._emit(on_step, "检测发布结果")
            await self._dismiss_toasts(page)
            url = await self._detect_result_and_extract(
                page, title, baseline_feedback, on_step
            )
            await self._navigate_to_articles_after_accepted_publish(page)
            return url
        except UnknownError:
            if checkpoint_started:
                try:
                    await self._record_post_submit_unknown(page)
                except Exception:  # noqa: BLE001 diagnostics cannot mask the unknown result
                    pass
            raise

    async def _navigate_to_articles_after_accepted_publish(
        self, page: "Page",
    ) -> bool:
        """Leave a stuck accepted editor only so passive list proof can run."""
        accepted_post_id = self._accepted_post_id
        if (
            not self._online_rules_enabled
            or self._submission_receipt != "publish_api_accepted"
            or not isinstance(accepted_post_id, str)
            or not accepted_post_id
            or re.fullmatch(r"[1-9][0-9]{0,31}", accepted_post_id) is None
            or not hasattr(page, "goto")
            or not isinstance(getattr(page, "url", None), str)
        ):
            return False

        editor_path = (
            ((self._candidate_page_rules or {}).get("routes") or {}).get("editor_path")
            or "/profile_v4/graphic/publish"
        )

        def _on_editor(current_url: str) -> bool:
            try:
                return (
                    urlsplit(current_url).path.rstrip("/")
                    == editor_path.rstrip("/")
                )
            except (AttributeError, ValueError):
                return False

        loop = asyncio.get_running_loop()
        deadline = loop.time() + _POST_ACCEPT_NATURAL_REDIRECT_WAIT_S
        while _on_editor(str(getattr(page, "url", "") or "")):
            remaining = deadline - loop.time()
            if remaining <= 0:
                break
            await asyncio.sleep(min(0.25, remaining))
        if not _on_editor(str(getattr(page, "url", "") or "")):
            return False

        try:
            await asyncio.wait_for(
                page.goto(
                    self.articles_url,
                    wait_until="domcontentloaded",
                    timeout=20000,
                ),
                timeout=21.0,
            )
        except Exception:  # noqa: BLE001 accepted receipt remains authoritative
            return False
        return True

    def _v2_step_mode(self, step: str) -> str:
        if not self._v2_rules_enabled or not isinstance(self._candidate_page_rules, dict):
            return "required"
        steps = self._candidate_page_rules.get("steps") or {}
        if step in (steps.get("required_steps") or []):
            return "required"
        if step in (steps.get("optional_steps") or []):
            return "optional"
        return "skip"

    def _v2_optional_failure_action(self) -> str:
        if not self._v2_rules_enabled or not isinstance(self._candidate_page_rules, dict):
            return "log_diagnostic"
        return str((self._candidate_page_rules.get("steps") or {}).get("on_optional_failure", "log_diagnostic"))

    async def _resolve_v2_submit_button(
        self, page: "Page", timeout: float,
    ) -> tuple[str, object] | None:
        deadline = _loop_now() + timeout
        normalized_labels = {
            re.sub(r"[\s\u200b\u200c\u200d\ufeff]+", "", item)
            for item in self._v2_labels("submit")
        }
        while _loop_now() < deadline:
            for selector in self._v2_selectors("submit"):
                button = page.locator(selector)
                try:
                    if await button.count() != 1 or not await button.is_visible():
                        continue
                    try:
                        enabled = await button.is_enabled()
                    except Exception:
                        enabled = True
                    if not enabled:
                        continue
                    label = re.sub(
                        r"[\s\u200b\u200c\u200d\ufeff]+", "",
                        await button.inner_text(),
                    )
                    if label in normalized_labels:
                        return selector, button
                except PyBrowserError:
                    raise
                except Exception:
                    continue
            await asyncio.sleep(0.25)
        return None

    async def _real_click_button(
        self,
        page: "Page",
        text: str,
        timeout: float,
        *,
        before_click: Callable[[], Awaitable[None]] | None = None,
    ) -> bool:
        """用 Playwright 的真实鼠标事件点击可见、未禁用的目标按钮。

        今日头条的最终「确认发布」会拒绝 ``HTMLElement.click()`` 产生的
        ``isTrusted=false`` 合成事件。优先用 DOM 找到按钮中心后由 ``page.mouse``
        派发可信指针事件；这与 Go 发布器保持一致，也绕过长文 autosave 导致的
        locator 文本过滤/元素稳定性等待。旧驱动若不支持 evaluate/mouse，再回退到
        locator.click(force=True)。
        """
        v2_submit = self._v2_rules_enabled and text in self._v2_labels("submit")
        if v2_submit or (
            self._online_rules_enabled
            and self._candidate_page_rules is not None
            and text == self._candidate_page_rules["submit_boundary"]["label"]
        ):
            if v2_submit:
                resolved = await self._resolve_v2_submit_button(page, timeout)
                if resolved is None:
                    return False
                selector, button = resolved
            else:
                selector = ""
                boundary = self._candidate_page_rules["submit_boundary"]
                button = page.get_by_role(
                    boundary.get("role", "button"), name=boundary["label"], exact=True
                )
                if (
                    await button.count() != 1 or not await button.is_visible()
                    or not await button.is_enabled()
                ):
                    return False
            if before_click is not None:
                await before_click()
            # The checkpoint can outlive a React render. Re-resolve the exact
            # control and never fall back to a broad/first-match button.
            if v2_submit:
                button = page.locator(selector)
                if await button.count() != 1 or not await button.is_visible():
                    raise UnknownError("最终提交检查点后按钮已变化，未点击，禁止再次尝试")
            elif (
                await button.count() != 1 or not await button.is_visible()
                or not await button.is_enabled()
            ):
                raise UnknownError("最终提交检查点后按钮已变化，未点击，禁止再次尝试")
            try:
                bk.note_final_publish_click(page)
                await button.click(timeout=5000)
                bk.note_final_publish_click_completed(page)
            except Exception as exc:
                raise UnknownError("最终发布点击结果不确定，禁止再次点击", detail=str(exc)) from exc
            return True
        if getattr(self, "_desktop_execution", False):
            button = page.locator("button:visible, [role='button']:visible").filter(has_text=text)
            if await button.count() != 1:
                return False
            if before_click is not None:
                await before_click()
            try:
                bk.note_final_publish_click(page)
                await button.click(timeout=5000)
                bk.note_final_publish_click_completed(page)
            except Exception as exc:
                raise UnknownError("最终发布点击结果不确定，禁止再次点击", detail=str(exc)) from exc
            return True
        # 头条按钮是 React 微前端动态挂载的，Playwright 的 ``:visible`` + has_text
        # 组合在重渲染窗口偶尔拿不到它；DOM 几何命中更贴近用户实际看到的按钮。
        find_point = """(text) => {
            const norm = (s) => (s || '').replace(/[\\s\\u200B\\u200C\\u200D\\uFEFF]/g, '');
            const wanted = norm(text);
            for (const b of document.querySelectorAll('button,[role=\"button\"]')) {
                if (b.offsetParent === null || b.disabled
                    || b.getAttribute('aria-disabled') === 'true') continue;
                if (!norm(b.textContent).includes(wanted)) continue;
                try { b.scrollIntoView({block: 'center', inline: 'center'}); } catch (e) {}
                const r = b.getBoundingClientRect();
                if (r.width <= 0 || r.height <= 0) continue;
                const x = r.left + r.width / 2;
                const y = r.top + r.height / 2;
                const hit = document.elementFromPoint(x, y);
                if (!hit || (hit !== b && !b.contains(hit))) continue;
                return {x, y};
            }
            return null;
        }"""
        deadline = _loop_now() + timeout
        checkpointed = False
        while _loop_now() < deadline:
            remaining = deadline - _loop_now()
            if remaining <= 0:
                break
            point = await _eval(page, find_point, text, default=None)
            if isinstance(point, dict):
                if before_click is not None and not checkpointed:
                    await before_click()
                    checkpointed = True
                    # Checkpoint persistence can wait on the coordinator while
                    # React replaces or moves the preview button. Never send a
                    # pointer event to coordinates captured before that wait.
                    point = await _eval(page, find_point, text, default=None)
                    if not isinstance(point, dict):
                        raise UnknownError(
                            "最终提交检查点后按钮已变化，未点击，禁止再次尝试"
                        )
                try:
                    x = float(point["x"])
                    y = float(point["y"])
                    await page.mouse.move(x, y)
                    bk.note_final_publish_click(page)
                    await page.mouse.down()
                    await page.mouse.up()
                    bk.note_final_publish_click_completed(page)
                    return True
                except Exception as exc:  # noqa: BLE001 页面重渲染/驱动竞态时走回退
                    if checkpointed:
                        raise UnknownError(
                            "最终发布点击结果不确定，禁止再次点击", detail=str(exc)
                        ) from exc
                    _log.debug(
                        "头条 DOM 指针点击失败,尝试 locator 回退",
                        extra={"fields": {"text": text, "err": str(exc)}},
                    )
            try:
                button = (
                    page.locator("button:visible, [role='button']:visible")
                    .filter(has_text=text)
                    .first
                )
                # 与二次确认按钮保持一致：Patchright 1.50 在部分 Chromium
                # 版本上会让 Locator.is_enabled() 对普通 <button> 抛出
                # “not input/textarea/select”。locator.click 自身会校验元素是否
                # 可操作，因此这里只判定 locator 是否命中，避免回退路径把可见的
                # 「预览并发布」误当成 React 重渲染而一直跳过。
                if await button.count():
                    if before_click is not None and not checkpointed:
                        await before_click()
                        checkpointed = True
                    bk.note_final_publish_click(page)
                    await button.click(
                        force=True,
                        timeout=max(100, int(min(remaining, 1.0) * 1000)),
                    )
                    bk.note_final_publish_click_completed(page)
                    return True
            except (
                Exception
            ) as exc:  # 元素可能在 React 重渲染中瞬时失效，继续找新节点。
                if isinstance(exc, PyBrowserError):
                    raise
                if checkpointed:
                    raise UnknownError(
                        "最终发布点击结果不确定，禁止再次点击", detail=str(exc)
                    ) from exc
                _log.debug(
                    "头条 locator 点击失败",
                    extra={"fields": {"text": text, "err": str(exc)}},
                )
            await asyncio.sleep(0.3)
        return False

    async def _real_click_publish_confirm(
        self,
        page: "Page",
        text: str,
        timeout: float,
        *,
        before_click: Callable[[], Awaitable[None]] | None = None,
    ) -> bool:
        """Click one confirmed inline publish control, never a generic dialog button.

        The observed Toutiao footer has either ``返回编辑 + 确认发布`` or
        ``预览 + 确认发布``. A dialog whose only label is ``确定`` has no
        verified publishing identity, so it cannot authorize a continuation.
        """
        default_boundary = {
            "context_css": ".publish-footer.inline-editor",
            "confirm_labels": ["确认发布", "立即发布"],
            "back_label": "返回编辑",
            "preview_label": "预览",
            "preview_button_css": "button.publish-btn.publish-btn-last",
        }
        rules = self._candidate_page_rules or {}
        if self._v2_rules_enabled:
            boundary = {
                **default_boundary,
                "context_css": self._v2_platform_value(
                    "confirmation_footer_css", default_boundary["context_css"],
                ),
                "confirm_labels": list(
                    self._v2_labels("confirm") or default_boundary["confirm_labels"]
                ),
            }
        else:
            boundary = rules.get("confirmation_boundary", default_boundary)
        if text not in boundary["confirm_labels"]:
            return False
        # The DOM probe reports a category and a page-local element token. The
        # token prevents a React replacement after the durable continuation
        # checkpoint from inheriting an old click authorization.
        find_target = r"""(arg) => {
            const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
            const visible = (el) => {
                if (!el || !el.getClientRects().length) return false;
                const style = getComputedStyle(el);
                return style.display !== 'none' && style.visibility !== 'hidden'
                    && style.opacity !== '0';
            };
            const candidates = [];
            for (const footer of document.querySelectorAll(arg.context_css)) {
                if (!visible(footer)) continue;
                const controls = [...footer.querySelectorAll('button,[role="button"]')]
                    .filter(visible);
                const back = controls.filter(el => norm(el.textContent) === arg.back_label);
                const preview = controls.filter(el => norm(el.textContent) === arg.preview_label);
                const backVariant = back.length === 1 && preview.length === 0;
                const previewVariant = preview.length === 1 && back.length === 0;
                if (!backVariant && !previewVariant) continue;
                for (const button of controls) {
                    if (norm(button.textContent) !== arg.text || button.disabled
                        || button.getAttribute('aria-disabled') === 'true') continue;
                    if (previewVariant && !button.matches(arg.preview_button_css)) continue;
                    candidates.push(button);
                }
            }
            if (candidates.length > 1) return {state: 'ambiguous'};
            if (candidates.length === 0) return {state: 'not_seen'};
            const button = candidates[0];
            try { button.scrollIntoView({block: 'center', inline: 'center'}); } catch (_) {}
            const rect = button.getBoundingClientRect();
            if (rect.width <= 0 || rect.height <= 0) return {state: 'not_seen'};
            const x = rect.left + rect.width / 2;
            const y = rect.top + rect.height / 2;
            const hit = document.elementFromPoint(x, y);
            if (!hit || (hit !== button && !button.contains(hit)))
                return {state: 'not_seen'};
            const ids = window.__geoToutiaoConfirmIds ||= new WeakMap();
            window.__geoToutiaoConfirmNext ||= 1;
            if (!ids.has(button)) ids.set(button, window.__geoToutiaoConfirmNext++);
            return {state: 'unique', token: ids.get(button), x, y};
        }"""
        probe_arg = {
            "context_css": boundary["context_css"],
            "text": text,
            "back_label": boundary["back_label"],
            "preview_label": boundary["preview_label"],
            "preview_button_css": boundary["preview_button_css"],
        }
        deadline = _loop_now() + timeout
        while _loop_now() < deadline:
            target = await _eval(page, find_target, probe_arg, default=None)
            state = target.get("state") if isinstance(target, dict) else "probe_error"
            if state == "ambiguous":
                bk.require_publish_confirmation()
                self._publish_confirm_target_state = "ambiguous"
                raise UnknownError("发布确认控件不唯一，未点击，禁止再次尝试")
            if state == "unique" and type(target.get("token")) is int:
                self._publish_confirm_target_state = "unique"
                if before_click is not None:
                    await before_click()
                    refreshed = await _eval(page, find_target, probe_arg, default=None)
                    if (not isinstance(refreshed, dict)
                        or refreshed.get("state") != "unique"
                        or refreshed.get("token") != target["token"]):
                        self._publish_confirm_target_state = "changed_after_checkpoint"
                        raise UnknownError(
                            "最终确认检查点后按钮已变化，未点击，禁止再次尝试"
                        )
                    target = refreshed
                try:
                    x, y = float(target["x"]), float(target["y"])
                    await page.mouse.move(x, y)
                    bk.note_final_publish_click(page)
                    await page.mouse.down()
                    await page.mouse.up()
                    bk.note_final_publish_click_completed(page)
                    self._publish_confirm_target_state = "clicked"
                    return True
                except Exception as exc:  # noqa: BLE001 click may have been sent
                    self._publish_confirm_target_state = "click_unknown"
                    raise UnknownError(
                        "发布确认点击结果不确定，禁止再次点击", detail=str(exc)
                    ) from exc
            self._publish_confirm_target_state = (
                "not_seen" if state == "not_seen" else "probe_error"
            )
            await asyncio.sleep(0.2)
        return False

    async def _visible_publish_feedback_texts(self, page: "Page") -> list[str]:
        """读取可见 Toast/Alert/Dialog 文案；不扫描整个 document.body。"""
        value = await _eval(
            page,
            """() => {
                const selectors = [
                    '[role="alert"]', '[role="dialog"]',
                    '.byte-message', '.byte-message-notice', '.byte-message-wrapper',
                    '.byte-notification-notice', '.byte-toast', '.byte-modal', '.byte-dialog',
                    '[class*="toast"]', '[class*="Toast"]'
                ];
                const seen = new Set();
                const out = [];
                for (const el of document.querySelectorAll(selectors.join(','))) {
                    if (seen.has(el)) continue;
                    seen.add(el);
                    const style = getComputedStyle(el);
                    if (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0') continue;
                    if (!el.getClientRects().length) continue;
                    const text = (el.innerText || el.textContent || '').replace(/\\s+/g, ' ').trim().slice(0, 500);
                    if (text) out.push(text);
                }
                return out;
            }""",
            default=[],
        )
        return [str(v) for v in value] if isinstance(value, list) else []

    def _publish_confirmation_required(self) -> bool:
        if self._v2_rules_enabled:
            return bool(self._v2_platform_value("confirmation_required", False))
        return bool(self._candidate_page_rules and self._candidate_page_rules.get("confirmation_boundary"))

    async def _detect_result_and_extract(
        self,
        page: "Page",
        title: str,
        baseline_feedback: set[str] | None = None,
        on_step: "OnStep | None" = None,
    ) -> str:
        """点发布后轮询成功/被拒/风控信号,成功则到内容管理页抓文章链接。

        120s:给瞬时 7050「保存失败」充分的重试自愈窗口(真站:重试约 24s/6 次后转 code 0 成功)。
        """
        deadline = _loop_now() + self._v2_timeout(
            "post_submit_observation_s", 120.0,
        )
        # 单次提交闩锁:预览按钮已点击后,无论确认弹窗是否出现,都禁止再次点击预览。
        # 否则每次无终态循环都会把发布面板 toggle 一次,表现为页面约每 2 秒刷新/闪回。
        confirm_clicked = False
        confirmation_required = self._publish_confirmation_required()
        while True:
            if _loop_now() >= deadline:
                # 超时报错分两种情形(publish_last 只记带签名真发布,auto-save 7050 噪音已滤掉):
                out = self._watcher.publish_last if self._watcher else None
                phase = getattr(self._watcher, "final_submit_phase", "none")
                if out is not None and confirmation_required and phase != "confirmation":
                    raise UnknownError(
                        "仅观察到预览阶段发布接口回执，未取得确认发布点击后的独立回执，结果待核验且禁止重试"
                    )
                if out is not None:
                    # 情形①:真发布请求发出过但没返 code:0 → 报它的真实业务码。
                    msg = out.get("msg") or "未知"
                    hint = "请稍后重发"
                    if out.get("code") == 7050:
                        hint = "真发布持续保存失败多为短时间发布过多触发头条软限流(同号约 10 篇/天),请间隔数小时或换号再发"
                    calls = self._watcher.publish_calls if self._watcher else 0
                    raise PlatformDownError(
                        f"头条真发布接口返回 code {out.get('code')}「{msg}」(已发起 {calls} 次签名发布仍未成功);"
                        f"{hint}{self._autosave_fail_note()}"
                    )
                # 情形②:从未发出带签名的真发布请求(多为软限流或发布按钮没点中/草稿未就绪)。
                tip = (
                    "点「预览并发布」后未推进到「确认发布」,签名发布未发出;最常见是同号短时间发布过多"
                    "触发头条软限流(预览并发布点了无反应也无提示),请间隔数小时或换号再发"
                )
                hint = await self._publish_stuck_hint(page)
                if hint:
                    raise UnknownError(
                        f"未发出真正的发布请求({tip};{hint}){self._autosave_fail_note()}"
                    )
                raise UnknownError(
                    f"未发出真正的发布请求({tip}){self._autosave_fail_note()}"
                )

            # 风控强信号(验证码/登录失效/封号)中途冒出 → 直接归类。
            signal, fatal = await self._classify_page(page)
            if fatal is not None:
                fatal.message = f"发布中命中风控信号 {signal}"
                raise fatal

            # When confirmation is NOT required (e.g. v2 confirmation_required=False
            # or legacy flow), consume any authoritative code==0 / rejection receipt
            # already observed from the preview click BEFORE probing or arming the
            # confirmation phase, so arm_final_submit("confirmation") never clears it.
            if not confirmation_required and self._watcher is not None:
                early_out = self._watcher.publish_last
                if early_out is not None and early_out.get("code") == 0:
                    self._submission_receipt = "publish_api_accepted"
                    bk.mark_final_request_status("response_observed")
                    bk.mark_final_receipt_status("business_accepted")
                    pgc = early_out.get("pgc_id") or ""
                    pgc_text = str(pgc) if type(pgc) in (str, int) else ""
                    if re.fullmatch(r"[1-9][0-9]{0,31}", pgc_text):
                        self._accepted_post_id = pgc_text
                        return f"{_ARTICLE_URL_PREFIX}{pgc_text}/"
                    return ""
                if _authoritative_content_rejection(early_out):
                    bk.mark_final_request_status("failed")
                    bk.mark_final_receipt_status("business_rejected")
                    raise ContentRejectedError("本次正式发布接口明确拒绝内容")

            # Frozen online rules describe an explicit inline confirmation.
            # Probe/click it before consuming any signed response observed
            # since preview; pre-confirm responses are not bound to this click.
            confirm_step_mode = self._v2_step_mode("confirm") if self._v2_rules_enabled else "optional"
            if not confirm_clicked and confirm_step_mode != "skip":
                confirm_labels = (
                    self._v2_labels("confirm")
                    if self._v2_rules_enabled else ("确认发布", "立即发布")
                )
                for confirm_text in confirm_labels:

                    async def confirm_checkpoint() -> None:
                        if on_step is None:
                            raise PlatformDownError(
                                "缺少最终提交确认回调，已阻止确认发布"
                            )
                        await on_step(
                            "确认今日头条最终发布", "final_submit_continuation"
                        )
                        if isinstance(self._watcher, _DraftAPIWatcher):
                            self._watcher.arm_final_submit("confirmation")

                    if await self._real_click_publish_confirm(
                        page, confirm_text, 0.5, before_click=confirm_checkpoint
                    ):
                        confirm_clicked = True
                        break

            # response 监听器异步读 body；给本轮真发布回执一个很短的完成窗口，再考虑 UI 兜底信号。
            if self._watcher is not None:
                await self._watcher.wait_for_publish_outcome(0.35)

            # ★ 主信号:确认阶段绑定的 /article/publish 业务码 code==0 → API 接受。
            out = self._watcher.publish_last if self._watcher else None
            phase = getattr(self._watcher, "final_submit_phase", "none")
            receipt_is_final = not confirmation_required or phase == "confirmation"
            if receipt_is_final and out is not None and out.get("code") == 0:
                self._submission_receipt = "publish_api_accepted"
                bk.mark_final_request_status("response_observed")
                bk.mark_final_receipt_status("business_accepted")
                pgc = out.get("pgc_id") or ""
                pgc_text = str(pgc) if type(pgc) in (str, int) else ""
                if re.fullmatch(r"[1-9][0-9]{0,31}", pgc_text):
                    self._accepted_post_id = pgc_text
                    return f"{_ARTICLE_URL_PREFIX}{pgc_text}/"
                return ""
            if receipt_is_final and _authoritative_content_rejection(out):
                bk.mark_final_request_status("failed")
                bk.mark_final_receipt_status("business_rejected")
                raise ContentRejectedError("本次正式发布接口明确拒绝内容")

            # ⚠绝不用 DOM 文案/URL 跳转判**成功**。失败兜底也只看本次点击后新出现的
            # 可见 Toast/Alert/Dialog；内容管理页筛选项、历史文章“审核未通过”等全局文字不参与。
            feedback = await self._visible_publish_feedback_texts(page)
            kind, word = _classify_publish_feedback(feedback, baseline_feedback)
            if kind == "rate":
                raise RateLimitError(f"平台限频({word})")
            if kind == "fail":
                # 表单提示可能是本地必填校验，普通“发布失败”也不是拒稿回执。
                # 最终点击已经开始，结果不明时交给 Go 的检查点保护和只读核验。
                raise UnknownError(f"本次发布出现失败提示({word})，未取得明确拒稿回执")

            await asyncio.sleep(0.5)

    async def post_submit_diagnostic(self, page: "Page") -> dict[str, str]:
        """Return bounded observations; none of these establish a safe retry."""
        watcher = self._watcher
        request_state, business_state = (
            watcher.final_submit_diagnostic()
            if isinstance(watcher, _DraftAPIWatcher) else ("unavailable", "unavailable")
        )
        submit_phase = (
            watcher.final_submit_phase
            if isinstance(watcher, _DraftAPIWatcher) else "unavailable"
        )
        confirmation_state = self._publish_confirm_target_state
        if confirmation_state not in {
            "not_attempted", "not_seen", "unique", "clicked", "ambiguous",
            "changed_after_checkpoint", "click_unknown", "probe_error",
        }:
            confirmation_state = "probe_error"
        if not isinstance(watcher, _DraftAPIWatcher) or watcher.publish_last is None:
            receipt_post_id = "unavailable" if watcher is None else "none"
        else:
            post_id = watcher.publish_last.get("pgc_id")
            if post_id in (None, ""):
                receipt_post_id = "missing"
            elif type(post_id) in (str, int) and re.fullmatch(
                r"[1-9][0-9]{0,31}", str(post_id)
            ):
                receipt_post_id = "present"
            else:
                receipt_post_id = "invalid"
        try:
            route = _post_submit_route_class(getattr(page, "url", "") or "")
        except Exception:  # noqa: BLE001 detached page cannot mask the failure
            route = "probe_error"
        list_surface = "not_applicable" if page is not None else "unavailable"
        if route == "content_list":
            try:
                list_surface = await _eval(
                    page,
                    """() => {
                        if (document.readyState === 'loading') return 'loading';
                        const cards = document.querySelectorAll(
                            '[class*="article-card"],[class*="content-item"],[class*="feed-card"]'
                        );
                        return [...cards].some(el => el.getClientRects().length > 0)
                            ? 'candidate_cards_visible' : 'no_candidate_cards';
                    }""",
                    default="probe_error",
                )
            except Exception:  # noqa: BLE001 diagnostic probe cannot mask failure
                list_surface = "probe_error"
            if list_surface not in {
                "loading", "candidate_cards_visible", "no_candidate_cards", "probe_error"
            }:
                list_surface = "probe_error"
        return {
            "postSubmitRequestState": request_state,
            "postSubmitBusinessState": business_state,
            "postSubmitRoute": route,
            "postSubmitListSurface": list_surface,
            "postSubmitPhase": submit_phase,
            "postSubmitConfirmationState": confirmation_state,
            "postSubmitReceiptPostID": receipt_post_id,
        }

    @staticmethod
    def _sync_final_trace_status(request_state: str, business_state: str) -> None:
        """Keep pre_submit_diagnostic request/receipt aligned with post-submit facts."""
        request_map = {
            "sent_no_response": "dispatched",
            "response_2xx": "response_observed",
            "response_non2xx": "failed",
            "request_failed": "failed",
            "request_aborted": "failed",
        }
        mapped_request = request_map.get(request_state)
        if mapped_request:
            bk.mark_final_request_status(mapped_request)
        trace = bk.current_pre_submit_trace()
        if trace is not None and trace.final_receipt_status == "loaded_destination":
            return
        receipt_map = {
            "accepted": "business_accepted",
            "rejected": "business_rejected",
            "http_failure": "business_rejected",
        }
        mapped_receipt = receipt_map.get(business_state)
        if mapped_receipt:
            bk.mark_final_receipt_status(mapped_receipt)

    async def _record_post_submit_unknown(self, page: "Page") -> dict[str, str]:
        """Observe this attempt without navigating or turning weak UI into success."""
        diagnostic = await self.post_submit_diagnostic(page)
        self._sync_final_trace_status(
            diagnostic["postSubmitRequestState"],
            diagnostic["postSubmitBusinessState"],
        )
        _log.warning("头条最终提交结果未确定", extra={"fields": {
            "post_submit_request_state": diagnostic["postSubmitRequestState"],
            "post_submit_business_state": diagnostic["postSubmitBusinessState"],
            "post_submit_route": diagnostic["postSubmitRoute"],
            "post_submit_list_surface": diagnostic["postSubmitListSurface"],
            "post_submit_phase": diagnostic.get("postSubmitPhase", "unavailable"),
            "post_submit_confirmation_state": diagnostic.get(
                "postSubmitConfirmationState", "unavailable"
            ),
            "post_submit_receipt_post_id": diagnostic.get(
                "postSubmitReceiptPostID", "unavailable"
            ),
        }})
        return diagnostic

    async def _publish_stuck_hint(self, page: "Page") -> str:
        """发布超时(无成败文案)时收集页面状态线索,拼进错误信息辅助排障。"""
        return await _eval(
            page,
            """() => {
                const bits = [];
                const b = (document.body ? document.body.innerText : '');
                if (b.includes('保存失败')) bits.push('草稿保存失败');
                const stillEditor = [...document.querySelectorAll('button')]
                    .some(x => x.offsetParent !== null && (x.textContent || '').trim().startsWith('预览并发布'));
                if (stillEditor) bits.push('页面仍停在编辑器');
                if (b.includes('展示封面')) {
                    const norm = (s) => (s || '').replace(/\\s+/g, '');
                    const noCoverOn = [...document.querySelectorAll('label')].some(l => {
                        if (norm(l.textContent) !== '无封面') return false;
                        const i = l.querySelector('input[type="radio"]');
                        const marker = l.querySelector('.byte-radio-inner');
                        return !!(i && i.checked) || !!(marker && /checked|active|selected/i.test(String(marker.className)))
                            || /checked|active|selected/i.test(String(l.className));
                    });
                    const re = /image-tt-private|toutiaoimg\\.com|byteimg\\.com|tos-cn-i-|p\\d+-sign|^blob:/;
                    const hasThumb = [...document.querySelectorAll('.article-cover-images img,.article-cover img')]
                        .some(im => im.offsetParent !== null && re.test(im.src || ''));
                    if (!noCoverOn && !hasThumb) bits.push('封面未设置,疑被必填校验拦下');
                }
                const btns = [...document.querySelectorAll('button')]
                    .filter(x => x.offsetParent !== null && !x.disabled)
                    .map(x => (x.textContent || '').replace(/\\s+/g, '').slice(0, 12)).filter(Boolean).slice(0, 8);
                if (btns.length) bits.push('可见按钮[' + btns.join('|') + ']');
                const modal = [...document.querySelectorAll('[role="dialog"],.byte-modal,.byte-dialog,[class*="Modal"]')]
                    .find(m => m.offsetParent !== null);
                if (modal) bits.push('弹窗[' + (modal.innerText || '').replace(/\\s+/g, ' ').trim().slice(0, 60) + ']');
                return bits.join(';');
            }""",
            default="",
        )

    async def _extract_article_url(self, page: "Page", title: str) -> str:
        """Deprecated: management/history pages are never submit evidence."""
        del page, title
        return ""
        """Legacy unreachable implementation kept for patch compatibility."""
        """发布成功后到内容管理页按标题定位文章 id，拼成公开链接。

        命门:审核中文章在列表里没有公开 item 链接,但 pgc_id 藏在列表行的 preview?pgc_id=<id> 里。
        只允许从标题匹配的列表行取公开 item/preview pgc_id；绝不能退化成“页面第一篇”，
        否则发布回执不带 id 时会把历史文章误记成本次发布结果。
        """
        head = _first_n_runes(_truncate_toutiao_title(title), 12)
        try:
            await page.goto(self.articles_url, wait_until="commit", timeout=20000)
        except Exception:  # noqa: BLE001
            return ""
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        js = r"""(head) => {
            const cards = [...document.querySelectorAll('[class*=article-card],[class*=content-item],[class*=list-item],[class*=feed-card],[class*=card]')];
            for (const card of cards) {
                if (!head || !(card.innerText || '').includes(head)) continue;
                for (const a of card.querySelectorAll('a[href]')) {
                    const href = a.href || '';
                    const item = href.match(/toutiao\.com\/item\/(\d+)/);
                    if (item) return item[1];
                    const preview = href.match(/[?&]pgc_id=(\d+)/);
                    if (preview) return preview[1];
                }
            }
            return '';
        }"""
        deadline = _loop_now() + 20.0
        while _loop_now() < deadline:
            article_id = await _eval(page, js, head, default="")
            if article_id:
                return f"{_ARTICLE_URL_PREFIX}{article_id}/"
            await asyncio.sleep(1.5)
        return ""

    # ── 风控分类 / 清场 / 草稿 ────────────────────────────────────────────────
    async def _classify_page(self, page: "Page") -> tuple[str, PyBrowserError | None]:
        """读当前 url + body,分类登录态/验证码/封号/未开通创作者。

        返回 (信号串, 致命错误);致命错误只对登录失效/验证码/封号三类强信号置位,no_creator 弱信号
        只回信号串不报错(交后续真流程判定)。
        """
        s = await _eval(
            page,
            """() => {
                const u = (location.href || '').toLowerCase();
                const body = (document.body ? document.body.innerText : '').slice(0, 8000);
                // 账号被强制绑定手机号(sso.toutiao.com/bind_mobile_index):非 cookie 失效,须人工绑定手机。
                if (/bind_mobile/.test(u) || body.includes('手机绑定') || body.includes('请绑定手机号')) return 'bind_mobile';
                // 账号未完成注册/开通(auth/page/register、register-type):须人工完成账号开通。
                if (/auth\\/page\\/register|register-type|\\/register(\\/|$)/.test(u)) return 'register';
                if (/sso\\.toutiao\\.com|passport|\\/login|auth\\/page\\/login/.test(u)) return 'login';
                const capUrl = /captcha|verify|challenge|seccode/.test(u);
                const capText = ['环境异常','完成验证','请完成下方验证','拖动滑块','向右滑动完成验证','请输入验证码','安全验证'].some(x => body.includes(x));
                const capDom = !!document.querySelector("[class*='captcha'],[class*='Captcha'],[id*='captcha'],iframe[src*='captcha'],.secsdk-captcha");
                if (capUrl || capText || capDom) return 'captcha';
                const ban = ['账号已被封禁','账号被冻结','账号已注销','永久封禁','您的账号存在违规'].find(x => body.includes(x));
                if (ban) return 'ban:' + ban;
                const noCreator = ['申请开通','成为头条号','开通头条号','注册头条号'].find(x => body.includes(x));
                if (noCreator) return 'no_creator:' + noCreator;
                return 'ok';
            }""",
            default="ok",
        )
        if not isinstance(s, str) or not s:
            return "ok", None  # 读不到就乐观放行,让真流程自己撞错
        if s == "bind_mobile":
            return s, LoginRequiredError(
                "账号需先绑定手机号才能发文(头条平台强制要求),请人工登录该账号完成手机号绑定后重试"
            )
        if s == "register":
            return s, LoginRequiredError(
                "账号未完成头条号注册/开通,请人工登录完成账号开通后重试"
            )
        if s == "login":
            return s, LoginRequiredError(
                "被重定向到登录页,cookie 已失效,请重新登录该账号"
            )
        if s == "captcha":
            return s, CaptchaError(
                "遇到人机验证/安全验证,无人值守无法自动过验证,请人工处理后重试"
            )
        if s.startswith("ban:"):
            return s, AccountBannedError(f"账号被封禁/冻结:{s}")
        return s, None

    async def _dismiss_draft_recovery(self, page: "Page") -> None:
        """关掉「草稿 [无标题] 继续编辑 | 更多草稿 | X」恢复条(best-effort)。"""
        if getattr(self, "_desktop_execution", False):
            # The recovery strip is optional. Avoid a generic close control
            # that could dismiss a different dialog.
            return
        await _eval(
            page,
            """() => {
                const tips = [...document.querySelectorAll('div,section')].filter(e => {
                    const t = e.textContent || '';
                    return (t.includes('继续编辑') || t.includes('[无标题]') || t.includes('更多草稿')) && e.childElementCount <= 8;
                });
                for (const tip of tips) {
                    const close = tip.querySelector('[class*="close"],[aria-label*="close"],svg[class*="close"]');
                    if (close) { try { close.click(); } catch(e){} }
                }
                return true;
            }""",
            default=True,
        )

    async def _install_autosave_toast_guard(self, page: "Page") -> None:
        """隐藏提交前由普通自动保存 7050 产生的重复 toast。

        头条的自动保存与最终发布共用接口。自动保存 XHR 偶发 7050 时，
        官方页面会连续创建“保存失败”消息，但其前端仍会继续保存/提交。
        这些消息会遮挡编辑器并造成用户误判。守卫只移除消息/通知容器，
        不拦请求、不改业务状态；最终提交检查点完成后必须撤销，确保正式
        发布反馈继续对人工可见。
        """
        script = r"""() => {
            const key = '__geoAutosaveToastGuard';
            const enabledKey = '__geoAutosaveToastGuardEnabled';
            try {
                if (sessionStorage.getItem(enabledKey) === '0') return;
                sessionStorage.setItem(enabledKey, '1');
            } catch (_) {}
            const selectors = [
                '.byte-message', '.byte-message-notice', '.byte-toast',
                '[class*="message"]', '[class*="Message"]',
                '[class*="toast"]', '[class*="Toast"]',
                '[class*="notification"]', '[role="alert"]'
            ].join(',');
            const removeFailures = (root) => {
                const nodes = [];
                if (root && root.nodeType === 1 && root.matches && root.matches(selectors)) {
                    nodes.push(root);
                }
                if (root && root.querySelectorAll) {
                    nodes.push(...root.querySelectorAll(selectors));
                }
                for (const el of nodes) {
                    const text = (el.innerText || el.textContent || '').replace(/\s+/g, '');
                    if (text.includes('保存失败') || text.includes('草稿保存失败')) {
                        try { el.remove(); } catch (_) {}
                    }
                }
            };
            const start = () => {
                const root = document.documentElement;
                if (!root) return;
                const old = window[key];
                if (old && old.observer) old.observer.disconnect();
                removeFailures(root);
                const observer = new MutationObserver((records) => {
                    for (const record of records) {
                        if (record.target) removeFailures(record.target);
                        for (const node of record.addedNodes || []) removeFailures(node);
                    }
                });
                observer.observe(root, {subtree: true, childList: true, characterData: true});
                window[key] = {observer};
            };
            if (document.documentElement) start();
            else document.addEventListener('DOMContentLoaded', start, {once: true});
        }"""
        try:
            # 先注册导航初始化脚本，再覆盖当前文档。当前页面通常还是
            # about:blank，双路径可确保 SPA 重载后守卫仍存在。
            await page.evaluate(
                "() => { try { sessionStorage.setItem('__geoAutosaveToastGuardEnabled', '1'); } catch (_) {} }"
            )
            await page.add_init_script(script=script)
            await page.evaluate(script)
            self._autosave_toast_guard_installed = True
        except Exception as exc:  # noqa: BLE001 视觉降噪失败不应中断安全发布
            _log.debug(
                "头条自动保存提示守卫安装失败",
                extra={"fields": {"err": str(exc)}},
            )

    async def _remove_autosave_toast_guard(self, page: "Page") -> None:
        if not self._autosave_toast_guard_installed:
            return
        try:
            await _eval(
                page,
                """() => {
                    const key = '__geoAutosaveToastGuard';
                    try { sessionStorage.setItem('__geoAutosaveToastGuardEnabled', '0'); } catch (_) {}
                    const guard = window[key];
                    if (guard && guard.observer) guard.observer.disconnect();
                    try { delete window[key]; } catch (_) { window[key] = null; }
                    return true;
                }""",
                default=True,
            )
        except Exception:  # noqa: BLE001 页面关闭/导航时无需补救
            pass
        self._autosave_toast_guard_installed = False

    async def _dismiss_toasts(self, page: "Page") -> None:
        """扫一遍 byte-message / toast,关掉「保存失败/网络错误」类提示(best-effort)。"""
        if getattr(self, "_desktop_execution", False):
            return
        await _eval(
            page,
            """() => {
                const kws = ['保存失败','草稿保存失败','网络错误'];
                document.querySelectorAll('[class*="message"],[class*="Message"],[class*="toast"],[class*="Toast"],[class*="notification"]').forEach(el => {
                    const t = (el.innerText || '').slice(0, 50);
                    if (kws.some(k => t.includes(k))) { try { el.remove(); } catch(e){} }
                });
                document.querySelectorAll('.byte-message__close,.byte-message-notice-close,.byte-toast__close,[class*="message"] [class*="close"],[class*="Toast"] [class*="close"]').forEach(el => {
                    try { el.click(); } catch(e){}
                });
                return true;
            }""",
            default=True,
        )

    async def _warmup_real_input(self, page: "Page") -> None:
        """给字节系风控真实输入熵池喂入若干 isTrusted 鼠标移动(裸 CDP mouse.move,无点击无副作用)。

        命门:Playwright page.mouse.move 直发 CDP Input.dispatchMouseEvent(isTrusted),不等元素稳定
        (对齐 Go 用裸 CDP、不用 go-rod 带 WaitStable 的 Mouse.Move 之教训)。best-effort,失败静默。
        """
        path = [
            (120, 160),
            (280, 300),
            (470, 210),
            (640, 400),
            (820, 260),
            (560, 520),
            (300, 440),
        ]
        for x, y in path:
            try:
                await page.mouse.move(x, y)
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(0.07)

    # ── 小工具 ────────────────────────────────────────────────────────────────
    async def _click_primary_by_text(
        self, page: "Page", timeout: float, *texts: str
    ) -> tuple[str, bool]:
        """在 timeout 内合成点击首个「文本前缀命中 texts 之一」的可用按钮(byte-btn-primary 优先)。"""
        if getattr(self, "_desktop_execution", False):
            deadline = _loop_now() + timeout
            while _loop_now() < deadline:
                for text in texts:
                    buttons = page.locator("button:visible").filter(has_text=text)
                    if await buttons.count() == 1:
                        button = buttons.first
                        if await button.is_enabled():
                            await button.click(timeout=3000)
                            return text, True
                await asyncio.sleep(0.3)
            return "", False
        js = """(texts) => {
            const usable = (b) => b.offsetParent !== null && !b.disabled && !/disabled|loading/i.test(String(b.className));
            const hit = (b) => { const t = (b.textContent || '').trim(); return texts.some(x => t.startsWith(x)) ? t : ''; };
            const btns = [...document.querySelectorAll('button')];
            for (const b of btns) { if (usable(b) && /byte-btn-primary/.test(String(b.className))) { const t = hit(b); if (t) { b.click(); return t; } } }
            for (const b of btns) { if (usable(b)) { const t = hit(b); if (t) { b.click(); return t; } } }
            return '';
        }"""
        deadline = _loop_now() + timeout
        while _loop_now() < deadline:
            t = await _eval(page, js, list(texts), default="")
            if isinstance(t, str) and t:
                return t, True
            await asyncio.sleep(0.3)
        return "", False

    def _autosave_fail_note(self) -> str:
        """把最近一次草稿接口失败拼成错误信息后缀;无记录返回空。"""
        if self._watcher and (
            self._watcher.last_autosave_fail or self._watcher.last_fail
        ):
            note = self._watcher.last_autosave_fail or self._watcher.last_fail
            return "(最近草稿接口失败: " + note + ")"
        return ""


# ── 纯逻辑辅助(单测覆盖,无浏览器依赖)──────────────────────────────────────


def _truncate_toutiao_title(raw: str) -> str:
    """把标题规整到头条 2~30 字硬限:超 30 字截到 28 字(去尾标点)+「…」;不足 2 字交由 fillTitle 拒收。"""
    t = (raw or "").strip()
    if len(t) <= _TITLE_MAX_RUNES:
        return t
    cut = t[: _TITLE_MAX_RUNES - 2].rstrip("，。！？、,.;:; ")
    return cut + "…"


def _split_body_segments(md: str) -> list[tuple[bool, str]]:
    """把正文 markdown 按「独立图片行」切成有序段:连续文字合并成一个文字块,每个独立图片行单独成图片块。

    返回 [(is_image, text)],保证图文顺序与原文一致(ProseMirror 顺序灌入)。
    """
    segs: list[tuple[bool, str]] = []
    buf: list[str] = []

    def flush() -> None:
        if buf:
            segs.append((False, "\n".join(buf)))
            buf.clear()

    for line in (md or "").split("\n"):
        m = _STANDALONE_IMG_RE.match(line)
        if m:
            flush()
            segs.append((True, m.group(1)))
            continue
        buf.append(line)
    flush()
    return segs


def _extract_image_refs(content: str) -> list[str]:
    """从正文里提取所有图片引用(http(s) 绝对 URL + 站内 /uploads 相对路径),按出现顺序、已去重。

    忽略 data: / blob: / protocol-relative(//host)。对齐 Go browserkit.ExtractImageRefs。
    """
    seen: set[str] = set()
    out: list[str] = []

    def push(u: str) -> None:
        u = (u or "").strip()
        if not u or u in seen:
            return
        ok = (
            u.startswith("http://")
            or u.startswith("https://")
            or (u.startswith("/") and not u.startswith("//"))
        )
        if not ok:
            return
        seen.add(u)
        out.append(u)

    for m in _MD_IMAGE_RE.finditer(content or ""):
        push(m.group(1))
    for m in _HTML_IMAGE_SRC_RE.finditer(content or ""):
        push(m.group(1))
    return out


def _resolve_inline_local(src: str, inline: dict[str, str]) -> str:
    """把正文里的 img URL 映射到本地文件:先精确匹配 inline 的 key,再按文件名匹配。对齐 Go resolveInlineLocal。"""
    if src in inline:
        return inline[src]
    want = _base_name(src)
    if not want:
        return ""
    for k, lp in inline.items():
        if _base_name(k) == want:
            return lp
    return ""


def _base_name(u: str) -> str:
    for i, ch in enumerate(u):
        if ch in "?#":
            u = u[:i]
            break
    idx = u.rfind("/")
    if idx >= 0:
        u = u[idx + 1 :]
    return u


def _first_n_runes(s: str, n: int) -> str:
    s = (s or "").strip()
    return s if len(s) <= n else s[:n]


def _clean_url(u: str) -> str:
    """去掉 query/fragment(别把 token/签名拼进错误信息)。对齐 Go cleanURL。"""
    for i, ch in enumerate(u):
        if ch in "?#":
            return u[:i]
    return u


def _truncate_runes(s: str, n: int) -> str:
    """按字符截断(Python str 即字符序列,无需特殊处理中文)。对齐 Go truncateRunes。"""
    s = (s or "").strip()
    return s if len(s) <= n else s[:n] + "…"


def _is_success_text(s: str) -> bool:
    s = (s or "").strip().lower().rstrip("!.！。 \t")
    return s in ("success", "succ", "ok", "成功")


def _first_json_int(m: dict, *keys: str) -> tuple[int, bool]:
    """取信封里第一个能解析成整数的键(兼容数字与字符串数字)。对齐 Go firstJSONInt。"""
    for k in keys:
        if k not in m:
            continue
        v = m[k]
        if isinstance(v, bool):
            continue
        if isinstance(v, int):
            return v, True
        if isinstance(v, float) and v.is_integer():
            return int(v), True
        if isinstance(v, str):
            try:
                return int(v.strip()), True
            except (ValueError, TypeError):
                continue
    return 0, False


def _first_json_string(m: dict, *keys: str) -> str:
    """取信封里第一个非空字符串键。对齐 Go firstJSONString。"""
    for k in keys:
        v = m.get(k)
        if isinstance(v, str) and v.strip():
            return v.strip()
    return ""


def _summarize_draft_failure(u: str, body: str) -> str:
    """解析草稿/发布接口 2xx 响应体,业务失败返回简短摘要;成功/解析不出失败信号返回空串。对齐 Go。"""
    body = (body or "").strip()
    if not body:
        return ""
    head = body[:4000]
    try:
        m = json.loads(head)
    except (json.JSONDecodeError, TypeError):
        m = None
    if isinstance(m, dict) and m:
        code, has_code = _first_json_int(
            m, "code", "err_no", "errno", "errcode", "no", "status_code", "dm_error"
        )
        msg = _first_json_string(
            m, "message", "msg", "errmsg", "prompts", "description"
        )
        if has_code and code != 0:
            return f"{u} → 业务码 {code} {_truncate_runes(msg, 80)}"
        if msg and not _is_success_text(msg):
            return f"{u} → {_truncate_runes(msg, 80)}"
        return ""  # 业务成功
    # 非 JSON 响应:扫常见失败文案。
    for kw in ("保存失败", "频繁", "违规", "敏感", "未登录", "登录"):
        if kw in body:
            return f"{u} → {_truncate_runes(body, 80)}"
    return ""


def _parse_draft_outcome(u: str, body: str) -> tuple[bool | None, str]:
    """解析草稿回执，区分成功、失败和不可判定。"""
    raw = (body or "").strip()
    if not raw:
        return None, ""
    try:
        payload = json.loads(raw)
    except (json.JSONDecodeError, TypeError):
        payload = None
    if isinstance(payload, dict) and payload:
        code, has_code = _first_json_int(
            payload,
            "code",
            "err_no",
            "errno",
            "errcode",
            "no",
            "status_code",
            "dm_error",
        )
        msg = _first_json_string(
            payload, "message", "msg", "errmsg", "prompts", "description"
        )
        if has_code:
            if code == 0:
                return True, ""
            return False, f"{u} → 业务码 {code} {_truncate_runes(msg, 80)}".rstrip()
        if msg:
            if _is_success_text(msg):
                return True, ""
            return False, f"{u} → {_truncate_runes(msg, 80)}"
        return None, ""
    note = _summarize_draft_failure(u, raw)
    if note:
        return False, note
    return None, ""


def _first_json_id(m: dict, *keys: str) -> str:
    """Extract a non-empty string or positive integer ID without accepting booleans."""
    for k in keys:
        v = m.get(k)
        if isinstance(v, str) and v.strip():
            return v.strip()
        if type(v) is int and v > 0:
            return str(v)
    return ""


def _parse_publish_outcome(body: str) -> dict | None:
    """解析 /article/publish 响应体里的业务码、文案、pgc_id。解析失败返回 None。对齐 Go parsePublishOutcome。

    ⚠绝不在 json 解析前按字节截断 body!头条部分账号的发布成功响应会回带整篇渲染正文(data.content,
    常达数 KB),截断会致 JSON 解析失败 → code:0 成功信号被丢弃 → 误判假失败。直接全量解析。
    """
    body = (body or "").strip()
    try:
        m = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return None
    if not isinstance(m, dict) or not m:
        return None
    out: dict = {"code": None, "msg": "", "pgc_id": ""}
    code, ok = _first_json_int(m, "code", "err_no", "errno")
    if ok:
        out["code"] = code
    out["msg"] = _first_json_string(m, "message", "reason", "msg")
    data = m.get("data")
    if isinstance(data, dict):
        out["pgc_id"] = _first_json_id(data, "pgc_id", "pgcId", "id")
    return out


# ── 最小 markdown→HTML 渲染(替代 Go goldmark/GFM,无第三方依赖,import 安全)──────
#
# Go 用 goldmark(GFM)把文字块渲染成干净 HTML 灌进 ProseMirror;Python 无 markdown 依赖,
# 这里实现 GFM 常用子集(标题/段落/无序有序列表/引用/表格 + 行内 加粗/斜体/行内码/链接)。
# 与 goldmark 的输出细节(heading id、嵌套列表、松散列表语义)有不可避免差异,但对自媒体
# 正文足够(发出去是 <h2>/<p>/<strong>/<ul> 真 HTML,不漏 ## / ** / ![ 字面)。
# 注:独立图片行已在 _split_body_segments 切走单独工具栏上传;残留行内图在 inline 渲染里被丢弃,
# fillBody 再用 _HTML_IMG_TAG_RE 兜底剥一次,绝不让外链/图片语法漏进正文。

_HEADING_RE = re.compile(r"^(#{1,6})\s+(.*)$")
_UL_RE = re.compile(r"^[-*+]\s+(.*)$")
_OL_RE = re.compile(r"^\d+\.\s+(.*)$")
_QUOTE_RE = re.compile(r"^>\s?(.*)$")
_TABLE_SEPARATOR_CELL_RE = re.compile(r"^:?-{3,}:?$")
_FENCE_RE = re.compile(r"^\s*(`{3,}|~{3,})(.*)$")

_INLINE_IMG_RE = re.compile(r"!\[[^\]]*\]\([^)]*\)")
_INLINE_LINK_RE = re.compile(r"\[([^\]]+)\]\(\s*([^)\s]+)[^)]*\)")
_BOLD_RE = re.compile(r"\*\*([^*]+)\*\*")
_BOLD2_RE = re.compile(r"__([^_]+)__")
_ITALIC_RE = re.compile(r"(?<!\*)\*([^*]+)\*(?!\*)")
_CODE_RE = re.compile(r"`([^`]+)`")


def _html_escape(s: str) -> str:
    return s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def _render_inline(text: str) -> str:
    """行内 markdown → HTML(在已 HTML 转义的文本上做;丢弃行内图,绝不留 ![]() 字面)。"""
    out = _html_escape(text)
    out = _INLINE_IMG_RE.sub("", out)  # 行内图丢弃(图走工具栏上传)
    out = _INLINE_LINK_RE.sub(lambda m: f'<a href="{m.group(2)}">{m.group(1)}</a>', out)
    out = _BOLD_RE.sub(r"<strong>\1</strong>", out)
    out = _BOLD2_RE.sub(r"<strong>\1</strong>", out)
    out = _ITALIC_RE.sub(r"<em>\1</em>", out)
    out = _CODE_RE.sub(r"<code>\1</code>", out)
    return out


def _split_table_row(line: str) -> tuple[list[str], bool]:
    """按未转义且不在行内代码里的 | 切 GFM 表格行。"""
    text = line.strip()
    cells: list[str] = []
    cell: list[str] = []
    has_pipe = False
    code_ticks = 0
    i = 0
    while i < len(text):
        char = text[i]
        if char == "\\" and i + 1 < len(text) and text[i + 1] == "|":
            cell.append("|")
            i += 2
            continue
        if char == "`":
            run = 1
            while i + run < len(text) and text[i + run] == "`":
                run += 1
            cell.append(text[i : i + run])
            if code_ticks == 0:
                code_ticks = run
            elif code_ticks == run:
                code_ticks = 0
            i += run
            continue
        if char == "|" and code_ticks == 0:
            has_pipe = True
            cells.append("".join(cell).strip())
            cell = []
            i += 1
            continue
        cell.append(char)
        i += 1
    cells.append("".join(cell).strip())
    if cells and not cells[0]:
        cells = cells[1:]
    if cells and not cells[-1]:
        cells = cells[:-1]
    return cells, has_pipe


def _table_alignments(separator_cells: list[str]) -> list[str]:
    aligns: list[str] = []
    for raw in separator_cells:
        cell = raw.replace(" ", "").strip()
        if cell.startswith(":") and cell.endswith(":"):
            aligns.append("center")
        elif cell.endswith(":"):
            aligns.append("right")
        elif cell.startswith(":"):
            aligns.append("left")
        else:
            aligns.append("")
    return aligns


def _parse_table(lines: list[str], start: int) -> tuple[str, int] | None:
    if start + 1 >= len(lines):
        return None
    if len(lines[start]) - len(lines[start].lstrip(" \t")) >= 4:
        return None
    if len(lines[start + 1]) - len(lines[start + 1].lstrip(" \t")) >= 4:
        return None
    headers, header_has_pipe = _split_table_row(lines[start])
    separators, separator_has_pipe = _split_table_row(lines[start + 1])
    if (
        not header_has_pipe
        or not separator_has_pipe
        or not headers
        or len(headers) != len(separators)
        or any(
            not _TABLE_SEPARATOR_CELL_RE.fullmatch(cell.replace(" ", "").strip())
            for cell in separators
        )
    ):
        return None

    aligns = _table_alignments(separators)
    rows: list[list[str]] = []
    next_line = start + 2
    while next_line < len(lines):
        raw = lines[next_line]
        if not raw.strip():
            break
        cells, has_pipe = _split_table_row(raw)
        if not has_pipe:
            break
        rows.append(cells)
        next_line += 1

    parts = ["<table><thead><tr>"]
    for index, header in enumerate(headers):
        style = f' style="text-align:{aligns[index]}"' if aligns[index] else ""
        parts.append(f"<th{style}>" + _render_inline(header) + "</th>")
    parts.append("</tr></thead><tbody>")
    for row in rows:
        parts.append("<tr>")
        for index in range(len(headers)):
            value = row[index] if index < len(row) else ""
            style = f' style="text-align:{aligns[index]}"' if aligns[index] else ""
            parts.append(f"<td{style}>" + _render_inline(value) + "</td>")
        parts.append("</tr>")
    parts.append("</tbody></table>")
    return "".join(parts), next_line


def _render_markdown_to_html(s: str) -> str:
    """GFM 子集 markdown → 干净 HTML;空串返回空串。对齐 Go RenderMarkdownToHTML 的"不漏字面"目标。"""
    s = (s or "").strip()
    if not s:
        return ""
    html: list[str] = []
    list_kind: str | None = None  # 'ul' / 'ol' / None
    para: list[str] = []

    def close_list() -> None:
        nonlocal list_kind
        if list_kind:
            html.append(f"</{list_kind}>")
            list_kind = None

    def flush_para() -> None:
        if para:
            text = " ".join(para).strip()
            if text:
                html.append("<p>" + _render_inline(text) + "</p>")
            para.clear()

    lines = s.split("\n")
    i = 0
    while i < len(lines):
        raw = lines[i]
        stripped = raw.strip()
        fence = _FENCE_RE.match(raw)
        if fence:
            flush_para()
            close_list()
            marker = fence.group(1)
            marker_char = marker[0]
            marker_len = len(marker)
            code_lines: list[str] = []
            i += 1
            while i < len(lines):
                candidate = lines[i].strip()
                if (
                    candidate
                    and candidate[0] == marker_char
                    and len(candidate) - len(candidate.lstrip(marker_char))
                    >= marker_len
                    and not candidate.lstrip(marker_char).strip()
                ):
                    i += 1
                    break
                code_lines.append(lines[i])
                i += 1
            html.append(
                "<pre><code>" + _html_escape("\n".join(code_lines)) + "</code></pre>"
            )
            continue
        if stripped == "":
            flush_para()
            close_list()
            i += 1
            continue
        table = _parse_table(lines, i)
        if table is not None:
            flush_para()
            close_list()
            table_html, i = table
            html.append(table_html)
            continue
        m = _HEADING_RE.match(stripped)
        if m:
            flush_para()
            close_list()
            level = len(m.group(1))
            html.append(
                f"<h{level}>" + _render_inline(m.group(2).strip()) + f"</h{level}>"
            )
            i += 1
            continue
        m = _UL_RE.match(stripped)
        if m:
            flush_para()
            if list_kind != "ul":
                close_list()
                html.append("<ul>")
                list_kind = "ul"
            html.append("<li>" + _render_inline(m.group(1).strip()) + "</li>")
            i += 1
            continue
        m = _OL_RE.match(stripped)
        if m:
            flush_para()
            if list_kind != "ol":
                close_list()
                html.append("<ol>")
                list_kind = "ol"
            html.append("<li>" + _render_inline(m.group(1).strip()) + "</li>")
            i += 1
            continue
        m = _QUOTE_RE.match(stripped)
        if m:
            flush_para()
            close_list()
            html.append(
                "<blockquote>" + _render_inline(m.group(1).strip()) + "</blockquote>"
            )
            i += 1
            continue
        # 普通段落行。
        if list_kind:
            close_list()
        para.append(stripped)
        i += 1

    flush_para()
    close_list()
    return "".join(html)


class _BodyImageSourceParser(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.sources: list[str] = []

    def handle_starttag(
        self, tag: str, attrs: list[tuple[str, str | None]]
    ) -> None:
        if tag.lower() != "img":
            return
        values = {key.lower(): value or "" for key, value in attrs}
        self.sources.append(
            values.get("src")
            or values.get("data-original")
            or values.get("data-actual-src")
            or ""
        )

    def handle_startendtag(
        self, tag: str, attrs: list[tuple[str, str | None]]
    ) -> None:
        self.handle_starttag(tag, attrs)


def _canonical_image_src(value: str) -> str:
    value = (value or "").strip()
    if not value:
        return ""
    try:
        parsed = urlsplit(value)
        return urlunsplit(
            (parsed.scheme.lower(), parsed.netloc.lower(), parsed.path, "", "")
        )
    except ValueError:
        return value


def _summarize_mapped_body(
    html: str, uploaded_source_map: dict[str, str], *,
    normalize_single_container_paragraphs: bool = False,
    normalize_quote_paragraphs: bool = False,
) -> bk.StructureSummary:
    """Use measured CDN-to-source evidence for image identity, or fail closed."""
    summary = bk.summarize_html_structure(
        html,
        normalize_single_container_paragraphs=normalize_single_container_paragraphs,
        normalize_quote_paragraphs=normalize_quote_paragraphs,
    )
    if not summary.image:
        return summary
    parser = _BodyImageSourceParser()
    try:
        parser.feed(html or "")
        parser.close()
    except Exception:  # noqa: BLE001 - malformed readback is not identity proof
        return replace(summary, image_order_fingerprint="")
    if len(parser.sources) != summary.image:
        return replace(summary, image_order_fingerprint="")

    authoritative: list[str] = []
    for source in parser.sources:
        identity = uploaded_source_map.get(_canonical_image_src(source), "")
        if not identity:
            return replace(summary, image_order_fingerprint="")
        authoritative.append(identity)
    identity_summary = bk.summarize_html_structure(
        "".join(f'<img src="{_html_escape(source)}">' for source in authoritative)
    )
    return replace(
        summary,
        image_order_fingerprint=identity_summary.image_order_fingerprint,
    )


def _summarize_authoritative_body(
    markdown: str, *, normalize_single_container_paragraphs: bool = False,
) -> bk.StructureSummary:
    html_parts: list[str] = []
    source_map: dict[str, str] = {}
    for is_image, value in _split_body_segments(markdown):
        if is_image:
            identity = _canonical_image_src(value)
            if identity:
                # A standalone Markdown image line occupies one ProseMirror
                # block, matching the committed editor readback.
                html_parts.append(
                    f'<p><img src="{_html_escape(identity)}"></p>'
                )
                source_map[identity] = identity
            continue
        html = _HTML_IMG_TAG_RE.sub("", _render_markdown_to_html(value))
        if html.strip():
            html_parts.append(html)
    html = "".join(html_parts)
    return _summarize_mapped_body(
        html, source_map,
        normalize_single_container_paragraphs=normalize_single_container_paragraphs,
    )


def _new() -> ToutiaoPublisher:
    return ToutiaoPublisher()


# 模块底部自注册(被 registry.autodiscover() import 时触发)。
registry.register(CODE, _new)
