#!/usr/bin/env bash
# 在 Linux x86_64 上把 geo-pybrowser 打成 PyInstaller onedir 二进制。
#
# 为什么必须 Linux:PyInstaller 不是交叉编译器(与 Go 用 zig 在 Windows 交叉编译根本不同)。
# 在 ubuntu/manylinux 容器或 WSL2 里跑本脚本。
#
# 产物:dist/linux-amd64/geo-pybrowser/        (onedir,含可执行 + .so + 数据)
#       dist/geo-pybrowser-linux-amd64.tar.gz  (打包,供中心分发)
#       dist/geo-pybrowser-linux-amd64.tar.gz.sha256
#
# 注意:Playwright 的 chromium 二进制【不】打进产物 —— 运行期复用 Go installer.go
# 解析出的 chromium(executable_path 指过去),与现状一致。
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$HERE"

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "ERROR: 必须在 Linux 上构建(PyInstaller 不能跨平台)。当前: $(uname -s)" >&2
  exit 1
fi

OUT_DIR="dist/geo-pybrowser"
APP_NAME="geo-pybrowser"

if [[ "${PYBROWSER_USE_SYSTEM_ENV:-0}" == "1" ]]; then
  echo "==> 复用预构建 Python 环境"
  command -v pyinstaller >/dev/null 2>&1 || {
    echo "ERROR: PYBROWSER_USE_SYSTEM_ENV=1 但当前环境没有 pyinstaller" >&2
    exit 1
  }
else
  echo "==> 准备虚拟环境"
  python3 -m venv build/venv
  # shellcheck disable=SC1091
  source build/venv/bin/activate
  python -m pip install --upgrade pip
  pip install -r requirements-dev.txt
fi

echo "==> PyInstaller 打包(onedir)"
rm -rf build/pyi dist
pyinstaller --noconfirm --clean \
  --distpath "dist/_raw" \
  --workpath "build/pyi" \
  geo_pybrowser.spec

# onedir 目录名保持 geo-pybrowser(Go supervisor 解压后按 <cache>/geo-pybrowser/geo-pybrowser 取二进制)。
rm -rf "$OUT_DIR"
mv "dist/_raw/$APP_NAME" "$OUT_DIR"
rm -rf "dist/_raw"

# ⭐冻结包自检:在【真实冻结环境】里 import+初始化 ddddocr/onnxruntime(B站验证码 OCR)。
# 不过即让构建失败 —— 绝不打出「OCR 起不来、线上才发现 B站 验证码过不了」的包(spec 已 collect_all 收集,
# 这里是最后一道闸,验收集是否真生效)。
echo "==> 冻结包自检(B站验证码 OCR 等关键运行时)"
"$OUT_DIR/$APP_NAME" --selfcheck || {
  echo "ERROR: 冻结包自检失败 —— ddddocr/onnxruntime 没被打进 _internal(B站验证码会过不了)。" >&2
  echo "       排查:geo_pybrowser.spec 的 collect_all 是否含 ddddocr/onnxruntime;构建镜像是否装了 libgomp1。" >&2
  exit 1
}

echo "==> 打 tar.gz + sha256(归档内含 geo-pybrowser/ 目录)"
tar -C "dist" -czf "dist/${APP_NAME}-linux-amd64.tar.gz" "geo-pybrowser"
( cd dist && sha256sum "${APP_NAME}-linux-amd64.tar.gz" > "${APP_NAME}-linux-amd64.tar.gz.sha256" )

if declare -F deactivate >/dev/null 2>&1; then
  deactivate || true
fi
echo "==> 完成:"
ls -la dist
echo "二进制:$OUT_DIR/$APP_NAME"
