from __future__ import annotations

import asyncio
import io
import logging
import re
import time
from collections import deque
from difflib import SequenceMatcher
from typing import TYPE_CHECKING, Any

from .db import DEFAULT_OCR_REGION, Database, now_iso

if TYPE_CHECKING:
    from .engine import BroadcastEngine

logger = logging.getLogger("danmaku_ocr")

# Noise / system message patterns that must never trigger replies
_NOISE_PATTERNS = (
    "欢迎来到直播间",
    "系统提示",
    "绿色直播",
    "严禁",
    "禁止",
    "未成年",
    "理性消费",
    "点亮了",
    "赞了主播",
    "关注了主播",
    "关注了直播间",
    "分享了直播间",
    "正在去购买",
    "刚下单",
    "送出了",
    "送出",
    "为主播点赞",
    "主播已开启",
    "已置顶",
    "本直播间",
    "抖音安全",
    "平台倡导",
)

_JOIN_RE = re.compile(r"^(.{1,18}?)\s*(?:来了|进入直播间|加入了直播间|进入)$")
_COMMENT_RE = re.compile(r"^([^:：]{1,18})[:：]\s*(.+)$")
_TIME_ONLY_RE = re.compile(r"^\d{1,2}[:：]\d{2}(?:[:：]\d{2})?$")
_PUNCT_STRIP_RE = re.compile(r"[\s`~!@#$%^&*()\-_=+\[\]{}\\|;:'\",.<>/?，。！？、；：“”‘’（）【】《》~～…·]+")


def check_ocr_environment() -> dict[str, Any]:
    """Check cross-platform OCR runtime dependencies without initializing heavy ONNX sessions."""
    mss_ok = False
    pil_ok = False
    rapid_ok = False
    errors: list[str] = []

    try:
        import mss  # noqa: F401

        mss_ok = True
    except Exception as exc:
        errors.append(f"mss 不可用: {exc}")

    try:
        from PIL import Image  # noqa: F401

        pil_ok = True
    except Exception as exc:
        errors.append(f"Pillow 不可用: {exc}")

    try:
        import rapidocr_onnxruntime  # noqa: F401

        rapid_ok = True
    except Exception as exc:
        errors.append(f"rapidocr-onnxruntime 不可用: {exc}")

    return {
        "ready": mss_ok and pil_ok and rapid_ok,
        "mss_available": mss_ok,
        "pillow_available": pil_ok,
        "rapidocr_available": rapid_ok,
        "error": "; ".join(errors),
    }


def normalize_ocr_line(text: str) -> str:
    """Strip punctuation & whitespace for fuzzy OCR deduplication."""
    return _PUNCT_STRIP_RE.sub("", (text or "").strip()).lower()


def classify_danmaku_line(raw_line: str) -> dict[str, str] | None:
    """
    Parse a single OCR line from a live chat panel into structured event:
      - {"type": "join", "nickname": ..., "raw": ...}
      - {"type": "comment", "nickname": ..., "content": ..., "raw": ...}
      - None if noise/system message/unrecognized
    """
    line = re.sub(r"\s+", " ", (raw_line or "").strip())
    if len(line) < 2:
        return None

    # Ignore pure timestamps or numeric counters
    if _TIME_ONLY_RE.match(line) or line.isdigit():
        return None

    for noise in _NOISE_PATTERNS:
        if noise in line:
            return None

    # 1. Comment line: `昵称: 内容` or `昵称：内容`
    m_comment = _COMMENT_RE.match(line)
    if m_comment:
        nick = m_comment.group(1).strip(" @#[]【】")
        content = m_comment.group(2).strip()
        if not nick or not content or len(content) < 1:
            return None
        if nick.isdigit() or nick in ("系统", "公告", "通知", "提示", "主播"):
            return None
        for noise in _NOISE_PATTERNS:
            if noise in content:
                return None
        return {
            "type": "comment",
            "nickname": nick[:20],
            "content": content[:200],
            "raw": line,
        }

    # 2. Viewer join line: `小明 来了` / `小红进入直播间` / `大强加入了直播间`
    m_join = _JOIN_RE.match(line)
    if m_join:
        nick = m_join.group(1).strip(" @#[]【】")
        if not nick or nick.isdigit() or nick in ("欢迎", "主播", "系统", "大家", "朋友们"):
            return None
        return {
            "type": "join",
            "nickname": nick[:18],
            "raw": line,
        }

    return None


