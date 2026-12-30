import asyncio
import logging
import os
from types import SimpleNamespace

import pytest

from app.drivers import load_async_playwright
from app.logging import get_logger
from app.pool.fingerprint import derive
from app.pool.identity import ContextState, context_key
from app.pool.pool import BrowserPool
from app.pool.slot import BrowserSlot, _chromium_args


def test_context_key_isolates_no_init_and_viewport_modes():
    normal = context_key(7, "http://proxy:7890")
    no_init = context_key(7, "http://proxy:7890", no_init_scripts=True)
    no_viewport = context_key(7, "http://proxy:7890", no_viewport=True)
    assert len({normal, no_init, no_viewport}) == 3


def test_context_key_keeps_legacy_identity_without_metric_credential():
    assert context_key(7, "http://proxy:7890") == (
        "7|http://proxy:7890|no_viewport=0|no_init_scripts=0"
    )


def test_metric_context_reuses_same_credential_and_isolates_changed_bundle():
    class Identity:
        def __init__(self, key):
            self.key = key
            self.state = ContextState.IDLE
            self.closed = False

        def touch(self):
            return None

        async def close(self):
            self.closed = True
            self.state = ContextState.CLOSED

    class Slot:
        state = "ready"

        def __init__(self):
            self.contexts = {}
            self.created = []

        def has_capacity(self):
            return True

        async def create_context(self, key, *_args, **_kwargs):
            identity = Identity(key)
            self.contexts[key] = identity
            self.created.append(identity)
            return identity

        async def drop_context(self, key):
            identity = self.contexts.pop(key)
            await identity.close()

    async def scenario():
        config = SimpleNamespace(
            pool=SimpleNamespace(
                min_slots=0,
                max_slots=1,
                max_total_contexts=8,
                max_contexts_per_slot=8,
            )
        )
        pool = BrowserPool(config, logging.getLogger("test.pool.metric-credential"))
        pool.available = True
        slot = Slot()
        pool._slots = [slot]

        first = await pool.acquire(
            7, "http://proxy:7890", credential_fingerprint="bundle-a"
        )
        await pool.release(first)
        same = await pool.acquire(
            7, "http://proxy:7890", credential_fingerprint="bundle-a"
        )
        assert same.context is first.context
        await pool.release(same)

        changed = await pool.acquire(
            7, "http://proxy:7890", credential_fingerprint="bundle-b"
        )
        assert changed.context is not first.context
        assert len(slot.created) == 2
        assert changed.key != first.key

    asyncio.run(scenario())


def test_slot_no_init_context_skips_every_context_init_script():
    class Context:
        def __init__(self):
            self.scripts = []

        async def add_init_script(self, script):
            self.scripts.append(script)

        async def close(self):
            return None

    class Browser:
        version = ""

        def __init__(self):
            self.contexts = []
            self.kwargs = []

        async def new_context(self, **kwargs):
            context = Context()
            self.contexts.append(context)
            self.kwargs.append(kwargs)
            return context

    config = SimpleNamespace(pool=SimpleNamespace(max_contexts_per_slot=4))
    slot = BrowserSlot(1, config, logging.getLogger("test.pool.slot"))
    browser = Browser()
    slot._browser = browser
    fingerprint = derive(7)

    asyncio.run(
        slot.create_context(
            "lieju",
            fingerprint,
            "http://proxy:7890",
            no_viewport=True,
            no_init_scripts=True,
        )
    )
    assert browser.contexts[0].scripts == []
    assert browser.kwargs[0]["proxy"] == {"server": "http://proxy:7890"}

    asyncio.run(
        slot.create_context(
            "ordinary",
            fingerprint,
            "http://proxy:7890",
            no_viewport=True,
        )
    )
    assert len(browser.contexts[1].scripts) == 2


def test_desktop_launch_uses_native_dpi_and_maximized_window():
    args = _chromium_args(SimpleNamespace(desktop_native_window=True))

    assert "--start-maximized" in args
    assert "--window-size=1280,1000" not in args
    assert "--disable-gpu" not in args
    assert "--no-sandbox" not in args
    assert "--disable-dev-shm-usage" not in args
    assert not any(arg.startswith("--force-device-scale-factor=") for arg in args)


def test_cloud_launch_keeps_viewer_geometry():
    args = _chromium_args(SimpleNamespace(desktop_native_window=False))

    assert "--window-size=1280,1000" in args
    assert "--no-sandbox" in args
    assert "--disable-dev-shm-usage" in args
    assert "--start-maximized" not in args


