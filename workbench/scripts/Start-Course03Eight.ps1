[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^[a-zA-Z0-9_][a-zA-Z0-9_-]*@[a-zA-Z0-9][a-zA-Z0-9.-]*$')]
    [string]$SshTarget,

    [Parameter(Mandatory)]
    [ValidatePattern('^/(?:(?!\.{1,2}/)[A-Za-z0-9_.-]+/)*c03_stack8_[A-Za-z0-9_]+$')]
    [string]$RemoteRoot,

    [Parameter(Mandatory)]
    [string]$ElectronPath,

    [Parameter(Mandatory)]
    [string]$ProfileDirectory,

    [ValidateRange(1024, 65535)]
    [int]$LocalPort = 18873,

    [switch]$VerifyOnly
)

$ErrorActionPreference = 'Stop'
$electron = (Resolve-Path -LiteralPath $ElectronPath).ProviderPath
$desktop = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../../client/desktop')).ProviderPath
if (-not [IO.Path]::IsPathFullyQualified($ProfileDirectory)) { throw 'Provide an absolute dedicated profile path.' }
$profilePath = [IO.Path]::GetFullPath($ProfileDirectory)
$receipt = Join-Path $profilePath 'course03-receipt.json'
if ($VerifyOnly -and (Test-Path -LiteralPath $profilePath)) { throw 'Verification requires a fresh profile.' }

$ssh = (Get-Command ssh.exe -ErrorAction Stop).Source
$settings = @('-o', 'BatchMode=yes', '-o', 'ConnectTimeout=8', '-o', 'StrictHostKeyChecking=yes')
$serverProcesses = @(& $ssh @settings $SshTarget "bash $RemoteRoot/stack-eight-server.sh status")
if ($LASTEXITCODE -or @($serverProcesses | Where-Object { $_ -match '^p[4-8] [0-9]+$' }).Count -ne 5) {
    throw 'Five course server processes are not ready.'
}
$token = (& $ssh @settings $SshTarget "cat $RemoteRoot/rpc.token" | Out-String).Trim()
if ($LASTEXITCODE -or $token -notmatch '^[A-Za-z0-9_-]{32,96}$') { throw 'Course workspace credential unavailable.' }

$address = "127.0.0.1:$LocalPort"
$tcp = [Net.Sockets.TcpClient]::new()
try {
    if ($tcp.ConnectAsync('127.0.0.1', $LocalPort).Wait(300) -and $tcp.Connected) {
        throw "The requested local tunnel port is in use: $LocalPort"
    }
} catch {
    if ($_.Exception.GetBaseException() -isnot [Net.Sockets.SocketException]) { throw }
} finally { $tcp.Dispose() }

$tunnelOptions = $settings + @('-N', '-o', 'ExitOnForwardFailure=yes', '-o', 'ServerAliveInterval=10',
    '-o', 'ServerAliveCountMax=2', '-L', "${address}:127.0.0.1:18873", $SshTarget)
$tunnel = Start-Process -FilePath $ssh -ArgumentList $tunnelOptions -WindowStyle Hidden -PassThru
try {
    $connected = $false
    for ($attempt = 0; $attempt -lt 30; $attempt++) {
        if ($tunnel.HasExited) { throw 'SSH tunnel could not start.' }
        $probe = [Net.Sockets.TcpClient]::new()
        try {
            $connect = $probe.ConnectAsync('127.0.0.1', $LocalPort)
            if ($connect.Wait(200) -and $probe.Connected) { $connected = $true; break }
        } catch {
            if ($_.Exception.GetBaseException() -isnot [Net.Sockets.SocketException]) { throw }
        } finally { $probe.Dispose() }
        Start-Sleep -Milliseconds 150
    }
    if (-not $connected) { throw 'SSH tunnel did not become ready.' }
    $electronArgs = @(('"{0}"' -f $desktop), '--course03-stack')
    if ($VerifyOnly) { $electronArgs += '--course03-verify' }
    $launchEnvironment = @{
        P3_WORKSPACE_TOKEN = $token
        P3_WORKSPACE_ADDRESS = $address
        COURSE03_ELECTRON_PROFILE = $profilePath
    }
    $launchOptions = @{}
    if ($VerifyOnly) {
        $null = New-Item -ItemType Directory -Path $profilePath
        $launchOptions = @{
            WindowStyle = 'Hidden'
            RedirectStandardOutput = (Join-Path $profilePath 'electron.stdout.log')
            RedirectStandardError = (Join-Path $profilePath 'electron.stderr.log')
        }
    }
    $app = Start-Process -FilePath $electron -ArgumentList $electronArgs -WorkingDirectory $desktop -Environment $launchEnvironment @launchOptions -PassThru
    $token = $null
    $launchEnvironment.Clear()
    if ($VerifyOnly) {
        if (-not $app.WaitForExit(60000)) { $app.Kill($true); throw 'Electron verification timed out.' }
        if ($app.ExitCode -ne 0 -or -not (Test-Path -LiteralPath $receipt)) { throw 'Electron verification did not produce a receipt.' }
        $readback = Get-Content -Raw -LiteralPath $receipt | ConvertFrom-Json
        $orderId = [string]$readback.testOrderId
        if ($orderId -notmatch '^[1-9][0-9]{0,17}$') { throw 'Course verification order ID is missing.' }
        $serverProcesses
        Get-Content -LiteralPath $receipt
        & $ssh @settings $SshTarget "bash $RemoteRoot/stack-eight-server.sh verify-events $orderId"
        if ($LASTEXITCODE) { throw 'Work-order event readback failed.' }
        & $ssh @settings $SshTarget "bash $RemoteRoot/stack-eight-server.sh verify-social"
        if ($LASTEXITCODE) { throw 'Content and feed readback failed.' }
    } else {
        $app.WaitForExit()
        if ($app.ExitCode -ne 0) { throw 'Course 03 Electron session failed.' }
    }
} finally {
    if (-not $tunnel.HasExited) { $tunnel.Kill(); $tunnel.WaitForExit() }
}
