"""搜狐发布页必填「创作声明」的控制流测试(不需真浏览器)。"""

import asyncio
import os

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import PlatformDownError  # noqa: E402
from app.publishers import sohu as sohu_mod  # noqa: E402
from app.publishers.sohu import SohuPublisher  # noqa: E402


def test_sohu_creation_declaration_defaults_to_none_and_maps_ai(monkeypatch):
    calls: list[tuple[object, object]] = []

    async def fake_eval(_page, _selector, *, default, _func, _arg):
        calls.append((_func, _arg))
        if _func == sohu_mod._SELECT_CREATION_DECLARATION_JS:
            return "clicked"
        if _func == sohu_mod._VERIFY_CREATION_DECLARATION_JS:
            return True
        return default

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    pub = SohuPublisher()

    got = asyncio.run(pub._select_creation_declaration(object(), False))
    assert got == "无需声明"
    assert calls[0][1] == "无需声明"

    calls.clear()
    got = asyncio.run(pub._select_creation_declaration(object(), True))
    assert got == "含有AI生成内容"
    assert calls[0][1] == "含有AI生成内容"


def test_sohu_creation_declaration_missing_stops_publish(monkeypatch):
    async def fake_eval(_page, _selector, *, default, _func, _arg):
        return "missing-section"

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)

    try:
        asyncio.run(SohuPublisher()._select_creation_declaration(object(), False))
    except PlatformDownError as exc:
        assert "无需声明" in exc.message
        assert "页面结构可能已变化" in exc.message
        return
    raise AssertionError("找不到搜狐创作声明时必须停止发布")


def test_sohu_creation_declaration_unchecked_stops_publish(monkeypatch):
    async def fake_eval(_page, _selector, *, default, _func, _arg):
        if _func == sohu_mod._SELECT_CREATION_DECLARATION_JS:
            return "clicked"
        return False

    async def no_sleep(_seconds):
        return None

    monkeypatch.setattr(sohu_mod.bk, "eval_script", fake_eval)
    monkeypatch.setattr(sohu_mod.asyncio, "sleep", no_sleep)

    try:
        asyncio.run(SohuPublisher()._select_creation_declaration(object(), False))
    except PlatformDownError as exc:
        assert "未进入选中状态" in exc.message
        assert "已停止发布" in exc.message
        return
    raise AssertionError("搜狐创作声明点击后未选中时必须停止发布")
