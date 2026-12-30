#!/usr/bin/env bash
# 反检测 #13/#14(即死项):chromium 声称 Windows UA,但 Linux 容器若无 Windows 字体栈,
# measureText / getBoundingClientRect 的 fallback 字形宽度与真 Win Chrome 不符 → 一测即穿。
#
# 本脚本在运行 chromium 的主机(宝塔/节点)上:
#   1) 装中文 + emoji 字体(补 Go preflight 之外的"声称 Windows"所需字形)
#   2) 用 fontconfig 别名把 "Microsoft YaHei"/"SimSun"/"SimHei"/"Segoe UI" 解析到自带等价字体
#      → document.fonts.check('12px "Microsoft YaHei"') === true,度量稳定一致
#
# 说明:微软字体不可自由再分发,故用"思源/Noto/文泉驿"等价字体 + fontconfig 别名替代。
# 这不是像素级完全一致,但消除"声称有却完全缺失"的硬矛盾(缺失=fallback 宽度即穿)。
# 幂等;需 root 或 NOPASSWD sudo。装完必须 fc-cache,且 chromium/geo-server 须重启(fontconfig 启动锁定)。
set -euo pipefail

SUDO=""
if [[ "$(id -u)" != "0" ]]; then
  if command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then SUDO="sudo"; else
    echo "需要 root 或 NOPASSWD sudo 安装字体" >&2; exit 1
  fi
fi

CONF_SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/49-geo-font-aliases.conf"

install_debian() {
  export DEBIAN_FRONTEND=noninteractive
  $SUDO apt-get update -y
  # 中文(黑体/宋体等价)、emoji、西文常见;fonts-noto-cjk 覆盖 SC/TC/JP/KR。
  $SUDO apt-get install -y --no-install-recommends \
    fonts-noto-cjk fonts-noto-cjk-extra \
    fonts-wqy-microhei fonts-wqy-zenhei \
    fonts-noto-color-emoji fonts-noto-core \
    fonts-liberation fontconfig || true
}

install_rhel() {
  $SUDO ${PKG} install -y \
    google-noto-sans-cjk-fonts google-noto-serif-cjk-fonts \
    google-noto-emoji-color-fonts wqy-microhei-fonts wqy-zenhei-fonts \
    liberation-fonts fontconfig || true
}

if command -v apt-get >/dev/null 2>&1; then
  install_debian
elif command -v dnf >/dev/null 2>&1; then
  PKG=dnf install_rhel
elif command -v yum >/dev/null 2>&1; then
  PKG=yum install_rhel
else
  echo "未识别的包管理器,请手动安装 Noto CJK + emoji + 文泉驿字体" >&2
fi

# 安装 fontconfig 别名(把声称的 Windows 字体名映射到自带等价字体)。
if [[ -f "$CONF_SRC" ]]; then
  $SUDO install -m 0644 "$CONF_SRC" /etc/fonts/conf.d/49-geo-font-aliases.conf
  echo "已安装 fontconfig 别名 → /etc/fonts/conf.d/49-geo-font-aliases.conf"
fi

$SUDO fc-cache -f >/dev/null 2>&1 || true
echo "字体安装完成。验证:fc-match 'Microsoft YaHei' ; 然后重启 geo-server(fontconfig 启动锁定)。"
fc-match "Microsoft YaHei" || true
fc-match "SimSun" || true
