"""测评执行期的图片验证码识别与页面操作。

只有可见、可定位的形态才自动操作。识别失败或平台未放行时返回稳定原因，
由 RuleProber 保持发送状态并结束本次查询；本模块绝不发送测评问题。
"""

from __future__ import annotations

import asyncio
import struct
from dataclasses import dataclass, field

from . import captcha_vision, common
from .rule import CaptchaConfig, CaptchaStrategy


@dataclass
class CaptchaAttempt:
    passed: bool = False
    reason: str = "captcha_unsupported"
    trace: dict = field(default_factory=dict)


_BUILTIN_STRATEGIES = (
    # 与已验收的百家号旋转验证码 DOM 一致；只在元素可见时匹配。
    CaptchaStrategy(
        kind="rotate", image_selector=".passMod_spin-context",
        handle_selector=".passMod_slide-btn",
    ),
    # 与腾讯 TCaptcha 的真站滑块 DOM 一致，其他页面不依赖类名猜测。
    CaptchaStrategy(
        kind="slider", frame_url_contains="captcha",
        image_selector="#slideBg, .tc-bg-img, .slideBg",
        handle_selector=".tc-fg-item.tc-slider-normal, #verifyBtn, .tc-verify-button",
        track_selector="#tcImgArea, .tc-imgarea, .tc-verify-button-wrap",
    ),
)


def _png_size(data: bytes) -> tuple[int, int]:
    if len(data) < 24 or data[:8] != b"\x89PNG\r\n\x1a\n":
        return 0, 0
    return struct.unpack(">II", data[16:24])


async def _visible(scope, selector: str):
    if not selector:
        return None
    try:
        for part in selector.split(","):
            el = await scope.query_selector(part.strip())
            if el is not None and await el.is_visible():
                return el
    except Exception:  # noqa: BLE001 页面改版或 frame 已关闭
        return None
    return None


async def _scope_visible(page, scope) -> bool:
    if scope is page:
        return True
    try:
        element = await scope.frame_element()
        return await element.is_visible()
    except Exception:  # noqa: BLE001
        return False


async def _profile_match(page, profile: CaptchaStrategy):
    if profile.kind not in {"slider", "rotate", "click", "char"} or not profile.image_selector:
        return None
    scopes = [page, *list(getattr(page, "frames", []) or [])]
    for scope in scopes:
        if scope is not page:
            try:
                if profile.frame_url_contains and profile.frame_url_contains.lower() not in scope.url.lower():
                    continue
            except Exception:  # noqa: BLE001
                continue
        elif profile.frame_url_contains:
            continue
        if not await _scope_visible(page, scope):
            continue
        image = await _visible(scope, profile.image_selector)
        if image is None:
            continue
        if profile.kind in {"slider", "rotate"} and await _visible(scope, profile.handle_selector) is None:
            continue
        if profile.kind == "char" and await _visible(scope, profile.answer_selector) is None:
            continue
        return scope, image
    return None


async def _known_grid_visible(page) -> bool:
    frame = captcha_vision._find_captcha_frame(page)
    if frame is None or not await _scope_visible(page, frame):
        return False
    return len(await captcha_vision._collect_cells(frame)) == 9 and await captcha_vision._drop_box(frame) is not None


async def visible(page, cfg: CaptchaConfig) -> bool:
    if await common.detect_captcha(page, cfg) or await _known_grid_visible(page):
        return True
    for profile in [*cfg.strategies, *_BUILTIN_STRATEGIES]:
        if await _profile_match(page, profile):
            return True
    return False


def _vision_reason(trace: dict, solve) -> str:
    reason = trace.get("reason")
    phase = trace.get("phase")
    if reason == "solver_not_configured":
        return "captcha_solver_unavailable"
    if phase == "vision_request":
        return getattr(solve, "failure_reason", "") or "captcha_recognition_failed"
    if reason == "challenge_still_visible":
        return "captcha_not_cleared"
    if phase in {"drag", "submit", "verify"}:
        return "captcha_action_failed"
    return "captcha_unsupported"


async def _local_text(image: bytes) -> str:
    try:
        import ddddocr  # noqa: PLC0415 图形运行时只在需要时加载

        ocr = await asyncio.to_thread(ddddocr.DdddOcr, show_ad=False)
        return str(await asyncio.to_thread(ocr.classification, image)).strip()
    except Exception:  # noqa: BLE001
        return ""


