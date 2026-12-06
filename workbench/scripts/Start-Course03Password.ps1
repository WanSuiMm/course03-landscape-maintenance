[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^[A-Za-z0-9_-]+@[A-Za-z0-9.-]+$')]
    [string]$SshTarget,
    [Parameter(Mandatory)][string]$ElectronPath,
    [Parameter(Mandatory)][string]$ProfileDirectory,
    [ValidateRange(1024,65535)][int]$RemoteRpcPort = 19123,
    [ValidateRange(1024,65535)][int]$RemoteAuthPort = 19125
)

$ErrorActionPreference = 'Stop'
$profile = $ProfileDirectory
if (![IO.Path]::IsPathFullyQualified($profile)) { throw 'Use an absolute dedicated profile.' }
$profile = [IO.Path]::GetFullPath($profile)
if (Test-Path -LiteralPath $profile) { throw 'Use a fresh profile; do not point this at the existing demo.' }
$electron = (Resolve-Path -LiteralPath $ElectronPath).ProviderPath
$desktop = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../../client/desktop')).ProviderPath
$ssh = (Get-Command ssh.exe).Source
$args = @('-N','-o','BatchMode=yes','-o','StrictHostKeyChecking=yes','-o','ConnectTimeout=8',
    '-o','ExitOnForwardFailure=yes','-o','ServerAliveInterval=10',
    '-L', "127.0.0.1:19133:127.0.0.1:$RemoteRpcPort",
    '-L', "127.0.0.1:19135:127.0.0.1:$RemoteAuthPort", $SshTarget)
$tunnel = Start-Process -FilePath $ssh -ArgumentList $args -WindowStyle Hidden -PassThru
try {
    $ready = $false
    for ($i = 0; $i -lt 30; $i++) {
        if ($tunnel.HasExited) { throw 'SSH forwarding could not start.' }
        try {
            # A HEAD/GET on the login endpoint must not authenticate anyone.
            $probe = Invoke-WebRequest -Method Get -Uri 'http://127.0.0.1:19135/login' -TimeoutSec 2 -SkipHttpErrorCheck -NoProxy
            if ($probe.StatusCode -eq 405) { $ready = $true; break }
        } catch {}
        Start-Sleep -Milliseconds 200
    }
    if (!$ready) { throw 'Isolated password service is not reachable through the tunnel.' }
    $settings = @{
        COURSE03_ELECTRON_PROFILE = $profile
        COURSE03_AUTH_URL = 'http://127.0.0.1:19135'
        P3_WORKSPACE_ADDRESS = '127.0.0.1:19133'
    }
    $app = Start-Process -FilePath $electron -ArgumentList @(('"{0}"' -f $desktop),'--course03-stack','--course03-password') -WorkingDirectory $desktop -Environment $settings -PassThru
    $app.WaitForExit()
    if ($app.ExitCode -ne 0) { throw 'Electron password-mode session failed.' }
} finally {
    if (!$tunnel.HasExited) { $tunnel.Kill(); $tunnel.WaitForExit() }
}
