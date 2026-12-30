"""九宫格「按描述多选 + 拖拽」验证码(字节 semantic_reasoning / 豆包 verifycenter)的执行层。

识别交多模态模型(Go /internal/captcha/vision-solve),本模块负责把匹配图片拖到投放区并复验。
任何异常都返回 False,由上层回落人工;trace 保留模型实际输入和逐次拖动现场,用于区分识别与执行失败。
"""

from __future__ import annotations

import asyncio
import random

from ..logging import get_logger
from . import common

_log = get_logger("prober.captcha_vision")

_FRAME_URL_HINTS = ("verifycenter/captcha", "rmc.bytedance.com", "/captcha/v2")

# 已按真站 iframe DOM 校准(debug 包 metric-debug-2995 captcha_frame_0.html)。
_SEL_GRID = ".img-container"
_SEL_CELL = ".img-container .canvas-container"
_SEL_DROP = ".drag-area"
_SEL_SUBMIT = ".vc-captcha-verify-pc-button"
_SEL_TITLE = ".captcha_verify_bar--title"
_SEL_DESC = ".desc"

# 页面结构改版时的几何兜底(占验证码 iframe 外接框比例)。
_GRID_TOP, _GRID_BOTTOM, _GRID_LEFT, _GRID_RIGHT = 0.22, 0.68, 0.03, 0.97
_GRID_COLS, _GRID_ROWS = 3, 3
_DROP_X, _DROP_Y = 0.50, 0.82


def _looks_like_captcha_frame(url: str) -> bool:
    u = (url or "").lower()
    return any(h in u for h in _FRAME_URL_HINTS)


def _find_captcha_frame(page):
    try:
        for fr in page.frames:
            try:
                if _looks_like_captcha_frame(fr.url):
                    return fr
            except Exception:  # noqa: BLE001
                continue
    except Exception:  # noqa: BLE001
        pass
    return None


async def _box_of(el) -> "dict | None":
    try:
        box = await el.bounding_box()
        if box and box["width"] > 0 and box["height"] > 0:
            return box
    except Exception:  # noqa: BLE001
        pass
    return None


def _center(box) -> tuple[float, float]:
    return box["x"] + box["width"] / 2, box["y"] + box["height"] / 2


async def _collect_cells(frame) -> list[dict]:
    """收集恰好 9 个可见格子,按页面几何位置排序成 1..9,避免依赖 DOM 顺序。"""
    items: list[dict] = []
    try:
        els = await frame.query_selector_all(_SEL_CELL)
        for dom_index, el in enumerate(els):
            box = await _box_of(el)
            if box is None:
                continue
            try:
                if not await el.is_visible():
                    continue
            except Exception:  # noqa: BLE001
                continue
            items.append({"element": el, "dom_index": dom_index, "box": box})
    except Exception:  # noqa: BLE001
        return []
    if len(items) != _GRID_COLS * _GRID_ROWS:
        return []
    items.sort(key=lambda item: (item["box"]["y"] + item["box"]["height"] / 2,
                                 item["box"]["x"] + item["box"]["width"] / 2))
    rows = [items[i:i + _GRID_COLS] for i in range(0, len(items), _GRID_COLS)]
    ordered = [item for row in rows for item in sorted(row, key=lambda item: item["box"]["x"])]
    return ordered


async def _drop_box(frame) -> "dict | None":
    try:
        el = await frame.query_selector(_SEL_DROP)
        if el is not None and await el.is_visible():
            return await _box_of(el)
    except Exception:  # noqa: BLE001
        pass
    return None


async def _grid_shot(page, frame) -> tuple["bytes | None", str]:
    """返回模型实际输入图及来源;只有 grid 是高置信输入,frame/page 仅保留诊断。"""
    try:
        el = await frame.query_selector(_SEL_GRID)
        if el is not None and await el.is_visible():
            shot = await el.screenshot(type="png")
            if shot:
                return shot, "grid"
    except Exception:  # noqa: BLE001
        pass
    try:
        fel = await frame.frame_element()
        shot = await fel.screenshot(type="png")
        if shot:
            return shot, "frame"
    except Exception:  # noqa: BLE001
        pass
    try:
        return await common.screenshot_full_page(page), "page"
    except Exception:  # noqa: BLE001
        return None, "none"


