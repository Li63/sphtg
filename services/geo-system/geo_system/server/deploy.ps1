# ============================================================
# 元序界 GEO geo-server — 服务端发布包构建脚本 (Windows PowerShell)
# 产出: geo-system-release-YYYYMMDD.tar.gz (宝塔 / 裸机 / systemd 通用)
# 同一天多次打包:geo-system-release-YYYYMMDD-2.tar.gz、-3.tar.gz ...
#
# 设计参考 E:\sale\server\deploy.ps1,关键差异:
#   ① 模块路径 github.com/yuanxujie/geo-system
#   ② binary 名 geo-server / geoctl
#   ③ 三个 SPA(admin-web 超管 / portal-web 企业 / agent-web 代理)分别 build 后 go:embed 进 binary
#   ④ 启动端口 :8200(避开 sale 8090;由 .env / configs/config.yaml 实际控制)
#   ⑤ storage/ 含 logs / tmp / uploads / vectors / releases 子目录
#   ⑥ 随包带 source/(server 模块源码 + 三端已 build dist + vendor 离线依赖),
#      中心机装好 go 工具链即可后台「一键打包节点发布包」(ReleaseService 现编现打);
#      用 -SkipSource 可跳过(产出回退为纯二进制包)
#
# 版本迭代:
#   - 每次发版改下方 $Version + $Tag 两行
#   - SemVer: bug fix → patch / 新功能 → minor / 破坏性 → major
#
# 历史:
#   v0.1.0  2026-05-20  Phase 1 骨架: 安装向导 + 三角色鉴权 + Provider/Prompt CRUD
#                       + admin-web / portal-web 双 SPA embed
#   v0.6.0  2026-06-01  P0-P6: 删平台规则发文 + 钱包/算力/支付四通道 + 代理体系(agent-web 第三 SPA)
#                       + 差价分账 + 套牌域名 + 独立节点(发布包自带 source/ 供中心现编现打)
#   v0.7.0  2026-09-30  桌面登录人工确认 + 公共账号打开 + AI 信源提示
#                       + 移除凭据历史出口一致性限制
# ============================================================

param(
    [string]$Version = "0.7.0",
    [string]$Tag     = "v0.7.0",
    [string]$OS      = "linux",
    [string]$Arch    = "amd64",
    [switch]$SkipFrontend,
    [switch]$SkipSource,
    [switch]$KeepBinary,
    [switch]$SkipPyBrowser,
    # geo-pybrowser(Python)构建:默认【自动用本机 Docker 构建】Linux 冻结二进制(PyInstaller 不能在 Windows 交叉编译,
    # 必须 Linux x86_64;本机 WSL 不可用时用 Docker)。下面开关控制是否/如何构建:
    #   -OnlyPyBrowser        只重建 geo-pybrowser(跳过前端/Go/打包),产出 pybrowser/dist 下新 tar.gz,供单独替换上服务器
    #   -SkipPyBrowserBuild   跳过构建,沿用 pybrowser/dist 下【已有】的 tar.gz(老行为;无 Docker 时用它)
    #   -PyBrowserBuildImage  构建基础镜像。默认 python:3.12-slim-bullseye(debian11/glibc2.31)——
    #     ⚠ 关键:必须用【老 glibc】基础镜像,否则冻结二进制的 libpython 会要求新 GLIBC_2.xx,在老服务器上
    #     报 "version `GLIBC_2.38' not found" 秒崩。bullseye(2.31)是仍能装 onnxruntime/opencv wheel(需≥2.28)
    #     的最低档,兼容 Ubuntu20.04+/Debian11+/CentOS8+。若服务器更老(CentOS7=2.17)需改 manylinux_2_28 方案。
    [switch]$OnlyPyBrowser,
    [switch]$SkipPyBrowserBuild,
    [string]$PyBrowserBuildImage = "python:3.12-slim-bullseye"
)

$ErrorActionPreference = "Stop"

$ScriptDir   = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $ScriptDir

$RepoRoot    = Split-Path -Parent $ScriptDir   # E:\yxj_geo\geo_system
$ReleaseDir  = Join-Path $ScriptDir "release"
$ReleaseName = "geo-system-release"
$ReleaseFileName = $null
$ModulePath  = "github.com/yuanxujie/geo-system"

$AdminWebDir  = Join-Path $RepoRoot "admin-web"
$PortalWebDir = Join-Path $RepoRoot "portal-web"
$AgentWebDir  = Join-Path $RepoRoot "agent-web"
$AdminEmbedDir  = Join-Path $ScriptDir "cmd\geo-server\admin-web\dist"
$PortalEmbedDir = Join-Path $ScriptDir "cmd\geo-server\portal-web\dist"
$AgentEmbedDir  = Join-Path $ScriptDir "cmd\geo-server\agent-web\dist"

function Log-Info($msg)  { Write-Host "[INFO] $msg"  -ForegroundColor Green }
function Log-Warn($msg)  { Write-Host "[WARN] $msg"  -ForegroundColor Yellow }
function Log-Error($msg) { Write-Host "[ERROR] $msg" -ForegroundColor Red }

