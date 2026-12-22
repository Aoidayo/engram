param(
    [ValidateSet('amd64')]
    [string]$Architecture = 'amd64',
    [switch]$Package
)

$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
$version = if ($env:APP_VERSION) { $env:APP_VERSION.TrimStart('v') } else { '0.1.0' }
$target = switch ($Architecture) {
    'amd64' { 'x86_64-pc-windows-gnu' }
    default { throw "Unsupported Windows architecture: $Architecture" }
}
$work = Join-Path $root "tmp/client-windows/$Architecture"
$npmCache = Join-Path $work 'npm-cache'
$env:CGO_ENABLED = '1'
$env:GOOS = 'windows'
$env:GOARCH = $Architecture
Remove-Item Env:GOROOT -ErrorAction SilentlyContinue
$env:GOMODCACHE = Join-Path $work 'go-mod-cache'
$env:GOCACHE = Join-Path $work 'go-build-cache'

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

# Go's Windows C archive is linked by the GNU Rust target. A GCC-compatible C
# toolchain must be installed and available through CC, or on PATH as gcc.
if (-not (Get-Command gcc -ErrorAction SilentlyContinue)) {
    throw "GCC was not found. Install a MinGW-w64 toolchain and add its bin directory to PATH before building the Windows client."
}
$archive = Join-Path $work 'libengram.a'
go build -tags engramclient -buildmode=c-archive -trimpath `
    -ldflags "-s -w -X main.version=$version" `
    -o $archive (Join-Path $root 'cmd/engram')

$env:ENGRAM_CORE_LIB = $work
$env:CARGO_TARGET_DIR = Join-Path $work 'target'
$manifest = Join-Path $root 'src-tauri/Cargo.toml'
$rustup = Get-Command rustup.exe -ErrorAction SilentlyContinue
$userRustup = Join-Path $env:USERPROFILE '.cargo/bin/rustup.exe'
if (Test-Path $userRustup) { $rustup = Get-Item $userRustup }
if (-not $rustup) { throw 'rustup was not found. Install Rust with rustup before building the Windows client.' }
& $rustup.FullName target add $target
if ($LASTEXITCODE -ne 0) { throw "rustup could not install target $target" }
$cargo = Join-Path $env:USERPROFILE '.cargo/bin/cargo.exe'
if (-not (Test-Path $cargo)) { $cargo = 'cargo' }
if ($Package) {
    & $cargo tauri build --manifest-path $manifest --target $target --bundles nsis --config "{`"version`":`"$version`"}"
} else {
    & $cargo build --locked --manifest-path $manifest --target $target --release --bin engram-client
}

$binary = Join-Path $env:CARGO_TARGET_DIR "$target/release/engram-client.exe"
if (-not (Test-Path $binary)) {
    throw "Windows client was not produced at $binary"
}
Write-Output $binary
