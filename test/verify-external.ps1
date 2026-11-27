param([switch]$AcceptMinecraftEula, [switch]$Bridge, [switch]$Restore, [switch]$Runner)
$ErrorActionPreference = 'Stop'
if ($Bridge -and $Runner) { throw 'Runner verification requires the shared namespace' }
if (!$AcceptMinecraftEula) { throw 'Pass -AcceptMinecraftEula only if you accept https://aka.ms/MinecraftEULA' }

function Checked([string]$Program, [string[]]$Arguments) {
    & $Program @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Program exited with code $LASTEXITCODE" }
}
function Wait-Paper {
    $id = Checked docker ($compose + @('ps', '-q', 'minecraft'))
    $until = (Get-Date).AddMinutes(3)
    do {
        if ((Checked docker @('inspect', '--format', '{{.State.Health.Status}}', $id)) -eq 'healthy') { return }
        Start-Sleep -Seconds 2
    } while ((Get-Date) -lt $until)
    Checked docker ($compose + @('logs', '--tail', '50', 'minecraft'))
    throw 'Paper did not become healthy'
}
function Get-PortalKey {
    # ssh-keyscan writes its banner to stderr even on success.
    $ErrorActionPreference = 'Continue'
    $until = (Get-Date).AddSeconds(30)
    do {
        $line = & ssh-keyscan -T 2 -t ed25519 -p $env:PORTAL_PORT 127.0.0.1 2>$null |
            Where-Object { $_ -match ' ssh-ed25519 ' } | Select-Object -First 1
        if ($line) { return ($line -split '\s+')[2] }
        Start-Sleep -Seconds 1
    } while ((Get-Date) -lt $until)
    Checked docker ($compose + @('logs', '--tail', '30', 'percycraft'))
    throw 'Phase 1 SSH host key was not available'
}

function Assert-Topology {
    $portal = Checked docker ($compose + @('ps', '-q', 'percycraft'))
    $paper = Checked docker ($compose + @('ps', '-q', 'minecraft'))
    $p = Checked docker @('inspect', $portal) | ConvertFrom-Json
    $m = Checked docker @('inspect', $paper) | ConvertFrom-Json
    $ports = @($p.NetworkSettings.Ports.PSObject.Properties | Where-Object { $_.Value })
    if ($ports.Count -ne 1 -or $ports[0].Name -ne '25565/tcp' -or
        @($ports[0].Value).Count -ne 1 -or $ports[0].Value[0].HostIp -ne '127.0.0.1') {
        throw 'Expected one loopback SSH port publication'
    }
    if ($m.NetworkSettings.Ports.PSObject.Properties | Where-Object { $_.Value }) {
        throw 'Paper must not publish ports'
    }
    if ($Bridge) {
        $network = "$($compose[2])_gameplay"
        foreach ($c in @($p, $m)) {
            $attached = @($c.NetworkSettings.Networks.PSObject.Properties)
            if ($attached.Count -ne 1 -or $attached[0].Name -ne $network) { throw 'Expected only the project gameplay network' }
        }
        if ($p.NetworkSettings.Networks.$network.IPAddress -eq $m.NetworkSettings.Networks.$network.IPAddress) {
            throw 'Bridge mode must have separate container IPs'
        }
    } elseif ($m.HostConfig.NetworkMode -ne "container:$portal") {
        throw 'Expected Paper to share the portal network namespace'
    }
}

$project = 'percycraft-phase1-' + [Guid]::NewGuid().ToString('N').Substring(0, 8)
$temp = Join-Path ([IO.Path]::GetTempPath()) $project
$keys = @('MOTD', 'PORTAL_SECRETS_DIR', 'PORTAL_BIND', 'PORTAL_PORT', 'MINECRAFT_EULA', 'PHASE1_SSH_ADDRESS', 'PHASE1_SSH_KEY', 'PHASE2_ADMIN_PASSWORD')
$old = @{}
foreach ($key in $keys) { $old[$key] = [Environment]::GetEnvironmentVariable($key, 'Process') }
$started = $false
$restoreCompose = $null
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $null = New-Item -ItemType Directory $temp
    $env:PORTAL_SECRETS_DIR = $temp
    $env:PORTAL_BIND = '127.0.0.1'
    $env:MINECRAFT_EULA = 'TRUE'
    $env:MOTD = 'Percycraft disposable status fixture'
    $socket = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    try { $socket.Start(); $env:PORTAL_PORT = [string]$socket.LocalEndpoint.Port } finally { $socket.Stop() }
    $env:PHASE1_SSH_ADDRESS = "127.0.0.1:$env:PORTAL_PORT"
    $env:PHASE2_ADMIN_PASSWORD = if ($Runner) { [Guid]::NewGuid().ToString('N') } else { '' }
    @'
import os
import bcrypt, pathlib, secrets, sys
p = pathlib.Path(sys.argv[1])
p.chmod(0o700)
admin = os.getenv('PHASE2_ADMIN_PASSWORD')
if admin:
    runner = p / 'runner.password'
    runner.write_text(secrets.token_urlsafe(32), encoding='ascii')
    runner.chmod(0o644)
for name, password in [("player.hash", b"test"), ("admin.hash", admin.encode() if admin else secrets.token_bytes(24))]:
    file = p / name
    file.write_bytes(bcrypt.hashpw(password, bcrypt.gensalt(4)))
    file.chmod(0o644)