class OcrIncrementalTracker:
    """
    Sliding-window incremental line deduplicator for scrolling live chat panels:
      - First frame populates baseline silently (returns empty list so old chat never fires replies)
      - Subsequent frames suppress exact & punctuation-stripped fuzzy duplicates
    """

    def __init__(self, maxlen: int = 240, fuzzy_threshold: float = 0.88) -> None:
        self.maxlen = maxlen
        self.fuzzy_threshold = fuzzy_threshold
        self.baseline_initialized: bool = False
        self._window: deque[str] = deque(maxlen=maxlen)
        self._window_set: set[str] = set()

    def reset(self) -> None:
        self.baseline_initialized = False
        self._window.clear()
        self._window_set.clear()

    def _remember(self, norm: str) -> None:
        if norm in self._window_set:
            return
        if len(self._window) == self.maxlen:
            oldest = self._window.popleft()
            self._window_set.discard(oldest)
        self._window.append(norm)
        self._window_set.add(norm)

    def _is_duplicate(self, norm: str) -> bool:
        if norm in self._window_set:
            return True
        n_len = len(norm)
        if n_len < 4:
            return False
        # Compare against recent lines for single-char OCR jitter
        for prev in reversed(self._window):
            if abs(len(prev) - n_len) > 2:
                continue
            if SequenceMatcher(None, norm, prev).ratio() >= self.fuzzy_threshold:
                return True
        return False

    def feed_frame(self, lines: list[str]) -> list[str]:
        cleaned = [ln.strip() for ln in lines if ln and ln.strip()]
        if not self.baseline_initialized:
            for ln in cleaned:
                norm = normalize_ocr_line(ln)
                if norm:
                    self._remember(norm)
            self.baseline_initialized = True
            return []

        fresh: list[str] = []
        for ln in cleaned:
            norm = normalize_ocr_line(ln)
            if not norm:
                continue
            if self._is_duplicate(norm):
                continue
            self._remember(norm)
            fresh.append(ln)
        return fresh


def validate_ocr_region(region: dict[str, Any]) -> dict[str, int]:
    """
    Validate & normalize OCR capture region.
    Explicitly permits negative `left` and `top` coordinates for secondary monitors
    positioned to the left or above the primary display.
    """
    merged = dict(DEFAULT_OCR_REGION)
    if region:
        merged.update({k: v for k, v in region.items() if v is not None})

    try:
        monitor = int(merged.get("monitor", 1))
        left = int(merged.get("left", 40))
        top = int(merged.get("top", 420))
        width = int(merged.get("width", 360))
        height = int(merged.get("height", 340))
        interval_ms = int(merged.get("interval_ms", 1200))
    except (TypeError, ValueError) as exc:
        raise ValueError(f"OCR 区域坐标必须为整数：{exc}") from exc

    if monitor < 0 or monitor > 16:
        raise ValueError("显示器编号范围应为 0~16")
    if left < -16000 or left > 16000 or top < -16000 or top > 16000:
        raise ValueError("屏幕坐标超出合理范围（-16000 ~ 16000）")
    if width < 20 or width > 7680:
        raise ValueError("框选宽度需在 20 ~ 7680 像素之间")
    if height < 20 or height > 4320:
        raise ValueError("框选高度需在 20 ~ 4320 像素之间")
    if interval_ms < 400 or interval_ms > 10000:
        raise ValueError("采样间隔需在 400 ~ 10000 毫秒之间")

    return {
        "monitor": monitor,
        "left": left,
        "top": top,
        "width": width,
        "height": height,
        "interval_ms": interval_ms,
    }


def _list_monitors_sync() -> list[dict[str, Any]]:
    import mss

    # Always create a fresh mss() instance inside the worker thread (Windows GDI safety)
    with mss.mss() as sct:
        monitors: list[dict[str, Any]] = []
        for idx, m in enumerate(sct.monitors):
            if idx == 0:
                label = f"全部屏幕合并 ({m['width']}×{m['height']})"
            elif idx == 1:
                label = f"主屏幕 #{idx} ({m['width']}×{m['height']}, 起点 {m['left']},{m['top']})"
            else:
                label = f"副屏幕 #{idx} ({m['width']}×{m['height']}, 起点 {m['left']},{m['top']})"
            monitors.append(
                {
                    "index": idx,
                    "label": label,
                    "left": int(m["left"]),
                    "top": int(m["top"]),
                    "width": int(m["width"]),
                    "height": int(m["height"]),
                    "is_primary": idx == 1,
                }
            )
        return monitors


def _grab_png_sync(bbox: dict[str, int]) -> tuple[bytes, int, int]:
    import mss
    from PIL import Image

    with mss.mss() as sct:
        shot = sct.grab(bbox)
        img = Image.frombytes("RGB", shot.size, shot.rgb)
        buf = io.BytesIO()
        img.save(buf, format="PNG")
        return buf.getvalue(), img.width, img.height