async def _criterion(frame) -> tuple[str, str]:
    # The title often says only "拖动图片完成验证"; the category lives in .desc.
    for sel in (_SEL_DESC, _SEL_TITLE):
        try:
            el = await frame.query_selector(sel)
            if el is not None:
                txt = (await el.inner_text()).replace("\xa0", " ").strip()
                if txt:
                    return txt, sel
        except Exception:  # noqa: BLE001
            continue
    try:
        text = (await frame.inner_text("body")).strip()[:200]
        if text:
            return text, "body"
    except Exception:  # noqa: BLE001
        pass
    return "请选择所有符合题目描述的图片", "fallback"


async def _grid_box(page, frame):
    try:
        el = await frame.frame_element()
        box = await _box_of(el)
        if box and box["width"] > 60:
            return box
    except Exception:  # noqa: BLE001
        pass
    for sel in ('iframe[src*="verifycenter"]', '[id*="captcha"]'):
        try:
            el = await page.query_selector(sel)
            if el is not None:
                box = await _box_of(el)
                if box and box["width"] > 60:
                    return box
        except Exception:  # noqa: BLE001
            continue
    return None


def _geo_points(box) -> tuple[list[tuple[float, float]], tuple[float, float]]:
    pts = []
    gx = box["x"] + box["width"] * _GRID_LEFT
    gw = box["width"] * (_GRID_RIGHT - _GRID_LEFT)
    gy = box["y"] + box["height"] * _GRID_TOP
    gh = box["height"] * (_GRID_BOTTOM - _GRID_TOP)
    for idx in range(_GRID_COLS * _GRID_ROWS):
        row, col = divmod(idx, _GRID_COLS)
        pts.append((gx + gw * (col + 0.5) / _GRID_COLS, gy + gh * (row + 0.5) / _GRID_ROWS))
    return pts, (box["x"] + box["width"] * _DROP_X, box["y"] + box["height"] * _DROP_Y)


async def _frame_shot(frame) -> "bytes | None":
    try:
        fel = await frame.frame_element()
        return await fel.screenshot(type="png")
    except Exception:  # noqa: BLE001
        return None


async def _submit_state(frame) -> dict:
    state = {"found": False, "enabled": False, "class": "", "disabled": None, "aria_disabled": ""}
    try:
        el = await frame.query_selector(_SEL_SUBMIT)
        if el is None or not await el.is_visible():
            return state
        cls = (await el.get_attribute("class")) or ""
        disabled = await el.get_attribute("disabled")
        aria_disabled = (await el.get_attribute("aria-disabled")) or ""
        state.update(
            {
                "found": True,
                "class": cls,
                "disabled": disabled,
                "aria_disabled": aria_disabled,
                "enabled": "disable" not in cls and disabled is None and aria_disabled.lower() != "true",
            }
        )
    except Exception as exc:  # noqa: BLE001
        state["error"] = str(exc)
    return state


async def _drop_state(frame) -> dict:
    state = {"found": False, "child_count": 0, "text": "", "class": ""}
    try:
        el = await frame.query_selector(_SEL_DROP)
        if el is None or not await el.is_visible():
            return state
        state.update(
            {
                "found": True,
                "child_count": await el.eval_on_selector_all(":scope > *", "els => els.length"),
                "text": ((await el.inner_text()) or "").strip()[:120],
                "class": (await el.get_attribute("class")) or "",
            }
        )
    except Exception as exc:  # noqa: BLE001
        state["error"] = str(exc)
    return state


