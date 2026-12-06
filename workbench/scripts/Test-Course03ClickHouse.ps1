[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^[A-Za-z0-9_-]+@[A-Za-z0-9.-]+$')]
    [string]$SshTarget,
    [Parameter(Mandatory)]
    [ValidatePattern('^/(?:(?!\.{1,2}/)[A-Za-z0-9_.-]+/)*c03_ch_[A-Za-z0-9_]+$')]
    [string]$RemoteRoot,
    [Parameter(Mandatory)]
    [string]$GoPath,
    [Parameter(Mandatory)]
    [string]$StageDirectory,
    [switch]$PrepareOnly,
    [switch]$RuntimePrepared,
    [switch]$DeployOnly
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$sshArgs = @('-o','BatchMode=yes','-o','ConnectTimeout=8','-o','StrictHostKeyChecking=yes')
if ($PrepareOnly -and $RuntimePrepared) { throw 'Choose only one runtime mode.' }
if (!$RuntimePrepared) {
    & ssh.exe @sshArgs $SshTarget "umask 077 && mkdir -- $RemoteRoot"
    & scp.exe @sshArgs (Join-Path $PSScriptRoot 'fetch-course03-clickhouse.sh') "${SshTarget}:$RemoteRoot/"
    & ssh.exe @sshArgs $SshTarget "bash $RemoteRoot/fetch-course03-clickhouse.sh"
}
if ($PrepareOnly) { return }

if (![IO.Path]::IsPathFullyQualified($StageDirectory) -or (Test-Path -LiteralPath $StageDirectory)) {
    throw 'Provide a fresh absolute staging directory.'
}
$go = (Resolve-Path -LiteralPath $GoPath).ProviderPath
$p3 = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).ProviderPath
$schema = (Resolve-Path -LiteralPath (Join-Path $p3 '../database/sql')).ProviderPath
$null = New-Item -ItemType Directory -Path $StageDirectory
$clickhouse = Join-Path $StageDirectory 'course03-clickhouse'
$p3Bin = Join-Path $StageDirectory 'p3'
$p3Test = Join-Path $StageDirectory 'p3-test'

$buildEnv = @{ GOOS = 'linux'; GOARCH = 'amd64'; CGO_ENABLED = '0'; GOTOOLCHAIN = 'local' }
$old = @{}
Push-Location $p3
try {
    foreach ($key in $buildEnv.Keys) {
        $old[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
        [Environment]::SetEnvironmentVariable($key, $buildEnv[$key], 'Process')
    }
    & $go build -mod=readonly -trimpath -o $clickhouse ./cmd/course03-clickhouse
    & $go build -mod=readonly -trimpath -o $p3Bin ./cmd/p3
    & $go test -mod=readonly -c -trimpath -o $p3Test ./cmd/p3
} finally {
    foreach ($key in $old.Keys) { [Environment]::SetEnvironmentVariable($key, $old[$key], 'Process') }
    Pop-Location
}

$files = @(
    $clickhouse, $p3Bin, $p3Test,
    (Join-Path $schema '001_schema.sql'),
    (Join-Path $schema '002_seed.sql'),
    (Join-Path $p3 'permissions.sql'),
    (Join-Path $p3 'sql/011_clickhouse_reader.sql'),
    (Join-Path $PSScriptRoot 'verify-course03-clickhouse.sh')
)
& scp.exe @sshArgs @files "${SshTarget}:$RemoteRoot/"
& ssh.exe @sshArgs $SshTarget "chmod u+x $RemoteRoot/course03-clickhouse $RemoteRoot/p3 $RemoteRoot/p3-test && bash -n $RemoteRoot/verify-course03-clickhouse.sh"
if (!$DeployOnly) {
    & ssh.exe @sshArgs $SshTarget "bash $RemoteRoot/verify-course03-clickhouse.sh"
}
