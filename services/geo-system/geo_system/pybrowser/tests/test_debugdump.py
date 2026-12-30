"""发文失败现场调试包(app/debugdump.py)单测(不需真浏览器,全用 duck-typed 假对象)。

覆盖:
  - 纯辅助:_cap_text 截断 / _sanitize 文件名 / _new_bundle_dir 相对路径 / _prune_bundles 轮转。
  - FailureRecorder:console/network 环形缓冲累积 + 失败请求登记。
  - capture():page 关闭前采集纯结构计数和网络元数据，
    返回相对路径;采集子步抛错也绝不掀翻整体(单步兜底)。
"""

import os
import stat

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

import json  # noqa: E402
import logging  # noqa: E402

import app.debugdump as dd  # noqa: E402


# ── 纯辅助 ────────────────────────────────────────────────────────────────────
def test_log_ring_applies_publish_allowlist_to_message_fields_and_logger_name():
    record = logging.LogRecord(
        "publishers.PRIVATE_ARTICLE_TITLE",
        logging.WARNING,
        __file__,
        1,
        "PRIVATE ARTICLE BODY",
        (),
        None,
    )
    record.fields = {"err": "PRIVATE EXCEPTION BODY", "record_id": 9}
    ring = dd._LogRing()

    ring.emit(record)

    assert len(ring.buf) == 1
    _, _, logger_name, message = ring.buf[0]
    assert logger_name == "publish"
    assert "PRIVATE" not in message
    assert json.loads(message) == {
        "logger": "publish",
        "msg": "publish_event",
        "record_id": 9,
    }


def test_cap_text_truncates():
    assert dd._cap_text("abc", 10) == "abc"
    long = "x" * 100
    out = dd._cap_text(long, 10)
    assert out.startswith("x" * 10)
    assert "truncated" in out
    assert dd._cap_text(None) == ""


def test_sanitize_html_snapshot_removes_inline_credentials_but_keeps_dom():
    jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.signature_value"
    html = (
        '<html><head><script src="https://cdn.example/app.js"></script>'
        f'<script>window.__INIT_AUTH__={{"access_token":"{jwt}"}};</script></head>'
        f'<body data-auth-token="{jwt}"><input value="headline"></body></html>'
    )

    out = dd._sanitize_html_snapshot(html)

    assert "window.__INIT_AUTH__" not in out
    assert jwt not in out
    assert "headline" not in out
    assert "access_token" not in out
    assert "<html>" in out and '<input>' in out


def test_sanitize_html_snapshot_redacts_bearer_and_named_secret_attributes():
    html = '<div authorization="Bearer abcdefghijklmnop" data-x="ok" cookie="sid=secret"></div>'
    out = dd._sanitize_html_snapshot(html)
    assert "abcdefghijklmnop" not in out
    assert "sid=secret" not in out
    assert "data-x" not in out


def test_sanitize_filename():
    assert dd._sanitize("bilibili") == "bilibili"
    assert dd._sanitize("a/b\\c:d*e") == "a_b_c_d_e"
    assert dd._sanitize("") == "x"
    assert len(dd._sanitize("y" * 100)) <= 40


def test_new_bundle_dir_relative(tmp_path):
    class _Cfg:
        storage_dir = str(tmp_path)

    class _Acc:
        id = 7

    abs_dir, rel = dd._new_bundle_dir(str(tmp_path / "selfmedia_debug"), _Cfg(), "bilibili", _Acc())
    assert os.path.isdir(abs_dir)
    assert stat.S_IMODE(os.stat(abs_dir).st_mode) == 0o700
    assert stat.S_IMODE(os.stat(os.path.dirname(abs_dir)).st_mode) == 0o700
    assert stat.S_IMODE(os.stat(tmp_path / "selfmedia_debug").st_mode) == 0o700
    # 相对路径以 selfmedia_debug/ 开头,Go 可在 storage 根下解析。
    assert rel.startswith("selfmedia_debug/")
    assert "bilibili" in rel and "acc7" in rel


def test_private_writers_enforce_owner_only_modes(tmp_path):
    bundle = tmp_path / "bundle"
    bundle.mkdir(mode=0o755)
    text_path = bundle / "manifest.json"
    bytes_path = bundle / "screenshot.png"
    text_path.write_text("old", encoding="utf-8")
    bytes_path.write_bytes(b"old")
    os.chmod(text_path, 0o644)
    os.chmod(bytes_path, 0o666)

    dd._write_text(str(bundle), "manifest.json", "new")
    dd._write_bytes(str(bundle), "screenshot.png", b"new")

    assert stat.S_IMODE(bundle.stat().st_mode) == 0o700
    assert stat.S_IMODE(text_path.stat().st_mode) == 0o600
    assert stat.S_IMODE(bytes_path.stat().st_mode) == 0o600


