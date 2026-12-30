"""可插拔浏览器驱动加载器测试。

显式用 monkeypatch 模拟驱动是否可用，避免测试结果依赖运行环境是否安装
patchright/playwright。
"""

import logging

from app import drivers

_log = logging.getLogger("test")


def test_unknown_driver_coerced_and_none_when_absent(monkeypatch):
    def unavailable(_name):
        raise ImportError("driver unavailable")

    monkeypatch.setattr(drivers, "_import_async_playwright", unavailable)
    starter, name = drivers.load_async_playwright("nonsense", _log)
    assert starter is None and name is None


def test_drissionpage_falls_back_and_none_when_absent(monkeypatch):
    def unavailable(_name):
        raise ImportError("driver unavailable")

    monkeypatch.setattr(drivers, "_import_async_playwright", unavailable)
    starter, name = drivers.load_async_playwright("drissionpage", _log)
    assert starter is None and name is None


def test_resolution_order_with_monkeypatch(monkeypatch):
    # 模拟:只有 playwright 可用,patchright 不可用。
    def fake_import(n):
        if n == drivers.DRIVER_PATCHRIGHT:
            raise ImportError("no patchright")
        return f"starter:{n}"

    monkeypatch.setattr(drivers, "_import_async_playwright", fake_import)

    # 想要 patchright(默认)→ 回落 playwright。
    starter, name = drivers.load_async_playwright("patchright", _log)
    assert name == drivers.DRIVER_PLAYWRIGHT
    assert starter == "starter:playwright"

    # 想要 drissionpage → 回落链 patchright(失败)→ playwright。
    starter, name = drivers.load_async_playwright("drissionpage", _log)
    assert name == drivers.DRIVER_PLAYWRIGHT


def test_prefers_requested_when_available(monkeypatch):
    monkeypatch.setattr(drivers, "_import_async_playwright", lambda n: f"starter:{n}")
    starter, name = drivers.load_async_playwright("patchright", _log)
    assert name == drivers.DRIVER_PATCHRIGHT
