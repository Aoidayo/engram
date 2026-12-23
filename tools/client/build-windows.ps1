param(
    [ValidateSet('amd64')]
    [string]$Architecture = 'amd64',
    [switch]$Package
)

$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
$version = if ($env:APP_VERSION) { $env:APP_VERSION.TrimStart('v') } else { '0.1.0' }
if ($version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+$') { throw 'Invalid Windows version' }
$work = Join-Path $root "tmp/client-windows/$Architecture"
$npmCache = Join-Path $work 'npm-cache'
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = $Architecture

New-Item -ItemType Directory -Force -Path $work | Out-Null
$frontend = Join-Path $root 'frontend'
if (-not (Test-Path (Join-Path $frontend 'node_modules/.bin/vite'))) {
    npm --prefix $frontend ci --cache $npmCache --prefer-offline
    if ($LASTEXITCODE -ne 0) { throw "npm ci failed with exit code $LASTEXITCODE" }
}
if (-not (Test-Path (Join-Path $frontend 'node_modules/.bin/vite'))) {
    throw "Vite was not installed in frontend/node_modules. Run npm --prefix frontend ci and inspect its output."
}
npm --prefix $frontend run build
if ($LASTEXITCODE -ne 0) { throw "frontend build failed with exit code $LASTEXITCODE" }

$binary = Join-Path $work 'Engram.exe'
Push-Location (Join-Path $root 'cmd/engram')
try {
    windres.exe --input engram-icon.rc --output-format=coff --output engram-icon_windows_amd64.syso
    if ($LASTEXITCODE) { throw 'Windows resource compilation failed' }
    go build -tags wailsclient,production -trimpath -ldflags "-H windowsgui -s -w -X main.version=$version" -o $binary .
    if ($LASTEXITCODE) { throw 'Wails build failed' }
} finally {
    Pop-Location
}
Write-Output $binary
if ($Package) {
    $compiler = (Get-Command makensis.exe -ErrorAction SilentlyContinue).Source
    if (-not $compiler) { $compiler = Join-Path ${env:ProgramFiles(x86)} 'NSIS/makensis.exe' }
    $out = Join-Path $work 'installer'
    New-Item -ItemType Directory -Force -Path $out | Out-Null
    $installer = Join-Path $out "Engram-$version-windows-x64-setup.exe"
    & $compiler "/DAPP_VERSION=$version" "/DBINARY=$binary" "/DOUTPUT=$installer" "$PSScriptRoot/windows.nsi"
    if ($LASTEXITCODE -or !(Test-Path $installer)) { throw 'NSIS packaging failed' }
    Write-Output $installer
}