async def _human_drag(page, sx: float, sy: float, dx: float, dy: float) -> None:
    """CDP 鼠标拖拽;仅模拟页面交互,不保证通过服务端行为风控。"""
    await page.mouse.move(sx, sy, steps=8)
    await asyncio.sleep(0.15 + random.random() * 0.2)
    await page.mouse.down()
    await asyncio.sleep(0.08 + random.random() * 0.12)
    steps = 22 + random.randint(0, 14)
    for i in range(1, steps + 1):
        t = i / steps
        ease = t * t * (3 - 2 * t)
        await page.mouse.move(
            sx + (dx - sx) * ease + random.uniform(-2.5, 2.5),
            sy + (dy - sy) * ease + random.uniform(-2.0, 2.0),
        )
        await asyncio.sleep(0.008 + random.random() * 0.02)
    await page.mouse.move(dx, dy, steps=3)
    await asyncio.sleep(0.08 + random.random() * 0.12)
    await page.mouse.up()
    await asyncio.sleep(0.5 + random.random() * 0.3)


async def _click_submit(frame) -> dict:
    """每轮重查按钮,避免 React 替换节点后旧句柄把 detached 误判成 enabled。"""
    result = {"found": False, "enabled": False, "clicked": False}
    for _ in range(12):
        state = await _submit_state(frame)
        result.update(state)
        if state.get("enabled"):
            try:
                el = await frame.query_selector(_SEL_SUBMIT)
                if el is None:
                    result["error"] = "submit disappeared before click"
                    return result
                await el.click()
                result["clicked"] = True
            except Exception as exc:  # noqa: BLE001
                result["error"] = str(exc)
            return result
        await asyncio.sleep(0.2)
    return result


async def _captcha_frame_visible(page) -> bool:
    frame = _find_captcha_frame(page)
    if frame is None:
        return False
    try:
        fel = await frame.frame_element()
        return await fel.is_visible()
    except Exception:  # noqa: BLE001
        return True


async def _confirm_passed(page, captcha_cfg) -> bool:
    """连续三次看不到可见 challenge frame 且顶层检测也消失才判通过。"""
    for _ in range(3):
        if await _captcha_frame_visible(page) or await common.detect_captcha(page, captcha_cfg):
            return False
        await asyncio.sleep(0.4)
    return True


def _fail(trace: "dict | None", phase: str, reason: str) -> bool:
    if trace is not None:
        trace["phase"] = phase
        trace["reason"] = reason
        trace["passed"] = False
    return False


