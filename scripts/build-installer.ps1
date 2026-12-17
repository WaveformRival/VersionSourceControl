# Puts the built parts of the client into the installer (07 §6). task installer
# builds them first.
#   scripts/build-installer.ps1 -Version 1.0.0 -Plugins "5.5 5.6 5.7 5.8"
param(
    [string]$Version = '0.0.0-dev',
    [string]$Plugins = '5.5 5.6 5.7 5.8'
)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent

$iscc = @(
    $env:ISCC,
    (Join-Path $env:LOCALAPPDATA 'Programs\Inno Setup 6\ISCC.exe'),
    (Join-Path ${env:ProgramFiles(x86)} 'Inno Setup 6\ISCC.exe'),
    (Join-Path $env:ProgramFiles 'Inno Setup 6\ISCC.exe')
) | Where-Object { $_ -and (Test-Path $_) } | Select-Object -First 1
if (-not $iscc) { throw 'Inno Setup 6 is not found: winget install JRSoftware.InnoSetup, or set ISCC' }

$webview = Join-Path $root 'installer\client\redist\MicrosoftEdgeWebview2Setup.exe'
if (-not (Test-Path $webview)) {
    throw "download the Evergreen Bootstrapper of WebView2 from developer.microsoft.com/microsoft-edge/webview2 to $webview"
}
$signature = Get-AuthenticodeSignature $webview
if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch 'O=Microsoft Corporation') {
    throw "$webview is not signed by Microsoft"
}

foreach ($file in 'dist\avcs-agent.exe', 'desktop\bin\avcs-desktop.exe') {
    if (-not (Test-Path (Join-Path $root $file))) { throw "$file is not built" }
}

$notices = Join-Path $root 'dist\installer\ThirdPartyNotices.txt'
& (Join-Path $PSScriptRoot 'third-party-notices.ps1') -Out $notices

$defines = @("/DVersion=$Version", "/DNotices=$notices")
$all = '5.5', '5.6', '5.7', '5.8'
foreach ($ue in ($Plugins -split '\s+' | Where-Object { $_ })) {
    if ($all -notcontains $ue) { throw "unknown version of the engine: $ue" }
    if (-not (Test-Path (Join-Path $root "dist\ueplugin\UE_$ue\AVCSSourceControl\AVCSSourceControl.uplugin"))) {
        throw "the plugin for UE $ue is not built"
    }
    $defines += "/DUE$($ue -replace '\.')"
}
$left = $all | Where-Object { ($Plugins -split '\s+') -notcontains $_ }
if ($left) { Write-Warning "NOT A RELEASE: no plugin for UE $($left -join ', ')" }

& (Join-Path $PSScriptRoot 'print-guide.ps1') -Source 'docs\user\user-guide.md' -Out 'dist\release\work\user-guide.pdf'
$defines += "/DUserGuide=$(Join-Path $root 'dist\release\work\user-guide.pdf')"

& $iscc /Qp @defines (Join-Path $root 'installer\client\avcs-client.iss')
if ($LASTEXITCODE -ne 0) { throw "ISCC failed with code $LASTEXITCODE" }
"built dist\installer\avcs-client-setup-$Version.exe"
