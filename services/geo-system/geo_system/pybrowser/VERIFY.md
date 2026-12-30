# geo-pybrowser 本地 docker 真站验证 runbook

> 铁律(禁假站自测当交付):浏览器自动化的真站行为只能用**真 chromium + 真 cookie**验证。
> 本机无 chromium,以下在**你的本地 docker(已存 cookie)**上跑;结果如实记录。

## 0. 准备:起服务(二选一)

**A. docker(推荐,自带 chromium + 中文字体)**
```bash
cd geo_system/pybrowser
docker build -t geo-pybrowser:dev .
docker run --rm -p 8230:8230 \
  -e GEO_PYBROWSER_TOKEN=devtoken \
  -e GEO_PYBROWSER_DRIVER=patchright \
  geo-pybrowser:dev
# 另开终端:curl -s -H "Authorization: Bearer devtoken" http://127.0.0.1:8230/v1/pool/stats
```

**B. 宿主直跑(已有 chromium)**
```bash
cd geo_system/pybrowser
python -m venv .venv && . .venv/bin/activate
pip install -r requirements-dev.txt
patchright install chromium          # 或 playwright install chromium
bash deploy/setup-fonts.sh           # 装中文字体 + fontconfig 别名(反检测 #13)
GEO_PYBROWSER_TOKEN=devtoken python run.py --addr 127.0.0.1:8230
```

## 1. 反检测信号自检(本机信号层)
```bash
# 在 pybrowser/ 容器内或宿主:
python tools/verify_antidetect.py --account-id 123 --out ./verify-out
python tools/verify_antidetect.py --account-id 123 --proxy http://user:pass@ip:port --out ./verify-proxy
```
看 `verify-out/report.json` 的 checks 全 PASS,并人工看截图:
- `creepjs.png`:lies/headless 评分、trust score、worker 一致性。
- `webrtc_leak.png`:**确认无公网 IP 泄漏**(反检测 #29;每次 chromium 升级复测)。
- `ip.png`:出口 IP == 代理 IP(带 --proxy 时)。

关键判定项(脚本已自动判):webdriver≠true、languages 多元素、outerWidth≠0、字体 YaHei 命中、**无 Playwright 协议泄漏(需 patchright)**、**Worker hardwareConcurrency/WebGL 与主线程一致(#28)**。

## 2. 测评(metric)真站验证
用一个真账号(豆包/DeepSeek 等)的 cookie:
```bash
curl -s -X POST http://127.0.0.1:8230/v1/metric/ask \
  -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" \
  -d @ask.json    # ask.json: {platform_code, question, account:{id,cookies:{...}}, proxy_url, rule:{...}}
```
`rule` 取自中心 `metric_rules` 表对应平台的 DSL(admin 导出);看返回 `response_text` 非空、`share_url`/`screenshot_path` 命中。或直接在中心 admin 把该测评租户 `browser_engine=python` 灰度,走正常测评流程对比 go/python(影子双跑日志)。

## 3. 自媒体(每平台)DryRun smoke
逐平台用真 cookie 跑 `dry_run:true`(走到发布前一步不真发):
```bash
curl -s -X POST http://127.0.0.1:8230/v1/publish \
  -H "Authorization: Bearer devtoken" -H "Content-Type: application/json" \
  -d '{"platform_code":"cnblogs","proxy_url":"","account":{"id":1,"platform_code":"cnblogs","cookies":{"cookies":[...]}},"article":{"title":"测试标题够长","content":"# 正文\n够长的正文..."},"opts":{"dry_run":true}}'
```
低→中→高逐个验:cnblogs/jianshu → csdn/zhihu/baijiahao/sohu → toutiao/bilibili/netease。
看返回 `platform_post_id=="dry-run"`(走到发布按钮可见)或 `error_code`(对照各 publisher 的真站验证 TODO 调选择器)。**确认无误再去掉 dry_run 真发一篇**。

## 4. 逐平台真站验证 TODO(各 publisher 移植说明里列了)
每个 `app/publishers/<x>.py` 顶部/移植报告标注了需现场核对的选择器与时序(平台改版高发):
- 编辑器选择器(ProseMirror/Quill/Draft.js/CKEditor/UEditor/Kalamu)
- 图床上传回读时序、发布判定文案、验证码(B站 ddddocr)
- CSDN hosts 钉节点 IP 绕 CDN 云盾(部署层)

## 5. 放量门(全过才切 python 引擎正式承接)
对照 `docs/pybrowser-anti-detection.md §5` 验收清单 + 本 runbook §1-3 全绿,再在中心 admin 把对应租户/平台 `browser_engine` 切 `python`;不满意翻 flag 即回 `go`(无需重新部署,子进程不健康也自动回落)。
