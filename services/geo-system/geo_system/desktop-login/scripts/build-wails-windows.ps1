[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^\d+\.\d+\.\d+\.\d+$')]
    [string]$Version
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$InfoPath = Join-Path $Root "build/windows/info.json"
$Executable = Join-Path $Root "build/bin/GeoLoginAssistant.exe"

# Wails embeds build/windows/info.json directly in the PE resource. Keep the
# tracked source file unchanged after packaging so provenance still names a
# clean commit, including when Wails fails.
$OriginalInfo = [System.IO.File]::ReadAllBytes($InfoPath)
try {
    $Info = [System.IO.File]::ReadAllText($InfoPath, [System.Text.Encoding]::UTF8) | ConvertFrom-Json
    if (-not $Info.fixed -or -not $Info.info) { throw "Wails Windows version metadata is incomplete" }
    $Info.fixed.file_version = $Version
    $Info.fixed.product_version = $Version
    foreach ($Language in $Info.info.PSObject.Properties) {
        $Language.Value.FileVersion = $Version
        $Language.Value.ProductVersion = $Version
    }
    $Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($InfoPath, ($Info | ConvertTo-Json -Depth 10), $Utf8NoBom)

    Push-Location $Root
    try {
        # Windows PowerShell 5.1 can turn Wails' ordinary stderr progress
        # (including its KnownStructs line) into a terminating ErrorRecord
        # when the caller redirects all streams under Stop. Capture the native
        # process streams directly and decide by its exit code instead.
        $Wails = (Get-Command "wails.exe" -ErrorAction Stop).Source
        $Stdout = Join-Path $env:TEMP ("geo-wails-" + [guid]::NewGuid().ToString("N") + ".out")
        $Stderr = Join-Path $env:TEMP ("geo-wails-" + [guid]::NewGuid().ToString("N") + ".err")
        try {
            $Build = Start-Process -FilePath $Wails -ArgumentList @("build", "-platform", "windows/amd64", "-clean") -WorkingDirectory $Root -NoNewWindow -Wait -PassThru -RedirectStandardOutput $Stdout -RedirectStandardError $Stderr
            foreach ($Line in [System.IO.File]::ReadAllLines($Stdout)) { Write-Host $Line }
            foreach ($Line in [System.IO.File]::ReadAllLines($Stderr)) { Write-Host $Line }
            if ($Build.ExitCode -ne 0) { throw "Wails build failed (exit $($Build.ExitCode))" }
        } finally {
            Remove-Item -Force $Stdout, $Stderr -ErrorAction SilentlyContinue
        }
    } finally { Pop-Location }
} finally {
    [System.IO.File]::WriteAllBytes($InfoPath, $OriginalInfo)
}

if (-not (Test-Path $Executable)) { throw "Wails executable is missing: $Executable" }
$PeVersion = [System.Diagnostics.FileVersionInfo]::GetVersionInfo($Executable)
if ($PeVersion.FileVersion -ne $Version -or $PeVersion.ProductVersion -ne $Version) {
    throw "Wails executable version mismatch: expected $Version, got FileVersion=$($PeVersion.FileVersion), ProductVersion=$($PeVersion.ProductVersion)"
}
