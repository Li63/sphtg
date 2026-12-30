[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$SidecarPath
)

$ErrorActionPreference = "Stop"
$ResolvedSidecar = (Resolve-Path -LiteralPath $SidecarPath -ErrorAction Stop).Path

# The self-check writes its PASS line to stderr. Capture native streams so
# Windows PowerShell 5.1 does not promote that line to a terminating error
# under Stop when the package job redirects output.
$SelfcheckOut = Join-Path $env:TEMP ("geo-sidecar-selfcheck-" + [guid]::NewGuid().ToString("N") + ".out")
$SelfcheckErr = Join-Path $env:TEMP ("geo-sidecar-selfcheck-" + [guid]::NewGuid().ToString("N") + ".err")
try {
    $Selfcheck = Start-Process -FilePath $ResolvedSidecar -ArgumentList @("--selfcheck") -NoNewWindow -Wait -PassThru -RedirectStandardOutput $SelfcheckOut -RedirectStandardError $SelfcheckErr
    foreach ($Line in [System.IO.File]::ReadAllLines($SelfcheckOut)) { Write-Host $Line }
    foreach ($Line in [System.IO.File]::ReadAllLines($SelfcheckErr)) { Write-Host $Line }
    if ($Selfcheck.ExitCode -ne 0) {
        throw "frozen desktop sidecar self-check failed (exit $($Selfcheck.ExitCode)): $ResolvedSidecar"
    }
} finally {
    Remove-Item -Force $SelfcheckOut, $SelfcheckErr -ErrorAction SilentlyContinue
}

$StartInfo = New-Object System.Diagnostics.ProcessStartInfo
$StartInfo.FileName = $ResolvedSidecar
$StartInfo.UseShellExecute = $false
$StartInfo.CreateNoWindow = $true
$StartInfo.RedirectStandardInput = $true
$StartInfo.RedirectStandardOutput = $true
$StartInfo.RedirectStandardError = $true
$Process = New-Object System.Diagnostics.Process
$Process.StartInfo = $StartInfo
$Started = $false

try {
    if (-not $Process.Start()) {
        throw "frozen desktop sidecar stdio smoke could not start"
    }
    $Started = $true
    $StdoutTask = $Process.StandardOutput.ReadToEndAsync()
    $StderrTask = $Process.StandardError.ReadToEndAsync()
    $Process.StandardInput.WriteLine('{"jsonrpc":"2.0","id":1,"method":"ping"}')
    $Process.StandardInput.WriteLine('{"jsonrpc":"2.0","id":2,"method":"shutdown"}')
    $Process.StandardInput.Close()
    if (-not $Process.WaitForExit(30000)) {
        $Process.Kill()
        throw "frozen desktop sidecar stdio smoke timed out"
    }
    $Stdout = $StdoutTask.Result
    $Stderr = $StderrTask.Result
    $ExitCode = $Process.ExitCode
} finally {
    if ($Started -and -not $Process.HasExited) {
        $Process.Kill()
        $Process.WaitForExit()
    }
    $Process.Dispose()
}

if ($ExitCode -ne 0) {
    throw "frozen desktop sidecar stdio smoke failed with exit code ${ExitCode}: $Stderr"
}
$Lines = @($Stdout -split "`r?`n" | Where-Object { $_.Trim() })
if ($Lines.Count -ne 2) {
    throw "frozen desktop sidecar stdio smoke returned $($Lines.Count) protocol lines instead of 2"
}
try {
    $Ping = $Lines[0] | ConvertFrom-Json
    $Shutdown = $Lines[1] | ConvertFrom-Json
} catch {
    throw "frozen desktop sidecar stdio smoke returned invalid JSON: $($_.Exception.Message)"
}
if ($Ping.jsonrpc -ne "2.0" -or $Ping.id -ne 1 -or
    $Ping.result.protocolVersion -ne 1 -or $Ping.result.browserAvailable -ne $true) {
    throw "frozen desktop sidecar ping response was invalid"
}
if ($Shutdown.jsonrpc -ne "2.0" -or $Shutdown.id -ne 2 -or $Shutdown.result.ok -ne $true) {
    throw "frozen desktop sidecar shutdown response was invalid"
}

Write-Host "Frozen desktop sidecar self-check and stdio smoke passed: $ResolvedSidecar"
