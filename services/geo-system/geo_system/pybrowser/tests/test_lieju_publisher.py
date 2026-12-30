import asyncio
import inspect
import os
import struct
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.api import login as login_api  # noqa: E402
from app.api.login import (  # noqa: E402
    LoginOpenRequest,
    LoginSession,
    LoginStatus,
    _detect_logged_in,
    _run_opener,
    collect,
)
from app.api.publish import (  # noqa: E402
    _allow_page_init_scripts,
    health_account,
    publish as publish_endpoint,
)
from app.errors import (  # noqa: E402
    ContentRejectedError,
    ErrorCode,
    FormatRepairExhaustedError,
    PlatformDownError,
    UnknownError,
)
from app.pool import PoolUnavailableError  # noqa: E402
from app.progress import SUBMIT_STATE_FINAL_STARTED  # noqa: E402
from app.prober import common as prober_common  # noqa: E402
from app.publishers import lieju as lieju_mod  # noqa: E402
from app.publishers.lieju import (  # noqa: E402
    LiejuPublisher,
    _BODY,
    _CAPTCHA_HANDLE,
    _CAPTCHA_TRACK,
    _HOME,
    _IMAGES,
    _SUBMIT_INPUT,
)
from app.schemas import (  # noqa: E402
    Account,
    Article,
    Cookie,
    CookieBundle,
    HealthAccountRequest,
    PublishOpts,
    PublishRequest,
)


def _account(**extra_config: str) -> Account:
    return Account(id=1, platform_code="lieju", extra_config=extra_config)


def test_lieju_uses_member_center_and_real_form_controls():
    assert _HOME == "https://www.lieju.com/member/"
    assert "#in_url1" in _IMAGES
    assert "#sub" in _SUBMIT_INPUT
    assert _CAPTCHA_HANDLE[0] == ".tc-fg-item.tc-slider-normal"
    assert _CAPTCHA_TRACK[:2] == ("#tcImgArea", ".tc-imgarea")
    params = inspect.signature(LiejuPublisher.publish).parameters
    assert "solve_captcha" in params
    assert "captcha_trace" in params


def test_lieju_rejects_overlong_body_before_browser_interaction():
    class NoBrowserInteraction:
        def __getattr__(self, name):
            raise AssertionError(f"超长正文预检前不得访问浏览器: {name}")

    with pytest.raises(ContentRejectedError, match=r"最多 15000 个字符，当前 15001") as caught:
        asyncio.run(
            LiejuPublisher().publish(
                NoBrowserInteraction(),
                _account(),
                Article(title="合格标题", content="正" * 15001),
                PublishOpts(dry_run=True),
            )
        )

    assert caught.value.code == ErrorCode.CONTENT_REJECTED


def test_lieju_rejects_too_many_images_before_browser_interaction():
    class NoBrowserInteraction:
        def __getattr__(self, name):
            raise AssertionError(f"图片数量预检前不得访问浏览器: {name}")

    article = Article(
        title="合格标题",
        content="足够长的分类信息描述",
        cover_local_path="/tmp/cover.jpg",
        inline_images={
            "inline://1": "/tmp/one.jpg",
            "inline://2": "/tmp/two.jpg",
        },
    )
    with pytest.raises(ContentRejectedError, match=r"最多上传 2 张图片，当前 3 张") as caught:
        asyncio.run(
            LiejuPublisher().publish(
                NoBrowserInteraction(), _account(), article, PublishOpts(dry_run=True)
            )
        )

    assert caught.value.code == ErrorCode.CONTENT_REJECTED


def test_lieju_login_publish_and_health_request_no_init_context():
    assert not _allow_page_init_scripts("lieju")
    assert _allow_page_init_scripts("taojianghu")

    class Pool:
        def __init__(self):
            self.calls = []

        async def acquire(self, *args, **kwargs):
            self.calls.append((args, kwargs))
            raise PoolUnavailableError("test stop before browser creation")

    login_pool = Pool()
    login_req = LoginOpenRequest(
        session_id="lieju-no-init",
        platform_code="lieju",
        login_url="https://www.lieju.com/login/",
        proxy_url="http://proxy:7890",
    )
    session = LoginSession(
        session_id="lieju-no-init",
        req=login_req,
        account_id=-99,
    )
    asyncio.run(_run_opener(login_pool, session))
    assert session.status == LoginStatus.FAILED
    assert login_pool.calls[0][1] == {"no_viewport": True, "no_init_scripts": True}

    publish_pool = Pool()
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=publish_pool)))
    publish_req = PublishRequest(
        platform_code="lieju",
        proxy_url="http://proxy:7890",
        account=Account(
            id=1,
            platform_code="lieju",
            extra_config={"city_code": "1", "category_code": "2", "zone_id": "3"},
            sensitive_config={"contact_phone": "13800000000", "business_address": "测试地址"},
        ),
        article=Article(title="合格测试标题", content="有效测试正文" * 10),
    )
    result = asyncio.run(publish_endpoint(publish_req, request))
    assert result.error_code == ErrorCode.PLATFORM_DOWN
    assert publish_pool.calls[0][1] == {"no_init_scripts": True}

    health_pool = Pool()
    request.app.state.pool = health_pool
    asyncio.run(
        health_account(
            HealthAccountRequest(
                proxy_url="http://proxy:7890",
                account=Account(id=1, platform_code="lieju"),
            ),
            request,
        )
    )
    assert health_pool.calls[0][1] == {"no_init_scripts": True, "ephemeral": True}


def test_health_cookie_install_error_never_echoes_credential():
    credential = "PRIVATE_COOKIE_VALUE"

    class CookiePayloadError(RuntimeError):
        pass

    class Context:
        async def apply_cookies(self, _cookies):
            raise CookiePayloadError(f"invalid cookie value={credential}")

    class Lease:
        context = Context()

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return Lease()

        async def release(self, _lease):
            return None

    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=Pool())))
    result = asyncio.run(
        health_account(
            HealthAccountRequest(
                account=Account(
                    id=1,
                    platform_code="lieju",
                    cookies=CookieBundle(
                        cookies=[Cookie(name="session", value=credential)]
                    ),
                )
            ),
            request,
        )
    )

    assert result == {
        "ok": False,
        "status": "unknown",
        "note": "注入 cookie 失败: error_type=CookiePayloadError",
        "quota_left": -1,
    }
    assert credential not in repr(result)


def test_lieju_anonymous_usr_cookie_does_not_count_as_login():
    class Context:
        async def cookies(self):
            return [{"name": "USR", "value": "anonymous"}]

    class Page:
        context = Context()

        @staticmethod
        def is_closed():
            return False

    session = LoginSession(
        session_id="lieju-anonymous",
        req=LoginOpenRequest(
            platform_code="lieju",
            login_url="https://www.lieju.com/login/",
            auth_cookie_names=["lieju_passport", "token_secret"],
        ),
        account_id=-100,
        page=Page(),
    )

    assert not asyncio.run(_detect_logged_in(session))


def test_collect_missing_required_cookies_never_navigates_home(monkeypatch):
    class Page:
        goto_calls = []

        @staticmethod
        def is_closed():
            return False

        async def goto(self, url, **_kwargs):
            self.goto_calls.append(url)
            raise AssertionError("缺少必需 cookie 时不应导航到 home_url")

    page = Page()
    session_id = "lieju-incomplete-collect"
    session = LoginSession(
        session_id=session_id,
        req=LoginOpenRequest(
            platform_code="lieju",
            login_url="https://www.lieju.com/login/",
            home_url="https://www.lieju.com/member/",
            required_cookie_names=["lieju_passport", "token_secret", "USR"],
        ),
        account_id=-101,
        page=page,
    )

    async def fake_collect_bundle(_page, domain):
        return CookieBundle(
            domain=domain,
            cookies=[Cookie(name="USR", value="anonymous")],
        )

    async def fail_extract_account_name(*_args, **_kwargs):
        raise AssertionError("缺少必需 cookie 时不应抓取账号名")

    monkeypatch.setattr(login_api, "_collect_bundle", fake_collect_bundle)
    monkeypatch.setattr(prober_common, "extract_account_name_generic", fail_extract_account_name)
    login_api._SESSIONS[session_id] = session
    try:
        result = asyncio.run(collect(session_id))
    finally:
        login_api._SESSIONS.pop(session_id, None)

    assert not result.complete
    assert result.missing == ["lieju_passport", "token_secret"]
    assert result.account_name == ""
    assert session.phase == login_api.LoginPhase.INTERACTIVE_LOGIN
    assert page.goto_calls == []


