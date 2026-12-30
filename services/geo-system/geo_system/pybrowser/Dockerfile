# geo-pybrowser 本地测试/真站验证镜像。
#
# 用途:本地 docker 里独立跑 geo-pybrowser(自带 chromium + 中文字体),
#       用已存 cookie 打 CreepJS / browserleaks / 豆包等真站验证反检测与发文/测评。
# 注意:生产**不**走 docker —— 生产由 Go PySupervisor 拉起 PyInstaller 二进制、
#       复用 installer 的 chromium(executable_path)。本镜像仅供本地验证便利。
FROM python:3.12-slim

ENV DEBIAN_FRONTEND=noninteractive \
    PYTHONUNBUFFERED=1 \
    GEO_PYBROWSER_HOST=0.0.0.0 \
    GEO_PYBROWSER_PORT=8230 \
    GEO_PYBROWSER_HEADLESS=true \
    GEO_PYBROWSER_DRIVER=patchright \
    PIP_INDEX_URL=https://mirrors.aliyun.com/pypi/simple/ \
    PIP_TRUSTED_HOST=mirrors.aliyun.com \
    GEO_PYBROWSER_CHROMIUM_PATH=/usr/bin/chromium

WORKDIR /app

# 国内网络:deb.debian.org 常被 fake-ip/DNS 拦截 → 换 aliyun 镜像源(apt + pip);
# chromium 走 npmmirror(上方 PLAYWRIGHT_DOWNLOAD_HOST)。这是中国网络部署的常规做法。
RUN set -eux; \
    if [ -f /etc/apt/sources.list.d/debian.sources ]; then \
      sed -i 's|deb.debian.org|mirrors.aliyun.com|g; s|security.debian.org|mirrors.aliyun.com|g' /etc/apt/sources.list.d/debian.sources; \
    fi; \
    if [ -f /etc/apt/sources.list ]; then \
      sed -i 's|deb.debian.org|mirrors.aliyun.com|g; s|security.debian.org|mirrors.aliyun.com|g' /etc/apt/sources.list; \
    fi

# 系统依赖 + chromium + 字体(反检测 #13/#14:声称 Windows 须有中文字体栈)。
# 用 debian 的 chromium 包:apt 自动解决全部 .so 依赖(含 t64 重命名),池经 executable_path 用它,
# 避开 patchright --with-deps 在 trixie 上装 ttf-unifont/ttf-ubuntu-font-family(无候选)失败。
COPY deploy/ /app/deploy/
# 重试循环:本机 fake-ip DNS 间歇把 aliyun 解析成 198.18.x.x → 偶发连接失败;最多重试 5 次跨过抖动。
RUN set -eu; \
    ok=0; \
    for i in 1 2 3 4 5; do \
      if apt-get update -y \
         && apt-get install -y --no-install-recommends \
            -o Acquire::Retries=8 -o Acquire::http::Timeout=40 \
            ca-certificates curl wget gnupg chromium \
            fonts-noto-cjk fonts-wqy-microhei fonts-noto-color-emoji \
            fonts-noto-core fonts-liberation fontconfig; then ok=1; break; fi; \
      echo "apt attempt $i failed (likely fake-ip DNS), retrying..."; sleep 6; \
    done; \
    [ "$ok" = 1 ] || { echo "apt failed after retries"; exit 1; }; \
    install -m 0644 deploy/49-geo-font-aliases.conf /etc/fonts/conf.d/49-geo-font-aliases.conf; \
    fc-cache -f; \
    rm -rf /var/lib/apt/lists/*

# Python 依赖(经 PIP_INDEX_URL=aliyun)。patchright/playwright 的 node 驱动随 pip 装好;
# chromium 二进制走系统 /usr/bin/chromium(executable_path),无需 patchright install 下载。
COPY requirements.txt /app/requirements.txt
RUN set -eu; \
    ok=0; \
    for i in 1 2 3 4 5; do \
      if pip install --no-cache-dir --retries 8 --timeout 60 -r requirements.txt; then ok=1; break; fi; \
      echo "mirror install attempt $i failed, trying official PyPI"; \
      if PIP_INDEX_URL=https://pypi.org/simple PIP_TRUSTED_HOST=pypi.org \
         pip install --no-cache-dir --retries 8 --timeout 60 -r requirements.txt; then ok=1; break; fi; \
      echo "pip attempt $i failed on both indexes, retrying..."; sleep 6; \
    done; \
    [ "$ok" = 1 ] || { echo "pip failed after retries"; exit 1; }

COPY . /app

# 注意:GEO_PYBROWSER_HOST=0.0.0.0 仅本地容器内便于宿主访问;
# 生产恒 127.0.0.1(由 Go supervisor 注入)。绝不在公网暴露本端口。
EXPOSE 8230
# 起服务(token 必须运行时经 -e GEO_PYBROWSER_TOKEN=... 注入,否则鉴权 fail-closed)。
CMD ["python", "run.py"]
