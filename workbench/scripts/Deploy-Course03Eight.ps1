[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^[a-zA-Z0-9_][a-zA-Z0-9_-]*@[a-zA-Z0-9][a-zA-Z0-9.-]*$')]
    [string]$SshTarget,

    [Parameter(Mandatory)]
    [ValidatePattern('^/(?:(?!\.{1,2}/)[A-Za-z0-9_.-]+/)*c03_stack8_[A-Za-z0-9_]+$')]
    [string]$RemoteRoot,

    [Parameter(Mandatory)]
    [string]$BinaryDirectory
)

$ErrorActionPreference = 'Stop'
$p3 = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).ProviderPath
$sql = (Resolve-Path -LiteralPath (Join-Path $p3 '../database/sql')).ProviderPath
$names = @('p3', 'content-api', 'feed-worker', 'course03-events')
$binaries = @($names | ForEach-Object { (Resolve-Path -LiteralPath (Join-Path $BinaryDirectory $_)).ProviderPath })
$scripts = @(
    (Join-Path $sql '001_schema.sql'),
    (Join-Path $sql '002_seed.sql'),
    (Join-Path $p3 'permissions.sql'),
    (Join-Path $p3 'sql/008_course03_events.sql')
) | ForEach-Object { (Resolve-Path -LiteralPath $_).ProviderPath }
$server = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot 'stack-eight-server.sh')).ProviderPath
$sshArgs = @('-o', 'BatchMode=yes', '-o', 'ConnectTimeout=8', '-o', 'StrictHostKeyChecking=yes')
function Check-Exit([string]$task) {
    if ($LASTEXITCODE -ne 0) { throw "$task failed. Existing deployments were not overwritten." }
}

& ssh.exe @sshArgs $SshTarget "umask 077 && mkdir -- $RemoteRoot && mkdir -- $RemoteRoot/bin $RemoteRoot/sql"
Check-Exit 'Create fresh course directory'
& scp.exe @sshArgs @binaries "${SshTarget}:$RemoteRoot/bin/"
Check-Exit 'Copy course binaries'
& scp.exe @sshArgs @scripts "${SshTarget}:$RemoteRoot/sql/"
Check-Exit 'Copy course SQL'
& scp.exe @sshArgs $server "${SshTarget}:$RemoteRoot/"
Check-Exit 'Copy course supervisor'
& ssh.exe @sshArgs $SshTarget "chmod u+x -- $RemoteRoot/bin/p3 $RemoteRoot/bin/content-api $RemoteRoot/bin/feed-worker $RemoteRoot/bin/course03-events && bash -n $RemoteRoot/stack-eight-server.sh && bash $RemoteRoot/stack-eight-server.sh start"
Check-Exit 'Start the five course processes'
