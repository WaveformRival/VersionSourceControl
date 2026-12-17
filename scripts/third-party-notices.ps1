# Writes ThirdPartyNotices.txt from the licences of what the client is built of:
# the Go modules of the agent and Desktop and the npm packages of its frontend.
#   scripts/third-party-notices.ps1 -Out <file>
param([Parameter(Mandatory)][string]$Out)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$env:GOOS = 'windows'
$env:CGO_ENABLED = '0'

function Get-Licence([string]$dir) {
    $files = Get-ChildItem -LiteralPath $dir -File | Where-Object Name -match '^(LICEN[CS]E|COPYING|NOTICE)' | Sort-Object Name
    ($files | ForEach-Object { Get-Content -LiteralPath $_.FullName -Raw -Encoding UTF8 }) -join "`n"
}

$text = New-Object System.Text.StringBuilder
function Add-Part([string]$title, [string]$body) {
    [void]$text.AppendLine(('=' * 78)).AppendLine($title).AppendLine(('=' * 78)).AppendLine($body.Trim()).AppendLine()
}
Add-Part 'Go standard library and runtime' (Get-Content -Raw (Join-Path (go env GOROOT) 'LICENSE'))

$format = '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}'
$modules = @()
foreach ($build in @(@{ dir = $root; package = './cmd/avcs-agent' }, @{ dir = (Join-Path $root 'desktop'); package = '.' })) {
    Push-Location $build.dir
    try {
        $modules += go list -deps -f $format $build.package
        if ($LASTEXITCODE -ne 0) { throw "go list failed in $($build.dir)" }
    } finally { Pop-Location }
}
foreach ($line in ($modules | Where-Object { $_ } | Sort-Object -Unique)) {
    $path, $version, $dir = $line -split '\|'
    # The modules of this repository are not third party.
    if ($path -like 'avcs*') { continue }
    $licence = Get-Licence $dir
    if (-not $licence) { throw "no licence file in the module $path" }
    Add-Part "$path $version" $licence
}

$frontend = Join-Path $root 'desktop\frontend'
Push-Location $frontend
try {
    # npm writes warnings about the configuration to stderr.
    $ErrorActionPreference = 'Continue'
    $dirs = npm ls --omit=dev --all --parseable 2>$null
    $ErrorActionPreference = 'Stop'
    if ($LASTEXITCODE -ne 0) { throw 'npm ls failed' }
} finally { Pop-Location }
$seen = @{}
foreach ($dir in ($dirs | Where-Object { $_ -match 'node_modules' } | Sort-Object)) {
    $package = Get-Content -Raw -Encoding UTF8 (Join-Path $dir 'package.json') | ConvertFrom-Json
    $title = "$($package.name) $($package.version)"
    if ($seen[$title]) { continue }
    $seen[$title] = $true
    $licence = Get-Licence $dir
    if (-not $licence) {
        if (-not $package.license) { throw "no licence of the package $title" }
        $licence = "License: $($package.license)"
    }
    Add-Part $title $licence
}

New-Item -ItemType Directory -Force (Split-Path $Out -Parent) | Out-Null
[IO.File]::WriteAllText($Out, $text.ToString(), (New-Object System.Text.UTF8Encoding $true))
"written $Out"