'@ | & python - $temp
    if ($LASTEXITCODE -ne 0) { throw 'Could not generate fixture password hashes' }
    $compose = @('compose', '-p', $project, '-f', 'compose.external.yaml')
    if ($Bridge) { $compose += @('-f', 'compose.bridge.yaml') }
    if ($Runner) { $compose += @('-f', 'compose.runner.yaml') }
    $started = $true
    Checked docker ($compose + @('up', '-d', '--build', 'percycraft'))
    $env:PHASE1_SSH_KEY = Get-PortalKey
    Checked docker ($compose + @('up', '-d', 'minecraft'))
    Wait-Paper
    Assert-Topology
    Checked go @('test', '-count=1', '-v', '-run', '^TestExternalDeployment$', '.')
    Checked docker ($compose + @('exec', '-T', 'minecraft', 'test', '-s', '/data/world/level.dat'))
    Checked docker ($compose + @('exec', '-T', 'minecraft', 'touch', '/data/world/.phase1-volume-marker'))
    if (!$Bridge) {
        Checked docker ($compose + @('stop', 'minecraft'))
        Checked docker ($compose + @('rm', '-f', 'minecraft'))
    }
    $before = Checked docker ($compose + @('ps', '-q', 'minecraft'))
    Checked docker ($compose + @('up', '-d', '--no-deps', '--force-recreate', 'percycraft'))
    if ((Get-PortalKey) -ne $env:PHASE1_SSH_KEY) { throw 'SSH host identity changed on recreation' }
    if ($Bridge) {
        if ((Checked docker ($compose + @('ps', '-q', 'minecraft'))) -ne $before) {
            throw 'Portal recreation must not require recreating Paper in bridge mode'
        }
        Checked go @('test', '-count=1', '-v', '-run', '^TestExternalDeployment$', '.')
        Checked docker ($compose + @('up', '-d', '--no-deps', '--force-recreate', 'minecraft'))
    } else {
        Checked docker ($compose + @('up', '-d', 'minecraft'))
    }
    Wait-Paper
    Assert-Topology
    Checked go @('test', '-count=1', '-v', '-run', '^TestExternalDeployment$', '.')
    Checked docker ($compose + @('exec', '-T', 'minecraft', 'test', '-f', '/data/world/.phase1-volume-marker'))
    if ($Runner) {
        Checked go @('test', '-count=1', '-v', '-run', '^TestExternalAdminConsole$', '.')
        Checked docker ($compose + @('stop', 'minecraft'))
        Checked docker ($compose + @('start', 'minecraft'))
        Wait-Paper
        Checked go @('test', '-count=1', '-v', '-run', '^TestExternalAdminConsole$', '.')
    }
    if ($Restore) {
        $inspect = Checked docker ($compose + @('ps', '-q', 'minecraft'))
        $image = Checked docker @('inspect', '--format', '{{.Image}}', $inspect)
        Checked docker ($compose + @('stop', 'minecraft', 'percycraft'))
        $restoreProject = "$project-restore"
        $restoreCompose = $compose.Clone()
        $restoreCompose[2] = $restoreProject
        foreach ($volume in @('portal-data', 'world-data')) {
            $dest = "${restoreProject}_$volume"
            $source = "${project}_$volume"
            Checked docker @('volume', 'create', '--label', "com.docker.compose.project=$restoreProject", '--label', "com.docker.compose.volume=$volume", $dest)
            # Use an isolated helper, no network or host Docker socket. Move the archive
            # as a file (Windows PowerShell would corrupt a binary shell pipeline).
            $archive = Join-Path $temp "$volume.tar"
            Checked docker @('run', '--rm', '--network', 'none', '--entrypoint', 'tar', '-v', "${source}:/source:ro", '-v', "${temp}:/backup", $image, '-C', '/source', '-cpf', "/backup/$volume.tar", '.')
            if (!(Test-Path -LiteralPath $archive)) { throw "Backup missing: $volume" }
            Checked docker @('run', '--rm', '--network', 'none', '--entrypoint', 'tar', '-v', "${dest}:/restore", '-v', "${temp}:/backup:ro", $image, '-C', '/restore', '-xpf', "/backup/$volume.tar")
        }
        $originalCompose = $compose
        try {
            $compose = $restoreCompose
            Checked docker ($compose + @('up', '-d', '--build'))
            if ((Get-PortalKey) -ne $env:PHASE1_SSH_KEY) { throw 'Restored host key differs' }
            Wait-Paper
            Assert-Topology
            Checked go @('test', '-count=1', '-v', '-run', '^TestExternalDeployment$', '.')
            Checked docker ($compose + @('exec', '-T', 'minecraft', 'test', '-f', '/data/world/.phase1-volume-marker'))
            Write-Output 'PASS: offline backup restored into fresh volumes with the original SSH identity and world marker'
        } finally { $compose = $originalCompose }
    }
    $mode = if ($Bridge) { 'private bridge' } else { 'shared namespace' }
    Write-Output "PASS ($mode): independent startup, SSH/Paper forwarding, port isolation, recreation and world volume persistence"
} finally {
    if ($restoreCompose) { & docker @restoreCompose down -v }
    if ($started) { & docker @compose down -v }
    Pop-Location
    if (Test-Path -LiteralPath $temp) { Remove-Item -Recurse -Force -LiteralPath $temp }
    foreach ($key in $keys) { [Environment]::SetEnvironmentVariable($key, $old[$key], 'Process') }
}