def test_prune_bundles_by_count(tmp_path):
    base = str(tmp_path)
    # 造 5 个调试包目录(同一天),设不同 mtime。
    made = []
    for i in range(5):
        d = os.path.join(base, "2026-06-29", f"b{i}")
        os.makedirs(d, exist_ok=True)
        with open(os.path.join(d, "x.txt"), "w") as fh:
            fh.write("x")
        os.utime(d, (1000 + i, 1000 + i))  # b0 最旧 … b4 最新
        made.append(d)
    dd._prune_bundles(base, max_bundles=2, max_age_days=0)
    survivors = sorted(os.listdir(os.path.join(base, "2026-06-29")))
    # 只留最新 2 个(b3,b4)。
    assert survivors == ["b3", "b4"], survivors


# ── 假对象 ────────────────────────────────────────────────────────────────────
class _FakeMsg:
    def __init__(self, type_, text):
        self.type = type_
        self.text = text
        self.location = {"url": "https://example.com/app.js", "lineNumber": 12}


class _FakeReq:
    def __init__(self, method, url, rtype, headers=None, post_data=None):
        self.method = method
        self.url = url
        self.resource_type = rtype
        self.headers = headers or {}
        self.post_data = post_data
        self.failure = None


class _FakeResp:
    def __init__(self, req, status, headers=None, text=""):
        self.request = req
        self.status = status
        self.status_text = "OK" if status == 200 else "ERR"
        self.headers = headers or {}
        self._text = text
        self.from_service_worker = False

    async def text(self):
        return self._text


class _FakeFrame:
    def __init__(self, url, html, ls=None, ss=None):
        self.url = url
        self._html = html
        self._ls = ls or {}
        self._ss = ss or {}

    async def content(self):
        return self._html

    async def evaluate(self, _js):
        return {"tags": {"html": 1, "body": 1}, "editable_count": 1,
                "iframe_count": 0, "input_count": 0, "button_count": 1}


class _FakeContext:
    def __init__(self, cookies):
        self._cookies = cookies

    async def cookies(self):
        return self._cookies


class _FakePage:
    def __init__(self):
        self.url = "https://member.bilibili.com/editor"
        self.main_frame = _FakeFrame("https://member.bilibili.com", "<html>main</html>", {"tok": "abc"})
        self._child = _FakeFrame("https://member.bilibili.com/iframe", "<html>child</html>")
        self.frames = [self.main_frame, self._child]
        self.context = _FakeContext([{"name": "SESSDATA", "value": "secret", "domain": ".bilibili.com"}])
        self.handlers: dict = {}

    def on(self, ev, cb):
        self.handlers.setdefault(ev, []).append(cb)

    def remove_listener(self, ev, cb):
        self.handlers.get(ev, []).remove(cb)

    async def title(self):
        return "B站编辑器"

    async def screenshot(self, **_kw):
        return b"\x89PNG\r\n\x1a\nFAKEPNG"

    async def content(self):
        return "<html><body>main</body></html>"

    async def evaluate(self, _js):
        return {"tags": {"html": 1, "body": 1}, "editable_count": 1,
                "iframe_count": 1, "input_count": 1, "button_count": 2}


def _recorder(tmp_path, page):
    return dd.FailureRecorder(
        page, platform_code="bilibili", account=None, article=None, opts=None, base_dir=str(tmp_path)
    )


# ── 监听累积 ──────────────────────────────────────────────────────────────────
def test_attach_registers_listeners(tmp_path):
    page = _FakePage()
    rec = _recorder(tmp_path, page)
    rec.attach()
    for ev in ("console", "pageerror", "request", "response", "requestfailed"):
        assert page.handlers.get(ev), f"{ev} 未挂监听"
    rec.detach()
    for ev in ("console", "request"):
        assert not page.handlers.get(ev), f"{ev} 未摘除"


def test_network_and_console_accumulate(tmp_path):
    page = _FakePage()
    rec = _recorder(tmp_path, page)
    rec.attach()
    rec._on_console(_FakeMsg("error", "boom"))
    req = _FakeReq("POST", "https://api.bilibili.com/create", "xhr", {"x": "1"}, '{"title":"t"}')
    rec._on_request(req)
    rec._on_response(_FakeResp(req, 200, {"y": "2"}, '{"ok":true}'))
    # 失败请求。
    req2 = _FakeReq("GET", "https://api.bilibili.com/down", "fetch")
    rec._on_request(req2)
    req2.failure = "net::ERR_TIMED_OUT"
    rec._on_requestfailed(req2)

    assert len(rec._console) == 1
    assert len(rec._net) == 2
    e = rec._net[0]
    assert e.method == "POST" and not hasattr(e, "request_body")
    e2 = rec._net[1]
    assert e2.failure == "request_failed"


def test_net_index_does_not_leak_on_eviction(tmp_path):
    """环形缓冲溢出时 _by_req 索引必须按 req_id 精确摘除被挤出项,绝不无界增长(回归 0629 审查发现)。"""
    page = _FakePage()
    rec = _recorder(tmp_path, page)
    rec.attach()
    cap = rec._net.maxlen
    # 推 2 倍容量的请求;deque 恒为 maxlen,索引 dict 不得超过 maxlen。
    for i in range(cap * 2):
        rec._on_request(_FakeReq("GET", f"https://x/{i}", "image"))
    assert len(rec._net) == cap
    assert len(rec._by_req) <= cap, f"_by_req 漏增到 {len(rec._by_req)}(应 ≤ {cap})"