def _grab_monitor_png_sync(monitor_index: int) -> tuple[bytes, dict[str, int]]:
    import mss
    from PIL import Image

    with mss.mss() as sct:
        idx = monitor_index
        if idx < 0 or idx >= len(sct.monitors):
            idx = 1 if len(sct.monitors) > 1 else 0
        mon = sct.monitors[idx]
        bbox = {
            "left": int(mon["left"]),
            "top": int(mon["top"]),
            "width": int(mon["width"]),
            "height": int(mon["height"]),
        }
        shot = sct.grab(bbox)
        img = Image.frombytes("RGB", shot.size, shot.rgb)
        buf = io.BytesIO()
        img.save(buf, format="PNG")
        meta = {
            "monitor": idx,
            "left": bbox["left"],
            "top": bbox["top"],
            "width": bbox["width"],
            "height": bbox["height"],
            "image_width": img.width,
            "image_height": img.height,
        }
        return buf.getvalue(), meta


def _grab_rgb_array_sync(region: dict[str, int]) -> Any:
    import mss
    import numpy as np

    bbox = {
        "left": region["left"],
        "top": region["top"],
        "width": region["width"],
        "height": region["height"],
    }
    with mss.mss() as sct:
        shot = sct.grab(bbox)
        # Convert BGRA -> RGB numpy array for RapidOCR
        arr = np.asarray(shot, dtype=np.uint8)
        return arr[:, :, :3][:, :, ::-1].copy()


