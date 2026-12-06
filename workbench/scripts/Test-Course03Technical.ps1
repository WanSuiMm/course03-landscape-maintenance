[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^[a-zA-Z0-9_][a-zA-Z0-9_-]*@[a-zA-Z0-9][a-zA-Z0-9.-]*$')]
    [string]$SshTarget,

    [Parameter(Mandatory)]
    [ValidatePattern('^/(?:(?!\.{1,2}/)[A-Za-z0-9_.-]+/)*c03_tech_[A-Za-z0-9_]+$')]
    [string]$RemoteRoot,

    [Parameter(Mandatory)]
    [string]$GoPath,

    [Parameter(Mandatory)]
    [string]$StageDirectory
)

$ErrorActionPreference = 'Stop'
if (-not [IO.Path]::IsPathFullyQualified($StageDirectory) -or (Test-Path -LiteralPath $StageDirectory)) {
    throw 'Provide a fresh absolute staging directory.'
}
$go = (Resolve-Path -LiteralPath $GoPath).ProviderPath
$p3 = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).ProviderPath
$schemaRoot = (Resolve-Path -LiteralPath (Join-Path $p3 '../database/sql')).ProviderPath
$null = New-Item -ItemType Directory -Path $StageDirectory
$server = Join-Path $StageDirectory 'p3'
$test = Join-Path $StageDirectory 'p3-tech-test'
$buildEnv = @{ GOOS = 'linux'; GOARCH = 'amd64'; CGO_ENABLED = '0'; GOTOOLCHAIN = 'local' }
$oldEnv = @{}
try {
    foreach ($key in $buildEnv.Keys) {
        $oldEnv[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
        [Environment]::SetEnvironmentVariable($key, $buildEnv[$key], 'Process')
    }
    Push-Location $p3
    try {
        & $go build -mod=readonly -trimpath -o $server ./cmd/p3
        if ($LASTEXITCODE) { throw 'P4 build failed.' }
        & $go test -mod=readonly -c -trimpath -o $test ./cmd/p3
        if ($LASTEXITCODE) { throw 'P4 acceptance test build failed.' }
    } finally { Pop-Location }
} finally {
    foreach ($key in $oldEnv.Keys) {
        [Environment]::SetEnvironmentVariable($key, $oldEnv[$key], 'Process')
    }
}

$files = @(
    $server, $test,
    (Join-Path $schemaRoot '001_schema.sql'),
    (Join-Path $schemaRoot '002_seed.sql'),
    (Join-Path $p3 'permissions.sql'),
    (Join-Path $p3 'sql/010_technical_roles.sql'),
    (Join-Path $PSScriptRoot 'verify-course03-tech.sh'),
    (Join-Path $PSScriptRoot 'verify-course03-restore.sh')
)
$sshArgs = @('-o', 'BatchMode=yes', '-o', 'ConnectTimeout=8', '-o', 'StrictHostKeyChecking=yes')
& ssh.exe @sshArgs $SshTarget "umask 077 && mkdir -- $RemoteRoot"
if ($LASTEXITCODE) { throw 'Could not create the new remote acceptance directory.' }
& scp.exe @sshArgs @files "${SshTarget}:$RemoteRoot/"
if ($LASTEXITCODE) { throw 'Could not upload the isolated acceptance package.' }
& ssh.exe @sshArgs $SshTarget "chmod u+x -- $RemoteRoot/p3 $RemoteRoot/p3-tech-test && bash -n $RemoteRoot/verify-course03-tech.sh && bash -n $RemoteRoot/verify-course03-restore.sh && bash $RemoteRoot/verify-course03-tech.sh"
if ($LASTEXITCODE) { throw 'Server technical acceptance failed; inspect the evidence in the dedicated run directory.' }
