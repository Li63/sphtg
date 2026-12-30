"""编辑器静态资源挂起 → 重新导航冷加载自救 的控制流单测(不需真浏览器)。

背景(debug-4629 搜狐 / debug-4630 百家号 / debug-4665 B站,同一病根):页面主文档 200,
但随后部分请求挂起无一返回(节点代理的取流链路挂死)—— 搜狐/百家号是 CDN(g1.itc.cn /
now.bdstatic.com)JS chunk 挂起 SPA 恒不渲染;B站是落地页 york/read-draft **iframe 的
document 请求**挂起,iframe 恒空壳、「新的创作」永不出现。旧逻辑空等超时后只报笼统
platform_down(B站还误导「选择器/iframe 漂移」),不自救。修复=检测到停滞态先重新导航
冷加载(掐掉挂死的 pending 请求换新连接重拉,最多 2 次),仍失败才带确切线索精确报错。

真站时序无法在无 chromium 环境验证;本测 stub 掉浏览器依赖,只作自救控制流的回归护栏:
何时 reload、reload 后成功即返回、几次后放弃、放弃时报错文案是否带确切线索。
"""

import asyncio
import os

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import LoginRequiredError, PlatformDownError  # noqa: E402
from app.publishers import sohu as sohu_mod  # noqa: E402
from app.publishers.baijiahao import BaijiahaoPublisher  # noqa: E402
from app.publishers.bilibili import BilibiliPublisher  # noqa: E402
from app.publishers.sohu import SohuPublisher  # noqa: E402
from app.schemas import Account  # noqa: E402


class FakePage:
    """只记录 goto 调用;load 状态等待恒成功(挂起场景由 stub 的判定方法表达)。"""

    def __init__(self) -> None:
        self.gotos: list[str] = []
        self.url = "https://baijiahao.baidu.com/builder/rc/edit?type=news"

    async def goto(self, url: str, wait_until: str = "", timeout: float = 0) -> None:
        self.gotos.append(url)

    async def wait_for_load_state(self, state: str = "load", timeout: float = 0) -> None:
        return None


async def _noop(*_a, **_k) -> None:
    return None


def _seq(values, default):
    """依次吐 values,耗尽后恒返 default 的 async stub。"""
    it = iter(values)

    async def fn(*_a, **_k):
        try:
            return next(it)
        except StopIteration:
            return default

    return fn


# ── 百家号 _ensure_editor_ready ────────────────────────────────────────────────


def _mk_bjh() -> tuple[BaijiahaoPublisher, FakePage]:
    pub = BaijiahaoPublisher()
    pub._dismiss_tour = _noop
    pub._try_solve_captcha = _seq([], False)
    return pub, FakePage()


def test_bjh_title_ready_no_reload():
    pub, page = _mk_bjh()
    pub._wait_title_ok = _seq([True], True)
    asyncio.run(pub._ensure_editor_ready(page))
    assert page.gotos == []


def test_bjh_desktop_bootstrap_stops_on_blank_root_without_reload():
    pub, page = _mk_bjh()
    pub._wait_title_ok = _seq([], False)
    pub._editor_blank = _seq([True], False)
    pub._classify_page = _seq([("ok", None)], ("ok", None))

    async def forbidden_tour(*_a, **_k):
        raise AssertionError("tour must not be dismissed before desktop baseline")

    pub._dismiss_tour = forbidden_tour
    try:
        asyncio.run(pub.desktop_prepare_editor(page, Account(id=287, platform_code="baijiahao")))
    except PlatformDownError as exc:
        assert "首次加载未渲染" in exc.message
    else:
        raise AssertionError("blank desktop editor should stop before a second navigation")
    assert page.gotos == [pub.editor_url]


