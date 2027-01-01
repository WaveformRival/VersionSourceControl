# Builds the UE plugin for one version of the engine (06 §1):
#   scripts/build-plugin.ps1 -UE 5.8 [-EngineDir <dir>] [-Version 1.0.0]
# The result is dist\ueplugin\UE_<ver>\AVCSSourceControl.
param(
    [Parameter(Mandatory)][ValidateSet('5.5', '5.6', '5.7', '5.8')][string]$UE,
    [string]$EngineDir,
    [string]$Version
)
$ErrorActionPreference = 'Stop'

function Find-Engine([string]$ver) {
    $list = Join-Path $env:ProgramData 'Epic\UnrealEngineLauncher\LauncherInstalled.dat'
    if (Test-Path $list) {
        $found = (Get-Content -Raw $list | ConvertFrom-Json).InstallationList |
            Where-Object AppName -eq "UE_$ver" | Select-Object -First 1
        if ($found) { return $found.InstallLocation }
    }
    # The list of the launcher is missing on some computers; the registry may know.
    $key = "HKLM:\SOFTWARE\EpicGames\Unreal Engine\$ver"
    if (Test-Path $key) { return (Get-ItemProperty $key).InstalledDirectory }
    $builds = 'HKCU:\SOFTWARE\Epic Games\Unreal Engine\Builds'
    if (Test-Path $builds) { return (Get-ItemProperty $builds).$ver }
}

if (-not $EngineDir) { $EngineDir = Find-Engine $UE }
if (-not $EngineDir) { throw "Unreal Engine $UE is not found; pass -EngineDir" }
$uat = Join-Path $EngineDir 'Engine\Build\BatchFiles\RunUAT.bat'
if (-not (Test-Path $uat)) { throw "no RunUAT.bat in $EngineDir" }

$root = Split-Path $PSScriptRoot -Parent
$plugin = Join-Path $root 'ueplugin\AVCSSourceControl\AVCSSourceControl.uplugin'
$package = Join-Path $root "dist\ueplugin\UE_$UE\AVCSSourceControl"

& $uat BuildPlugin "-Plugin=$plugin" "-Package=$package" -TargetPlatforms=Win64
if ($LASTEXITCODE -ne 0) { throw "BuildPlugin failed with code $LASTEXITCODE" }
Copy-Item -LiteralPath (Join-Path (Split-Path -Parent $plugin) 'LICENSE.txt') -Destination (Join-Path $package 'LICENSE.txt')

# VersionName is the version of the product; a development build keeps the one of
# the source.
if ($Version -and $Version -ne '0.0.0-dev') {
    $built = Join-Path $package 'AVCSSourceControl.uplugin'
    $text = (Get-Content -Raw $built) -replace '("VersionName"\s*:\s*)"[^"]*"', "`${1}`"$Version`""
    [IO.File]::WriteAllText($built, $text)
}
"built $package"