def test_desktop_slot_launches_stable_system_chrome_channel():
    class Browser:
        version = "140.0"

        async def new_browser_cdp_session(self):
            return object()

    class Chromium:
        def __init__(self):
            self.kwargs = None

        async def launch(self, **kwargs):
            self.kwargs = kwargs
            return Browser()

    async def scenario():
        chromium = Chromium()
        playwright = SimpleNamespace(chromium=chromium)
        config = SimpleNamespace(
            headless=False,
            chromium_path="",
            desktop_native_window=True,
            pool=SimpleNamespace(max_contexts_per_slot=1),
        )
        slot = BrowserSlot(1, config, logging.getLogger("test.pool.slot"))

        await slot.launch(playwright)

        assert chromium.kwargs["channel"] == "chrome"
        assert "executable_path" not in chromium.kwargs

    asyncio.run(scenario())


def test_desktop_slot_accepts_exact_system_chrome_path_without_channel_fallback():
    class Browser:
        version = "140.0"

        async def new_browser_cdp_session(self):
            return object()

    class Chromium:
        def __init__(self):
            self.kwargs = None

        async def launch(self, **kwargs):
            self.kwargs = kwargs
            return Browser()

    async def scenario():
        chromium = Chromium()
        playwright = SimpleNamespace(chromium=chromium)
        config = SimpleNamespace(
            headless=False,
            chromium_path="C:/Program Files/Google/Chrome/Application/chrome.exe",
            desktop_native_window=True,
            pool=SimpleNamespace(max_contexts_per_slot=1),
        )
        slot = BrowserSlot(1, config, logging.getLogger("test.pool.slot"))

        await slot.launch(playwright)

        assert chromium.kwargs["executable_path"].endswith("/chrome.exe")
        assert "channel" not in chromium.kwargs

    asyncio.run(scenario())


def test_adapt_native_window_maximizes_real_browser_window():
    class CDP:
        def __init__(self):
            self.calls = []
            self.detached = False

        async def send(self, method, params=None):
            self.calls.append((method, params))
            if method == "Browser.getWindowForTarget":
                return {"windowId": 9}
            return {}

        async def detach(self):
            self.detached = True

    class Context:
        def __init__(self, cdp):
            self.cdp = cdp

        async def new_cdp_session(self, _page):
            return self.cdp

    cdp = CDP()
    page = SimpleNamespace(context=Context(cdp))
    config = SimpleNamespace(
        desktop_native_window=True,
        pool=SimpleNamespace(max_contexts_per_slot=1),
    )
    slot = BrowserSlot(1, config, logging.getLogger("test.pool.slot"))

    asyncio.run(slot.adapt_native_window(page))

    assert cdp.calls == [
        ("Browser.getWindowForTarget", None),
        (
            "Browser.setWindowBounds",
            {"windowId": 9, "bounds": {"windowState": "maximized"}},
        ),
    ]
    assert cdp.detached


def test_desktop_publish_window_adaptation_failure_is_fail_closed():
    class CDP:
        def __init__(self):
            self.detached = False

        async def send(self, method, _params=None):
            if method == "Browser.getWindowForTarget":
                return {"windowId": 9}
            raise RuntimeError("window manager rejected maximize")

        async def detach(self):
            self.detached = True

    class Context:
        def __init__(self, cdp):
            self.cdp = cdp

        async def new_cdp_session(self, _page):
            return self.cdp

    cdp = CDP()
    page = SimpleNamespace(context=Context(cdp))
    config = SimpleNamespace(
        desktop_native_window=True,
        pool=SimpleNamespace(max_contexts_per_slot=1),
    )
    slot = BrowserSlot(1, config, logging.getLogger("test.pool.slot"))

    with pytest.raises(RuntimeError, match="适配到当前显示器"):
        asyncio.run(slot.adapt_native_window(page, strict=True))
    assert cdp.detached


