# Run only against the disposable, isolated Phase 0 Compose project.
param([switch]$AcceptMinecraftEula, [switch]$ManualNative, [switch]$CheckTransport)
$ErrorActionPreference = 'Stop'
if (!$AcceptMinecraftEula) { throw 'Pass -AcceptMinecraftEula only if you accept https://aka.ms/MinecraftEULA' }
if ($CheckTransport -and !$ManualNative) { throw '-CheckTransport requires -ManualNative' }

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
$manualHelper = $null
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
    $nativeServer = Join-Path $temp 'native'
    $relay = Join-Path $temp 'relay.exe'
    if ($ManualNative) {
        $env:GOOS = & go env GOHOSTOS
        if ($LASTEXITCODE -ne 0) { throw 'Could not determine host OS' }
        $env:GOARCH = & go env GOHOSTARCH
        if ($LASTEXITCODE -ne 0) { throw 'Could not determine host architecture' }
        $env:CGO_ENABLED = '0'
        Invoke-Checked go @('build', '-o', $relay, './relay')
    }
    $env:GOOS = 'linux'
    $env:GOARCH = $arch
    $env:CGO_ENABLED = '0'
    if ($ManualNative) {
        Invoke-Checked go @('build', '-o', $nativeServer, './native')
    } else {
        Invoke-Checked go @('test', '-c', '-o', $nativeProbe, './native')
        Invoke-Checked go @('build', '-o', $runnerProbe, './runner')
        Push-Location (Join-Path $PSScriptRoot '../..')
        try {
            Invoke-Checked go @('test', '-c', '-o', $sshProbe, '.')
        } finally {
            Pop-Location
        }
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
    if ($ManualNative) {
        $manualHelper = "$project-manual"
        Invoke-Checked docker @('run', '-d', '--name', $manualHelper, '--network', "container:$ns",
            '--mount', "type=bind,source=$nativeServer,target=/native,readonly", '--entrypoint', '/native',
            $alpine, '--disposable-test-password', '--fixture-backend')
        $ready = $false
        for ($i = 0; $i -lt 15; $i++) {
            & docker exec $manualHelper nc -z -w 1 127.0.0.1 25570
            if ($LASTEXITCODE -eq 0) { $ready = $true; break }
            Start-Sleep -Seconds 1
        }
        if (!$ready) {
            & docker logs $manualHelper
            throw 'Native probe did not become ready'
        }
        if ($CheckTransport) {
            Invoke-Checked $relay @($manualHelper, '--check')
        } else {
            Write-Output "In another terminal, inspect probe events with: docker logs -f $manualHelper"
            Invoke-Checked $relay @($manualHelper)
        }
        return
    }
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
    if ($manualHelper) { & docker rm -f $manualHelper }
    if ($started) { & docker @compose down -v }
    Pop-Location
    Remove-Item -Recurse -Force -LiteralPath $temp
    $env:GOOS = $oldGOOS
    $env:GOARCH = $oldGOARCH
    $env:CGO_ENABLED = $oldCGO
    $env:PHASE0_EULA = $oldEULA
    $env:PHASE0_RUNNER_PASSWORD = $oldPassword
}