def test_bjh_desktop_bootstrap_uses_loader_bound_navigation():
    pub, _page = _mk_bjh()

    class SecurePage(FakePage):
        def __init__(self) -> None:
            super().__init__()
            self.secure_gotos: list[str] = []

        async def desktop_baijia_navigate_editor(self, url: str) -> None:
            self.secure_gotos.append(url)

        async def goto(self, *_args, **_kwargs) -> None:
            raise AssertionError("desktop preflight must use the CDP-bound navigation")

    page = SecurePage()
    pub._wait_title_ok = _seq([True], True)
    pub._editor_blank = _seq([True], False)
    pub._classify_page = _seq([("ok", None)], ("ok", None))
    asyncio.run(pub.desktop_prepare_editor(page, Account(id=287, platform_code="baijiahao")))
    assert page.secure_gotos == [pub.editor_url]


def test_bjh_desktop_bootstrap_stops_on_captcha_without_solver():
    pub, page = _mk_bjh()
    pub._wait_title_ok = _seq([], False)
    pub._editor_blank = _seq([], True)
    pub._classify_page = _seq(
        [("captcha", LoginRequiredError("人工验证"))], ("ok", None)
    )

    async def forbidden_solver(*_a, **_k):
        raise AssertionError("captcha must not be solved before desktop baseline")

    pub._try_solve_captcha = forbidden_solver
    try:
        asyncio.run(pub.desktop_prepare_editor(page, Account(id=287, platform_code="baijiahao")))
    except LoginRequiredError:
        assert page.gotos == [pub.editor_url]
        return
    raise AssertionError("captcha should stop preflight")


def test_bjh_rendered_shell_without_title_recovers_once_then_stops():
    # React 外壳已渲染但标题缺失时，只在写入前重进一次编辑页。
    pub, page = _mk_bjh()
    pub._wait_title_ok = _seq([], False)
    pub._editor_blank = _seq([], False)
    pub._classify_page = _seq([], ("ok", None))
    try:
        asyncio.run(pub._ensure_editor_ready(page))
    except PlatformDownError as exc:
        assert "标题框仍未就绪" in exc.message
    else:
        raise AssertionError("rendered shell without title must stop before write")
    assert page.gotos == [pub.editor_url]


def test_bjh_blank_recovers_after_one_reload():
    pub, page = _mk_bjh()
    pub._wait_title_ok = _seq([False, True], True)  # 首等失败;reload 后出现
    pub._editor_blank = _seq([True], False)
    pub._classify_page = _seq([("ok", None)], ("ok", None))
    asyncio.run(pub._ensure_editor_ready(page))
    assert page.gotos == [pub.editor_url]


def test_bjh_blank_after_two_reloads_raises_precise_error():
    pub, page = _mk_bjh()
    pub._wait_title_ok = _seq([], False)
    pub._editor_blank = _seq([], True)
    pub._classify_page = _seq([], ("ok", None))
    try:
        asyncio.run(pub._ensure_editor_ready(page))
    except PlatformDownError as exc:
        assert len(page.gotos) == 2
        assert "编辑器页面未渲染" in exc.message
        assert "重新导航 2 次" in exc.message
        assert "now.bdstatic.com" not in exc.message
        return
    raise AssertionError("恒空白应抛 PlatformDownError")


def test_bjh_reload_surfaces_fatal_from_classify():
    # reload 后页面这次弹出登录页 → 强信号早探的确切错误必须外抛,不被自救吞掉。
    pub, page = _mk_bjh()
    pub._wait_title_ok = _seq([], False)
    pub._editor_blank = _seq([], True)
    pub._classify_page = _seq([("login", LoginRequiredError("cookie 已失效"))], ("ok", None))
    try:
        asyncio.run(pub._ensure_editor_ready(page))
    except LoginRequiredError:
        assert len(page.gotos) == 1
        return
    raise AssertionError("classify 的 fatal 应外抛")


# ── 搜狐 _open_editor ①b 自救 ─────────────────────────────────────────────────