function Get-DatedReleaseFileName {
    $date = Get-Date -Format "yyyyMMdd"
    $prefix = "$ReleaseName-$date"
    $candidate = "$prefix.tar.gz"
    $n = 2

    while (Test-Path (Join-Path $ScriptDir $candidate)) {
        $candidate = "$prefix-$n.tar.gz"
        $n++
    }

    return $candidate
}

$ReleaseFileName = Get-DatedReleaseFileName

function Check-Deps {
    $missing = $false

    try {
        $nodeVer = (node -v) -replace 'v',''
        $major = [int]($nodeVer.Split('.')[0])
        if ($major -lt 18) {
            Log-Error "Node.js version too low ($nodeVer), need >= 18"
            $missing = $true
        }
    } catch {
        Log-Error "Node.js not found"
        $missing = $true
    }

    try { $null = go version } catch {
        Log-Error "Go not found"
        $missing = $true
    }

    if (-not (Test-Path "$env:SystemRoot\System32\tar.exe")) {
        Log-Error "tar.exe not found at $env:SystemRoot\System32\tar.exe (need Windows 10 1803+)"
        $missing = $true
    }

    if ($missing) { exit 1 }

    Log-Info "Node.js $(node -v), $(go version)"
    Log-Info "Build target: GOOS=$OS GOARCH=$Arch"
    Log-Info "Version=$Version  Tag=$Tag"
    Log-Info "Release file: $ReleaseFileName"
}

