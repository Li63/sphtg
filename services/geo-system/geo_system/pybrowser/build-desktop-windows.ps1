[CmdletBinding()]
param(
    [string]$OutputDirectory = "dist/windows-amd64",
    [switch]$UseSystemEnvironment
)

$ErrorActionPreference = "Stop"
$Here = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $Here

if (-not [Environment]::Is64BitOperatingSystem) {
    throw "geo-pybrowser-stdio must be built on Windows x64"
}
if ($env:OS -ne "Windows_NT") {
    throw "PyInstaller is not a cross compiler; run this script on Windows 10/11 x64"
}

$Output = Join-Path $Here $OutputDirectory
$Work = Join-Path $Here "build/desktop-windows"
$Python = "python"

function Resolve-DesktopPython {
    # PyInstaller 6.11.1 supports Python < 3.14. Build hosts may have a newer
    # system Python, so prefer an explicit, reproducible 3.12 runtime from uv.
    $Uv = Get-Command "uv.exe" -ErrorAction SilentlyContinue
    if ($Uv) {
        $Candidate = (& $Uv.Source python find 3.12 2>$null | Select-Object -First 1)
        if ($LASTEXITCODE -eq 0 -and $Candidate -and (Test-Path $Candidate.Trim())) {
            return $Candidate.Trim()
        }
    }

    $Candidate = (Get-Command "python.exe" -ErrorAction SilentlyContinue).Source
    if (-not $Candidate) {
        throw "Python 3.12 is required to build the desktop sidecar"
    }
    $Version = (& $Candidate -c "import sys; print(f'{sys.version_info.major}.{sys.version_info.minor}')").Trim()
    if ($LASTEXITCODE -ne 0 -or $Version -ne "3.12") {
        throw "Python 3.12 is required to build the desktop sidecar; install it with: uv python install 3.12"
    }
    return $Candidate
}

if (-not $UseSystemEnvironment) {
    $Venv = Join-Path $Work "venv"
    $BasePython = Resolve-DesktopPython
    $VenvPython = Join-Path $Venv "Scripts/python.exe"
    if (Test-Path $VenvPython) {
        $VenvVersion = (& $VenvPython -c "import sys; print(f'{sys.version_info.major}.{sys.version_info.minor}')").Trim()
        if ($LASTEXITCODE -ne 0 -or $VenvVersion -ne "3.12") {
            Remove-Item -Recurse -Force $Venv
        }
    }
    if (-not (Test-Path $VenvPython)) {
        New-Item -ItemType Directory -Force -Path $Work | Out-Null
        & $BasePython -m venv $Venv
        if ($LASTEXITCODE -ne 0) { throw "desktop sidecar virtual environment creation failed" }
    }
    $Python = $VenvPython
    & $Python -m pip install --upgrade pip
    if ($LASTEXITCODE -ne 0) { throw "desktop sidecar pip upgrade failed" }
    & $Python -m pip install -r requirements-desktop.txt
    if ($LASTEXITCODE -ne 0) { throw "desktop sidecar dependency installation failed" }
}

Remove-Item -Recurse -Force $Output -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path $Output | Out-Null
# PyInstaller writes normal progress to stderr. Windows PowerShell 5.1 treats
# redirected native stderr as a terminating error under Stop, even when the
# process would finish successfully. Capture both streams and check the actual
# exit code so a clean package job does not stop at its first INFO line.
$PyInstallerOut = Join-Path $env:TEMP ("geo-pyinstaller-" + [guid]::NewGuid().ToString("N") + ".out")
$PyInstallerErr = Join-Path $env:TEMP ("geo-pyinstaller-" + [guid]::NewGuid().ToString("N") + ".err")
try {
    $Freeze = Start-Process -FilePath $Python -ArgumentList @(
        "-m", "PyInstaller", "--noconfirm", "--clean",
        "--distpath", $Output,
        "--workpath", (Join-Path $Work "pyinstaller"),
        "geo_pybrowser_stdio.spec"
    ) -WorkingDirectory $Here -NoNewWindow -Wait -PassThru -RedirectStandardOutput $PyInstallerOut -RedirectStandardError $PyInstallerErr
    foreach ($Line in [System.IO.File]::ReadAllLines($PyInstallerOut)) { Write-Host $Line }
    foreach ($Line in [System.IO.File]::ReadAllLines($PyInstallerErr)) { Write-Host $Line }
    if ($Freeze.ExitCode -ne 0) { throw "desktop sidecar PyInstaller build failed (exit $($Freeze.ExitCode))" }
} finally {
    Remove-Item -Force $PyInstallerOut, $PyInstallerErr -ErrorAction SilentlyContinue
}

$Sidecar = Join-Path $Output "geo-pybrowser-stdio.exe"
if (-not (Test-Path $Sidecar)) {
    throw "desktop sidecar output is incomplete"
}

# Both checks run against the frozen executable. They deliberately do not launch
# Chrome; use --selfcheck-chrome separately on a Windows acceptance-test machine.
& (Join-Path $Here "verify-desktop-sidecar.ps1") -SidecarPath $Sidecar
if ($LASTEXITCODE -ne 0) { throw "frozen desktop sidecar verification failed" }

Get-FileHash -Algorithm SHA256 $Sidecar |
    ForEach-Object { "{0}  {1}" -f $_.Hash.ToLowerInvariant(), $_.Path.Substring($Output.Length + 1) } |
    Set-Content -Encoding ascii (Join-Path $Output "SHA256SUMS")

Write-Host "Desktop sidecar ready: $Output"