async def try_pass_grid_captcha(
    page, *, solve, captcha_cfg, description_hint: str = "", trace: "dict | None" = None
) -> bool:
    """截图→识别→逐格拖动→提交→复验;返回 True 仅表示验证码已连续消失。"""
    if solve is None:
        return _fail(trace, "vision_request", "solver_not_configured")
    try:
        if trace is not None:
            trace.update(phase="frame_lookup", reason="", passed=False)
        frame = _find_captcha_frame(page)
        if frame is None:
            return _fail(trace, "frame_lookup", "frame_not_found")
        if trace is not None:
            trace["frame_url"] = frame.url

        cells_info = await _collect_cells(frame)
        drop_box = await _drop_box(frame)
        located_by_element = len(cells_info) == 9 and drop_box is not None
        geo_points: list[tuple[float, float]] = []
        geo_drop: tuple[float, float] | None = None
        if not located_by_element:
            box = await _grid_box(page, frame)
            if box is None:
                return _fail(trace, "grid_wait", "grid_or_drop_not_found")
            geo_points, geo_drop = _geo_points(box)
        if trace is not None:
            trace["located_by_element"] = located_by_element
            trace["cell_count"] = len(cells_info) if located_by_element else len(geo_points)
            trace["cell_map"] = [
                {"visual_index": i + 1, "dom_index": item["dom_index"], "box": item["box"]}
                for i, item in enumerate(cells_info)
            ]

        shot, shot_source = await _grid_shot(page, frame)
        if trace is not None:
            trace["shot_source"] = shot_source
            if shot:
                trace["vision_input_png"] = shot
        if not shot:
            return _fail(trace, "grid_wait", "vision_input_capture_failed")
        if shot_source != "grid":
            return _fail(trace, "grid_wait", f"unsafe_shot_source_{shot_source}")

        description, criterion_selector = await _criterion(frame)
        if description_hint:
            description, criterion_selector = description_hint, "hint"
        if trace is not None:
            trace["criterion"] = description[:200]
            trace["criterion_selector"] = criterion_selector
            trace["phase"] = "vision_request"
        model_cells = await solve(shot, description, cell_count=9)
        if trace is not None:
            trace["model_cells"] = model_cells
        if model_cells is None:
            return _fail(trace, "vision_request", "vision_request_or_parse_failed")
        if not model_cells:
            return _fail(trace, "vision_request", "vision_empty")
        if any(type(c) is not int or c < 1 or c > 9 for c in model_cells):
            return _fail(trace, "vision_request", "invalid_model_cells")

        if trace is not None:
            trace["before_drag_png"] = await _frame_shot(frame)
            trace["drag_attempts"] = []
            trace["phase"] = "drag"
        for order, cell in enumerate(model_cells, 1):
            before_drop = await _drop_state(frame)
            before_submit = await _submit_state(frame)
            if located_by_element:
                source_box = await _box_of(cells_info[cell - 1]["element"])
                current_drop_box = await _drop_box(frame)
                if source_box is None:
                    return _fail(trace, "drag", f"cell_{cell}_detached")
                if current_drop_box is None:
                    return _fail(trace, "drag", "drop_detached")
                sx, sy = _center(source_box)
                dx, dy = _center(current_drop_box)
            else:
                sx, sy = geo_points[cell - 1]
                dx, dy = geo_drop  # type: ignore[misc]
                source_box = {"x": sx, "y": sy, "width": 0, "height": 0}
                current_drop_box = {"x": dx, "y": dy, "width": 0, "height": 0}
            await _human_drag(page, sx, sy, dx, dy)
            after_drop = await _drop_state(frame)
            after_submit = await _submit_state(frame)
            if trace is not None:
                trace["drag_attempts"].append(
                    {
                        "order": order,
                        "cell": cell,
                        "source_box": source_box,
                        "drop_box": current_drop_box,
                        "drop_before": before_drop,
                        "drop_after": after_drop,
                        "submit_before": before_submit,
                        "submit_after": after_submit,
                    }
                )
                snap = await _frame_shot(frame)
                if snap:
                    trace[f"drag_{order:02d}_png"] = snap

        if trace is not None:
            trace["after_drag_png"] = await _frame_shot(frame)
            trace["phase"] = "submit"
        submit = await _click_submit(frame)
        if trace is not None:
            trace["submit"] = submit
            trace["submit_enabled"] = bool(submit.get("enabled"))
        if not submit.get("found"):
            return _fail(trace, "submit", "submit_not_found")
        if not submit.get("enabled"):
            return _fail(trace, "submit", "submit_still_disabled")
        if not submit.get("clicked"):
            return _fail(trace, "submit", "submit_click_failed")

        await asyncio.sleep(1.5)
        passed = await _confirm_passed(page, captcha_cfg)
        if trace is not None:
            trace["phase"] = "verify"
            trace["passed"] = passed
            trace["reason"] = "pass_confirmed" if passed else "challenge_still_visible"
        if not passed:
            return False
        _log.info("captcha vision: 验证码已连续消失,判为通过")
        return True
    except Exception as exc:  # noqa: BLE001
        if trace is not None:
            trace["phase"] = trace.get("phase") or "unknown"
            trace["reason"] = "exception"
            trace["error"] = str(exc)
            trace["passed"] = False
        _log.warning("captcha vision 执行异常,回落人工", extra={"fields": {"err": str(exc)}})
        return False