def test_collect_manual_confirm_with_nonempty_bundle_can_complete(monkeypatch):
    class Page:
        @staticmethod
        def is_closed():
            return False

        async def goto(self, _url, **_kwargs):
            raise AssertionError("已在会员中心且已抓到账号名时不应再次导航")

    session_id = "lieju-manual-confirm"
    session = LoginSession(
        session_id=session_id,
        req=LoginOpenRequest(
            platform_code="lieju",
            login_url="https://www.lieju.com/login/",
            home_url="https://www.lieju.com/member/",
            required_cookie_names=[],
        ),
        account_id=-102,
        manual_confirm=True,
        page=Page(),
    )

    async def fake_collect_bundle(_page, domain):
        return CookieBundle(
            domain=domain,
            cookies=[Cookie(name="USR", value="nonempty")],
        )

    async def fake_extract_account_name(*_args, **_kwargs):
        return "列举网会员"

    monkeypatch.setattr(login_api, "_collect_bundle", fake_collect_bundle)
    monkeypatch.setattr(prober_common, "extract_account_name_generic", fake_extract_account_name)
    login_api._SESSIONS[session_id] = session
    try:
        result = asyncio.run(collect(session_id))
    finally:
        login_api._SESSIONS.pop(session_id, None)

    assert result.complete
    assert result.missing == []
    assert result.account_name == "列举网会员"


def test_lieju_route_codes_are_numeric():
    publisher = LiejuPublisher()
    assert publisher._numeric_config(_account(city_code="108"), "city_code") == "108"
    with pytest.raises(ContentRejectedError, match="只能填写数字代码"):
        publisher._numeric_config(_account(city_code="../login"), "city_code")


def test_lieju_skips_category_type_when_current_form_has_no_control(monkeypatch):
    async def no_type_control(_page, _selectors, **_kwargs):
        return None

    monkeypatch.setattr("app.publishers.lieju.fk.first_locator", no_type_control)
    asyncio.run(LiejuPublisher()._choose_category_type(object(), _account()))


def test_lieju_requires_category_type_when_control_exists(monkeypatch):
    async def type_control(_page, _selectors, **_kwargs):
        return object()

    monkeypatch.setattr("app.publishers.lieju.fk.first_locator", type_control)
    with pytest.raises(ContentRejectedError, match="必须选择子类别"):
        asyncio.run(LiejuPublisher()._choose_category_type(object(), _account()))


@pytest.mark.parametrize(
    "key",
    [
        "address",
        "business_address",
        "dizhi",
        "phone",
        "contact_phone",
        "mobphone",
        "contact",
        "linkman",
        "editpwd",
        "password",
    ],
)
def test_lieju_rejects_sensitive_values_in_plaintext_extra_config(key: str):
    with pytest.raises(ContentRejectedError, match="不得写入明文 extra_config"):
        LiejuPublisher._reject_plaintext_sensitive_config(_account(**{key: "secret"}))


def test_lieju_allows_only_non_sensitive_route_config():
    LiejuPublisher._reject_plaintext_sensitive_config(
        _account(city_code="108", category_code="103", zone_id="925", leibie="1")
    )


def test_lieju_reads_only_canonical_encrypted_fields():
    account = Account(
        id=1,
        platform_code="lieju",
        sensitive_config={
            "contact_phone": "runtime-phone",
            "business_address": "runtime-address",
        },
    )
    assert set(account.sensitive_config) == {"contact_phone", "business_address"}
    LiejuPublisher._reject_plaintext_sensitive_config(account)


def test_lieju_fills_missing_contact_fields_from_sensitive_config(monkeypatch):
    class Locator:
        async def evaluate(self, _script: str) -> str:
            return ""

    async def first_locator(_page, _selectors, **_kwargs):
        return Locator()

    filled: list[tuple[str, str]] = []

    async def fill_control(_page, _selectors, value: str, *, label: str, **_kwargs):
        filled.append((label, value))

    monkeypatch.setattr("app.publishers.lieju.fk.first_locator", first_locator)
    monkeypatch.setattr("app.publishers.lieju.fk.fill_control", fill_control)
    account = Account(
        id=1,
        platform_code="lieju",
        sensitive_config={"contact_phone": "runtime-phone", "business_address": "runtime-address"},
    )
    asyncio.run(LiejuPublisher()._fill_sensitive_fields(object(), account))
    assert filled == [("业务地址", "runtime-address"), ("联系电话", "runtime-phone")]


def test_lieju_requires_both_encrypted_contact_fields(monkeypatch):
    class Locator:
        async def evaluate(self, _script: str) -> str:
            return ""

    async def first_locator(_page, _selectors, **_kwargs):
        return Locator()

    async def fill_control(_page, _selectors, _value: str, *, label: str, **_kwargs):
        return None

    monkeypatch.setattr("app.publishers.lieju.fk.first_locator", first_locator)
    monkeypatch.setattr("app.publishers.lieju.fk.fill_control", fill_control)
    account = Account(
        id=1,
        platform_code="lieju",
        sensitive_config={"contact_phone": "runtime-phone"},
    )
    with pytest.raises(ContentRejectedError, match="business_address"):
        asyncio.run(LiejuPublisher()._fill_sensitive_fields(object(), account))


def test_lieju_image_limit_follows_account_but_never_exceeds_two():
    class Page:
        def __init__(self, limit: int):
            self.limit = limit

        async def evaluate(self, _script: str) -> int:
            return self.limit

    publisher = LiejuPublisher()
    assert asyncio.run(publisher._image_upload_limit(Page(1))) == 1
    assert asyncio.run(publisher._image_upload_limit(Page(4))) == 2
    assert asyncio.run(publisher._image_upload_limit(Page(0))) == 0


def test_lieju_ticket_already_present_skips_captcha_trigger(monkeypatch):
    class Locator:
        @property
        def first(self):
            return self

        async def count(self):
            return 1

        async def input_value(self):
            return "verified-ticket"

    class Page:
        @staticmethod
        def locator(_selector):
            return Locator()

    async def forbidden_locator(*_args, **_kwargs):
        raise AssertionError("ticket 已存在时不应触发或查找验证码")

    monkeypatch.setattr("app.publishers.lieju.fk.first_locator", forbidden_locator)
    assert not asyncio.run(LiejuPublisher()._captcha_pending(Page()))


def test_lieju_hidden_iframe_does_not_call_solver(monkeypatch):
    publisher = LiejuPublisher()
    solver_calls = 0

    async def solver(*_args, **_kwargs):
        nonlocal solver_calls
        solver_calls += 1
        return {"distance": 30}

    async def ticket_not_ready(_page):
        return False

    async def no_visible_frame(_page):
        return None

    publisher._solve_captcha = solver
    monkeypatch.setattr(publisher, "_ticket_ready", ticket_not_ready)
    monkeypatch.setattr(publisher, "_visible_captcha_frame", no_visible_frame)

    assert not asyncio.run(publisher._try_solve_tcaptcha(object()))
    assert solver_calls == 0


def test_lieju_no_solver_fails_closed(monkeypatch):
    publisher = LiejuPublisher()
    attempts = []

    class Trace:
        def add_attempt(self, *, meta, images):
            attempts.append((meta, images))

    async def ticket_not_ready(_page):
        return False

    publisher._captcha_trace = Trace()
    monkeypatch.setattr(publisher, "_ticket_ready", ticket_not_ready)

    assert not asyncio.run(publisher._try_solve_tcaptcha(object()))
    assert attempts == [({"kind": "slider", "platform": "lieju", "outcome": "no_solver"}, {})]