def _mk_sohu(
    monkeypatch, visible_seq, stalled_seq, entry_seq=None
) -> tuple[SohuPublisher, FakePage]:
    pub = SohuPublisher()
    pub._handle_account_gate = _noop
    pub._guard_risk_control = _noop
    pub._dismiss_overlays = _noop
    pub._click_publish_entry = _seq(entry_seq or [], False)
    pub._spa_stalled = _seq(stalled_seq, stalled_seq[-1] if stalled_seq else False)
    monkeypatch.setattr(sohu_mod, "_wait_load", _noop)
    monkeypatch.setattr(
        sohu_mod, "_wait_visible_ok",
        _seq(visible_seq, visible_seq[-1] if visible_seq else False),
    )
    return pub, FakePage()


def test_sohu_stalled_recovers_after_one_reload(monkeypatch):
    # ① 直达标题框没出现 + 停滞 → 重新导航一次后标题框出现 → 就绪返回,不走 ②。
    pub, page = _mk_sohu(monkeypatch, visible_seq=[False, True], stalled_seq=[True])
    asyncio.run(pub._open_editor(page, ""))
    assert page.gotos == [pub.editor_url, pub.editor_url]


def test_sohu_redesigned_manage_page_clicks_entry_without_leaving_login(monkeypatch):
    # 2026-09 改版:旧 addarticle 直达落到已登录“我的内容”页。应直接点击新版入口,
    # 标题框出现后返回,不能再导航到公开 mp.sohu.com 首页丢失创作中心上下文。
    pub, page = _mk_sohu(
        monkeypatch,
        visible_seq=[False, True],
        stalled_seq=[False],
        entry_seq=[True],
    )
    asyncio.run(pub._open_editor(page, ""))
    assert page.gotos == [pub.editor_url]


def test_sohu_current_page_without_entry_falls_back_to_creator_home(monkeypatch):
    pub, page = _mk_sohu(
        monkeypatch,
        visible_seq=[False, True],
        stalled_seq=[False],
        entry_seq=[False, True],
    )
    asyncio.run(pub._open_editor(page, ""))
    assert page.gotos == [pub.editor_url, pub.home_url]


def test_sohu_stalled_exhausts_reloads_then_reports_count(monkeypatch):
    # 恒停滞:2 次自救均失败 → 走 ② 也失败 → _editor_missing_error 收到 reloads=2。
    pub, page = _mk_sohu(monkeypatch, visible_seq=[], stalled_seq=[True, True])
    captured: list[int] = []

    async def fake_missing(page_, reloads=0):
        captured.append(reloads)
        return PlatformDownError("sentinel")

    pub._editor_missing_error = fake_missing
    try:
        asyncio.run(pub._open_editor(page, ""))
    except PlatformDownError as exc:
        # 初次直达 + 2 次自救重载 + ② 首页 = 4 次导航。
        assert page.gotos == [pub.editor_url, pub.editor_url, pub.editor_url, pub.home_url]
        assert captured == [2]
        assert exc.message == "sentinel"
        return
    raise AssertionError("恒停滞应抛 PlatformDownError")


def test_sohu_missing_error_mentions_reloads_and_cdn():
    pub = SohuPublisher()
    pub._tencent_captcha_visible = _seq([], False)
    pub._spa_stalled = _seq([], True)
    err = asyncio.run(pub._editor_missing_error(FakePage(), 2))
    assert isinstance(err, PlatformDownError)
    assert "g1.itc.cn" in err.message
    assert "已自动重载 2 次" in err.message
    # 没经过自救(reloads=0)不得谎称重载过。
    err0 = asyncio.run(pub._editor_missing_error(FakePage(), 0))
    assert "已自动重载" not in err0.message


# ── B站 _enter_editor 落地页挂死自救(debug-4665)──────────────────────────────


def _mk_bili() -> tuple[BilibiliPublisher, FakePage]:
    pub = BilibiliPublisher()
    pub._dismiss_popups = _noop
    pub._daily_limit_hit = _seq([], False)
    # 缩短时长预算:首探立即可触发;循环 sleep 1s/轮,总耗时控制在 ~1-2s。
    pub.enter_editor_wait_s = 6.0
    pub.stall_probe_after_s = 0.0
    pub.stall_reload_wait_s = 6.0
    return pub, FakePage()


