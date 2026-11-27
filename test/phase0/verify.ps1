# Run only against the disposable, isolated Phase 0 Compose project.
param([switch]$AcceptMinecraftEula)
$ErrorActionPreference = 'Stop'
if (!$AcceptMinecraftEula) { throw 'Pass -AcceptMinecraftEula only if you accept https://aka.ms/MinecraftEULA' }

function Invoke-Checked([string]$Program, [string[]]$Arguments) {
    & $Program @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Program exited with code $LASTEXITCODE" }
}
function Wait-Paper([string]$Container) {
    $until = (Get-Date).AddMinutes(3)
    do {
        $health = & docker inspect --format '{{.State.Health.Status}}' $Container
        if ($LASTEXITCODE -eq 0 -and $health -eq 'healthy') {
            Invoke-Checked docker @('exec', $Container, 'mc-health')
            return
        }
        Start-Sleep 2
    } while ((Get-Date) -lt $until)
    throw 'Paper did not become healthy'
}

$project = 'percycraft-phase0-' + [Guid]::NewGuid().ToString('N').Substring(0, 8)
$compose = @('compose', '-p', $project, '-f', (Join-Path $PSScriptRoot 'compose.yaml'))
$temp = Join-Path ([IO.Path]::GetTempPath()) $project
$oldEULA = $env:PHASE0_EULA
$oldPassword = $env:PHASE0_RUNNER_PASSWORD
$oldGOOS = $env:GOOS
$oldGOARCH = $env:GOARCH
$oldCGO = $env:CGO_ENABLED
$started = $false
New-Item -ItemType Directory $temp | Out-Null
Push-Location $PSScriptRoot
try {
    $arch = & docker version --format '{{.Server.Arch}}'
    if ($LASTEXITCODE -ne 0 -or $arch -notin @('amd64', 'arm64')) { throw 'A Linux Docker engine on amd64 or arm64 is required' }
    $env:PHASE0_EULA = 'TRUE'
    $env:PHASE0_RUNNER_PASSWORD = [Guid]::NewGuid().ToString('N')
    $passwordFile = Join-Path $temp 'runner-password'
    [IO.File]::WriteAllText($passwordFile, $env:PHASE0_RUNNER_PASSWORD)
    $nativeProbe = Join-Path $temp 'native.test'
    $sshProbe = Join-Path $temp 'ssh.test'
    $runnerProbe = Join-Path $temp 'runner'
    $env:GOOS = 'linux'
    $env:GOARCH = $arch
    $env:CGO_ENABLED = '0'
    Invoke-Checked go @('test', '-c', '-o', $nativeProbe, './native')
    Invoke-Checked go @('build', '-o', $runnerProbe, './runner')
    Push-Location (Join-Path $PSScriptRoot '../..')
    try {
        Invoke-Checked go @('test', '-c', '-o', $sshProbe, '.')
    } finally {
        Pop-Location
    }
    $started = $true
    Invoke-Checked docker ($compose + @('up', '-d'))
    $mc = (& docker @compose ps -q minecraft)
    if ($LASTEXITCODE -ne 0 -or !$mc) { throw 'Minecraft fixture container not found' }
    $ns = (& docker @compose ps -q namespace)
    if ($LASTEXITCODE -ne 0 -or !$ns) { throw 'Namespace fixture container not found' }
    $helper = @('run', '--rm', '--network', "container:$ns")
    $alpine = 'alpine@sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6'
    Wait-Paper $mc
    Invoke-Checked docker ($helper + @('--mount', "type=bind,source=$nativeProbe,target=/probe,readonly", '-e', 'PHASE0_PROBE_PAPER=1', '--entrypoint', '/probe', $alpine, '-test.v=true', '-test.run=Test'))
    Invoke-Checked docker ($helper + @('--mount', "type=bind,source=$nativeProbe,target=/probe,readonly", '--mount', "type=bind,source=$sshProbe,target=/ssh-test,readonly", '-e', 'PHASE0_SSH_NATIVE_PROBE=/probe', '--entrypoint', '/ssh-test', $alpine, '-test.v=true', '-test.run=^TestPhase0SSHForwardToPaper$'))
    Invoke-Checked docker ($helper + @('--mount', "type=bind,source=$runnerProbe,target=/runner,readonly", '--mount', "type=bind,source=$passwordFile,target=/run/phase0/runner-password,readonly", '--entrypoint', '/runner', $alpine))
    Invoke-Checked docker ($compose + @('stop', 'minecraft'))
    Start-Sleep 12
    $state = & docker inspect --format '{{.State.Status}}/{{.State.ExitCode}}' $mc
    if ($LASTEXITCODE -ne 0 -or $state -ne 'exited/0') { throw 'Intentional stop did not persist or Minecraft did not exit cleanly' }
    Invoke-Checked docker ($compose + @('start', 'minecraft'))
    Wait-Paper $mc
    Invoke-Checked docker ($compose + @('restart', 'minecraft'))
    Wait-Paper $mc
    Write-Output 'PASS: disposable fixture, encrypted synthetic join, legacy SSH join, runner, and host-side lifecycle smoke test'
} finally {
    if ($started) { & docker @compose down -v }
    Pop-Location
    Remove-Item -Recurse -Force -LiteralPath $temp
    $env:GOOS = $oldGOOS
    $env:GOARCH = $oldGOARCH
    $env:CGO_ENABLED = $oldCGO
    $env:PHASE0_EULA = $oldEULA
    $env:PHASE0_RUNNER_PASSWORD = $oldPassword
}