def _png_header(width: int, height: int = 80) -> bytes:
    return b"\x89PNG\r\n\x1a\n" + b"\x00" * 8 + struct.pack(">II", width, height)


def test_lieju_slider_scales_distance_and_accepts_only_top_ticket(monkeypatch):
    publisher = LiejuPublisher()
    background_png = _png_header(200)
    clear_calls = 0
    drag_calls = []
    solve_calls = []
    attempts = []

    class Locator:
        def __init__(self, box, *, screenshot=b""):
            self.box = box
            self.image = screenshot

        async def screenshot(self, **_kwargs):
            assert clear_calls > 0
            return self.image

        async def bounding_box(self):
            return self.box

    background = Locator({"x": 10, "y": 20, "width": 100, "height": 40}, screenshot=background_png)
    handle = Locator({"x": 15, "y": 70, "width": 20, "height": 20})
    track = Locator({"x": 10, "y": 70, "width": 100, "height": 20})

    class Trace:
        def add_attempt(self, *, meta, images):
            attempts.append((meta, images))

    async def solver(image, kind, **kwargs):
        solve_calls.append((image, kind, kwargs))
        return {"distance": 100, "raw": "must-not-enter-trace"}

    async def ticket_not_ready(_page):
        return False

    async def visible_frame(_page):
        return object()

    async def first_visible(_frame, selectors):
        from app.publishers import lieju as lieju_module

        if selectors == lieju_module._CAPTCHA_BACKGROUND:
            return background
        if selectors == lieju_module._CAPTCHA_HANDLE:
            return handle
        if selectors == lieju_module._CAPTCHA_TRACK:
            return track
        raise AssertionError(f"unexpected selectors: {selectors}")

    async def clear_sensitive(_page):
        nonlocal clear_calls
        clear_calls += 1

    async def drag(_page, x, y, distance):
        drag_calls.append((x, y, distance))
        return [[round(x + distance, 1), round(y, 1)]]

    async def wait_for_ticket(_page, *, timeout):
        assert timeout == 3.0
        return True

    publisher._solve_captcha = solver
    publisher._captcha_trace = Trace()
    monkeypatch.setattr(publisher, "_ticket_ready", ticket_not_ready)
    monkeypatch.setattr(publisher, "_visible_captcha_frame", visible_frame)
    monkeypatch.setattr(publisher, "_first_visible_in_frame", first_visible)
    monkeypatch.setattr(publisher, "_clear_sensitive_fields", clear_sensitive)
    monkeypatch.setattr(publisher, "_human_drag", drag)
    monkeypatch.setattr(publisher, "_wait_for_ticket", wait_for_ticket)

    assert asyncio.run(publisher._try_solve_tcaptcha(object()))
    assert solve_calls == [(background_png, "slider", {"platform_code": "lieju"})]
    assert drag_calls == [(25.0, 80.0, 50.0)]
    assert attempts[0][0]["outcome"] == "passed"
    assert attempts[0][0]["drag_px"] == 50.0
    assert set(attempts[0][1]) == {"background.png"}
    assert "raw" not in attempts[0][0]


def test_lieju_remote_none_uses_local_slider_fallback(monkeypatch):
    publisher = LiejuPublisher()
    remote_background = _png_header(200)
    clean_background = _png_header(200)
    local_calls = 0
    drag_distances = []
    attempts = []

    class Locator:
        def __init__(self, box, *, image=b""):
            self.box = box
            self.image = image

        async def screenshot(self, **_kwargs):
            return self.image

        async def bounding_box(self):
            return self.box

    background = Locator({"x": 0, "y": 0, "width": 100, "height": 40}, image=remote_background)
    handle = Locator({"x": 5, "y": 50, "width": 20, "height": 20})
    track = Locator({"x": 0, "y": 50, "width": 100, "height": 20})

    class Trace:
        def add_attempt(self, *, meta, images):
            attempts.append((meta, images))

    async def remote_solver(*_args, **_kwargs):
        return None

    async def ticket_not_ready(_page):
        return False

    async def visible_frame(_page):
        return object()

    async def first_visible(_frame, selectors):
        from app.publishers import lieju as lieju_module

        return {
            lieju_module._CAPTCHA_BACKGROUND: background,
            lieju_module._CAPTCHA_HANDLE: handle,
            lieju_module._CAPTCHA_TRACK: track,
        }[selectors]

    async def local_solution(_frame, _background, images):
        nonlocal local_calls
        local_calls += 1
        images.clear()
        images.update({"target.png": b"target", "background.png": clean_background})
        return 80.0, clean_background

    async def drag(_page, _x, _y, distance):
        drag_distances.append(distance)
        return []

    async def wait_for_ticket(_page, *, timeout):
        assert timeout == 3.0
        return True

    async def no_op(*_args, **_kwargs):
        return None

    publisher._solve_captcha = remote_solver
    publisher._captcha_trace = Trace()
    monkeypatch.setattr(publisher, "_ticket_ready", ticket_not_ready)
    monkeypatch.setattr(publisher, "_visible_captcha_frame", visible_frame)
    monkeypatch.setattr(publisher, "_first_visible_in_frame", first_visible)
    monkeypatch.setattr(publisher, "_local_slider_solution", local_solution)
    monkeypatch.setattr(publisher, "_human_drag", drag)
    monkeypatch.setattr(publisher, "_wait_for_ticket", wait_for_ticket)
    monkeypatch.setattr(publisher, "_clear_sensitive_fields", no_op)

    assert asyncio.run(publisher._try_solve_tcaptcha(object()))
    assert local_calls == 1
    assert drag_distances == [40.0]
    assert attempts[0][0]["solver"] == "local_ddddocr"
    assert set(attempts[0][1]) == {"target.png", "background.png"}


def test_lieju_local_ddddocr_success_and_failure(monkeypatch):
    publisher = LiejuPublisher()
    target_png = _png_header(50)
    background_png = _png_header(340)

    async def capture(_frame, _background):
        return target_png, background_png, 23.0

    monkeypatch.setattr(publisher, "_capture_local_slider_images", capture)
    monkeypatch.setattr(
        publisher,
        "_dddd_slide_match",
        lambda target, background: {"target": [123, 4, 170, 51]}
        if (target, background) == (target_png, background_png)
        else None,
    )
    images = {"stale.png": b"stale"}
    assert asyncio.run(publisher._local_slider_solution(object(), object(), images)) == (
        100.0,
        background_png,
    )
    assert set(images) == {"target.png", "background.png"}

    monkeypatch.setattr(publisher, "_dddd_slide_match", lambda *_args: {"target": []})
    monkeypatch.setattr(publisher, "_opencv_shape_match", lambda *_args: None)
    assert asyncio.run(publisher._local_slider_solution(object(), object(), images)) is None


def test_lieju_local_shape_fallback_when_dddd_matches_initial_position(monkeypatch):
    publisher = LiejuPublisher()
    target_png = _png_header(62)
    background_png = _png_header(340)

    async def capture(_frame, _background):
        return target_png, background_png, 25.0

    monkeypatch.setattr(publisher, "_capture_local_slider_images", capture)
    monkeypatch.setattr(publisher, "_dddd_slide_match", lambda *_args: {"target": [25, 10, 87, 72]})
    monkeypatch.setattr(publisher, "_opencv_shape_match", lambda *_args: 153.0)

    assert asyncio.run(publisher._local_slider_solution(object(), object(), {})) == (128.0, background_png)


