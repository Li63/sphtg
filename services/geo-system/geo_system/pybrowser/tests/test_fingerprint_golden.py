"""Golden 对齐:Python derive() 必须与 Go deriveFingerprint 逐账号逐字段一致。

golden 基准 fingerprint_golden.json 由 Go 侧测试导出:
  server/internal/infra/browser/fingerprint_golden_test.go (TestFingerprintGoldenExport)

指纹漂移 = 风控批量识别。这是阻断回归的红线测试:Go 改池/算法后须重导出 golden,Python 同步。
"""

import json
from pathlib import Path

import pytest

from app.pool import fingerprint as fp

_GOLDEN = json.loads((Path(__file__).parent / "fingerprint_golden.json").read_text("utf-8"))


@pytest.mark.parametrize("g", _GOLDEN, ids=lambda g: f"acct-{g['account_id']}")
def test_python_derive_matches_go_golden(g):
    f = fp.derive(g["account_id"])
    assert f.ua == g["ua"]
    assert f.accept_language == g["accept_language"]
    assert f.platform == g["platform"]
    assert f.timezone == g["timezone"]
    assert f.viewport_w == g["viewport_w"]
    assert f.viewport_h == g["viewport_h"]
    assert f.webgl_vendor == g["webgl_vendor"]
    assert f.webgl_renderer == g["webgl_renderer"]
    assert f.device_memory == g["device_memory"]
    assert f.hardware_concurrency == g["hardware_concurrency"]
    assert f.connection_rtt == g["connection_rtt"]
    assert f.connection_downlink == g["connection_downlink"]
    # Canvas 噪声 seed 也必须一致(否则同账号 Canvas 指纹漂移)。
    assert f.device_fingerprint_seed() == g["seed"]
