import asyncio
import json
import shutil
import subprocess

import pytest

from app.zhihu_subject import _READ_ME_ID_JS, hash_zhihu_subject, read_zhihu_subject


@pytest.mark.parametrize(
    ("response", "expected"),
    (("a" * 32, "a" * 32), ("", ""), ("nickname", ""), ("b" * 31, "")),
)
def test_only_stable_person_id_is_returned_to_local_collector(response, expected):
    class Page:
        async def evaluate(self, script):
            assert script == _READ_ME_ID_JS
            return response

    assert asyncio.run(read_zhihu_subject(Page())) == expected
    assert hash_zhihu_subject(response) == (
        hash_zhihu_subject(expected) if expected else ""
    )


def test_api_error_does_not_echo_response_or_exception():
    class Page:
        async def evaluate(self, _script):
            raise RuntimeError("private-id=" + "a" * 32)

    assert asyncio.run(read_zhihu_subject(Page())) == ""


@pytest.mark.parametrize(
    ("case", "expected"),
    (
        ({}, "a" * 32),
        ({"status": 401}, ""),
        ({"redirected": True}, ""),
        ({"url": "https://evil.example/api/v4/me"}, ""),
        ({"type": "text/html"}, ""),
        ({"id": "", "name": "nickname", "url_token": "profile"}, ""),
        ({"origin": "https://evil.example"}, ""),
        ({"throw": True}, ""),
    ),
)
def test_browser_js_requires_authenticated_exact_api_response(case, expected):
    node = shutil.which("node")
    if node is None:
        pytest.skip("Node.js unavailable")
    harness = f"""
const cfg = JSON.parse(process.argv[1]);
globalThis.location = new URL(cfg.origin || 'https://zhuanlan.zhihu.com/write');
globalThis.fetch = async (url, opts) => {{
  if (cfg.throw) throw new Error('secret');
  if (url !== 'https://www.zhihu.com/api/v4/me' || opts.credentials !== 'include' ||
      opts.cache !== 'no-store' || opts.redirect !== 'error') throw new Error('bad request');
  const status = cfg.status === undefined ? 200 : cfg.status;
  return {{
    status, ok: status >= 200 && status < 300,
    redirected: !!cfg.redirected,
    url: cfg.url || url,
    headers: {{get: () => cfg.type || 'application/json; charset=utf-8'}},
    json: async () => ({{id: cfg.id === undefined ? 'a'.repeat(32) : cfg.id,
                       name: cfg.name, url_token: cfg.url_token}}),
  }};
}};
({ _READ_ME_ID_JS })().then(value => process.stdout.write(JSON.stringify(value)));
"""
    result = subprocess.run(
        [node, "-e", harness, json.dumps(case)],
        check=True, capture_output=True, text=True, timeout=10,
    )
    assert json.loads(result.stdout) == expected
