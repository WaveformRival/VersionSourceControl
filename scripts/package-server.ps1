# Puts the built server and the guide into the archives of the distribution
# (07 §7). task dist:server builds the programs first.
#   scripts/package-server.ps1 -Version 1.0.0
param([string]$Version = '0.0.0-dev')
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$out = Join-Path $root 'dist\release'
$work = Join-Path $out 'work'
New-Item -ItemType Directory -Force $work | Out-Null

function Invoke-Dev {
    go run -C $root ./cmd/avcs-dev @args
    if ($LASTEXITCODE -ne 0) { throw "avcs-dev $($args[0]) failed" }
}

$pdf = Join-Path $work 'admin-guide.pdf'
& (Join-Path $PSScriptRoot 'print-guide.ps1') -Source 'docs\user\admin-guide.md' -Out 'dist\release\work\admin-guide.pdf'

$example = Join-Path $root 'deploy\avcs-server.example.toml'
Invoke-Dev pack --out (Join-Path $out "avcs-server-$Version-windows-amd64.zip") `
    "$(Join-Path $root 'dist\avcs-server.exe')*" $example $pdf
Invoke-Dev pack --out (Join-Path $out "avcs-server-$Version-linux-amd64.tar.gz") `
    "avcs-server=$(Join-Path $root 'dist\avcs-server-linux-amd64')*" $example $pdf
"built $out"