async def _attempt_profile(page, scope, image_el, profile: CaptchaStrategy, vendor_solve, cfg: CaptchaConfig) -> CaptchaAttempt:
    trace = {"kind": profile.kind, "phase": "recognition"}
    try:
        image = await image_el.screenshot(type="png")
        image_width, image_height = _png_size(image)
        image_box = await image_el.bounding_box()
        if not image or not image_width or not image_height or not image_box:
            return CaptchaAttempt(reason="captcha_action_failed", trace=trace)
        result = None
        if profile.kind == "char" and profile.type_code == 0:
            result = {"text": await _local_text(image)}
        elif vendor_solve is not None:
            prompt = await _visible(scope, profile.prompt_selector)
            ques = (await prompt.inner_text()).strip() if prompt is not None else ""
            sub_el = await _visible(scope, profile.sub_image_selector)
            sub_image = await sub_el.screenshot(type="png") if sub_el is not None else None
            result = await vendor_solve(
                image, profile.kind, sub_image=sub_image, ques=ques,
                circular=profile.kind == "rotate", type_code=profile.type_code,
            )
        else:
            return CaptchaAttempt(reason="captcha_solver_unavailable", trace=trace)
        if not isinstance(result, dict):
            return CaptchaAttempt(
                reason=getattr(vendor_solve, "failure_reason", "") or "captcha_recognition_failed", trace=trace
            )

        trace["phase"] = "action"
        if profile.kind == "slider" or profile.kind == "rotate":
            handle = await _visible(scope, profile.handle_selector)
            track = await _visible(scope, profile.track_selector) if profile.track_selector else None
            handle_box = await handle.bounding_box() if handle is not None else None
            track_box = await track.bounding_box() if track is not None else None
            if track_box is None and handle is not None:
                track_box = await handle.evaluate("el => { const r = el.parentElement?.getBoundingClientRect(); return r ? {x:r.x,y:r.y,width:r.width,height:r.height} : null }")
            if not handle_box or not track_box:
                return CaptchaAttempt(reason="captcha_action_failed", trace=trace)
            max_drag = max(0.0, float(track_box["width"]) - float(handle_box["width"]))
            if profile.kind == "slider":
                distance = result.get("distance")
                drag_px = float(distance) * float(image_box["width"]) / image_width if distance is not None else 0
            else:
                angle = result.get("angle")
                drag_px = float(angle) / 360.0 * max_drag if angle is not None else 0
            if not 0 < drag_px <= max_drag:
                return CaptchaAttempt(reason="captcha_recognition_failed", trace=trace)
            sx, sy = captcha_vision._center(handle_box)
            await captcha_vision._human_drag(page, sx, sy, sx + drag_px, sy)
        elif profile.kind == "click":
            points = result.get("points")
            if not isinstance(points, list) or not points:
                return CaptchaAttempt(reason="captcha_recognition_failed", trace=trace)
            for point in points[:6]:
                x = float(point["x"]) * image_box["width"] / image_width + image_box["x"]
                y = float(point["y"]) * image_box["height"] / image_height + image_box["y"]
                if not (image_box["x"] <= x <= image_box["x"] + image_box["width"] and
                        image_box["y"] <= y <= image_box["y"] + image_box["height"]):
                    return CaptchaAttempt(reason="captcha_recognition_failed", trace=trace)
                await page.mouse.click(x, y)
        else:
            answer = await _visible(scope, profile.answer_selector)
            value = str(result.get("text") or "").strip()
            if answer is None or not value:
                return CaptchaAttempt(reason="captcha_recognition_failed", trace=trace)
            await answer.fill(value)

        submit = await _visible(scope, profile.submit_selector)
        if submit is not None:
            await submit.click()
        trace["phase"] = "verify"
        await asyncio.sleep(1.2)
        if await visible(page, cfg):
            return CaptchaAttempt(reason="captcha_not_cleared", trace=trace)
        return CaptchaAttempt(passed=True, reason="", trace=trace)
    except Exception:  # noqa: BLE001 页面变化或浏览器操作失败，不外泄 DOM/图片
        return CaptchaAttempt(reason="captcha_action_failed", trace=trace)


async def try_pass(page, cfg: CaptchaConfig, vision_solve, vendor_solve) -> CaptchaAttempt:
    if await _known_grid_visible(page):
        trace: dict = {"kind": "grid_drag"}
        if vision_solve is None:
            return CaptchaAttempt(reason="captcha_solver_unavailable", trace=trace)
        passed = await captcha_vision.try_pass_grid_captcha(page, solve=vision_solve, captcha_cfg=cfg, trace=trace)
        return CaptchaAttempt(passed=passed, reason="" if passed else _vision_reason(trace, vision_solve), trace=trace)
    for profile in [*cfg.strategies, *_BUILTIN_STRATEGIES]:
        matched = await _profile_match(page, profile)
        if matched:
            scope, image = matched
            return await _attempt_profile(page, scope, image, profile, vendor_solve, cfg)
    return CaptchaAttempt(reason="captcha_unsupported", trace={"kind": "unknown"})