def test_lieju_local_capture_restores_foreground_styles_on_failure():
    publisher = LiejuPublisher()

    class Locator:
        def __init__(self, name, box, style):
            self.name = name
            self.box = box
            self.style = style
            self.screenshot_calls = 0

        async def is_visible(self):
            return True

        async def bounding_box(self):
            return self.box

        async def screenshot(self, **_kwargs):
            self.screenshot_calls += 1
            return self.name.encode()

        async def get_attribute(self, name):
            assert name == "style"
            return self.style

        async def evaluate(self, script, arg=...):
            if "visibility = 'hidden'" in script:
                self.style = ((self.style or "") + ";visibility:hidden").lstrip(";")
            elif "oldStyle" in script:
                self.style = None if arg is None else arg

    class Collection:
        def __init__(self, items):
            self.items = items

        async def count(self):
            return len(self.items)

        def nth(self, index):
            return self.items[index]

    piece = Locator("piece", {"x": 32, "y": 20, "width": 60, "height": 60}, "left:12px")
    bottom_strip = Locator("strip", {"x": 10, "y": 200, "width": 340, "height": 36}, None)

    class Frame:
        @staticmethod
        def locator(selector):
            if selector == ".tc-fg-item:not(.tc-slider-normal)":
                return Collection([bottom_strip, piece])
            if selector == ".tc-fg-item":
                return Collection([piece, bottom_strip])
            raise AssertionError(selector)

    class BrokenBackground:
        @staticmethod
        async def bounding_box():
            return {"x": 10, "y": 0, "width": 340, "height": 240}

        @staticmethod
        async def screenshot(**_kwargs):
            raise RuntimeError("capture failed")

    with pytest.raises(RuntimeError, match="capture failed"):
        asyncio.run(publisher._capture_local_slider_images(Frame(), BrokenBackground()))

    assert piece.screenshot_calls == 1
    assert bottom_strip.screenshot_calls == 0
    assert piece.style == "left:12px"
    assert bottom_strip.style is None


def test_lieju_slider_stops_after_two_attempts(monkeypatch):
    publisher = LiejuPublisher()
    background_png = _png_header(100)
    solver_calls = 0
    drag_calls = 0
    refresh_calls = 0

    class Locator:
        def __init__(self, box, *, screenshot=b""):
            self.box = box
            self.image = screenshot

        async def screenshot(self, **_kwargs):
            return self.image

        async def bounding_box(self):
            return self.box

    background = Locator({"x": 0, "y": 0, "width": 100, "height": 40}, screenshot=background_png)
    handle = Locator({"x": 0, "y": 50, "width": 20, "height": 20})
    track = Locator({"x": 0, "y": 50, "width": 100, "height": 20})

    async def solver(*_args, **_kwargs):
        nonlocal solver_calls
        solver_calls += 1
        return {"distance": 40}

    async def false_ticket(_page):
        return False

    async def visible_frame(_page):
        return object()

    async def first_visible(_frame, selectors):
        from app.publishers import lieju as lieju_module

        return {
            lieju_module._CAPTCHA_BACKGROUND: background,
            lieju_module._CAPTCHA_HANDLE: handle,
            lieju_module._CAPTCHA_TRACK: track,
        }[selectors]

    async def drag(*_args):
        nonlocal drag_calls
        drag_calls += 1
        return []

    async def refresh(_frame):
        nonlocal refresh_calls
        refresh_calls += 1

    async def no_wait_ticket(_page, *, timeout):
        assert timeout == 3.0
        return False

    async def no_op(*_args, **_kwargs):
        return None

    publisher._solve_captcha = solver
    monkeypatch.setattr(publisher, "_ticket_ready", false_ticket)
    monkeypatch.setattr(publisher, "_visible_captcha_frame", visible_frame)
    monkeypatch.setattr(publisher, "_first_visible_in_frame", first_visible)
    monkeypatch.setattr(publisher, "_clear_sensitive_fields", no_op)
    monkeypatch.setattr(publisher, "_human_drag", drag)
    monkeypatch.setattr(publisher, "_wait_for_ticket", no_wait_ticket)
    monkeypatch.setattr(publisher, "_refresh_tcaptcha", refresh)
    monkeypatch.setattr("app.publishers.lieju.asyncio.sleep", no_op)

    assert not asyncio.run(publisher._try_solve_tcaptcha(object()))
    assert solver_calls == 2
    assert drag_calls == 2
    assert refresh_calls == 1


def test_lieju_dry_run_never_clicks_submit(monkeypatch):
    publisher = LiejuPublisher()
    submit_clicks = 0
    clear_calls = 0
    events = []
    checkpoints = []

    class Submit:
        async def is_enabled(self):
            return True

        async def click(self, **_kwargs):
            nonlocal submit_clicks
            submit_clicks += 1
            raise AssertionError("dry-run 不得点击最终提交")

    async def no_op(*_args, **_kwargs):
        return None

    async def checkpoint(message, state=""):
        if state:
            checkpoints.append((message, state))

    async def image_limit(_page):
        return 0

    async def verify_autofill(_page):
        events.append("verified")
        return {"联系人": "runtime-contact"}

    async def no_captcha(_page):
        raise AssertionError("dry-run 不得触发或检查验证码")

    async def repair_body(_page, authoritative_payload, images):
        assert not images
        decoded = lieju_mod._decode_plain_body_payload(authoritative_payload)
        assert decoded["markdown"] == "足够长的分类信息描述"
        events.append("body-repair")
        summary = lieju_mod._summarize_plain_body_payload(
            lieju_mod._plain_body_payload("足够长的分类信息描述", 0, [])
        )
        return lieju_mod.bk.BodyWriteResult(
            strategy="native_setter",
            capability="plain",
            expected_structure=summary,
            actual_structure=summary,
            format_preserved=True,
            dispatched=True,
            draft_reloaded=True,
        )

    async def read_body(_page):
        return lieju_mod._plain_body_payload("足够长的分类信息描述", 0, [])

    async def clear_sensitive(_page):
        nonlocal clear_calls
        clear_calls += 1
        events.append("cleared")

    async def restore_autofill(_page, values):
        assert values == {"联系人": "runtime-contact"}
        events.append("restored")

    async def submit_locator(_page, selectors, **_kwargs):
        assert selectors == _SUBMIT_INPUT
        return Submit()

    monkeypatch.setattr(publisher, "_step", no_op)
    monkeypatch.setattr(publisher, "_choose_category_type", no_op)
    monkeypatch.setattr(publisher, "_verify_sensitive_autofill", verify_autofill)
    monkeypatch.setattr(publisher, "_image_upload_limit", image_limit)
    monkeypatch.setattr(publisher, "_repair_plain_body", repair_body)
    monkeypatch.setattr(publisher, "_captcha_pending", no_captcha)
    monkeypatch.setattr(publisher, "_restore_autofill", restore_autofill)
    monkeypatch.setattr(publisher, "_fill_sensitive_fields", no_op)
    monkeypatch.setattr(publisher, "_validate_fresh_form_fields", no_op)
    monkeypatch.setattr(publisher, "_clear_sensitive_fields", clear_sensitive)
    monkeypatch.setattr("app.publishers.lieju.fk.choose_value", no_op)
    monkeypatch.setattr("app.publishers.lieju.fk.fill_control", no_op)
    monkeypatch.setattr("app.publishers.lieju.fk.local_image_paths", lambda *_args, **_kwargs: [])
    monkeypatch.setattr("app.publishers.lieju.fk.first_locator", submit_locator)

    result = asyncio.run(
        publisher.do_publish(
            object(),
            _account(zone_id="3"),
            Article(title="合格标题", content="足够长的分类信息描述"),
            PublishOpts(dry_run=True),
            checkpoint,
        )
    )
    assert result.platform_post_id == "dry-run"
    assert submit_clicks == 0
    assert checkpoints == []
    assert clear_calls >= 2
    assert events == ["body-repair", "verified", "cleared", "restored", "cleared"]


