[CmdletBinding()]
param(
    [string]$Version = "",
    [ValidatePattern('^[^"\r\n]+$')]
    [string]$Publisher = "Geo System",
    [string]$CertificateThumbprint = "",
    [string]$TimestampUrl = "http://timestamp.digicert.com",
    [string]$MakeNSISPath = "",
    [switch]$SkipGate,
    [switch]$SkipSign,
    [switch]$SkipBuild
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$RepositoryRoot = Split-Path -Parent $Root
$PyBrowserRoot = Join-Path $RepositoryRoot "pybrowser"
$ClientVersion = [regex]::Match(
    [System.IO.File]::ReadAllText((Join-Path $Root "internal/version/version.go")),
    'const Client = "([^"]+)"'
).Groups[1].Value
if ($ClientVersion -notmatch '^\d+\.\d+\.\d+$') {
    throw "client version is missing or invalid: $ClientVersion"
}
if (-not $Version) { $Version = "$ClientVersion.0" }
if ($Version -ne "$ClientVersion.0") {
    throw "package version $Version does not match client version $ClientVersion"
}
$OutputRoot = Join-Path $Root "build/installer"
$TemplatePath = Join-Path $Root "build/windows/nsis/GeoLoginAssistant.nsi.in"
$RenderedScript = Join-Path $OutputRoot "GeoLoginAssistant.nsi"
$OutputBaseName = "MediaMatrix-$Version-x64-setup"
$InstallerPath = Join-Path $OutputRoot "$OutputBaseName.exe"

function Require-Command([string]$Name) {
    $Command = Get-Command $Name -ErrorAction SilentlyContinue
    if (-not $Command) { throw "$Name was not found; install the required build tool" }
    return $Command.Source
}

function Sign-File([string]$Path) {
    if ($SkipSign) { return }
    if (-not $CertificateThumbprint) {
        throw "CertificateThumbprint is required for a production package; use -SkipSign only for internal POC builds"
    }
    & $script:SignTool sign /sha1 $CertificateThumbprint /fd SHA256 /tr $TimestampUrl /td SHA256 $Path
    if ($LASTEXITCODE -ne 0) { throw "signing failed: $Path" }
    & $script:SignTool verify /pa $Path
    if ($LASTEXITCODE -ne 0) { throw "signature verification failed: $Path" }
}

function Escape-NSISValue([string]$Value) {
    return $Value.Replace('$', '$$').Replace('"', '$\"')
}

if ($env:OS -ne "Windows_NT" -or -not [Environment]::Is64BitOperatingSystem) {
    throw "EXE packaging must run on Windows 10/11 x64"
}
if ($SkipBuild) {
    throw "release provenance requires a fresh client and sidecar build; -SkipBuild is not allowed"
}

$SourceStatus = & git -C $Root status --porcelain --untracked-files=all
if ($LASTEXITCODE -ne 0 -or $SourceStatus) {
    throw "desktop package source tree must be clean"
}
$SourceCommit = (& git -C $Root rev-parse --verify 'HEAD^{commit}').Trim()
if ($LASTEXITCODE -ne 0 -or $SourceCommit -notmatch '^[0-9a-f]{40}$') {
    throw "desktop package source commit is invalid"
}
$BuildTime = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")

if ($SkipGate) {
    Write-Warning "Skipping the desktop login regression gate; use only after an independent gate has passed"
} else {
    & (Join-Path $Root "scripts/test-desktop-login-local.ps1")
    if ($LASTEXITCODE -ne 0) { throw "desktop login regression gate failed; installer was not built" }
}

$script:SignTool = if ($SkipSign) { "" } else { Require-Command "signtool.exe" }

if (-not $MakeNSISPath) {
    $MakeNSISPath = (Get-Command "makensis.exe" -ErrorAction SilentlyContinue).Source
}
if (-not $MakeNSISPath -or -not (Test-Path $MakeNSISPath)) {
    throw "makensis.exe was not found; install NSIS 3 or pass -MakeNSISPath"
}

if (-not $SkipBuild) {
    Push-Location (Join-Path $Root "frontend")
    try {
        npm ci
        if ($LASTEXITCODE -ne 0) { throw "frontend dependency installation failed" }
        npm run build
        if ($LASTEXITCODE -ne 0) { throw "frontend build failed" }
    } finally { Pop-Location }

    Require-Command "wails.exe" | Out-Null
    & (Join-Path $Root "scripts/build-wails-windows.ps1") -Version $Version

    & (Join-Path $PyBrowserRoot "build-desktop-windows.ps1")
    if ($LASTEXITCODE -ne 0) { throw "desktop sidecar build failed" }
}

$MainExecutable = Join-Path $Root "build/bin/GeoLoginAssistant.exe"
$SidecarOutput = Join-Path $PyBrowserRoot "dist/windows-amd64"
$SidecarExecutable = Join-Path $SidecarOutput "geo-pybrowser-stdio.exe"
foreach ($Required in @($MainExecutable, $SidecarExecutable, $TemplatePath)) {
    if (-not (Test-Path $Required)) { throw "required build artifact missing: $Required" }
}

New-Item -ItemType Directory -Force -Path $OutputRoot | Out-Null
Sign-File $MainExecutable
Sign-File $SidecarExecutable

# SkipBuild may only reuse an artifact that still proves its frozen runtime and
# exact JSON-RPC framing. Run after signing so the bytes embedded by NSIS are the
# same frozen executable that passed the checks.
& (Join-Path $PyBrowserRoot "verify-desktop-sidecar.ps1") -SidecarPath $SidecarExecutable
if ($LASTEXITCODE -ne 0) { throw "existing desktop sidecar verification failed" }

$Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
$Template = [System.IO.File]::ReadAllText($TemplatePath, [System.Text.Encoding]::UTF8)
$Rendered = $Template.Replace("__VERSION__", (Escape-NSISValue $Version))
$Rendered = $Rendered.Replace("__PUBLISHER__", (Escape-NSISValue $Publisher))
$BuildComments = if ($SkipSign) { "Internal Test - Unsigned" } else { "Production signed build" }
$SpecialBuild = if ($SkipSign) { "Internal Test - Unsigned" } else { "Production" }
$Rendered = $Rendered.Replace("__BUILD_COMMENTS__", (Escape-NSISValue $BuildComments))
$Rendered = $Rendered.Replace("__SPECIAL_BUILD__", (Escape-NSISValue $SpecialBuild))
$Rendered = $Rendered.Replace("__INSTALLER_PATH__", (Escape-NSISValue $InstallerPath))
$Rendered = $Rendered.Replace("__MAIN_EXECUTABLE__", (Escape-NSISValue $MainExecutable))
$Rendered = $Rendered.Replace("__SIDECAR_EXECUTABLE__", (Escape-NSISValue $SidecarExecutable))
[System.IO.File]::WriteAllText($RenderedScript, $Rendered, $Utf8NoBom)

Remove-Item -Force $InstallerPath -ErrorAction SilentlyContinue
& $MakeNSISPath /V3 /WX /INPUTCHARSET UTF8 $RenderedScript
if ($LASTEXITCODE -ne 0) { throw "NSIS compilation failed" }
if (-not (Test-Path $InstallerPath)) { throw "installer output is missing: $InstallerPath" }

Sign-File $InstallerPath
Get-FileHash -Algorithm SHA256 $InstallerPath |
    ForEach-Object { "{0}  {1}" -f $_.Hash.ToLowerInvariant(), (Split-Path -Leaf $_.Path) } |
    Set-Content -Encoding ascii "$InstallerPath.sha256"

$ArtifactHash = (Get-FileHash -Algorithm SHA256 $InstallerPath).Hash.ToLowerInvariant()
$SignatureLevel = if ($SkipSign) { "windows unsigned internal" } else { "windows production signed" }
$Provenance = [ordered]@{
    schema = "geo/desktop-artifact-provenance@1"
    platform = "windows"
    artifact = (Split-Path -Leaf $InstallerPath)
    sha256 = $ArtifactHash
    client_version = $ClientVersion
    commit = $SourceCommit
    build_time = $BuildTime
    signature_level = $SignatureLevel
    enterprise_origin = "https://geo.shanxiqilaike.com"
}
$Provenance | ConvertTo-Json -Depth 3 |
    Set-Content -Encoding utf8 "$InstallerPath.provenance.json"

Write-Host "EXE installer ready: $InstallerPath"
