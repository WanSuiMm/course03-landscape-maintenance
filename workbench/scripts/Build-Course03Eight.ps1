[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$GoPath,

    [Parameter(Mandatory)]
    [string]$BuildDirectory
)

$ErrorActionPreference = 'Stop'
$go = (Resolve-Path -LiteralPath $GoPath).ProviderPath
if (-not [IO.Path]::IsPathFullyQualified($BuildDirectory)) { throw 'Use an absolute build directory.' }
$root = [IO.Path]::GetFullPath($BuildDirectory)
$bin = Join-Path $root 'bin'
if (Test-Path -LiteralPath $bin) { throw 'Use a new binary directory; existing artifacts are not overwritten.' }
$null = New-Item -ItemType Directory -Path $bin
$p3 = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).ProviderPath
$content = (Resolve-Path -LiteralPath (Join-Path $p3 '../reused/content-go')).ProviderPath
$contentMod = Join-Path $root 'content.mod'
Copy-Item -LiteralPath (Join-Path $content 'go.mod') -Destination $contentMod
Copy-Item -LiteralPath (Join-Path $content 'go.sum') -Destination (Join-Path $root 'content.sum')

$env:GOOS = 'linux'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
$env:GOTOOLCHAIN = 'local'
$env:GOCACHE = Join-Path $root 'go-cache'
$env:GOMODCACHE = Join-Path $root 'go-mod'

function Build-CourseBinary([string]$Name, [string]$Target, [string[]]$Options) {
    & $go build @Options -trimpath -o (Join-Path $bin $Name) $Target
    if ($LASTEXITCODE -ne 0) { throw "Go build failed for $Name." }
}
Push-Location $p3
try {
    Build-CourseBinary 'p3' './cmd/p3' @('-mod=readonly')
    Build-CourseBinary 'course03-events' './cmd/course03-events' @('-mod=readonly')
} finally { Pop-Location }
Push-Location $content
try {
    $options = @('-mod=mod', "-modfile=$contentMod")
    Build-CourseBinary 'content-api' './cmd/content-api' $options
    Build-CourseBinary 'feed-worker' './cmd/feed-worker' $options
} finally { Pop-Location }
Get-ChildItem -LiteralPath $bin | Select-Object Name,Length