@pytest.mark.asyncio
async def test_lieju_plain_body_repair_registers_three_persisted_strategies(
    monkeypatch,
):
    publisher = LiejuPublisher()
    source = "## 服务介绍\n\n**可靠**，欢迎咨询。\n\n#本地服务"
    normalized = lieju_mod.fk.markdown_plain(source)
    authoritative = lieju_mod._plain_body_payload(
        normalized,
        0,
        lieju_mod._extract_topic_tags(normalized),
        markdown=source,
    )
    current = lieju_mod._plain_body_payload(
        normalized, 0, lieju_mod._extract_topic_tags(normalized)
    )
    captured = {}
    events = []

    class Page:
        async def reload(self, **kwargs):
            assert kwargs == {"wait_until": "commit", "timeout": 30000}
            events.append("reload")

        async def wait_for_load_state(self, state, **kwargs):
            assert state == "domcontentloaded"
            assert kwargs == {"timeout": 15000}
            events.append("load")

    async def execute(**kwargs):
        captured.update(kwargs)
        for strategy in kwargs["strategies"]:
            rendered = await strategy.render(kwargs["authoritative_source"])
            decoded = lieju_mod._decode_plain_body_payload(rendered)
            assert decoded["body"] == normalized
            assert decoded["topics"] == ["本地服务"]
            assert "markdown" not in decoded
        assert "save_draft" not in kwargs and "reload_draft" not in kwargs
        expected = lieju_mod._summarize_plain_body_payload(current)
        return lieju_mod.bk.BodyWriteResult(
            strategy="native_setter",
            capability="plain",
            expected_structure=expected,
            actual_structure=lieju_mod.bk.StructureSummary(),
            text_coverage=0.0,
            format_preserved=False,
            dispatched=True,
            draft_reloaded=False,
            reason="write_dispatched",
        )

    async def read_body(_page):
        raise AssertionError("正文回读不应执行")

    monkeypatch.setattr(lieju_mod.bk, "execute_body_write_repair", execute)

    result = await publisher._repair_plain_body(Page(), authoritative, [])

    assert result.draft_reloaded is False
    assert captured["authoritative_source"] == authoritative
    assert captured["capability"] == "plain"
    assert [item.strategy for item in captured["strategies"]] == [
        "native_setter",
        "text_plain_paste",
        "insert_text",
    ]
    assert events == []


@pytest.mark.asyncio
async def test_lieju_body_write_failure_has_no_format_gate_or_body_leak(monkeypatch):
    publisher = LiejuPublisher()
    secret_body = "不可泄漏的列举网正文"
    expected = lieju_mod.bk.summarize_plain_text_structure(secret_body)
    actual = lieju_mod.bk.summarize_plain_text_structure("正文缺失")

    async def exhausted(**_kwargs):
        return lieju_mod.bk.BodyWriteResult(
            strategy="insert_text",
            capability="plain",
            expected_structure=expected,
            actual_structure=actual,
            text_coverage=0.2,
            format_preserved=False,
            dispatched=False,
            draft_reloaded=False,
            reason="format_repair_exhausted",
        )

    monkeypatch.setattr(lieju_mod.bk, "execute_body_write_repair", exhausted)

    with pytest.raises(PlatformDownError, match="正文写入未确认") as caught:
        await publisher._repair_plain_body(
            object(),
            lieju_mod._plain_body_payload(
                secret_body, 2, ["本地服务"], markdown=f"**{secret_body}**"
            ),
            [],
        )

    assert type(caught.value) is PlatformDownError
    assert not hasattr(caught.value, "format_validation")
    assert caught.value.detail == "stage=unknown;strategy=insert_text"
    assert secret_body not in caught.value.detail


def test_lieju_preflight_rejects_empty_plain_description() -> None:
    with pytest.raises(ContentRejectedError, match="纯文本描述为空"):
        LiejuPublisher._preflight_article(Article(title="标题", content="  "))


def test_lieju_composite_readback_detects_missing_images_and_topics():
    expected = lieju_mod._summarize_plain_body_payload(
        lieju_mod._plain_body_payload("服务正文 #本地服务", 2, ["本地服务"])
    )
    missing_image = lieju_mod._summarize_plain_body_payload(
        lieju_mod._plain_body_payload("服务正文 #本地服务", 1, ["本地服务"])
    )
    missing_topic = lieju_mod._summarize_plain_body_payload(
        lieju_mod._plain_body_payload("服务正文", 2, [])
    )

    assert not lieju_mod.bk.format_structure_preserved(
        expected, missing_image, "plain"
    )
    assert not lieju_mod.bk.format_structure_preserved(
        expected, missing_topic, "plain"
    )


class _LiejuPlainBodyPage:
    class _Files:
        async def count(self):
            return 0

        def nth(self, _index):
            raise AssertionError("没有图片控件时不得取 nth")

    def locator(self, selector):
        assert selector == "input[type='file'][name^='local_file']"
        return self._Files()


class _LiejuDomLocator:
    def __init__(self, page, selector, index=0):
        self.page = page
        self.selector = selector
        self.index = index

    @property
    def first(self):
        return self

    def nth(self, index):
        return _LiejuDomLocator(self.page, self.selector, index)

    async def count(self):
        if self.selector == "input[type='file'][name^='local_file']":
            return 2
        return int(self.selector in self.page.controls)

    async def is_visible(self):
        return True

    async def is_enabled(self):
        return True

    async def evaluate(self, script, arg=None):
        if "disabled || el.readOnly" in script:
            return False
        if arg is not None:
            self.page.controls[self.selector] = str(arg)
            return None
        if "String(el.value" in script or "el.value ||" in script:
            return self.page.controls.get(self.selector, "")
        raise AssertionError("unexpected form control evaluation")

    async def set_input_files(self, value):
        if value == []:
            self.page.images[self.index] = ""
        else:
            self.page.images[self.index] = os.path.basename(str(value))


class _LiejuFormDomPage:
    def __init__(self):
        self.frames = [self]
        self.body = ""
        self.images = ["", ""]
        self.controls = {
            "#atc_title": "列举网表单门禁测试",
            "#atc_zone_id": "3",
            "#atc_street_id": "31",
            "#atc_leibie": "service",
            "#atc_linkman": "自动联系人",
            "#atc_dizhi": "加密地址",
            "#atc_mobphone": "13800000000",
        }

    def locator(self, selector):
        return _LiejuDomLocator(self, selector)

    async def evaluate(self, script, arg=None):
        if "window.limitnum" in script:
            return 2
        if "return {body,image_count,image_ids}" in script:
            image_ids = [value for value in self.images if value]
            return {
                "body": self.body,
                "image_count": len(image_ids),
                "image_ids": image_ids,
            }
        if isinstance(arg, list) and len(arg) == 2 and isinstance(arg[0], list):
            self.body = arg[1]
            return True
        if arg == list(_BODY):
            self.body = ""
            return True
        return None


_LIEJU_CHROMIUM_MARKDOWN = """## 服务标题

这是 **重点服务** 说明。

- 第一段
- 第二段

#本地服务

不可丢失的尾段内容。
"""


def _lieju_chromium_form() -> str:
    return """
<!doctype html>
<html><head><meta charset="utf-8"></head><body>
  <input id="atc_title" name="atc_title">
  <textarea id="atc_content" name="atc_content"></textarea>
  <select id="atc_zone_id" name="atc_zone_id">
    <option value="3">区域三</option><option value="31">区域三十一</option>
  </select>
  <select id="atc_street_id" name="atc_street_id">
    <option value="31">街道三十一</option><option value="3">街道三</option>
  </select>
  <select id="atc_leibie" name="atc_leibie">
    <option value="service">服务</option><option value="other">其他</option>
  </select>
  <input id="atc_linkman" name="atc_linkman" value="自动联系人">
  <input id="atc_dizhi" name="atc_dizhi">
  <input id="atc_mobphone" name="atc_mobphone">
  <input type="file" id="in_url1" name="local_file1">
  <input type="file" id="in_url2" name="local_file2">
  <input id="sub" type="submit" name="sub" value="发布">
  <script>
    window.limitnum = 2;
    window.fixtureMutations = 0;
    document.addEventListener('input', () => window.fixtureMutations++);
    document.addEventListener('change', () => window.fixtureMutations++);
  </script>
</body></html>
"""


