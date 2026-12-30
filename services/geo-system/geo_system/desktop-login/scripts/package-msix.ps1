[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^CN=')]
    [string]$Publisher,
    [string]$Version = "",
    [string]$IdentityName = "GeoSystem.DesktopLogin",
    [string]$CertificateThumbprint = "",
    [string]$TimestampUrl = "http://timestamp.digicert.com",
    [string]$AppInstallerUri = "",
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
$OutputRoot = Join-Path $Root "build/msix"
$Stage = Join-Path $OutputRoot "stage"
$Assets = Join-Path $Stage "Assets"
$PackageName = "MediaMatrix-$Version-x64.msix"
$PackagePath = Join-Path $OutputRoot $PackageName

function Require-Command([string]$Name) {
    $Command = Get-Command $Name -ErrorAction SilentlyContinue
    if (-not $Command) { throw "$Name was not found; install the Windows SDK / required build tool" }
    return $Command.Source
}

function Resize-Png([string]$Source, [string]$Destination, [int]$Width, [int]$Height) {
    Add-Type -AssemblyName System.Drawing
    $InputImage = [System.Drawing.Image]::FromFile($Source)
    try {
        $Canvas = New-Object System.Drawing.Bitmap($Width, $Height)
        try {
            $Graphics = [System.Drawing.Graphics]::FromImage($Canvas)
            try {
                $Graphics.Clear([System.Drawing.Color]::Transparent)
                $Graphics.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
                $Graphics.DrawImage($InputImage, 0, 0, $Width, $Height)
                $Canvas.Save($Destination, [System.Drawing.Imaging.ImageFormat]::Png)
            } finally { $Graphics.Dispose() }
        } finally { $Canvas.Dispose() }
    } finally { $InputImage.Dispose() }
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

if ($env:OS -ne "Windows_NT" -or -not [Environment]::Is64BitOperatingSystem) {
    throw "MSIX packaging must run on Windows 10/11 x64"
}
& (Join-Path $Root "scripts/test-desktop-login-local.ps1")
if ($LASTEXITCODE -ne 0) { throw "desktop login regression gate failed; package was not built" }
$MakeAppx = Require-Command "makeappx.exe"
$script:SignTool = if ($SkipSign) { "" } else { Require-Command "signtool.exe" }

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
foreach ($Required in @($MainExecutable, $SidecarExecutable)) {
    if (-not (Test-Path $Required)) { throw "required build artifact missing: $Required" }
}
$PeVersion = [System.Diagnostics.FileVersionInfo]::GetVersionInfo($MainExecutable)
if ($PeVersion.FileVersion -ne $Version -or $PeVersion.ProductVersion -ne $Version) {
    throw "Wails executable version mismatch: expected $Version, got FileVersion=$($PeVersion.FileVersion), ProductVersion=$($PeVersion.ProductVersion)"
}

Remove-Item -Recurse -Force $Stage -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path $Stage, $Assets | Out-Null
Copy-Item -Force $MainExecutable (Join-Path $Stage "GeoLoginAssistant.exe")
Copy-Item -Force $SidecarExecutable (Join-Path $Stage "geo-pybrowser-stdio.exe")

$LogoSource = Join-Path $RepositoryRoot "portal-web/public/logo.png"
if (-not (Test-Path $LogoSource)) { throw "logo source missing: $LogoSource" }
Resize-Png $LogoSource (Join-Path $Assets "StoreLogo.png") 50 50
Resize-Png $LogoSource (Join-Path $Assets "Square44x44Logo.png") 44 44
Resize-Png $LogoSource (Join-Path $Assets "Square150x150Logo.png") 150 150
Resize-Png $LogoSource (Join-Path $Assets "Wide310x150Logo.png") 310 150
Resize-Png $LogoSource (Join-Path $Assets "Square310x310Logo.png") 310 310

Sign-File (Join-Path $Stage "GeoLoginAssistant.exe")
Sign-File (Join-Path $Stage "geo-pybrowser-stdio.exe")

# SkipBuild may only reuse an artifact that still proves its frozen runtime and
# exact JSON-RPC framing. Validate the signed staging copy so MakeAppx packages
# the same frozen executable that passed the checks.
& (Join-Path $PyBrowserRoot "verify-desktop-sidecar.ps1") `
    -SidecarPath (Join-Path $Stage "geo-pybrowser-stdio.exe")
if ($LASTEXITCODE -ne 0) { throw "existing desktop sidecar verification failed" }

$Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
$ManifestTemplatePath = Join-Path $Root "build/windows/msix/AppxManifest.xml.in"
$ManifestTemplate = [System.IO.File]::ReadAllText($ManifestTemplatePath, [System.Text.Encoding]::UTF8)
$Manifest = $ManifestTemplate.Replace("__IDENTITY_NAME__", $IdentityName).Replace("__PUBLISHER__", $Publisher).Replace("__VERSION__", $Version)
[System.IO.File]::WriteAllText((Join-Path $Stage "AppxManifest.xml"), $Manifest, $Utf8NoBom)

New-Item -ItemType Directory -Force -Path $OutputRoot | Out-Null
Remove-Item -Force $PackagePath -ErrorAction SilentlyContinue
& $MakeAppx pack /d $Stage /p $PackagePath /o
if ($LASTEXITCODE -ne 0) { throw "MakeAppx failed" }
Sign-File $PackagePath

Get-FileHash -Algorithm SHA256 $PackagePath |
    ForEach-Object { "{0}  {1}" -f $_.Hash.ToLowerInvariant(), (Split-Path -Leaf $_.Path) } |
    Set-Content -Encoding ascii "$PackagePath.sha256"

if ($AppInstallerUri) {
    $PackageUri = ([Uri]$AppInstallerUri).GetLeftPart([System.UriPartial]::Authority) + ([Uri]$AppInstallerUri).AbsolutePath.Substring(0, ([Uri]$AppInstallerUri).AbsolutePath.LastIndexOf('/') + 1) + $PackageName
    $AppInstallerTemplatePath = Join-Path $Root "build/windows/msix/GeoLoginAssistant.appinstaller.in"
    $AppInstallerTemplate = [System.IO.File]::ReadAllText($AppInstallerTemplatePath, [System.Text.Encoding]::UTF8)
    $AppInstaller = $AppInstallerTemplate.Replace("__IDENTITY_NAME__", $IdentityName).Replace("__PUBLISHER__", $Publisher).Replace("__VERSION__", $Version).Replace("__APPINSTALLER_URI__", $AppInstallerUri).Replace("__PACKAGE_URI__", $PackageUri)
    [System.IO.File]::WriteAllText((Join-Path $OutputRoot "MediaMatrix.appinstaller"), $AppInstaller, $Utf8NoBom)
}

Write-Host "MSIX ready: $PackagePath"
