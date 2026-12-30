"""Fail-closed upload surface for the local Toutiao pre-submit candidate.

The captured element handle is deliberately not reacquired after a redraw.
This module is never used by normal online publishing.
"""

from __future__ import annotations

import asyncio
import re
import secrets
from typing import Any

from app.errors import PlatformDownError


_CDN_RE = re.compile(
    r"image-tt-private|toutiaoimg\.com|byteimg\.com|tos-cn-i-|p\d+-sign|bdxiguastatic"
)
_BASELINE_OVERLAY_JS = r"""(el, arg) => {
    const visible = node => !!node && node.isConnected && node.getClientRects().length > 0 &&
        getComputedStyle(node).visibility !== 'hidden' &&
        getComputedStyle(node).display !== 'none';
    const nonUpload = node => {
        if (!visible(node)) return false;
        if (node.querySelector('input[type="file"]')) return false;
        const text = node.innerText || node.textContent || '';
        if (/(?:上传图片|本地上传|选择图片|封面上传|正文上传)/.test(text)) return false;
        const hasConfirm = [...node.querySelectorAll('button,[role="button"]')].some(btn =>
            visible(btn) && /^(?:确定|确认|完成|插入)$/.test((btn.innerText || btn.textContent || '').trim())
        );
        return !hasConfirm;
    };
    const store = (window.__geoToutiaoUploadBaselines ||= new Map());
    if (arg.mode === 'mark') {
        if (!nonUpload(el)) return false;
        let set = store.get(arg.token);
        if (!set) {
            if (store.size >= 16) {
                store.delete(store.keys().next().value);
            }
            set = new WeakSet();
            store.set(arg.token, set);
        }
        set.add(el);
        return true;
    }
    if (arg.mode === 'classify') {
        const set = store.get(arg.token);
        if (set && set.has(el)) {
            return nonUpload(el) ? 'baseline' : 'mutated';
        }
        if (!visible(el)) return 'hidden';
        if (arg.captureToken) {
            const expected = window.__geoToutiaoCapturedOverlays?.get(arg.captureToken);
            return el === expected ? 'captured' : 'new';
        }
        return 'new';
    }
    if (arg.mode === 'bind_overlay') {
        const bound = (window.__geoToutiaoCapturedOverlays ||= new Map());
        if (bound.size >= 16) {
            bound.delete(bound.keys().next().value);
        }
        bound.set(arg.captureToken, el);
        return true;
    }
    return false;
}"""
_PREVIEW_JS = r"""el => {
    if (!el.isConnected || !el.getClientRects().length) return {state:'lost'};
    const imgs = [...el.querySelectorAll('img')].filter(im => {
        const src = im.currentSrc || im.src || im.getAttribute('src') || '';
        return /image-tt-private|toutiaoimg\.com|byteimg\.com|tos-cn-i-|p\d+-sign|bdxiguastatic/.test(src)
            && !src.startsWith('data:') && im.getClientRects().length > 0
            && getComputedStyle(im).visibility !== 'hidden';
    });
    if (imgs.length > 1) return {state:'ambiguous'};
    if (!imgs.length) return {state:'waiting'};
    if (!imgs[0].complete || imgs[0].naturalWidth <= 0) return {state:'loading'};
    return {state:'ready',src:imgs[0].currentSrc || imgs[0].src || ''};
}"""