async def _run_real_lieju_chromium_gate(tmp_path, damage: str = "") -> dict:
    """Write the real form, then check the remaining non-body fields."""
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page(viewport={"width": 900, "height": 700})
            await page.set_content(_lieju_chromium_form())
            first = tmp_path / "first.png"
            second = tmp_path / "second.png"
            first.write_bytes(_png_header(1))
            second.write_bytes(_png_header(2))
            image_paths = [str(first), str(second)]

            publisher = LiejuPublisher()
            account = _lieju_gate_account()
            title = "列举网 Chromium 表单门禁"
            plain = lieju_mod._markdown_plain_preserve_lines(
                _LIEJU_CHROMIUM_MARKDOWN
            )
            payload = lieju_mod._plain_body_payload(
                plain,
                2,
                lieju_mod._extract_topic_tags(plain),
                markdown=_LIEJU_CHROMIUM_MARKDOWN,
                image_ids=[first.name, second.name],
            )

            await lieju_mod.fk.fill_control(
                page, lieju_mod._TITLE, title, label="标题"
            )
            await lieju_mod.fk.choose_value(
                page, lieju_mod._ZONE, "3", label="区域"
            )
            await lieju_mod.fk.choose_value(
                page, lieju_mod._STREET, "31", label="街道"
            )
            await lieju_mod.fk.choose_value(
                page, lieju_mod._TYPE, "service", label="栏目子类别"
            )
            await publisher._fill_sensitive_fields(page, account)
            result = await publisher._repair_plain_body(
                page, payload, image_paths
            )

            if damage == "partial":
                await page.locator("#atc_content").fill(plain.splitlines()[0])
            elif damage == "newline":
                await page.locator("#atc_content").fill(plain.replace("\n", " "))
            elif damage == "markdown_reflow":
                await page.locator("#atc_content").fill(_LIEJU_CHROMIUM_MARKDOWN)
            elif damage == "image_missing":
                await page.locator("#in_url2").set_input_files([])
            elif damage == "image_order":
                await page.locator("#in_url1").set_input_files(str(second))
                await page.locator("#in_url2").set_input_files(str(first))
            elif damage == "field_missing":
                await page.locator("#atc_title").fill("")
            elif damage == "field_reorder":
                await page.locator("#atc_zone_id").select_option("31")
                await page.locator("#atc_street_id").select_option("3")

            mutations_before_gate = int(
                await page.evaluate("() => window.fixtureMutations")
            )
            checkpoint_states: list[str] = []
            error = None
            try:
                await publisher._validate_fresh_form_fields(
                    page,
                    account,
                    title,
                    {"联系人": "自动联系人"},
                    include_sensitive=True,
                )
            except (FormatRepairExhaustedError, PlatformDownError) as exc:
                error = exc
            else:
                if damage:
                    checkpoint_states.append(SUBMIT_STATE_FINAL_STARTED)

            mutations_after_gate = int(
                await page.evaluate("() => window.fixtureMutations")
            )
            snapshot = await page.evaluate(
                """() => ({
                  body:document.querySelector('#atc_content').value,
                  image_ids:['#in_url1','#in_url2'].map(sel =>
                    document.querySelector(sel).files[0]?.name || '').filter(Boolean)
                })"""
            )
            current = lieju_mod._plain_body_payload(
                snapshot["body"], len(snapshot["image_ids"]),
                lieju_mod._extract_topic_tags(snapshot["body"]),
                image_ids=snapshot["image_ids"],
            )
            fields = await page.evaluate(
                """() => ({
                  title:document.querySelector('#atc_title').value,
                  zone:document.querySelector('#atc_zone_id').value,
                  street:document.querySelector('#atc_street_id').value,
                  type:document.querySelector('#atc_leibie').value,
                  contact:document.querySelector('#atc_linkman').value,
                  address:document.querySelector('#atc_dizhi').value,
                  phone:document.querySelector('#atc_mobphone').value
                })"""
            )
        finally:
            await browser.close()
    return {
        "result": result,
        "plain": plain,
        "payload": payload,
        "current": current,
        "fields": fields,
        "error": error,
        "checkpoint_states": checkpoint_states,
        "mutations_before_gate": mutations_before_gate,
        "mutations_after_gate": mutations_after_gate,
    }


@pytest.mark.asyncio
async def test_lieju_real_chromium_plain_fields_images_and_readonly_gate(
    tmp_path,
) -> None:
    state = await _run_real_lieju_chromium_gate(tmp_path)

    result = state["result"]
    decoded = lieju_mod._decode_plain_body_payload(state["current"])
    assert result.strategy == "native_setter"
    assert result.capability == "plain"
    assert result.dispatched is True
    assert result.draft_reloaded is False
    assert result.reason == "write_dispatched"
    assert decoded["body"] == state["plain"]
    assert decoded["image_ids"] == ["first.png", "second.png"]
    assert decoded["topics"] == ["本地服务"]
    assert all(marker not in decoded["body"] for marker in ("##", "**", "- "))
    assert "\n" in decoded["body"]
    assert state["fields"] == {
        "title": "列举网 Chromium 表单门禁",
        "zone": "3",
        "street": "31",
        "type": "service",
        "contact": "自动联系人",
        "address": "加密地址",
        "phone": "13800000000",
    }
    assert state["error"] is None
    assert state["checkpoint_states"] == []
    assert state["mutations_after_gate"] == state["mutations_before_gate"]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "damage",
    ["field_missing", "field_reorder"],
)
async def test_lieju_form_field_gate_fails_before_checkpoint(
    tmp_path, damage: str
) -> None:
    state = await _run_real_lieju_chromium_gate(tmp_path, damage)

    assert isinstance(state["error"], PlatformDownError)
    assert "回读不一致" in state["error"].message
    assert state["result"].reason == "write_dispatched"
    assert state["result"].draft_reloaded is False
    assert state["checkpoint_states"] == []
    assert state["mutations_after_gate"] == state["mutations_before_gate"]


def _lieju_gate_account():
    return Account(
        id=1,
        platform_code="lieju",
        extra_config={
            "zone_id": "3",
            "street_id": "31",
            "leibie": "service",
        },
        sensitive_config={
            "business_address": "加密地址",
            "contact_phone": "13800000000",
        },
    )


@pytest.mark.asyncio
async def test_lieju_real_form_dom_repair_preserves_newlines_and_image_order(
    monkeypatch,
):
    publisher = LiejuPublisher()
    page = _LiejuFormDomPage()
    body = "第一行服务说明\n第二行服务说明 #本地服务"
    image_paths = ["/tmp/first.jpg", "/tmp/second.jpg"]
    payload = lieju_mod._plain_body_payload(
        body,
        2,
        ["本地服务"],
        markdown=body,
        image_ids=["first.jpg", "second.jpg"],
    )

    async def no_sleep(*_args, **_kwargs):
        return None

    monkeypatch.setattr(lieju_mod.asyncio, "sleep", no_sleep)
    result = await publisher._repair_plain_body(page, payload, image_paths)

    assert result.dispatched is True
    assert result.draft_reloaded is False
    assert page.body == body
    assert page.images == ["first.jpg", "second.jpg"]




@pytest.mark.asyncio
@pytest.mark.parametrize(
    "selector",
    [
        "#atc_title",
        "#atc_zone_id",
        "#atc_street_id",
        "#atc_leibie",
        "#atc_linkman",
        "#atc_dizhi",
        "#atc_mobphone",
    ],
)
async def test_lieju_fresh_field_gate_rejects_pollution_before_checkpoint(
    selector,
):
    publisher = LiejuPublisher()
    page = _LiejuFormDomPage()
    page.controls[selector] = "污染值"
    checkpoint = []

    with pytest.raises(PlatformDownError, match="回读不一致"):
        await publisher._validate_fresh_form_fields(
            page,
            _lieju_gate_account(),
            "列举网表单门禁测试",
            {"联系人": "自动联系人"},
            include_sensitive=True,
        )
        checkpoint.append(SUBMIT_STATE_FINAL_STARTED)

    assert checkpoint == []