function Build-SPA($name, $srcDir, $embedDir) {
    Log-Info "===== Build $name ====="
    Set-Location $srcDir
    if (-not (Test-Path "node_modules")) {
        npm install --registry=https://registry.npmmirror.com --silent
        if ($LASTEXITCODE -ne 0) { throw "$name npm install failed" }
    }
    npm run build
    if ($LASTEXITCODE -ne 0) { throw "$name build failed" }

    Log-Info "Copy $name/dist -> $embedDir (for go:embed)"
    if (Test-Path $embedDir) { Remove-Item $embedDir -Recurse -Force }
    New-Item -ItemType Directory -Path $embedDir -Force | Out-Null
    Copy-Item "$srcDir\dist\*" $embedDir -Recurse -Force

    # 写「权威 dist 清单」.distfiles:本次干净构建产物的全部相对路径(正斜杠)。
    # 中心现编现打(release.go)据此清掉 source/dist 历次覆盖式升级残留的陈旧 hash 包,
    # 杜绝 go:embed 把旧 bundle 一并嵌入 → 节点二进制(发布包)单调膨胀。
    # 以「.」开头:go:embed 默认忽略点文件,既不嵌进二进制也无运行期作用,仅作打包期清单。
    $relPaths = Get-ChildItem -Path $embedDir -Recurse -File |
        ForEach-Object { $_.FullName.Substring($embedDir.Length + 1).Replace('\', '/') }
    # 无 BOM 写出(与本脚本其余 WriteAllText 一致);LF 分隔,Go 侧按 "\n" 切分。
    [System.IO.File]::WriteAllText(
        (Join-Path $embedDir ".distfiles"),
        (($relPaths -join "`n") + "`n"),
        [System.Text.UTF8Encoding]::new($false))

    Set-Location $ScriptDir
}

function Build-Frontend {
    if ($SkipFrontend) {
        if (-not (Test-Path (Join-Path $AdminEmbedDir "index.html"))) {
            throw "SkipFrontend 指定，但 $AdminEmbedDir\index.html 不存在"
        }
        if (-not (Test-Path (Join-Path $PortalEmbedDir "index.html"))) {
            throw "SkipFrontend 指定，但 $PortalEmbedDir\index.html 不存在"
        }
        if (-not (Test-Path (Join-Path $AgentEmbedDir "index.html"))) {
            throw "SkipFrontend 指定，但 $AgentEmbedDir\index.html 不存在"
        }
        Log-Warn "Skip SPA build (-SkipFrontend)"
        return
    }
    Build-SPA "admin-web"  $AdminWebDir  $AdminEmbedDir
    Build-SPA "portal-web" $PortalWebDir $PortalEmbedDir
    Build-SPA "agent-web"  $AgentWebDir  $AgentEmbedDir
}

function Build-Server {
    Log-Info "===== Cross compile Go ($OS/$Arch) ====="

    $commit = "unknown"
    try {
        $c = (git rev-parse --short HEAD 2>$null)
        if ($c) { $commit = $c.Trim() }
    } catch {}

    $buildTime = (Get-Date -AsUTC).ToString("yyyy-MM-ddTHH:mm:ssZ")

    $ldflags = "-s -w " +
        "-X $ModulePath/internal/pkg/version.Version=$Version " +
        "-X $ModulePath/internal/pkg/version.BuildTag=$Tag " +
        "-X $ModulePath/internal/pkg/version.Commit=$commit " +
        "-X $ModulePath/internal/pkg/version.BuildTime=$buildTime"

    # 检测 zig:有 zig → 启用 cgo 交叉编译(内置 embedding 模型可用),
    # 没 zig → 退回 CGO=0(纯 Go 交叉编译,embedding backend 是 stub)。
    # 装 zig 方式:https://ziglang.org/download/ 下 zig-windows-x86_64-0.13.0.zip
    # 解压加到 PATH 即可,绿色无需 install。同目录放两个 wrapper:
    #   zcc.bat:   @zig cc  -target x86_64-linux-gnu %*
    #   zcxx.bat:  @zig c++ -target x86_64-linux-gnu %*
    # 这两个 wrapper 必须放在 PATH 里能找到 zig.exe 的同一目录,本脚本会自动写。
    $useZig = $false
    $zigExePath = ""
    if ($OS -eq "linux" -and $Arch -eq "amd64") {
        try {
            $zigVer = (zig version 2>$null)
            if ($zigVer) {
                $useZig = $true
                $zigExePath = (Get-Command zig.exe -ErrorAction SilentlyContinue).Source
                Log-Info "zig $zigVer detected at $zigExePath -> cgo cross-compile enabled"
            }
        } catch {}
        if (-not $useZig) {
            Log-Warn "zig 未安装 -> CGO_ENABLED=0,内置 embedding backend 将是 stub 模式。"
            Log-Warn "  装 zig 启用内置 embedding:https://ziglang.org/download/ 下载 zip,解压到 PATH"
        }
    }

    $env:GOOS  = $OS
    $env:GOARCH = $Arch
    if ($useZig) {
        # Go cgo 把 CC 当 executable name 拿去 exec,**不接受带空格的命令**——
        # 不能直接 `CC="zig cc -target xxx"`,必须包一层 .bat。
        # 在 zig.exe 同目录确保有 zcc.bat / zcxx.bat 两个 wrapper(没有就自动写)。
        $zigDir = Split-Path -Parent $zigExePath
        $zcc  = Join-Path $zigDir "zcc.bat"
        $zcxx = Join-Path $zigDir "zcxx.bat"
        if (-not (Test-Path $zcc)) {
            [System.IO.File]::WriteAllText($zcc,  "@zig cc -target x86_64-linux-gnu %*`r`n",  [System.Text.UTF8Encoding]::new($false))
            Log-Info "Created wrapper: $zcc"
        }
        if (-not (Test-Path $zcxx)) {
            [System.IO.File]::WriteAllText($zcxx, "@zig c++ -target x86_64-linux-gnu %*`r`n", [System.Text.UTF8Encoding]::new($false))
            Log-Info "Created wrapper: $zcxx"
        }
        # 运行时还是 dlopen onnxruntime.so,onnxruntime 不会被静态链入,binary 体积变化很小
        $env:CGO_ENABLED = "1"
        $env:CC          = "zcc.bat"
        $env:CXX         = "zcxx.bat"
    } else {
        $env:CGO_ENABLED = "0"
    }

    $ext = if ($OS -eq "windows") { ".exe" } else { "" }
    $serverBin = Join-Path $ScriptDir "geo-server$ext"
    $ctlBin    = Join-Path $ScriptDir "geoctl$ext"

    Log-Info "Building geo-server (main, CGO=$($env:CGO_ENABLED)) ..."
    go build "-ldflags=$ldflags" -trimpath -o $serverBin ./cmd/geo-server
    if ($LASTEXITCODE -ne 0) { throw "go build geo-server failed" }

    # geoctl 不需要 cgo(没有 onnxruntime 依赖),固定 CGO=0 出更小 binary
    $env:CGO_ENABLED = "0"
    Remove-Item Env:CC, Env:CXX -ErrorAction SilentlyContinue
    Log-Info "Building geoctl (ops CLI, CGO=0) ..."
    go build "-ldflags=$ldflags" -trimpath -o $ctlBin ./cmd/geoctl
    if ($LASTEXITCODE -ne 0) { throw "go build geoctl failed" }

    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue

    $serverMB = [math]::Round((Get-Item $serverBin).Length / 1048576, 1)
    $ctlMB    = [math]::Round((Get-Item $ctlBin).Length    / 1048576, 1)
    $cgoTag = if ($useZig) { "cgo" } else { "stub" }
    Log-Info "Binary ready: geo-server ($serverMB MB, $cgoTag), geoctl ($ctlMB MB)"
}

function Pack-Source($destRoot) {
    # 把 server 模块源码打进发布包 source/,供中心机 ReleaseService「现编现打」节点发布包。
    # 闭包 = ./cmd/geo-server 的全部依赖:go.mod/go.sum + cmd/ internal/ pkg/ + 三端已 build dist
    #   + vendor/(离线依赖,中心 go build 自动走 -mod=vendor,无需联网/GOPROXY)。
    # 排除运行期与本地产物:release/ storage/ bin/ *.exe *.tar.gz node_modules .git。
    Log-Info "===== Bundle source (for 中心现编现打) ====="

    # 三端 dist 必须在场(go:embed 依赖),否则中心 go build 会失败
    foreach ($d in @($AdminEmbedDir, $PortalEmbedDir, $AgentEmbedDir)) {
        if (-not (Test-Path (Join-Path $d "index.html"))) {
            throw "Pack-Source: 缺少嵌入 dist $d\index.html,请勿配合 -SkipFrontend 使用 source 打包"
        }
    }

    $srcDir = Join-Path $destRoot "source"
    New-Item -ItemType Directory -Path $srcDir -Force | Out-Null

    # go.mod / go.sum
    Copy-Item "$ScriptDir\go.mod" $srcDir
    Copy-Item "$ScriptDir\go.sum" $srcDir

    # 只分发生产命令；cmd/ 其余一次性诊断工具不进入客户发布包。
    New-Item -ItemType Directory -Path "$srcDir\cmd" -Force | Out-Null
    foreach ($cmd in @("geo-server", "geoctl")) {
        Copy-Item (Join-Path $ScriptDir "cmd\$cmd") "$srcDir\cmd\" -Recurse -Force
    }
    foreach ($dir in @("internal", "pkg")) {
        Copy-Item (Join-Path $ScriptDir $dir) $srcDir -Recurse -Force
    }

    # 仅带配置示例(不带任何真实 config.yaml / 机密)
    New-Item -ItemType Directory -Path "$srcDir\configs" -Force | Out-Null
    Copy-Item "$ScriptDir\configs\config.example.yaml" "$srcDir\configs\"

    # vendor 离线依赖:-o 直接产出到 source/vendor,不污染工作树
    Log-Info "go mod vendor -> source/vendor (离线依赖,确保中心无网也能 build) ..."
    Push-Location $ScriptDir
    try {
        & go mod vendor -o "$srcDir\vendor"
        if ($LASTEXITCODE -ne 0) {
            Log-Warn "go mod vendor 失败 -> source 不含 vendor;中心 build 时需可达 GOPROXY"
            if (Test-Path "$srcDir\vendor") { Remove-Item "$srcDir\vendor" -Recurse -Force }
        }
    } finally {
        Pop-Location
    }

    $srcMB = [math]::Round(((Get-ChildItem $srcDir -Recurse -File | Measure-Object Length -Sum).Sum) / 1048576, 1)
    Log-Info "source/ bundled ($srcMB MB) -> 中心装好 go 即可后台一键打包节点发布包"
}

function Build-PyBrowser {
    # 自动在【本机 Docker】里跑 build-pybrowser.sh,产出 Linux PyInstaller 冻结二进制
    #   pybrowser/dist/geo-pybrowser-linux-amd64.tar.gz(+.sha256),供下面 Pack-PyBrowser 打进发布包。
    # 为什么必须容器:PyInstaller 不是交叉编译器,Linux 二进制只能在 Linux x86_64 上打(本机 WSL 不可用→用 Docker)。
    # 构建在容器原生目录 /build(避开 Docker Desktop bind-mount 对 PyInstaller 海量小文件的慢 I/O),
    # 仅把 tar.gz + sha256 两个产物拷回宿主 pybrowser/dist/。
    Log-Info "===== Build geo-pybrowser (Docker) ====="
    $pyDir = Join-Path $RepoRoot "pybrowser"
    if (-not (Test-Path (Join-Path $pyDir "build-pybrowser.sh"))) {
        throw "未找到 $pyDir\build-pybrowser.sh,无法构建 geo-pybrowser"
    }

    # 探测 docker(Docker Desktop 须已启动)
    & docker version --format '{{.Server.Version}}' 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "Docker 不可用(请先启动 Docker Desktop)。若想跳过 Python 构建沿用 pybrowser/dist 已有产物,加 -SkipPyBrowserBuild 重跑。"
    }

    # 容器内构建脚本写成临时 .sh,经 bind-mount 读(避免 PowerShell 向 docker 传多行 bash 的引号问题)。
    # 复刻 Dockerfile 的国内网络成功做法:换 aliyun apt/pip 源 + 重试;装 onnxruntime(ddddocr)运行所需 libgomp1
    # 与 PyInstaller 所需 binutils。源码经 tar 排除 build/dist/.venv 拉入容器原生 /build 再走 build-pybrowser.sh。
    $inner = @(
        'set -euo pipefail'
        'export DEBIAN_FRONTEND=noninteractive'
        'for f in /etc/apt/sources.list /etc/apt/sources.list.d/debian.sources; do'
        '  [ -f "$f" ] && sed -i "s|deb.debian.org|mirrors.aliyun.com|g; s|security.debian.org|mirrors.aliyun.com|g" "$f" || true'
        'done'
        'ok=0'
        'for i in 1 2 3 4 5; do'
        '  if apt-get update -y && apt-get install -y --no-install-recommends -o Acquire::Retries=8 -o Acquire::http::Timeout=40 ca-certificates libgomp1 binutils tar; then ok=1; break; fi'
        '  echo "apt attempt $i failed, retrying..."; sleep 6'
        'done'
        '[ "$ok" = 1 ] || { echo "apt failed after retries"; exit 1; }'
        'rm -rf /build && mkdir -p /build'
        "tar -C /src --exclude=build --exclude=dist --exclude=.venv --exclude=.git --exclude='*.log' --exclude='*.pyc' -cf - . | tar -C /build -xf -"
        'cd /build'
        'bash build-pybrowser.sh'
        'mkdir -p /src/dist'
        'cp -f dist/geo-pybrowser-linux-amd64.tar.gz /src/dist/'
        'cp -f dist/geo-pybrowser-linux-amd64.tar.gz.sha256 /src/dist/'
        'echo "==> 产物已写回宿主 pybrowser/dist/"'
    ) -join "`n"
    $wrapper = Join-Path $pyDir ".deploy-pybrowser-build.sh"
    [System.IO.File]::WriteAllText($wrapper, $inner + "`n", [System.Text.UTF8Encoding]::new($false))

    $pyDirDocker = $pyDir -replace '\\', '/'   # Docker Desktop 接受 E:/path 形式的 bind 源
    try {
        Log-Info "docker run $PyBrowserBuildImage -> build-pybrowser.sh(首次/换镜像约数分钟:装 pip 依赖 + PyInstaller 打包)"
        & docker run --rm `
            -e PIP_INDEX_URL=https://mirrors.aliyun.com/pypi/simple/ `
            -e PIP_TRUSTED_HOST=mirrors.aliyun.com `
            -v "${pyDirDocker}:/src" `
            -w /build `
            $PyBrowserBuildImage `
            bash /src/.deploy-pybrowser-build.sh
        if ($LASTEXITCODE -ne 0) { throw "geo-pybrowser Docker 构建失败(见上方容器日志)" }
    } finally {
        Remove-Item $wrapper -ErrorAction SilentlyContinue
    }

    $tar = Join-Path $pyDir "dist\geo-pybrowser-linux-amd64.tar.gz"
    if (-not (Test-Path $tar)) { throw "构建结束但未找到产物 $tar(检查容器日志)" }
    $mb = [math]::Round((Get-Item $tar).Length / 1048576, 1)
    Log-Info "geo-pybrowser built ($mb MB) -> $tar"
}

function Pack-PyBrowser($destRoot) {
    # 决策#4:geo-pybrowser 二进制不进 PyInstaller 单文件、不随 node zip;随【中心】release 下发,
    # 节点运行期从中心拉取。本步把【预构建】产物拷进 release/dist/pybrowser/(中心 geo-server 同级,
    # 运行期由 Go supervisor 解压 storage/pybrowser 用,也作中心分发端点的源)。
    #
    # 注意:PyInstaller 不能在 Windows 交叉编译 Linux 二进制 —— 必须先在 Linux 容器/WSL2 跑
    #   pybrowser/build-pybrowser.sh 产出 pybrowser/dist/geo-pybrowser-linux-amd64.tar.gz。
    # 此处只【校验+拷贝】,缺失则告警降级(Python 引擎不可用,Go 浏览器路径不受影响)。
    $distSrc = Join-Path $RepoRoot "pybrowser\dist\geo-pybrowser-linux-amd64.tar.gz"
    $shaSrc  = "$distSrc.sha256"
    $destDir = Join-Path $destRoot "dist\pybrowser"
    if (-not (Test-Path $distSrc)) {
        Log-Warn "未找到 $distSrc"
        Log-Warn "  → 发布包不含 geo-pybrowser;Python 浏览器引擎将不可用(browser_engine=python 会自动回落 go)。"
        Log-Warn "  → deploy 默认已尝试用 Docker 自动构建;本次缺失=显式 -SkipPyBrowserBuild 跳过了构建且无历史产物。"
        Log-Warn "  → 启动 Docker Desktop 后重跑 deploy 即自动构建;或 -SkipPyBrowser 显式不打包 Python。"
        return
    }
    New-Item -ItemType Directory -Path $destDir -Force | Out-Null
    Copy-Item $distSrc $destDir -Force
    if (Test-Path $shaSrc) { Copy-Item $shaSrc $destDir -Force } else { Log-Warn "缺少 sha256 sidecar,解压将跳过校验" }
    $mb = [math]::Round((Get-Item $distSrc).Length / 1048576, 1)
    Log-Info "geo-pybrowser bundled -> dist/pybrowser/ ($mb MB, 节点运行期从中心拉取)"
}

function Pack-Release {
    Log-Info "===== Pack release ====="

    if (Test-Path $ReleaseDir) { Remove-Item $ReleaseDir -Recurse -Force }
    New-Item -ItemType Directory -Path "$ReleaseDir\configs" -Force | Out-Null

    # storage 运行时骨架
    foreach ($sub in @("logs","tmp","uploads","vectors","releases")) {
        New-Item -ItemType Directory -Path "$ReleaseDir\storage\$sub" -Force | Out-Null
        New-Item -ItemType File "$ReleaseDir\storage\$sub\.gitkeep" -Force | Out-Null
    }

    # 二进制
    $ext = if ($OS -eq "windows") { ".exe" } else { "" }
    Copy-Item "$ScriptDir\geo-server$ext" "$ReleaseDir\"
    Copy-Item "$ScriptDir\geoctl$ext"     "$ReleaseDir\"

    # 配置示例(用户首次部署只需 cp config.example.yaml 然后由安装向导接管)
    Copy-Item "$ScriptDir\configs\config.example.yaml" "$ReleaseDir\configs\"

    # 运维参考文件随包(nginx 配置示例 + acme 自动签 cron 脚本 + 自定义域名 TLS 文档)。
    # 仅作参考,运维手动应用到 nginx;【不覆盖】现网 /www/server/panel 下的 nginx 配置,也不动 config.yaml。
    # 客户域名清单 geo-customer-domains.conf 由 geo-server 运行时自动维护(reconciler),此处占位仅供首次了解格式。
    $DeploySrc = Join-Path $RepoRoot "deploy"
    if (Test-Path $DeploySrc) {
        Copy-Item $DeploySrc "$ReleaseDir\deploy" -Recurse -Force
        Log-Info "deploy/ (nginx 配置 + acme cron 脚本) bundled as reference"
    } else {
        Log-Warn "未找到 $DeploySrc,发布包不含 nginx/acme 参考文件"
    }
    $TlsDoc = Join-Path $RepoRoot "docs\custom-domain-tls.md"
    if (Test-Path $TlsDoc) {
        New-Item -ItemType Directory -Path "$ReleaseDir\docs" -Force | Out-Null
        Copy-Item $TlsDoc "$ReleaseDir\docs\"
    }

    # geo-pybrowser 二进制(独立 Python 浏览器服务,决策#4 随中心 release 下发)
    if ($SkipPyBrowser) {
        Log-Warn "Skip geo-pybrowser bundle (-SkipPyBrowser) -> Python 浏览器引擎不可用,仅 Go 路径"
    } else {
        Pack-PyBrowser $ReleaseDir
    }


    # 启动脚本(here-string + 显式 LF + UTF-8 无 BOM)
    $startSh = @(
        '#!/bin/bash'
        'cd "$(dirname "$0")"'
        'chmod +x ./geo-server ./geoctl 2>/dev/null'
        ''
        'if [ -f geo-server.pid ] && kill -0 "$(cat geo-server.pid)" 2>/dev/null; then'
        '    echo "geo-server already running (PID: $(cat geo-server.pid))"'
        '    exit 1'
        'fi'
        ''
        'echo "Starting geo-server (元序界 GEO) ..."'
        'echo "  API:    http://<server-ip>:8200/"'
        'echo "  Admin:  http://<server-ip>:8200/admin/"'
        'echo "  Portal: http://<server-ip>:8200/portal/"'
        'echo "  Health: http://<server-ip>:8200/api/v1/health"'
        'echo ""'
        'nohup ./geo-server --config configs/config.yaml > geo-server.log 2>&1 &'
        'echo $! > geo-server.pid'
        'sleep 1'
        'if kill -0 "$(cat geo-server.pid)" 2>/dev/null; then'
        '    echo "Started (PID: $(cat geo-server.pid)), log: geo-server.log"'
        'else'
        '    echo "Start failed, check geo-server.log:"'
        '    tail -n 30 geo-server.log'
        '    exit 1'
        'fi'
    ) -join "`n"
    [System.IO.File]::WriteAllText("$ReleaseDir\start.sh", $startSh, [System.Text.UTF8Encoding]::new($false))

    $stopSh = @(
        '#!/bin/bash'
        'cd "$(dirname "$0")"'
        'if [ -f geo-server.pid ]; then'
        '    PID=$(cat geo-server.pid)'
        '    if kill -0 "$PID" 2>/dev/null; then'
        '        kill "$PID"'
        '        # 给优雅停机留足窗口让 in-flight 文章/测评收尾(与 server ShutdownTimeout=30s 对齐);'
        '        # 超时仍未停再 kill -9,残留任务由下次启动的 reconcile 兜底标 failed。'
        '        n=0'
        '        while kill -0 "$PID" 2>/dev/null && [ "$n" -lt 30 ]; do'
        '            sleep 1'
        '            n=$((n + 1))'
        '        done'
        '        kill -0 "$PID" 2>/dev/null && kill -9 "$PID"'
        '        echo "Stopped (PID: $PID)"'
        '    else'
        '        echo "Process not running"'
        '    fi'
        '    rm -f geo-server.pid'
        'else'
        '    echo "PID file not found"'
        'fi'
    ) -join "`n"
    [System.IO.File]::WriteAllText("$ReleaseDir\stop.sh", $stopSh, [System.Text.UTF8Encoding]::new($false))

    $restartSh = @(
        '#!/bin/bash'
        'cd "$(dirname "$0")"'
        './stop.sh'
        'sleep 1'
        './start.sh'
    ) -join "`n"
    [System.IO.File]::WriteAllText("$ReleaseDir\restart.sh", $restartSh, [System.Text.UTF8Encoding]::new($false))

    # 从源码 go.mod 读出要求的 Go 版本,README 据此提示,避免硬编码与 go.mod 漂移
    $goModVer = '1.25.0'
    $goModPath = "$ScriptDir\go.mod"
    if (Test-Path $goModPath) {
        $gm = [regex]::Match((Get-Content $goModPath -Raw), '(?m)^go[ \t]+([0-9]+\.[0-9]+(?:\.[0-9]+)?)')
        if ($gm.Success) { $goModVer = $gm.Groups[1].Value }
    }

    $readme = @(
        "元序界 GEO geo-server  $Version  ($Tag, built $(Get-Date -Format 'yyyy-MM-dd HH:mm:ss'))"
        "================================================================"
        ""
        "目录结构:"
        "  geo-server            主服务 binary(admin-web 超管 / portal-web 企业 / agent-web 代理 三 SPA 已 embed)"
        "  geoctl                运维 CLI(migrate / reset-password / version)"
        "  configs/              运行时配置;首次启动会由安装向导生成 config.yaml"
        "    config.example.yaml 配置参考"
        "  deploy/               运维参考(不自动应用、不覆盖现网):自定义域名 TLS 用"
        "    nginx/geo-nginx-stock.conf   stock nginx 客户自定义域名配置(A块自家静态证书 / B块客户变量证书)"
        "    nginx/geo-customer-domains.conf  客户域名 server_name 清单(运行时由 geo-server 自动维护,勿手改)"
        "    scripts/geo-cert-setup.sh    一键装 acme.sh+依赖+账户+crontab(sudo ./geo-cert-setup.sh 邮箱)"
        "    scripts/geo-cert-cron.sh     acme.sh 自动签 / 续期 reconciler(token 自动读 config.yaml)"
        "  docs/custom-domain-tls.md  自定义域名 + HTTPS(自动签 / 手动上传)部署运维完整文档"
        "  source/               server 模块源码 + 三端 dist + vendor 离线依赖(供中心现编现打节点发布包,见下)"
        "  storage/              运行时数据"
        "    logs/               应用日志(lumberjack 滚动)"
        "    tmp/                临时文件"
        "    uploads/            用户上传"
        "    vectors/            chromem-go 向量持久化"
        "    embed/              内置 Embedding 模型 + onnxruntime(首启动自动下载)"
        "    releases/           节点发布包产物(现编现打输出 geo-node-<ver>.zip)"
        "  start.sh / stop.sh / restart.sh"
        ""
        "首次部署:"
        "  1. 解压: tar -xzf $ReleaseFileName -C /www/geo"
        "  2. 准备 MySQL 5.7+ 和 Redis 6+"
        "  3. ./start.sh"
        "  4. 浏览器访问 http://<server-ip>:8200/admin/"
        "     按引导填: 数据库 → Redis → 站点 → 超管账号 → 确认"
        "     向导执行完毕后服务会自动重启,加载新配置"
        ""
        "★ 关于内置 Embedding 模型(bge-small-zh):"
        "  Binary 是否启用内置 embedding 取决于 deploy.ps1 编译时是否检测到 zig:"
        "    - 有 zig:CGO_ENABLED=1 交叉编译,admin 端'内置 Embedding 模型'卡可正常加载"
        "    - 无 zig:CGO_ENABLED=0 stub binary,卡片显示'未编译进 backend',需要租户自己配 Embedding API"
        "  发布者(打包者)装 zig:https://ziglang.org/download/ 下 zig-windows-x86_64-*.zip,解压加 PATH 即可。"
        "  运维(服务器)无需任何额外依赖,binary 自带 dlopen onnxruntime 能力。"
        ""
        "★ 关于「中心一键打包节点发布包」(超管后台·独立部署):"
        "  本包已自带 source/(源码 + 三端 dist + vendor 离线依赖),config 默认 release.source_dir=source。"
        "  中心机需有 Go 工具链(版本须 >= 源码 go.mod 要求,当前为 $goModVer)即可一键现编现打代理独立节点发布包:"
        "    - 推荐:超管后台「独立部署 → 发布包」点『自动安装 Go 工具链』,选镜像源(默认 golang.google.cn,可选阿里云/华为云等),"
        "      自动装好对应版本(落地 storage/toolchain,免改 PATH)并锁 GOTOOLCHAIN=local 离线确定性构建。"
        "    - 或手动装 go(>= $goModVer): https://go.dev/dl/  解压到 PATH(linux: tar -C /usr/local -xzf go*.tar.gz; export PATH=`$PATH:/usr/local/go/bin)"
        "    - 注意:vendor 只免去依赖联网,并不免去 Go 工具链版本要求;宿主 go 低于 $goModVer 时请用上面的自动安装。"
        "    - 未装 go(或本包用 -SkipSource 打的纯二进制包)→ 后台显示『未找到 go 工具链』,可点自动安装;中心其它功能不受影响"
        ""
        "Nginx 反代示例(HTTPS 由 Nginx 承担):"
        "  location / {"
        "      proxy_pass http://127.0.0.1:8200;"
        "      proxy_http_version 1.1;"
        "      proxy_set_header Host \$host;"
        "      proxy_set_header X-Real-IP \$remote_addr;"
        "      proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;"
        "      proxy_set_header X-Forwarded-Proto \$scheme;"
        "      # SSE 流式 LLM 需要 ↓"
        "      proxy_buffering off;"
        "      proxy_read_timeout 300s;"
        "  }"
        ""
        "运维常用:"
        "  ./geoctl version          查看版本"
        ""
        "故障排查:"
        "  - 启动失败: tail -n 100 geo-server.log"
        "  - 卡迁移 dirty: 见 docs/migration-guide.md 处理"
        "  - 忘密码: 重新部署(删 configs/install.lock 与 users 表重新走向导)"
    ) -join "`n"
    [System.IO.File]::WriteAllText("$ReleaseDir\README.txt", $readme, [System.Text.UTF8Encoding]::new($false))

    # 修复 .sh 换行符为 LF(仅顶层启动脚本;source/vendor 内文件保持原样不动)
    Get-ChildItem $ReleaseDir -Filter "*.sh" | ForEach-Object {
        $content = [System.IO.File]::ReadAllText($_.FullName)
        $content = $content -replace "`r`n", "`n"
        [System.IO.File]::WriteAllText($_.FullName, $content, [System.Text.UTF8Encoding]::new($false))
    }

    # 随包源码(供中心机现编现打节点发布包);-SkipSource 跳过则产出纯二进制包
    if ($SkipSource) {
        Log-Warn "Skip source bundle (-SkipSource) -> 中心机将无法一键打包节点发布包(需另配 release.source_dir)"
    } else {
        Pack-Source $ReleaseDir
    }

    # tar.gz 打包
    $tarFile = Join-Path $ScriptDir $ReleaseFileName
    if (Test-Path $tarFile) { throw "release file already exists: $tarFile" }
    & "$env:SystemRoot\System32\tar.exe" -czf $tarFile -C $ReleaseDir .
    if ($LASTEXITCODE -ne 0) { throw "tar failed" }

    if (-not $KeepBinary) {
        Remove-Item "$ScriptDir\geo-server$ext" -ErrorAction SilentlyContinue
        Remove-Item "$ScriptDir\geoctl$ext" -ErrorAction SilentlyContinue
    }

    $sizeMB = [math]::Round((Get-Item $tarFile).Length / 1048576, 1)
    Log-Info "===== Done ====="
    Log-Info "$ReleaseFileName ($sizeMB MB)  ->  $tarFile"
    Write-Host ""
    Write-Host "Deploy quick start:" -ForegroundColor Cyan
    Write-Host "  scp $ReleaseFileName root@<server>:/tmp/"
    Write-Host "  ssh root@<server>"
    Write-Host "  mkdir -p /www/geo && cd /www/geo"
    Write-Host "  tar -xzf /tmp/$ReleaseFileName"
    Write-Host "  ./start.sh"
    Write-Host "  # 浏览器访问 http://<server-ip>:8200/admin/ 走安装向导"
    Write-Host ""
}

# -OnlyPyBrowser:只重建 geo-pybrowser(跳过前端/Go/打包),供单独替换上服务器。不依赖 node/go,只需 Docker。
if ($OnlyPyBrowser) {
    Log-Info "OnlyPyBrowser:只重建 geo-pybrowser(跳过前端/Go/打包)"
    Build-PyBrowser
    Write-Host ""
    Write-Host "已更新: $RepoRoot\pybrowser\dist\geo-pybrowser-linux-amd64.tar.gz (+.sha256)" -ForegroundColor Cyan
    Write-Host "替换上服务器(无需重打整包):" -ForegroundColor Cyan
    Write-Host "  scp pybrowser\dist\geo-pybrowser-linux-amd64.tar.gz* root@<server>:<geo>/dist/pybrowser/"
    Write-Host "  ssh root@<server> 'cd <geo> && bash restart.sh'   # 重启后 geo-server 按 sha 自动失效旧缓存+重解压(P1b)"
    exit 0
}

Check-Deps
Build-Frontend
Build-Server
# geo-pybrowser(Python)Linux 冻结二进制:默认自动用 Docker 构建(PyInstaller 不能在 Windows 交叉编译)。
#   -SkipPyBrowser      连同打包一起跳过(纯 Go 发布包)
#   -SkipPyBrowserBuild 只跳过构建,Pack-PyBrowser 仍打包 pybrowser/dist 下【已有】的 tar.gz
if ($SkipPyBrowser) {
    Log-Warn "Skip geo-pybrowser 构建+打包 (-SkipPyBrowser) -> 纯 Go 发布包,Python 引擎不可用"
} elseif ($SkipPyBrowserBuild) {
    Log-Warn "Skip geo-pybrowser 构建 (-SkipPyBrowserBuild) -> 沿用 pybrowser/dist 下已有 tar.gz(如无则发布包不含 Python)"
} else {
    Build-PyBrowser
}
Pack-Release
