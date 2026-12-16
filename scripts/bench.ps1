# Runs the benchmarks of docs/plan/08-testing.md §6.3 on one machine: a server
# and an agent of their own in a work folder, a generated project, avcs-dev bench.
# Nothing of the installed AVCS (data, registry, credentials) is used or changed.
# The reference measurement needs the server on a second machine (§6.2).
param(
    [ValidateSet('small', 'large')] [string] $Spec = 'small',
    # Empty folder for the data; large needs about 160 GB. It is removed at the end.
    [string] $Work = (Join-Path ([IO.Path]::GetTempPath()) "avcs-bench-$Spec"),
    [int] $Port = 17443,
    [switch] $Keep
)
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
if ((Test-Path $Work) -and (Get-ChildItem -Force $Work)) { throw "the folder $Work is not empty" }
New-Item -ItemType Directory -Force $Work | Out-Null
$bin = Join-Path $Work 'bin'

function Invoke-Checked([string] $exe, [string[]] $arguments) {
    & $exe @arguments
    if ($LASTEXITCODE -ne 0) { throw "$exe $($arguments[0]) failed with code $LASTEXITCODE" }
}

# The params go through stdin: they hold passwords and need no quoting.
function Invoke-Agent([string] $method, $params) {
    $out = ($params | ConvertTo-Json -Compress) | & $dev call $method -
    if ($LASTEXITCODE -ne 0) { throw "$method failed" }
    return ($out | Out-String | ConvertFrom-Json)
}

function Invoke-Bench([string[]] $arguments) {
    $out = & $dev bench @arguments
    if ($LASTEXITCODE -ne 0) { throw "bench $($arguments[0]) failed" }
    $report = $out | Out-String | ConvertFrom-Json
    $script:results += $report
    Write-Host ($report | ConvertTo-Json -Compress)
}

$server = $null
$agent = $null
$results = @()
$saved = @{}
try {
    Push-Location $repoRoot
    $env:CGO_ENABLED = '0'
    $ldflags = '-X avcs/pkg/brand.Version=1.0.0'
    foreach ($name in 'avcs-server', 'avcs-agent', 'avcs-dev') {
        Invoke-Checked go @('build', '-ldflags', $ldflags, '-o', (Join-Path $bin "$name.exe"), "./cmd/$name")
    }
    Pop-Location
    $dev = Join-Path $bin 'avcs-dev.exe'
    $serverExe = Join-Path $bin 'avcs-server.exe'
    $agentExe = Join-Path $bin 'avcs-agent.exe'

    $testEnv = @{
        AVCS_AGENT_HOME   = (Join-Path $Work 'agent')
        AVCS_PIPE_NAME    = "\\.\pipe\avcs-bench-$PID"
        AVCS_CREDS        = 'memory'
        AVCS_NO_AUTOSTART = '1'
    }
    foreach ($key in $testEnv.Keys) {
        $saved[$key] = [Environment]::GetEnvironmentVariable($key)
        [Environment]::SetEnvironmentVariable($key, $testEnv[$key])
    }

    $url = "https://127.0.0.1:$Port"
    $config = Join-Path $Work 'server.toml'
    $data = (Join-Path $Work 'data').Replace('\', '/')
    "[server]`nlisten = ""127.0.0.1:$Port""`npublic_url = ""$url""`n[storage]`ndata_dir = ""$data""`n[gc]`nschedule = """"`n" |
        Set-Content -Encoding Ascii $config
    # Passwords of this run only; the server and its data are removed at the end.
    $first = 'init-' + [guid]::NewGuid().ToString('N')
    $password = 'run-' + [guid]::NewGuid().ToString('N')
    Invoke-Checked $serverExe @('init', '--admin-login', 'admin', '--admin-password', $first, '--config', $config) | Out-Null
    $server = Start-Process -FilePath $serverExe -ArgumentList 'run', '--config', "`"$config`"" -PassThru -WindowStyle Hidden
    $agent = Start-Process -FilePath $agentExe -PassThru

    $probe = $null
    foreach ($i in 1..50) {
        try { $probe = Invoke-Agent 'auth.probe' @{ server_url = $url }; break }
        catch { if ($i -eq 50) { throw }; Start-Sleep -Milliseconds 200 }
    }
    Invoke-Agent 'auth.trust_certificate' @{ server_url = $url; fingerprint = $probe.cert.fingerprint } | Out-Null
    Invoke-Agent 'auth.login' @{ server_url = $url; login = 'admin'; password = $first } | Out-Null
    Invoke-Agent 'auth.change_password' @{ server_url = $url; old_password = $first; new_password = $password } | Out-Null
    Invoke-Agent 'auth.login' @{ server_url = $url; login = 'admin'; password = $password } | Out-Null
    Invoke-Agent 'server.call' @{ server_url = $url; method = 'POST'; path = '/api/v1/repos'; body = @{ name = 'bench' } } | Out-Null

    $project = Join-Path $Work 'project'
    Invoke-Checked $dev @('gen-project', '--spec', $Spec, '--seed', '42', '--out', $project)
    $author = Invoke-Agent 'workspace.create' @{ server_url = $url; repo = 'bench'; branch = 'main'; root_path = $project
        name = 'author'; mode = 'adopt'; op_id = [guid]::NewGuid().ToString() }

    Invoke-Bench @('commit', '--ws', $author.id)   # the first commit
    Invoke-Bench @('clone', '--server', $url, '--repo', 'bench', '--dir', (Join-Path $Work 'copy'))
    $copy = (Invoke-Agent 'workspace.list' @{}).workspaces | Where-Object { $_.id -ne $author.id }
    Invoke-Bench @('commit', '--ws', $author.id, '--mutate', '10', '--seed', '1')
    Invoke-Bench @('sync', '--ws', $copy.id)
    Invoke-Bench @('lock', '--ws', $author.id)
    # Last: it restarts the agent, which forgets the tokens kept in memory.
    Invoke-Bench @('status', '--ws', $author.id, '--agent', $agentExe)

    $results | ConvertTo-Json -Depth 4
}
finally {
    if ($agent) {
        & (Join-Path $bin 'avcs-agent.exe') --shutdown | Out-Null
        if (-not $agent.HasExited) { $agent.Kill() }
    }
    if ($server -and -not $server.HasExited) { $server.Kill(); $server.WaitForExit() }
    foreach ($key in $saved.Keys) { [Environment]::SetEnvironmentVariable($key, $saved[$key]) }
    if (-not $Keep -and (Test-Path $Work)) {
        # Committed files of the working copies are read-only: -Force removes them too.
        Remove-Item -Recurse -Force $Work
    }
}
