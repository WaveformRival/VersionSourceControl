# Prints a guide of docs/user to PDF for a distribution (07 §7). Edge, which
# every Windows has, does the printing.
#   scripts/print-guide.ps1 -Source docs\user\user-guide.md -Out dist\release\work\user-guide.pdf
param([Parameter(Mandatory)][string]$Source, [Parameter(Mandatory)][string]$Out)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$source = Join-Path $root $Source
$pdf = Join-Path $root $Out
$work = Split-Path $pdf -Parent
New-Item -ItemType Directory -Force $work | Out-Null

$edge = @(
    (Join-Path ${env:ProgramFiles(x86)} 'Microsoft\Edge\Application\msedge.exe'),
    (Join-Path $env:ProgramFiles 'Microsoft\Edge\Application\msedge.exe')
) | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $edge) { throw "Microsoft Edge is not found: it prints $Out" }

$html = [IO.Path]::ChangeExtension($pdf, '.html')
go run -C $root ./cmd/avcs-dev md2html --in $source --out $html
if ($LASTEXITCODE -ne 0) { throw 'avcs-dev md2html failed' }
Remove-Item $pdf -ErrorAction SilentlyContinue
$profileDir = Join-Path $work 'edge'
$p = Start-Process $edge -PassThru -ArgumentList '--headless', '--disable-gpu', '--no-first-run',
    "--user-data-dir=`"$profileDir`"", '--no-pdf-header-footer', "--print-to-pdf=`"$pdf`"", "`"$(([Uri]$html).AbsoluteUri)`""
$null = $p.Handle
$p.WaitForExit()
foreach ($i in 1..60) { if (Test-Path $pdf) { break }; Start-Sleep -Milliseconds 500 }
if (-not (Test-Path $pdf)) { throw "Edge has not written $Out" }
