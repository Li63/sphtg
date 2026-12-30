"""publisher 框架单测(不需真浏览器)。

覆盖:
  - registry.autodiscover() 后已注册平台含 bilibili;get() 能拿到实例;未知平台抛 UnsupportedError。
  - browserkit 纯函数(strip_leading_title / IIFE 剥壳)。

真站发文逻辑(选择器/编辑器/时序)无法在无 chromium 环境验证 —— 只保证 import 安全 + 纯函数忠实,
真站验证留待本地 docker。平台专属纯函数的单测放各自 test_<platform>_*.py(如 test_xiaohongshu_body_cap.py)。
"""

import os

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.publishers import bilibili, registry  # noqa: E402
from app.publishers import browserkit as bk  # noqa: E402
from app.publishers.base import Publisher  # noqa: E402


# ── autodiscover / registry ──────────────────────────────────────────────────


def test_autodiscover_registers_platforms():
    registry.autodiscover()
    assert "bilibili" in registry.known()


def test_autodiscover_is_idempotent():
    registry.autodiscover()
    registry.autodiscover()  # 二次调用不应抛"重复注册"
    assert "bilibili" in registry.known()


def test_get_returns_publisher_instance():
    registry.autodiscover()
    pub = registry.get("bilibili")
    assert pub.code == "bilibili"
    assert isinstance(pub, bilibili.BilibiliPublisher)
    # 每次 get 是新实例(构造轻量,对齐 Go ctor)。
    assert registry.get("bilibili") is not pub


def test_get_unknown_platform_raises_unsupported():
    from app.errors import UnsupportedError

    try:
        registry.get("no_such_platform")
    except UnsupportedError:
        return
    raise AssertionError("unknown platform 应抛 UnsupportedError")


def test_every_registered_platform_has_read_only_health_check():
    """Desktop sync must never discover missing validation only in production."""
    registry.autodiscover()
    missing = [
        code
        for code in registry.known()
        if type(registry.get(code)).check_health is Publisher.check_health
    ]
    assert missing == []


# ── browserkit 纯函数 ────────────────────────────────────────────────────────


def test_strip_leading_title_removes_h1():
    assert bk.strip_leading_title("# 标题\n正文第一行\n正文第二行") == "正文第一行\n正文第二行"


def test_strip_leading_title_keeps_h2_and_no_title():
    assert bk.strip_leading_title("## 小标题\n正文") == "## 小标题\n正文"
    assert bk.strip_leading_title("正文直接开头") == "正文直接开头"


def test_strip_leading_title_only_strips_first():
    src = "# 一级标题\n# 这个不删\n正文"
    out = bk.strip_leading_title(src)
    assert out == "# 这个不删\n正文"


def test_strip_iife_unwraps():
    assert bk._strip_iife("(function(){return 1;})()") == "function(){return 1;}"
    assert bk._strip_iife("(() => 1)()") == "() => 1"
    # 裸函数 / 表达式不被破坏
    assert bk._strip_iife("() => 1") == "() => 1"
    assert bk._strip_iife("1 + 1") == "1 + 1"
