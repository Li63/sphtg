<#
.SYNOPSIS
  打包 geo_system 纯源码包(等同导出一个干净的 GitHub 仓库)。

.DESCRIPTION
  以 git 的视角(已跟踪 + 未跟踪未忽略 = "该上传到 GitHub 的文件")收集
  当前工作区的全部源码,精确套用 .gitignore,自动排除:
    - 依赖      : 各前端 node_modules/、server/vendor/
    - 构建产物  : 各前端 dist/ .vite/、server/bin server/release server/storage
    - 二进制/日志: *.exe *.log *.tar.gz、调试 profile
    - 敏感文件  : server/configs/config.yaml(含 master_key/DB 密码)、install.lock
  保留后端 go:embed 必需的 server/cmd/geo-server/*/dist(否则后端 go build 会失败)。
  反映当前工作区最新状态(含尚未 git commit 的改动),比 git 历史快照更新。

.PARAMETER RepoRoot
  仓库根目录,默认 = 本脚本所在目录(即 geo_system)。

.PARAMETER Output
  输出 zip 路径,默认 = 仓库父目录\<仓库名>_fullsource_<yyyyMMdd>.zip
  (刻意放在仓库外,避免把 zip 打进自身)。

.EXAMPLE
  pwsh -File .\pack-source.ps1
  pwsh -File .\pack-source.ps1 -Output D:\backup\geo_src.zip
#>
[CmdletBinding()]
param(
  [string]$RepoRoot = $PSScriptRoot,
  [string]$Output
)

$ErrorActionPreference = 'Stop'
# 关键:让 PowerShell 以 UTF-8 解码 git 输出,保证中文路径(docs 等)正确
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

# 1) 校验是 git 仓库
if (-not (Test-Path -LiteralPath (Join-Path $RepoRoot '.git'))) {
  throw "不是 git 仓库,无法用 .gitignore 规则筛选: $RepoRoot"
}
$repoName = [System.IO.Path]::GetFileName($RepoRoot.TrimEnd('\'))
$parent   = [System.IO.Path]::GetDirectoryName($RepoRoot.TrimEnd('\'))

# 2) 默认输出路径(父目录 + 日期)
if (-not $Output) {
  $stamp  = Get-Date -Format 'yyyyMMdd'
  $Output = Join-Path $parent ("{0}_fullsource_{1}.zip" -f $repoName, $stamp)
}

# 3) 临时 staging(唯一目录,结束必清理)
$stageRoot = Join-Path $env:TEMP ("packsrc_" + [Guid]::NewGuid().ToString('N'))
$stage     = Join-Path $stageRoot $repoName
New-Item -ItemType Directory -Path $stage -Force | Out-Null

try {
  # 4) git 清单:已跟踪 + 未跟踪未忽略;core.quotePath=false 保留原始 UTF-8 路径
  Push-Location -LiteralPath $RepoRoot
  $files = & git -c core.quotePath=false ls-files --cached --others --exclude-standard
  if ($LASTEXITCODE -ne 0) { throw "git ls-files 执行失败" }
  Pop-Location

  $copied = 0; $skipped = 0
  foreach ($rel in $files) {
    if ([string]::IsNullOrWhiteSpace($rel)) { continue }
    $relWin = $rel.Replace('/', '\')
    $abs    = Join-Path $RepoRoot $relWin
    # 已被删除但仍残留在 index 的文件:工作区已无,跳过(体现最新状态)
    if (-not (Test-Path -LiteralPath $abs -PathType Leaf)) { $skipped++; continue }
    $dest    = Join-Path $stage $relWin
    $destDir = [System.IO.Path]::GetDirectoryName($dest)
    if (-not (Test-Path -LiteralPath $destDir)) { New-Item -ItemType Directory -Path $destDir -Force | Out-Null }
    Copy-Item -LiteralPath $abs -Destination $dest -Force
    $copied++
  }

  # 5) 安全闸门:发现真正的敏感/产物文件立即中止(go:embed dist 合法,不在此列)
  $danger = Get-ChildItem -LiteralPath $stage -Recurse -Force -File | Where-Object {
    $_.Name -in 'config.yaml','install.lock' -or
    $_.Extension -in '.exe','.log' -or
    $_.Name -like '*.tar.gz' -or
    $_.FullName -match '\\node_modules\\' -or
    $_.FullName -match '\\vendor\\'
  }
  if ($danger.Count -gt 0) {
    $danger | ForEach-Object { Write-Warning "敏感/产物: $($_.FullName)" }
    throw "检测到 $($danger.Count) 个不该入包的文件,已中止"
  }

  # 6) 打 zip(Windows 自带 bsdtar,UTF-8;-a 按 .zip 扩展名自动选 zip 格式)
  if (Test-Path -LiteralPath $Output) { Remove-Item -LiteralPath $Output -Force }
  Push-Location -LiteralPath $stageRoot
  tar -a -c -f $Output $repoName
  $rc = $LASTEXITCODE
  Pop-Location
  if ($rc -ne 0) { throw "tar 打包失败 code=$rc" }

  $zip = Get-Item -LiteralPath $Output
  Write-Host ""
  Write-Host "[OK] 纯源码打包完成" -ForegroundColor Green
  Write-Host ("  输出 : {0}" -f $zip.FullName)
  Write-Host ("  大小 : {0:N2} MB" -f ($zip.Length / 1MB))
  Write-Host ("  文件 : {0} 个(跳过已删 {1} 个)" -f $copied, $skipped)
}
finally {
  # 7) 清理 staging
  if (Test-Path -LiteralPath $stageRoot) { Remove-Item -LiteralPath $stageRoot -Recurse -Force }
}