async def test_capture_writes_bundle(tmp_path):
    import logging

    page = _FakePage()
    rec = _recorder(tmp_path, page)
    rec.attach()
    secret = "PRIVATE_ARTICLE_AND_TOKEN_123"
    rec._on_console(_FakeMsg("error", secret))
    rec._on_pageerror(f"ReferenceError: {secret}")
    # 发布器动作轨迹:模拟 publisher 打一条结构化日志,应被日志环捕获并写进 publisher.log。
    logging.getLogger("publishers.bilibili").info("点发布", extra={"fields": {"x": 700, "via": "red-centroid"}})
    req = _FakeReq(
        "POST",
        f"https://api.bilibili.com/create?token={secret}",
        "xhr",
        {"authorization": f"Bearer {secret}", "content-type": "application/json"},
        f'{{"title":"{secret}"}}',
    )
    rec._on_request(req)
    rec._on_response(_FakeResp(req, 500, {"y": "2"}, '{"code":-1,"msg":"fail"}'))

    rel = await rec.capture("platform_down", f"标题框未出现 {secret}", RuntimeError(secret))
    assert rel  # 返回相对/绝对路径
    rec.detach()  # 停时间线任务,避免泄漏

    # 找到刚落的 bundle 目录。
    days = os.listdir(tmp_path)
    assert days
    day_dir = os.path.join(str(tmp_path), days[0])
    bundles = os.listdir(day_dir)
    assert len(bundles) == 1
    bdir = os.path.join(day_dir, bundles[0])
    assert stat.S_IMODE(os.stat(day_dir).st_mode) == 0o700
    assert stat.S_IMODE(os.stat(bdir).st_mode) == 0o700

    for f in ("manifest.json", "network.json", "console.log", "error.txt", "dom_shape.json", "pageerrors.log"):
        path = os.path.join(bdir, f)
        assert os.path.exists(path), f"缺文件 {f}"
        assert stat.S_IMODE(os.stat(path).st_mode) == 0o600, f"文件权限不安全 {f}"

    manifest = json.loads(open(os.path.join(bdir, "manifest.json"), encoding="utf-8").read())
    assert manifest["platform_code"] == "bilibili"
    assert manifest["error_code"] == "platform_down"
    assert manifest["counts"]["network"] == 1
    # 非 2xx 进失败概要。
    assert any(x["status"] == 500 for x in manifest["network_failures"])
    # 子 frame 只留下计数，不落 HTML。
    assert manifest["counts"]["frames"] == 1

    net = json.loads(open(os.path.join(bdir, "network.json"), encoding="utf-8").read())
    assert "request_body" not in net[0]
    assert "response_body" not in net[0]
    assert "cookies.json" not in manifest["files"]
    assert "storage.json" not in manifest["files"]
    assert "screenshot.png" not in manifest["files"]
    assert "publisher.log" not in manifest["files"]
    assert not os.path.exists(os.path.join(bdir, "page.html"))
    assert not os.path.exists(os.path.join(bdir, "frames"))
    shape = json.loads(open(os.path.join(bdir, "dom_shape.json"), encoding="utf-8").read())
    assert shape["editable_count"] == 1
    persisted = b"".join(
        open(os.path.join(bdir, name), "rb").read()
        for name in os.listdir(bdir)
        if os.path.isfile(os.path.join(bdir, name))
    )
    assert secret.encode() not in persisted


async def test_capture_disabled_returns_none(tmp_path):
    import types

    page = _FakePage()
    rec = _recorder(tmp_path, page)
    # 关闭总开关 → 不采集(Config 是 frozen,直接替换 recorder 持有的 _cfg 为一个最小替身)。
    rec._cfg = types.SimpleNamespace(debug_capture=False)
    rel = await rec.capture("unknown", "x", RuntimeError("y"))
    assert rel is None
    assert not os.listdir(tmp_path)


# ── redact_proxy_url:代理出口脱敏(manifest 记出口,凭据绝不入包)────────────────
def test_redact_proxy_url_strips_credentials():
    assert dd.redact_proxy_url("http://user:pass@1.2.3.4:8080") == "http://1.2.3.4:8080"
    assert dd.redact_proxy_url("socks5://u:p@proxy.example.com:1080") == "socks5://proxy.example.com:1080"


def test_redact_proxy_url_keeps_plain_forms():
    assert dd.redact_proxy_url("http://1.2.3.4:8080") == "http://1.2.3.4:8080"
    assert dd.redact_proxy_url("1.2.3.4:8080") == "1.2.3.4:8080"      # 裸 host:port(无 scheme)
    assert dd.redact_proxy_url("http://1.2.3.4") == "http://1.2.3.4"  # 无端口


def test_redact_proxy_url_empty_and_garbage():
    assert dd.redact_proxy_url("") == ""          # 直连
    assert dd.redact_proxy_url("   ") == ""
    # 解析不出 host / 非法 port:宁可整体打码,不冒漏凭据的险。
    assert dd.redact_proxy_url("http://user:pass@") == "<redacted>"
    assert dd.redact_proxy_url("http://u:p@host:notaport") == "<redacted>"
