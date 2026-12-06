[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^[A-Za-z0-9_-]+@[A-Za-z0-9.-]+$')]
    [string]$SshTarget,
    [Parameter(Mandatory)]
    [ValidatePattern('^/(?:(?!\.{1,2}/)[A-Za-z0-9_.-]+/)*c03_ch_[A-Za-z0-9_]+$')]
    [string]$RemoteRoot,
    [Parameter(Mandatory)]
    [string]$ElectronPath,
    [Parameter(Mandatory)]
    [string]$ProfileDirectory,
    [switch]$VerifyOnly
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false
$electron = (Resolve-Path -LiteralPath $ElectronPath).ProviderPath
$desktop = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../../client/desktop')).ProviderPath
$ssh = (Get-Command ssh.exe).Source
$options = @('-o','BatchMode=yes','-o','ConnectTimeout=8','-o','StrictHostKeyChecking=yes')
if (![IO.Path]::IsPathFullyQualified($ProfileDirectory) -or (Test-Path -LiteralPath $ProfileDirectory)) {
    throw 'Use a fresh absolute Electron profile directory.'
}
$null = New-Item -ItemType Directory -Path $ProfileDirectory
& $ssh @options $SshTarget "test -x $RemoteRoot/course03-clickhouse && test ! -e $RemoteRoot/evidence"
if ($LASTEXITCODE) { throw 'Deploy to a fresh isolated statistics directory first.' }
$runner = $null
$tunnel = $null
try {
    $logs = @{
        RedirectStandardOutput = Join-Path $ProfileDirectory 'server.stdout.log'
        RedirectStandardError = Join-Path $ProfileDirectory 'server.stderr.log'
    }
    $runner = Start-Process -FilePath $ssh -ArgumentList ($options + @($SshTarget, "bash $RemoteRoot/verify-course03-clickhouse.sh desktop")) -WindowStyle Hidden -PassThru @logs
    for ($i = 0; $i -lt 20; $i++) {
        if ($runner.HasExited) { throw 'Isolated statistics server exited; see server logs.' }
        & $ssh @options $SshTarget "test -f $RemoteRoot/desktop.ready"
        if (!$LASTEXITCODE) { break }
        Start-Sleep -Milliseconds 500
    }
    if ($i -ge 20) { throw 'Isolated server did not become ready.' }
    $grpcToken = (& $ssh @options $SshTarget "cat $RemoteRoot/rpc.token" | Out-String).Trim()
    $statsToken = (& $ssh @options $SshTarget "cat $RemoteRoot/stats.token" | Out-String).Trim()
    if ($grpcToken -notmatch '^[a-f0-9]{64}$' -or $statsToken -notmatch '^[a-f0-9]{64}$') {
        throw 'Isolated credentials unavailable.'
    }
    $forwards = @('-N','-o','ExitOnForwardFailure=yes','-o','ServerAliveInterval=10',
        '-L','127.0.0.1:19093:127.0.0.1:19083','-L','127.0.0.1:19096:127.0.0.1:19086',$SshTarget)
    $tunnel = Start-Process -FilePath $ssh -ArgumentList ($options + $forwards) -WindowStyle Hidden -PassThru
    foreach ($port in @(19093,19096)) {
        for ($i = 0; $i -lt 35; $i++) {
            if ($tunnel.HasExited) { throw 'ZeroTier SSH forwarding failed.' }
            $probe = [Net.Sockets.TcpClient]::new()
            try {
                $connection = $probe.ConnectAsync('127.0.0.1', $port)
                if ($connection.Wait(100) -and $probe.Connected) { break }
            } catch {
                if ($_.Exception.GetBaseException() -isnot [Net.Sockets.SocketException]) { throw }
            } finally { $probe.Dispose() }
            Start-Sleep -Milliseconds 150
        }
        if ($i -ge 35) { throw 'ZeroTier SSH forwarding not ready.' }
    }
    $environment = @{
        COURSE03_ELECTRON_PROFILE = $ProfileDirectory
        P3_WORKSPACE_ADDRESS = '127.0.0.1:19093'
        P3_WORKSPACE_TOKEN = $grpcToken
        COURSE03_STATS_URL = 'http://127.0.0.1:19096'
        COURSE03_STATS_TOKEN = $statsToken
    }
    $arguments = @(('"{0}"' -f $desktop), '--course03-stack', '--course03-statistics')
    $launch = @{}
    if ($VerifyOnly) {
        $arguments += '--course03-verify-statistics'
        $launch = @{
            WindowStyle = 'Hidden'
            RedirectStandardOutput = Join-Path $ProfileDirectory 'electron.stdout.log'
            RedirectStandardError = Join-Path $ProfileDirectory 'electron.stderr.log'
        }
    }
    $process = Start-Process $electron -ArgumentList $arguments -WorkingDirectory $desktop -Environment $environment -PassThru @launch
    $environment.Clear()
    $grpcToken = $null
    $statsToken = $null
    if ($VerifyOnly) {
        if (!$process.WaitForExit(120000)) { $process.Kill($true); throw 'Electron verification timed out.' }
        $receipt = Join-Path $ProfileDirectory 'course03-statistics-receipt.json'
        if ($process.ExitCode -ne 0 -or !(Test-Path -LiteralPath $receipt)) {
            throw 'Electron statistics verification failed; see electron.stderr.log.'
        }
    } else { $process.WaitForExit() }
    if ($process.ExitCode -ne 0) { throw 'Electron statistics session failed.' }
} finally {
    if ($tunnel -and !$tunnel.HasExited) { $tunnel.Kill(); $tunnel.WaitForExit() }
    if ($runner) {
        & $ssh @options $SshTarget "touch $RemoteRoot/desktop.stop"
        if (!$runner.WaitForExit(18000)) { $runner.Kill(); throw 'Server cleanup must be checked.' }
    }
}
if ($runner.ExitCode -ne 0) { throw 'The isolated server reported a failure; see server logs.' }
if ($VerifyOnly) { Get-Content -LiteralPath $receipt }