class CandidateUploadSurface:
    """Bind one image upload to the newly opened visible modal or drawer."""

    def __init__(self, page: Any, *, overlay_selector: str, input_selector: str) -> None:
        self.page = page
        self.overlay_selector = overlay_selector
        self.input_selector = input_selector
        self.overlay: Any | None = None
        self.file_input: Any | None = None
        self.failure_category = ""
        self._baseline_token = ""
        self._capture_token = ""

    async def require_absent(self) -> None:
        self._baseline_token = ""
        self._capture_token = ""
        if await self.page.locator(self.input_selector).count() != 0:
            raise PlatformDownError("头条候选上传前已有弹层，已停止预提交测试")
        containers = self.page.locator(self.overlay_selector)
        count = await containers.count()
        if count == 0:
            return
        token = secrets.token_hex(12)
        for index in range(count):
            handle = await containers.nth(index).element_handle()
            if handle is None:
                raise PlatformDownError("头条候选上传前已有弹层，已停止预提交测试")
            ok = await handle.evaluate(
                _BASELINE_OVERLAY_JS, {"mode": "mark", "token": token},
            )
            if ok is not True:
                raise PlatformDownError("头条候选上传前已有弹层，已停止预提交测试")
        self._baseline_token = token

    async def _non_baseline_overlays(self) -> list[Any]:
        containers = self.page.locator(self.overlay_selector)
        if not self._baseline_token:
            count = await containers.count()
            if count == 0:
                return []
            if count == 1:
                handle = await containers.element_handle()
                return [handle] if handle is not None else []
            return [object() for _ in range(count)]
        out: list[Any] = []
        for handle in await containers.element_handles():
            try:
                kind = await handle.evaluate(
                    _BASELINE_OVERLAY_JS,
                    {
                        "mode": "classify",
                        "token": self._baseline_token,
                        "captureToken": self._capture_token,
                    },
                )
            except Exception:
                if not await handle.is_visible():
                    continue
                raise
            if kind == "mutated":
                raise PlatformDownError("头条候选上传弹层已变化，已停止预提交测试")
            if kind == "baseline" or kind == "hidden":
                continue
            out.append(handle)
        return out

    async def capture(self, timeout: float = 4.0) -> None:
        deadline = asyncio.get_running_loop().time() + timeout
        while asyncio.get_running_loop().time() < deadline:
            if self.overlay is None:
                candidates = await self._non_baseline_overlays()
                if len(candidates) > 1:
                    raise PlatformDownError("头条候选上传弹层不唯一，已停止预提交测试")
                if len(candidates) == 1:
                    self.overlay = candidates[0]
                    if self.overlay is None:
                        raise PlatformDownError("头条候选上传弹层已失效，已停止预提交测试")
                    if self._baseline_token:
                        self._capture_token = secrets.token_hex(12)
                        await self.overlay.evaluate(
                            _BASELINE_OVERLAY_JS,
                            {"mode": "bind_overlay", "captureToken": self._capture_token},
                        )
            if self.overlay is not None:
                await self.require_active()
                inputs = self.page.locator(self.input_selector)
                if await inputs.count() > 1:
                    raise PlatformDownError("头条候选上传输入不唯一，已停止预提交测试")
                if await inputs.count() == 1:
                    selected = await inputs.element_handle()
                    if selected is None or not await self._input_belongs_to_overlay(selected):
                        raise PlatformDownError("头条候选上传输入归属不明，已停止预提交测试")
                    self.file_input = selected
                    if (await self._preview_state())[0] != "waiting":
                        raise PlatformDownError("头条候选上传弹层已有预览，已停止预提交测试")
                    return
            await asyncio.sleep(0.2)
        raise PlatformDownError("头条候选上传弹层未出现，已停止预提交测试")

    async def _input_belongs_to_overlay(self, file_input: Any) -> bool:
        selector = self.overlay_selector.replace(":visible", "")
        if not self._capture_token:
            return bool(await file_input.evaluate(
                """(input, sel) => {
                    if (!input.isConnected) return false;
                    const overlay = input.closest(sel);
                    return !!overlay && overlay.getClientRects().length > 0
                        && getComputedStyle(overlay).visibility !== 'hidden'
                        && overlay.contains(input);
                }""",
                selector,
            ))
        return bool(await file_input.evaluate(
            """(input, arg) => {
                if (!input.isConnected) return false;
                const overlay = input.closest(arg.selector);
                const expected = window.__geoToutiaoCapturedOverlays?.get(arg.captureToken);
                return !!overlay && !!expected && overlay === expected
                    && overlay.getClientRects().length > 0
                    && getComputedStyle(overlay).visibility !== 'hidden'
                    && overlay.contains(input);
            }""",
            {"selector": selector, "captureToken": self._capture_token},
        ))

    async def require_active(self) -> None:
        if self.overlay is None or not await self.overlay.is_visible():
            raise PlatformDownError("头条候选上传弹层已变化，已停止预提交测试")
        if not self._baseline_token:
            if await self.page.locator(self.overlay_selector).count() != 1:
                raise PlatformDownError("头条候选上传弹层出现歧义，已停止预提交测试")
            return
        candidates = await self._non_baseline_overlays()
        if len(candidates) != 1:
            raise PlatformDownError("头条候选上传弹层出现歧义，已停止预提交测试")
        if self._capture_token:
            kind = await candidates[0].evaluate(
                _BASELINE_OVERLAY_JS,
                {
                    "mode": "classify",
                    "token": self._baseline_token,
                    "captureToken": self._capture_token,
                },
            )
            if kind != "captured":
                raise PlatformDownError("头条候选上传弹层已变化，已停止预提交测试")

    async def set_file(self, path: str) -> None:
        await self.require_active()
        if self.file_input is None:
            raise PlatformDownError("头条候选上传输入已失效，已停止预提交测试")
        try:
            still_bound = await self._input_belongs_to_overlay(self.file_input)
            if still_bound is not True or await self.page.locator(self.input_selector).count() != 1:
                raise PlatformDownError("头条候选上传输入已变化，已停止预提交测试")
            await self.file_input.set_input_files(path)
        except PlatformDownError:
            raise
        except Exception as exc:
            raise PlatformDownError("头条候选文件选择结果不明，已停止预提交测试") from exc

    async def _preview_state(self) -> tuple[str, str]:
        if self.overlay is None:
            return "lost", ""
        try:
            result = await self.overlay.evaluate(_PREVIEW_JS)
        except Exception:
            return "lost", ""
        if not isinstance(result, dict):
            return "lost", ""
        state = result.get("state")
        source = result.get("src")
        if state == "ready" and isinstance(source, str) and _CDN_RE.search(source):
            return "ready", source
        return state if state in {"waiting", "loading", "ambiguous", "lost"} else "lost", ""

    async def wait_preview(self, timeout: float) -> str:
        deadline = asyncio.get_running_loop().time() + timeout
        while asyncio.get_running_loop().time() < deadline:
            await self.require_active()
            state, source = await self._preview_state()
            if state == "ready":
                return source
            if state not in {"waiting", "loading"}:
                raise PlatformDownError("头条候选上传预览不唯一，已停止预提交测试")
            await asyncio.sleep(0.3)
        raise PlatformDownError("头条候选上传预览未确认，已停止预提交测试")

    async def capture_preview_image(self, expected_source: str) -> bytes | None:
        """Keep one loaded drawer preview in memory for transformed-thumbnail checks."""
        await self.require_active()
        state, source = await self._preview_state()
        if state != "ready" or source != expected_source or self.overlay is None:
            raise PlatformDownError("头条候选上传预览已变化，已停止预提交测试")
        matches = []
        for image in await self.overlay.query_selector_all("img"):
            current = await image.evaluate(
                "im => im.complete && im.naturalWidth > 0 ? "
                "(im.currentSrc || im.src || '') : ''"
            )
            if current == expected_source and await image.is_visible():
                matches.append(image)
        if len(matches) != 1:
            raise PlatformDownError("头条候选上传预览不唯一，已停止预提交测试")
        try:
            return await matches[0].screenshot(timeout=5000)
        except Exception:  # noqa: BLE001 matching URL can still prove identity
            return None

    async def confirm_once(self, expected_source: str) -> None:
        self.failure_category = "overlay_invalid"
        deadline = asyncio.get_running_loop().time() + 8.0
        while asyncio.get_running_loop().time() < deadline:
            await self.require_active()
            state, source = await self._preview_state()
            if state != "ready" or source != expected_source:
                self.failure_category = "preview_changed"
                raise PlatformDownError("头条候选上传预览已变化，已停止预提交测试")
            assert self.overlay is not None
            buttons = await self.overlay.query_selector_all("button,[role='button']")
            matches = []
            for button in buttons:
                if (
                    await button.is_visible()
                    and re.fullmatch(r"确定|确认|完成|插入", (await button.inner_text()).strip())
                ):
                    matches.append(button)
            if len(matches) != 1:
                self.failure_category = "button_ambiguous" if matches else "button_missing"
                raise PlatformDownError("头条候选上传确认按钮不唯一，已停止预提交测试")
            if not await matches[0].is_enabled():
                self.failure_category = "button_disabled"
                await asyncio.sleep(0.2)
                continue
            try:
                await matches[0].click(timeout=5000)
            except Exception as exc:
                self.failure_category = "click_unconfirmed"
                raise PlatformDownError("头条候选上传确认结果不明，已停止预提交测试") from exc
            self.failure_category = ""
            return
        self.failure_category = "button_disabled"
        raise PlatformDownError("头条候选上传确认按钮未就绪，已停止预提交测试")

    async def _active_overlay_count(self) -> int:
        if not self._baseline_token:
            return await self.page.locator(self.overlay_selector).count()
        try:
            return len(await self._non_baseline_overlays())
        except PlatformDownError:
            self.failure_category = "overlay_invalid"
            raise

    async def wait_closed(self, timeout: float) -> None:
        self.failure_category = "overlay_not_closed"
        deadline = asyncio.get_running_loop().time() + timeout
        while asyncio.get_running_loop().time() < deadline:
            if self.overlay is None:
                active_count = await self._active_overlay_count()
                if active_count == 0:
                    self.failure_category = ""
                    return
                self.failure_category = "overlay_replaced"
                raise PlatformDownError("头条候选上传弹层发生替换，已停止预提交测试")
            visible = await self.overlay.is_visible()
            active_count = await self._active_overlay_count()
            if (not visible and active_count > 0) or (visible and active_count == 0):
                visible = await self.overlay.is_visible()
                active_count = await self._active_overlay_count()
            if not visible:
                if active_count == 0:
                    self.failure_category = ""
                    return
                self.failure_category = "overlay_replaced"
                raise PlatformDownError("头条候选上传弹层发生替换，已停止预提交测试")
            if active_count != 1:
                self.failure_category = "overlay_ambiguous"
                raise PlatformDownError("头条候选上传弹层出现歧义，已停止预提交测试")
            await asyncio.sleep(0.2)
        raise PlatformDownError("头条候选上传确认后弹层未关闭，已停止预提交测试")
