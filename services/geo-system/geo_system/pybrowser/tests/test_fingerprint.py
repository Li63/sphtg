"""指纹派生测试(逐字节移植 Go 的护栏)。

校验:① FNV-1a 算法正确(标准向量,须与 Go hash/fnv 一致);② 同账号派生稳定;
③ UA/platform 配对、各维度取自池;④ OverrideJS 含关键反检测段;⑤ UA 对齐与 Client Hints 一致。

⚠️ 阶段2 必补**Go-output golden**:在 Go 侧加 export 测试导出 deriveFingerprint(accountID) 的
   JSON,Python derive 逐账号逐字段比对。指纹漂移 = 风控。
"""

from app.pool import fingerprint as fp


def test_fnv1a32_known_vectors():
    # FNV-1a 32 标准向量(与 Go hash/fnv.New32a 一致)。
    assert fp.fnv1a32(b"") == 0x811C9DC5
    assert fp.fnv1a32(b"a") == 0xE40C292C
    assert fp.fnv1a32(b"foobar") == 0xBF9CF968


def test_derive_is_stable_per_account():
    assert fp.derive(123456) == fp.derive(123456)  # 同账号永远同指纹


def test_derive_fields_from_pools_and_paired():
    f = fp.derive(987654321)
    assert f.ua in fp._UA_POOL
    # platform 必须与 UA 同索引配对(防 macOS UA 配 Win32)。
    assert f.platform == fp._PLATFORM_POOL[fp._UA_POOL.index(f.ua)]
    assert f.viewport in fp._VIEWPORT_POOL
    assert (f.webgl_vendor, f.webgl_renderer) in fp._WEBGL_POOL
    assert (f.device_memory, f.hardware_concurrency) in fp._HARDWARE_POOL
    assert (f.connection_rtt, f.connection_downlink) in fp._NETWORK_POOL
    assert f.accept_language in fp._LANGUAGE_POOL
    assert f.timezone in fp._TIMEZONE_POOL


def test_override_js_has_critical_segments():
    js = fp.derive(42).override_js()
    # 命门段落必须在,且占位 token 全部已替换。
    assert "Navigator.prototype" in js  # webdriver 覆到原型层(反检测 #1/#20)
    assert "visibilityState" in js  # 否则豆包后台暂停 SSE
    assert "navigator.language" in js  # 单数对齐(豆包代理 IP 渲染中文)
    assert "outerWidth" in js
    assert "availHeight" in js  # screen 几何整组(反检测 #11)
    assert "hasFocus" in js  # 缓解 visibility 互搏(反检测 #24)
    assert "indexOf('cdc_')" not in js  # 已删给错框架的清理逻辑(反检测 #2;注释里提及不算)
    assert "%%" not in js  # 不能残留未替换的占位


def test_worker_override_js_consistent_with_main():
    # Worker 脚本必须 spoof hardwareConcurrency/deviceMemory/WebGL,且值与主线程一致(反检测 #28)。
    f = fp.derive(7)
    wjs = f.worker_override_js()
    assert "hardwareConcurrency" in wjs
    assert "deviceMemory" in wjs
    assert "WebGLRenderingContext" in wjs
    assert str(f.hardware_concurrency) in wjs
    assert f.webgl_renderer in wjs
    # worker 无 document/window:不应注入 visibilityState/outerWidth
    assert "visibilityState" not in wjs
    assert "%%" not in wjs


def test_languages_parsed_as_proper_array():
    # 修正 Go 的 tell:多元素 tag 数组,去权重 q。
    assert fp._parse_languages("zh-CN,zh;q=0.9,en;q=0.8") == ["zh-CN", "zh", "en"]
    assert fp._parse_languages("zh-CN,zh;q=0.9") == ["zh-CN", "zh"]
    # 注入到 JS 里应是数组而非单元素全串。
    js = fp.derive(1).override_js()
    assert '"zh-CN,zh;q=0.9"' not in js  # 绝不能出现整串塞数组的形态


def test_ua_align_and_client_hints_consistency():
    # UA 对齐:把 spoof 版本换成真实版本。
    spoof = "Mozilla/5.0 ... Chrome/131.0.0.0 Safari/537.36"
    aligned = fp.align_chrome_version(spoof, "Chrome/128.0.6613.137")
    assert "Chrome/128.0.6613.137" in aligned
    # Client Hints 主版本号与 UA 一致。
    meta = fp.build_ua_metadata(aligned)
    assert meta is not None
    assert meta["brands"][0]["version"] == "128"
    assert meta["platform"] == "Windows"
