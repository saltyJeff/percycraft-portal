param([switch]$AcceptMinecraftEula)
$ErrorActionPreference = 'Stop'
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

$project = 'percycraft-phase1-' + [Guid]::NewGuid().ToString('N').Substring(0, 8)
$temp = Join-Path ([IO.Path]::GetTempPath()) $project
$keys = @('PORTAL_SECRETS_DIR', 'PORTAL_BIND', 'PORTAL_PORT', 'MINECRAFT_EULA', 'PHASE1_SSH_ADDRESS', 'PHASE1_SSH_KEY')
$old = @{}
foreach ($key in $keys) { $old[$key] = [Environment]::GetEnvironmentVariable($key, 'Process') }
$started = $false
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $null = New-Item -ItemType Directory $temp
    $env:PORTAL_SECRETS_DIR = $temp
    $env:PORTAL_BIND = '127.0.0.1'
    $env:MINECRAFT_EULA = 'TRUE'
    $socket = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    try { $socket.Start(); $env:PORTAL_PORT = [string]$socket.LocalEndpoint.Port } finally { $socket.Stop() }
    $env:PHASE1_SSH_ADDRESS = "127.0.0.1:$env:PORTAL_PORT"
    @'
import bcrypt, pathlib, secrets, sys
p = pathlib.Path(sys.argv[1])
p.chmod(0o700)
for name, password in [("player.hash", b"test"), ("admin.hash", secrets.token_bytes(24))]:
    file = p / name
    file.write_bytes(bcrypt.hashpw(password, bcrypt.gensalt(4)))
    file.chmod(0o644)
'@ | & python - $temp
    if ($LASTEXITCODE -ne 0) { throw 'Could not generate fixture password hashes' }
    $compose = @('compose', '-p', $project, '-f', 'compose.external.yaml')
    $started = $true
    Checked docker ($compose + @('up', '-d', '--build', 'percycraft'))
    $env:PHASE1_SSH_KEY = Get-PortalKey
    Checked docker ($compose + @('up', '-d', 'minecraft'))
    Wait-Paper
    Checked go @('test', '-count=1', '-v', '-run', '^TestExternalDeployment$', '.')
    Checked docker ($compose + @('exec', '-T', 'minecraft', 'test', '-s', '/data/world/level.dat'))
    Checked docker ($compose + @('exec', '-T', 'minecraft', 'touch', '/data/world/.phase1-volume-marker'))
    Checked docker ($compose + @('stop', 'minecraft'))
    Checked docker ($compose + @('rm', '-f', 'minecraft'))
    Checked docker ($compose + @('up', '-d', '--no-deps', '--force-recreate', 'percycraft'))
    if ((Get-PortalKey) -ne $env:PHASE1_SSH_KEY) { throw 'SSH host identity changed on recreation' }
    Checked docker ($compose + @('up', '-d', 'minecraft'))
    Wait-Paper
    Checked go @('test', '-count=1', '-v', '-run', '^TestExternalDeployment$', '.')
    Checked docker ($compose + @('exec', '-T', 'minecraft', 'test', '-f', '/data/world/.phase1-volume-marker'))
    Write-Output 'PASS: independent startup, SSH/Paper forwarding, destination isolation, namespace recreation and world volume persistence'
} finally {
    if ($started) { & docker @compose down -v }
    Pop-Location
    if (Test-Path -LiteralPath $temp) { Remove-Item -Recurse -Force -LiteralPath $temp }
    foreach ($key in $keys) { [Environment]::SetEnvironmentVariable($key, $old[$key], 'Process') }
}
