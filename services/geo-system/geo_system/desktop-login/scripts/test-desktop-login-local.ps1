[CmdletBinding()]
param(
    [string]$ReportDirectory = ""
)

$Root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$RepositoryRoot = Split-Path -Parent $Root
$Runner = Join-Path $RepositoryRoot "scripts/run-desktop-login-prepackage.py"
$Python = Get-Command "python.exe" -ErrorAction SilentlyContinue
if (-not $Python) { throw "python.exe is required for the desktop login prepackage gate" }
$Arguments = @($Runner)
if ($ReportDirectory) { $Arguments += @("--report-dir", $ReportDirectory) }
& $Python.Source @Arguments
exit $LASTEXITCODE