class DanmakuOcrCollector:
    """
    Cross-platform (Windows + macOS) screen region OCR collector for live chat panels.
    - Lazy-loads `RapidOCR` in a background thread (never blocks FastAPI startup or 20ms audio frames)
    - Uses per-call `with mss.mss() as sct:` to avoid Windows GDI cross-thread failures
    """

    def __init__(self, db: Database, engine: BroadcastEngine) -> None:
        self.db = db
        self.engine = engine
        self.running: bool = False
        self.last_error: str = ""
        self.last_frame_at: str = ""
        self.last_elapsed_ms: int = 0
        self.frames_processed: int = 0
        self.events_dispatched: int = 0
        self.recent_lines: deque[dict[str, Any]] = deque(maxlen=40)

        self._ocr_engine: Any = None
        self._tracker = OcrIncrementalTracker()
        self._task: asyncio.Task[None] | None = None

    def _get_or_init_ocr_sync(self) -> Any:
        if self._ocr_engine is None:
            from rapidocr_onnxruntime import RapidOCR  # type: ignore[import-untyped]

            self._ocr_engine = RapidOCR()
        return self._ocr_engine

    def _capture_and_recognize_sync(self, region: dict[str, int]) -> tuple[list[str], int]:
        t0 = time.monotonic()
        img_rgb = _grab_rgb_array_sync(region)
        ocr = self._get_or_init_ocr_sync()
        result, _elapse = ocr(img_rgb)
        lines: list[str] = []
        if result:
            # Sort top-to-bottom by bounding box Y coordinate for natural reading order
            def _sort_key(item: Any) -> tuple[float, float]:
                try:
                    box = item[0]
                    return (float(box[0][1]), float(box[0][0]))
                except Exception:
                    return (0.0, 0.0)

            for item in sorted(result, key=_sort_key):
                if len(item) >= 2:
                    text = str(item[1]).strip()
                    score = float(item[2]) if len(item) >= 3 and item[2] is not None else 1.0
                    if text and score >= 0.45:
                        lines.append(text)
        elapsed_ms = int((time.monotonic() - t0) * 1000)
        return lines, elapsed_ms

    def get_config(self) -> dict[str, int]:
        settings = self.db.get_settings()
        raw = settings.get("ocr_region") or DEFAULT_OCR_REGION
        try:
            return validate_ocr_region(raw)
        except ValueError:
            return dict(DEFAULT_OCR_REGION)

    def update_config(self, patch: dict[str, Any]) -> dict[str, int]:
        current = self.get_config()
        current.update({k: v for k, v in patch.items() if v is not None})
        validated = validate_ocr_region(current)
        self.db.update_settings({"ocr_region": validated})
        # Reset baseline when capture coordinates change so new area doesn't flood replies
        self._tracker.reset()
        return validated

    async def list_monitors(self) -> list[dict[str, Any]]:
        env = check_ocr_environment()
        if not env["mss_available"]:
            raise RuntimeError(f"无法枚举显示器：{env['error']}")
        return await asyncio.to_thread(_list_monitors_sync)

    async def capture_monitor_png(self, monitor_index: int = 1) -> tuple[bytes, dict[str, int]]:
        env = check_ocr_environment()
        if not (env["mss_available"] and env["pillow_available"]):
            raise RuntimeError(f"截屏依赖未就绪：{env['error']}")
        return await asyncio.to_thread(_grab_monitor_png_sync, monitor_index)

    async def capture_region_png(self, region: dict[str, Any] | None = None) -> bytes:
        env = check_ocr_environment()
        if not (env["mss_available"] and env["pillow_available"]):
            raise RuntimeError(f"截屏依赖未就绪：{env['error']}")
        cfg = validate_ocr_region(region) if region is not None else self.get_config()
        bbox = {
            "left": cfg["left"],
            "top": cfg["top"],
            "width": cfg["width"],
            "height": cfg["height"],
        }
        png_bytes, _, _ = await asyncio.to_thread(_grab_png_sync, bbox)
        return png_bytes

    async def test_single_frame(self, region: dict[str, Any] | None = None) -> dict[str, Any]:
        """Capture one frame and run OCR + event parsing without triggering live replies."""
        env = check_ocr_environment()
        if not env["ready"]:
            raise RuntimeError(f"OCR 环境未就绪：{env['error']}")
        cfg = validate_ocr_region(region) if region is not None else self.get_config()
        lines, elapsed_ms = await asyncio.to_thread(self._capture_and_recognize_sync, cfg)
        parsed = []
        for ln in lines:
            evt = classify_danmaku_line(ln)
            parsed.append(
                {
                    "raw": ln,
                    "parsed": evt,
                }
            )
        return {
            "ok": True,
            "region": cfg,
            "elapsed_ms": elapsed_ms,
            "lines": lines,
            "parsed": parsed,
        }

    def status(self) -> dict[str, Any]:
        return {
            "running": self.running,
            "environment": check_ocr_environment(),
            "config": self.get_config(),
            "baseline_ready": self._tracker.baseline_initialized,
            "frames_processed": self.frames_processed,
            "events_dispatched": self.events_dispatched,
            "last_frame_at": self.last_frame_at,
            "last_elapsed_ms": self.last_elapsed_ms,
            "last_error": self.last_error,
            "recent_lines": list(self.recent_lines)[:20],
        }

    async def start(self) -> dict[str, Any]:
        if self.running:
            return self.status()
        env = check_ocr_environment()
        if not env["ready"]:
            self.last_error = f"OCR 依赖未就绪：{env['error']}"
            raise RuntimeError(self.last_error)

        self._tracker.reset()
        self.running = True
        self.last_error = ""
        self._task = asyncio.create_task(self._poll_loop(), name="danmaku-ocr-loop")
        await self.engine._log("info", "ocr", "公屏 OCR 增量采集已启动（首帧将作为历史基线静默忽略）")
        await self.engine._emit("ocr_status", self.status())
        return self.status()

    async def stop(self) -> dict[str, Any]:
        if not self.running:
            return self.status()
        self.running = False
        if self._task and not self._task.done():
            self._task.cancel()
            try:
                await self._task
            except asyncio.CancelledError:
                pass
        self._task = None
        await self.engine._log("info", "ocr", "公屏 OCR 增量采集已停止")
        await self.engine._emit("ocr_status", self.status())
        return self.status()

    async def _poll_loop(self) -> None:
        try:
            while self.running:
                cfg = self.get_config()
                interval_sec = max(0.4, cfg["interval_ms"] / 1000.0)
                try:
                    lines, elapsed_ms = await asyncio.to_thread(self._capture_and_recognize_sync, cfg)
                    self.frames_processed += 1
                    self.last_frame_at = now_iso()
                    self.last_elapsed_ms = elapsed_ms
                    self.last_error = ""

                    is_first = not self._tracker.baseline_initialized
                    fresh_lines = self._tracker.feed_frame(lines)
                    if is_first:
                        await self.engine._log(
                            "info",
                            "ocr",
                            f"OCR 首帧基线完成（记录 {len(lines)} 条历史文本，耗时 {elapsed_ms}ms，不触发回复）",
                        )
                    else:
                        for raw_line in fresh_lines:
                            parsed = classify_danmaku_line(raw_line)
                            record = {
                                "time": now_iso().split(" ")[1],
                                "raw": raw_line,
                                "parsed": parsed,
                                "dispatched": False,
                            }
                            if parsed:
                                record["dispatched"] = True
                                self.events_dispatched += 1
                                if parsed["type"] == "join":
                                    await self.engine.handle_viewer_join(parsed["nickname"])
                                elif parsed["type"] == "comment":
                                    await self.engine.handle_comment(
                                        nickname=parsed["nickname"],
                                        comment=parsed["content"],
                                        enqueue=True,
                                        source="ocr",
                                    )
                            self.recent_lines.appendleft(record)
                            await self.engine._emit("ocr_line", record)
                except asyncio.CancelledError:
                    raise
                except Exception as exc:
                    self.last_error = str(exc)
                    logger.warning("OCR poll iteration error: %s", exc)
                    await self.engine._log("warn", "ocr", f"OCR 采集中遇到异常：{exc}")
                    await asyncio.sleep(max(interval_sec, 2.0))
                    continue

                await asyncio.sleep(interval_sec)
        except asyncio.CancelledError:
            pass