def test_bili_stalled_recovers_after_one_reload():
    # read-draft iframe 挂死 → 重新导航一次后恢复 → 点到「新的创作」→ 编辑器 frame 返回。
    pub, page = _mk_bili()
    editor = object()
    pub._draft_frame_stalled = _seq([True], False)
    pub._click_new_create = _seq([], True)
    pub._find_editor_frame = _seq([None, None], editor)
    got = asyncio.run(pub._enter_editor(page))
    assert got is editor
    assert page.gotos == [pub.launch_url]


def test_bili_stalled_exhausts_two_reloads_then_precise_error():
    # 恒挂死:2 次自救均失败 → 精确报错(带 read-draft/重载次数/节点网络线索),不再误导「漂移」。
    pub, page = _mk_bili()
    pub.stall_reload_wait_s = 0.5
    pub._draft_frame_stalled = _seq([], True)
    pub._click_new_create = _seq([], False)
    pub._find_editor_frame = _seq([], None)
    try:
        asyncio.run(pub._enter_editor(page))
    except PlatformDownError as exc:
        assert page.gotos == [pub.launch_url, pub.launch_url]
        assert "read-draft" in exc.message
        assert "已自动重载 2 次" in exc.message
        assert "节点网络" in exc.message
        return
    raise AssertionError("恒挂死应抛 PlatformDownError")


def test_bili_not_stalled_keeps_original_drift_error():
    # 页面不停滞、单纯找不到按钮(真漂移/改版)→ 不 reload,保留原「选择器/iframe 漂移」语义。
    pub, page = _mk_bili()
    pub.enter_editor_wait_s = 0.5
    pub._draft_frame_stalled = _seq([], False)
    pub._click_new_create = _seq([], False)
    pub._find_editor_frame = _seq([], None)
    try:
        asyncio.run(pub._enter_editor(page))
    except PlatformDownError as exc:
        assert page.gotos == []
        assert "选择器/iframe 漂移" in exc.message
        return
    raise AssertionError("应抛 PlatformDownError")


def test_bili_stall_error_without_reload_no_false_claim():
    # 循环内未判挂死(没重载过)、兜底才判挂死 → 报错不得谎称「已自动重载」。
    pub, page = _mk_bili()
    pub.enter_editor_wait_s = 0.5
    pub._draft_frame_stalled = _seq([False], True)
    pub._click_new_create = _seq([], False)
    pub._find_editor_frame = _seq([], None)
    try:
        asyncio.run(pub._enter_editor(page))
    except PlatformDownError as exc:
        assert page.gotos == []
        assert "已自动重载" not in exc.message
        assert "read-draft" in exc.message
        return
    raise AssertionError("应抛 PlatformDownError")


class _PassportRedirectPage(FakePage):
    """reload 后被踢 passport 的页面:goto 改写 url,evaluate 回读之。"""

    async def goto(self, url: str, wait_until: str = "", timeout: float = 0) -> None:
        await super().goto(url, wait_until=wait_until, timeout=timeout)
        self.url = "https://passport.bilibili.com/login"

    async def evaluate(self, *_a, **_k):
        return self.url


def test_bili_reload_redirected_to_passport_raises_login():
    # 重载自救后被踢 passport → 必须给确切的 LoginRequiredError,绝不吞掉继续空等。
    pub, _ = _mk_bili()
    page = _PassportRedirectPage()
    pub._draft_frame_stalled = _seq([], True)
    pub._click_new_create = _seq([], False)
    pub._find_editor_frame = _seq([], None)
    try:
        asyncio.run(pub._enter_editor(page))
    except LoginRequiredError:
        assert page.gotos == [pub.launch_url]
        return
    raise AssertionError("passport 重定向应抛 LoginRequiredError")
