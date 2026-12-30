---
name: verify
summary: 本地验证 pybrowser API 与离线验证码诊断产物
---

1. 设置 `PYTHONPATH=<repo>\pybrowser`、`GEO_PYBROWSER_TOKEN`、`GEO_PYBROWSER_DRIVER=playwright`、`GEO_PYBROWSER_CHROMIUM_PATH`。
2. 启动：`python -m app.main --addr 127.0.0.1:<空闲端口>`。
3. 调 `GET /healthz`，再用 Bearer token 调目标 `/v1/*` API；无 token 应返回 401。
4. 验证验证码诊断包且不访问真站：`python -m app.verify_captcha_diagnostics --out <目录>`，检查 `failure-debug/vision_attempt.json` 与 `vision_*.png`。
5. Windows 控制台中文可能乱码；以 JSON 文件 UTF-8 内容为准。