@pytest.mark.asyncio
@pytest.mark.skipif(
    os.getenv("GEO_DESKTOP_WINDOW_GEOMETRY_TEST") != "1",
    reason=(
        "set GEO_DESKTOP_WINDOW_GEOMETRY_TEST=1 on macOS or Windows "
        "to run the visible system-Chrome geometry acceptance"
    ),
)
async def test_real_headed_chrome_no_viewport_tracks_native_window_resize() -> None:
    """Verify desktop layout follows a real headed Chrome window, not emulation."""
    starter, _ = load_async_playwright(
        os.getenv("GEO_PYBROWSER_DRIVER", "patchright"),
        get_logger("desktop.window.geometry.test"),
    )
    if starter is None:
        pytest.skip("Patchright/Playwright runtime unavailable")

    manager = starter()
    playwright = await manager.start()
    browser = None
    context = None
    cdp = None
    try:
        launch: dict[str, object] = {
            "headless": False,
            "args": ["--start-maximized"],
        }
        chrome_path = os.getenv("GEO_DESKTOP_CHROME_PATH", "").strip()
        if chrome_path:
            launch["executable_path"] = chrome_path
        else:
            launch["channel"] = "chrome"
        browser = await playwright.chromium.launch(**launch)
        context = await browser.new_context(no_viewport=True)
        page = await context.new_page()
        await page.set_content(
            "<meta name=viewport content='width=device-width,initial-scale=1'>"
            "<div id=width></div>"
        )

        config = SimpleNamespace(
            desktop_native_window=True,
            pool=SimpleNamespace(max_contexts_per_slot=1),
        )
        slot = BrowserSlot(1, config, logging.getLogger("test.pool.real-window"))
        await slot.adapt_native_window(page, strict=True)
        await page.wait_for_timeout(300)

        cdp = await context.new_cdp_session(page)
        target = await cdp.send("Browser.getWindowForTarget")
        window_id = target["windowId"]
        maximized_inner = await page.evaluate("() => ({w: innerWidth, h: innerHeight})")
        assert maximized_inner["w"] >= 600
        assert maximized_inner["h"] >= 400

        await cdp.send(
            "Browser.setWindowBounds",
            {"windowId": window_id, "bounds": {"windowState": "normal"}},
        )
        await cdp.send(
            "Browser.setWindowBounds",
            {
                "windowId": window_id,
                "bounds": {"left": 80, "top": 80, "width": 760, "height": 620},
            },
        )
        await page.wait_for_function(
            "before => innerWidth !== before.w || innerHeight !== before.h",
            arg=maximized_inner,
            timeout=5000,
        )
        resized_inner = await page.evaluate("() => ({w: innerWidth, h: innerHeight})")
        assert 600 <= resized_inner["w"] <= 760
        assert 400 <= resized_inner["h"] <= 620

        # Re-run the production adaptation hook: a user-resized window returns
        # to the active monitor's work area and the page follows that geometry.
        await slot.adapt_native_window(page, strict=True)
        await page.wait_for_function(
            "before => innerWidth !== before.w || innerHeight !== before.h",
            arg=resized_inner,
            timeout=5000,
        )
        restored_inner = await page.evaluate("() => ({w: innerWidth, h: innerHeight})")
        assert restored_inner["w"] >= resized_inner["w"]
        assert restored_inner["h"] >= resized_inner["h"]
    finally:
        if cdp is not None:
            await cdp.detach()
        if context is not None:
            await context.close()
        if browser is not None:
            await browser.close()
        await playwright.stop()


def test_ephemeral_acquire_never_reuses_and_is_closed_on_release():
    class Identity:
        def __init__(self, key):
            self.key = key
            self.state = ContextState.IDLE
            self.closed = False

        def touch(self):
            return None

        async def close(self):
            self.closed = True
            self.state = ContextState.CLOSED

    class Slot:
        state = "ready"

        def __init__(self, existing):
            self.contexts = {existing.key: existing}
            self.created = []

        def has_capacity(self):
            return True

        async def create_context(self, key, *_args, **_kwargs):
            identity = Identity(key)
            self.contexts[key] = identity
            self.created.append(identity)
            return identity

        async def drop_context(self, key):
            identity = self.contexts.pop(key)
            await identity.close()

    async def scenario():
        config = SimpleNamespace(
            pool=SimpleNamespace(
                min_slots=0,
                max_slots=1,
                max_total_contexts=8,
                max_contexts_per_slot=8,
            )
        )
        pool = BrowserPool(config, logging.getLogger("test.pool.ephemeral"))
        pool.available = True
        existing = Identity(context_key(7, "http://proxy:7890"))
        slot = Slot(existing)
        pool._slots = [slot]

        lease = await pool.acquire(7, "http://proxy:7890", ephemeral=True)

        assert lease.context is not existing
        assert lease.ephemeral
        assert "|ephemeral=" in lease.key
        await pool.release(lease)
        assert lease.context.closed
        assert lease.key not in slot.contexts
        assert slot.contexts[existing.key] is existing

    asyncio.run(scenario())