@pytest.mark.asyncio
@pytest.mark.parametrize("exact_selector", _BODY)
async def test_lieju_plain_body_runtime_accepts_only_exact_controls(
    monkeypatch, exact_selector
):
    publisher = LiejuPublisher()
    body = "精确正文控件测试 #本地服务"
    available = {
        exact_selector,
        "input[name='atc_title']",
        "textarea[name='comment']",
        "[contenteditable='true']",
    }
    state = {selector: "诱导内容" for selector in available}
    touched = []

    async def detector_must_not_run(*_args, **_kwargs):
        raise AssertionError("列举网纯文本正文不得调用通用编辑器检测")

    async def eval_script(_page, _selector, *, default, _arg, _func):
        selectors = _arg[0] if _arg and isinstance(_arg[0], list) else _arg
        assert selectors == list(_BODY)
        selected = next((item for item in selectors if item in available), None)
        if isinstance(_arg, list) and len(_arg) == 2 and isinstance(_arg[0], list):
            if selected is None:
                return False
            state[selected] = _arg[1]
            touched.append(selected)
            return True
        if "return {body,image_count" in _func:
            return {
                "body": state.get(selected, "") if selected else "",
                "image_count": 0,
            }
        if selected is None:
            return False
        state[selected] = ""
        touched.append(selected)
        return True

    async def no_sleep(_seconds):
        return None

    monkeypatch.setattr(lieju_mod.fk, "detect_body_editor", detector_must_not_run)
    monkeypatch.setattr(lieju_mod.bk, "eval_script", eval_script)
    monkeypatch.setattr(lieju_mod.asyncio, "sleep", no_sleep)

    result = await publisher._repair_plain_body(
        _LiejuPlainBodyPage(),
        lieju_mod._plain_body_payload(
            body, 0, ["本地服务"], markdown=body
        ),
        [],
    )

    assert result.dispatched
    assert state[exact_selector] == body
    assert set(touched) == {exact_selector}
    assert state["input[name='atc_title']"] == "诱导内容"
    assert state["textarea[name='comment']"] == "诱导内容"
    assert state["[contenteditable='true']"] == "诱导内容"


@pytest.mark.asyncio
async def test_lieju_plain_body_missing_exact_control_fails_before_write_or_checkpoint(
    monkeypatch,
):
    publisher = LiejuPublisher()
    generic_controls = {
        "input[name='atc_title']",
        "textarea[name='comment']",
        "textarea",
        "[contenteditable='true']",
    }
    writes = []
    checkpoints = []

    async def detector_must_not_run(*_args, **_kwargs):
        raise AssertionError("缺少精确正文控件时也不得调用通用编辑器检测")

    async def eval_script(_page, _selector, *, default, _arg, _func):
        selectors = _arg[0] if _arg and isinstance(_arg[0], list) else _arg
        assert selectors == list(_BODY)
        assert not generic_controls.intersection(selectors)
        if isinstance(_arg, list) and len(_arg) == 2 and isinstance(_arg[0], list):
            writes.append(_arg[1])
        if "return {body,image_count" in _func:
            return {"body": "", "image_count": 0}
        return default

    async def checkpoint(*args):
        checkpoints.append(args)

    async def no_op(*_args, **_kwargs):
        return None

    async def no_images(_page):
        return 0

    monkeypatch.setattr(lieju_mod.fk, "detect_body_editor", detector_must_not_run)
    monkeypatch.setattr(lieju_mod.bk, "eval_script", eval_script)
    monkeypatch.setattr(lieju_mod.fk, "choose_value", no_op)
    monkeypatch.setattr(lieju_mod.fk, "fill_control", no_op)
    monkeypatch.setattr(lieju_mod.fk, "local_image_paths", lambda *_args, **_kwargs: [])
    monkeypatch.setattr(publisher, "_choose_category_type", no_op)
    monkeypatch.setattr(publisher, "_image_upload_limit", no_images)

    with pytest.raises(PlatformDownError, match="最终提交前中止"):
        await publisher._fill_and_validate(
            _LiejuPlainBodyPage(),
            _account(zone_id="3"),
            Article(title="精确控件缺失测试", content="正文"),
            PublishOpts(dry_run=False),
            checkpoint,
        )

    assert writes == []
    assert all(state != SUBMIT_STATE_FINAL_STARTED for _message, state in checkpoints)


class _LiejuSubmitPage:
    def __init__(self):
        self.url = "https://post.lieju.com/1/74/"
        self.body_text = ""
        self.links = []
        self.listeners = {}

    def on(self, event, callback):
        self.listeners[event] = callback

    def remove_listener(self, event, callback):
        if self.listeners.get(event) is callback:
            self.listeners.pop(event, None)


class _LiejuSubmitButton:
    def __init__(self, page, after_click):
        self.page = page
        self.after_click = after_click
        self.clicks = 0

    async def is_visible(self):
        return True

    async def is_enabled(self):
        return True

    async def scroll_into_view_if_needed(self, **_kwargs):
        return None

    async def click(self, **_kwargs):
        self.clicks += 1
        await self.after_click(self.page)


class _LiejuPostRequest:
    method = "POST"

    def __init__(self, payload: bytes):
        self.post_data_buffer = payload


class _LiejuPostResponse:
    status = 200

    def __init__(self, payload: bytes, body: str = "信息发布成功 id=98765432"):
        self.url = "https://post.lieju.com/submit?id=98765432"
        self.request = _LiejuPostRequest(payload)
        self._body = body

    async def text(self):
        return self._body


def _wire_lieju_submit(monkeypatch, publisher, page, button):
    async def submit_locator(_page, selectors, **_kwargs):
        assert _page is page
        assert selectors == _SUBMIT_INPUT
        return button

    async def body_text(_page):
        return _page.body_text

    async def page_links(_page):
        return list(_page.links)

    monkeypatch.setattr("app.publishers.lieju.fk.first_locator", submit_locator)
    monkeypatch.setattr(publisher, "_page_body_text", body_text)
    monkeypatch.setattr(publisher, "_page_links", page_links)


def test_lieju_real_submit_clicks_once_and_requires_strong_success(monkeypatch):
    publisher = LiejuPublisher()
    page = _LiejuSubmitPage()

    async def success_after_click(current_page):
        current_page.url = "https://www.lieju.com/1/98765432.html"
        current_page.body_text = "信息发布成功"

    button = _LiejuSubmitButton(page, success_after_click)
    _wire_lieju_submit(monkeypatch, publisher, page, button)

    with pytest.raises(UnknownError, match="未取得明确成功或失败证据"):
        asyncio.run(publisher._submit_once(page, timeout=0.1))
    assert button.clicks == 1

    with pytest.raises(UnknownError, match="禁止再次点击"):
        asyncio.run(publisher._submit_once(page, timeout=0.1))
    assert button.clicks == 1


@pytest.mark.asyncio
async def test_lieju_real_success_requires_matching_actual_post_payload(monkeypatch):
    publisher = LiejuPublisher()
    page = _LiejuSubmitPage()
    body = "完整分类信息描述\n#本地服务"
    expected_payload = lieju_mod._plain_body_payload(
        body, 1, ["本地服务"], image_ids=["cover.jpg"]
    )
    summary = lieju_mod._summarize_plain_body_payload(expected_payload)
    body_write = lieju_mod.bk.BodyWriteResult(
        strategy="native_setter",
        capability="plain",
        expected_structure=summary,
        actual_structure=summary,
        text_coverage=1.0,
        format_preserved=True,
        dispatched=True,
        draft_reloaded=False,
        reason="draft_reload_not_supported",
    )
    multipart = (
        "Content-Disposition: form-data; name=atc_content\r\n\r\n"
        f"{body}\r\n"
        'Content-Disposition: form-data; name=local_file1; filename="cover.jpg"\r\n'
    ).encode()

    async def success_after_click(current_page):
        response = _LiejuPostResponse(multipart)
        current_page.listeners["response"](response)

    button = _LiejuSubmitButton(page, success_after_click)
    _wire_lieju_submit(monkeypatch, publisher, page, button)

    result = await publisher._submit_once(  # noqa: SLF001
        page,
        timeout=0.2,
        expected_payload=expected_payload,
        body_write=body_write,
    )

    assert result.platform_post_id == "98765432"
    assert button.clicks == 1


