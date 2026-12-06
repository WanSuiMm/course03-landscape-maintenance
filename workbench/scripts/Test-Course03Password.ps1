[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^[A-Za-z0-9_-]+@[A-Za-z0-9.-]+$')]
    [string]$SshTarget,
    [Parameter(Mandatory)]
    [ValidatePattern('^/(?:(?!\.{1,2}/)[A-Za-z0-9_.-]+/)*c03_auth_[A-Za-z0-9_]+$')]
    [string]$RemoteRoot,
    [Parameter(Mandatory)]
    [ValidatePattern('^/(?:(?!\.{1,2}(?:/|$))[A-Za-z0-9_.-]+/)*[A-Za-z0-9_.-]+$')]
    [string]$RemotePgBin,
    [Parameter(Mandatory)]
    [string]$GoPath,
    [Parameter(Mandatory)]
    [string]$StageDirectory
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
if (![IO.Path]::IsPathFullyQualified($StageDirectory) -or (Test-Path -LiteralPath $StageDirectory)) {
    throw 'Provide a fresh absolute staging directory.'
}
$go = (Resolve-Path -LiteralPath $GoPath).ProviderPath
$p3 = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).ProviderPath
$schema = (Resolve-Path -LiteralPath (Join-Path $p3 '../database/sql')).ProviderPath
$null = New-Item -ItemType Directory -Path $StageDirectory
$server = Join-Path $StageDirectory 'p3'
$tests = Join-Path $StageDirectory 'p3-test'
$buildEnv = @{ GOOS = 'linux'; GOARCH = 'amd64'; CGO_ENABLED = '0'; GOTOOLCHAIN = 'local' }
$old = @{}
Push-Location $p3
try {
    foreach ($key in $buildEnv.Keys) {
        $old[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
        [Environment]::SetEnvironmentVariable($key, $buildEnv[$key], 'Process')
    }
    & $go build -mod=readonly -trimpath -o $server ./cmd/p3
    & $go test -mod=readonly -c -trimpath -o $tests ./cmd/p3
} finally {
    foreach ($key in $old.Keys) { [Environment]::SetEnvironmentVariable($key, $old[$key], 'Process') }
    Pop-Location
}
$files = @(
    $server, $tests,
    (Join-Path $schema '001_schema.sql'), (Join-Path $schema '002_seed.sql'),
    (Join-Path $p3 'permissions.sql'), (Join-Path $p3 'sql/010_technical_roles.sql'),
    (Join-Path $p3 'sql/012_password_auth.sql'), (Join-Path $p3 'sql/013_work_order_audit.sql'),
    (Join-Path $PSScriptRoot 'verify-course03-password.sh')
)
$sshArgs = @('-o','BatchMode=yes','-o','ConnectTimeout=8','-o','StrictHostKeyChecking=yes')
& ssh.exe @sshArgs $SshTarget "umask 077 && mkdir -- $RemoteRoot"
& scp.exe @sshArgs @files "${SshTarget}:$RemoteRoot/"
& ssh.exe @sshArgs $SshTarget "chmod u+x $RemoteRoot/p3 $RemoteRoot/p3-test && COURSE03_PG_BIN=$RemotePgBin bash $RemoteRoot/verify-course03-password.sh"
