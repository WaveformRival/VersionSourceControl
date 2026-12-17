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

# The guide is printed by Edge, which every Windows has.
$edge = @(
    (Join-Path ${env:ProgramFiles(x86)} 'Microsoft\Edge\Application\msedge.exe'),
    (Join-Path $env:ProgramFiles 'Microsoft\Edge\Application\msedge.exe')
) | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $edge) { throw 'Microsoft Edge is not found: it prints admin-guide.pdf' }

$html = Join-Path $work 'admin-guide.html'
$pdf = Join-Path $work 'admin-guide.pdf'
Invoke-Dev md2html --in (Join-Path $root 'docs\user\admin-guide.md') --out $html
Remove-Item $pdf -ErrorAction SilentlyContinue
$profileDir = Join-Path $work 'edge'
$p = Start-Process $edge -PassThru -ArgumentList '--headless', '--disable-gpu', '--no-first-run',
    "--user-data-dir=`"$profileDir`"", '--no-pdf-header-footer', "--print-to-pdf=`"$pdf`"", "`"$(([Uri]$html).AbsoluteUri)`""
$null = $p.Handle
$p.WaitForExit()
foreach ($i in 1..60) { if (Test-Path $pdf) { break }; Start-Sleep -Milliseconds 500 }
if (-not (Test-Path $pdf)) { throw 'Edge has not written the PDF' }

$example = Join-Path $root 'deploy\avcs-server.example.toml'
Invoke-Dev pack --out (Join-Path $out "avcs-server-$Version-windows-amd64.zip") `
    "$(Join-Path $root 'dist\avcs-server.exe')*" $example $pdf
Invoke-Dev pack --out (Join-Path $out "avcs-server-$Version-linux-amd64.tar.gz") `
    "avcs-server=$(Join-Path $root 'dist\avcs-server-linux-amd64')*" $example $pdf
"built $out"