@pytest.mark.asyncio
async def test_lieju_success_response_with_partial_post_payload_stays_unknown(monkeypatch):
    publisher = LiejuPublisher()
    page = _LiejuSubmitPage()
    body = "完整分类信息描述\n不可丢失的结尾"
    expected_payload = lieju_mod._plain_body_payload(body, 0, [])

    async def partial_after_click(current_page):
        current_page.listeners["response"](
            _LiejuPostResponse(b"atc_content=" + body.splitlines()[0].encode())
        )

    button = _LiejuSubmitButton(page, partial_after_click)
    _wire_lieju_submit(monkeypatch, publisher, page, button)

    with pytest.raises(UnknownError, match="未取得明确成功或失败证据"):
        await publisher._submit_once(  # noqa: SLF001
            page, timeout=0.05, expected_payload=expected_payload
        )
    assert button.clicks == 1


@pytest.mark.asyncio
async def test_lieju_post_payload_body_must_be_in_exact_content_field() -> None:
    body = "不能只出现在无关字段中的完整正文"
    expected = lieju_mod._plain_body_payload(body, 0, [])
    unrelated = _LiejuPostRequest(
        f'name="other_field"\r\n\r\n{body}\r\n'.encode()
    )

    assert not await LiejuPublisher._request_matches_plain_payload(  # noqa: SLF001
        unrelated, expected
    )


def test_lieju_real_submit_explicit_error_never_retries(monkeypatch):
    publisher = LiejuPublisher()
    page = _LiejuSubmitPage()

    async def error_after_click(current_page):
        current_page.body_text = "发布失败：标题不能为空"

    button = _LiejuSubmitButton(page, error_after_click)
    _wire_lieju_submit(monkeypatch, publisher, page, button)

    with pytest.raises(ContentRejectedError, match="明确拒绝"):
        asyncio.run(publisher._submit_once(page, timeout=0.1))
    with pytest.raises(UnknownError, match="禁止再次点击"):
        asyncio.run(publisher._submit_once(page, timeout=0.1))
    assert button.clicks == 1


def test_lieju_real_submit_unknown_navigation_does_not_retry(monkeypatch):
    publisher = LiejuPublisher()
    page = _LiejuSubmitPage()

    async def unknown_after_click(current_page):
        current_page.url = "https://www.lieju.com/member/"
        current_page.body_text = "正在处理"

    button = _LiejuSubmitButton(page, unknown_after_click)
    _wire_lieju_submit(monkeypatch, publisher, page, button)

    with pytest.raises(UnknownError, match="未取得明确成功或失败证据"):
        asyncio.run(publisher._submit_once(page, timeout=0.01))
    with pytest.raises(UnknownError, match="禁止再次点击"):
        asyncio.run(publisher._submit_once(page, timeout=0.01))
    assert button.clicks == 1


def test_lieju_real_submit_success_text_without_real_id_is_unknown(monkeypatch):
    publisher = LiejuPublisher()
    page = _LiejuSubmitPage()

    async def success_without_id(current_page):
        current_page.url = "https://www.lieju.com/member/"
        current_page.body_text = "信息发布成功"

    button = _LiejuSubmitButton(page, success_without_id)
    _wire_lieju_submit(monkeypatch, publisher, page, button)

    with pytest.raises(UnknownError, match="未取得明确成功或失败证据"):
        asyncio.run(publisher._submit_once(page, timeout=0.01))
    with pytest.raises(UnknownError, match="禁止再次点击"):
        asyncio.run(publisher._submit_once(page, timeout=0.01))
    assert button.clicks == 1


@pytest.mark.asyncio
async def test_lieju_checkpoint_failure_prevents_final_click(monkeypatch):
    publisher = LiejuPublisher()
    body = "完整分类信息描述 #本地服务"
    payload = lieju_mod._plain_body_payload(body, 0, ["本地服务"])
    summary = lieju_mod._summarize_plain_body_payload(payload)
    body_result = lieju_mod.bk.BodyWriteResult(
        strategy="native_setter",
        capability="plain",
        expected_structure=summary,
        actual_structure=summary,
        text_coverage=1.0,
        format_preserved=True,
        dispatched=True,
        draft_reloaded=False,
        reason="draft_reload_not_supported",
    )
    publisher._choose_category_type = AsyncMock()  # noqa: SLF001
    publisher._image_upload_limit = AsyncMock(return_value=0)  # noqa: SLF001
    publisher._repair_plain_body = AsyncMock(return_value=body_result)  # noqa: SLF001
    publisher._verify_sensitive_autofill = AsyncMock(return_value={})  # noqa: SLF001
    publisher._validate_fresh_form_fields = AsyncMock()  # noqa: SLF001
    publisher._clear_sensitive_fields = AsyncMock()  # noqa: SLF001
    publisher._captcha_pending = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._restore_autofill = AsyncMock()  # noqa: SLF001
    publisher._fill_sensitive_fields = AsyncMock()  # noqa: SLF001
    publisher._submit_once = AsyncMock(  # noqa: SLF001
        side_effect=AssertionError("checkpoint failed before final click")
    )
    monkeypatch.setattr(lieju_mod.fk, "choose_value", AsyncMock())
    monkeypatch.setattr(lieju_mod.fk, "fill_control", AsyncMock())
    monkeypatch.setattr(lieju_mod.fk, "local_image_paths", lambda *_args, **_kwargs: [])

    async def on_step(_message, state=""):
        if state == SUBMIT_STATE_FINAL_STARTED:
            raise RuntimeError("checkpoint unavailable")

    with pytest.raises(RuntimeError, match="checkpoint unavailable"):
        await publisher._fill_and_validate(  # noqa: SLF001
            object(),
            _account(zone_id="3"),
            Article(title="列举网检查点测试", content=body),
            PublishOpts(dry_run=False),
            on_step,
        )

    publisher._submit_once.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_lieju_management_link_cannot_supply_current_post_id(monkeypatch):
    publisher = LiejuPublisher()

    class Page:
        url = "https://www.lieju.com/member/"

    page = Page()
    monkeypatch.setattr(
        publisher,
        "_page_links",
        AsyncMock(return_value=["https://www.lieju.com/1/98765432.html"]),
    )
    result = await publisher._success_result(  # noqa: SLF001
        page,
        before_url="https://post.lieju.com/1/74/",
        response_url="",
        evidence_text="信息发布成功",
    )

    assert result is None


@pytest.mark.asyncio
async def test_lieju_management_fallback_rejects_ambiguous_post_ids(monkeypatch):
    publisher = LiejuPublisher()

    class Page:
        url = "https://www.lieju.com/member/"

    monkeypatch.setattr(
        publisher,
        "_page_links",
        AsyncMock(
            return_value=[
                "https://www.lieju.com/1/98765432.html",
                "https://www.lieju.com/1/98765433.html",
            ]
        ),
    )
    result = await publisher._success_result(  # noqa: SLF001
        Page(),
        before_url="https://post.lieju.com/1/74/",
        response_url="",
        evidence_text="信息发布成功",
    )

    assert result is None


@pytest.mark.asyncio
async def test_lieju_verified_submit_response_without_id_is_receipt(monkeypatch):
    publisher = LiejuPublisher()
    page = _LiejuSubmitPage()
    body = "完整分类信息描述"
    expected_payload = lieju_mod._plain_body_payload(body, 0, [])

    async def after_click(current_page):
        response = _LiejuPostResponse(
            b"atc_content=" + body.encode(), body="信息发布成功"
        )
        response.url = "https://post.lieju.com/submit"
        current_page.listeners["response"](response)

    button = _LiejuSubmitButton(page, after_click)
    _wire_lieju_submit(monkeypatch, publisher, page, button)
    result = await publisher._submit_once(
        page, timeout=0.2, expected_payload=expected_payload
    )
    assert result.submission_receipt == "publish_api_accepted"
    assert not result.platform_post_id
    assert button.clicks == 1
