# Engram native clients

The clients embed the existing Go HTTP application (including its
compiled Svelte assets). Windows runs Wails with WebView2. macOS and iOS
use Tauri 2 over a C ABI.

## Build and run

The macOS build requires Apple Silicon and Xcode command-line tools. Windows requires Go, Node, WebView2 and MinGW windres. Install NSIS 3 for packaging.

```sh
npm --prefix frontend ci
./tools/client/build-macos.sh
open "$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")/engram-preview/Engram Preview.app"
```

The Windows script builds the Wails executable in `tmp/client-windows/amd64`.
With `-Package` it also produces a per-user NSIS installer under `installer/`.
The installer offers a directory page. An update reuses the registered
installation directory by default. It replaces `Engram.exe` and
`Uninstall.exe`, leaves other files in that directory intact, and does not
remove application data stored outside the installation directory.
When the default data directory is absent and no override is set, Wails reuses
the previous Tauri library if its database exists.

```powershell
npm --prefix frontend ci
.\tools\client\build-windows.ps1
.\tools\client\build-windows.ps1 -Package
```

## Windows frontend hot reload

Keep the Windows client running so its Go server continues using the local
library. Find its IPv4 loopback port and start Vite from the checkout root:

```powershell
Get-Process Engram | ForEach-Object { Get-NetTCPConnection -OwningProcess $_.Id -State Listen } |
    Where-Object LocalAddress -eq '127.0.0.1' | Select-Object OwningProcess,LocalPort
$env:ENGRAM_CLIENT_PORT = 'CHANGE_ME'
node frontend/node_modules/vite/bin/vite.js frontend --config frontend/vite.client.config.ts
```

Open [the development frontend](http://127.0.0.1:5173) in Edge and sign in
with the local client account. Vite updates the application interface on
save. Changes in circular route imports can trigger a full page reload.
The running client serves the API, media and sandboxed card and editor
frames. Rebuild the client when changing its Go code or the frame runtimes.

## Wails client storage

The Wails Windows client stores its database, media, local client configuration
and sync profiles together under `%APPDATA%\Engram\local` by default. The
directory can be overridden for one launch with either form below. A
command-line argument takes precedence over the environment variable.

```powershell
.\Engram.exe --data-dir D:\EngramData
$env:ENGRAM_CLIENT_DATA_DIR = 'D:\EngramData'
```

The Settings page can also change the directory for an ordinary launch. The
client records the request under `%APPDATA%\Engram`, closes the database, copies
the complete data directory to the new empty directory, records the new
location, and restarts. The previous directory remains available as a backup.
The settings control is disabled when a command-line argument or environment
variable selects the directory.

WebView2 browser data is stored separately under
`%LOCALAPPDATA%\Engram\WebView2`. This location does not depend on the
executable filename, so renaming the client does not create another WebView2
profile directory.

The app and DMG are written to `engram-preview/` in the main checkout, including
when building from a linked worktree. Set `ENGRAM_PREVIEW_OUT` to override
this location. Source archives without Git metadata use the source root.

Release DMGs use the stable `com.engram.client.preview` bundle identity so a newer version can replace the installed app and keep app data. The DMG includes an Applications shortcut. Builds use an ad-hoc signature by default; a Developer ID signature can be supplied via CODESIGN_IDENTITY. Gatekeeper may require manual approval for an unnotarized download. Replacing the same app bundle preserves its separate data directory.
The application creates its own SQLite database and media directory in
the platform app-data directory. It never reads the server's environment
file, data directory or database. Use the existing first-run account setup
screen to create a local account. A single active local account owns the downloaded replicas.

## Platform contract

The native shell passes an absolute private data directory into the Go
core and receives a loopback port only after the database and server are
ready. The port is persisted for a stable WebView origin; an occupied
port fails startup rather than opening someone else's server. The server
binds to IPv4 loopback and validates Host. Existing authentication, CSRF
checks, and sandboxed card/editor rendering are preserved. No privileged
Tauri commands are exposed to the loopback page. Local users/processes
with access to the loopback service remain in the local trust boundary;
a production version needs a hardened, device-specific bootstrap scheme.

| Platform | Shell | Planned core binding |
| --- | --- | --- |
| macOS | Tauri/WKWebView | Go C archive (implemented) |
| Windows | Wails/WebView2 | In-process Go server |
| Android | Tauri/Android WebView | Go mobile binding via Kotlin plugin |
| iOS | Tauri/WKWebView | Go C archive |

The iOS client uses the same in-process Go entry points, with its own app sandbox.
Mobile acceptance still needs suspend/resume, clipboard, iframe isolation and file picker coverage. The public HTTP service stays separate.
The loopback transport is a compatibility layer, not a required long-term
mobile transport.

Not included: automatic FSRS parameter optimizer
binary, native notifications or other target builds. Ordinary scheduling uses the same
existing Go core. The client intentionally does not bundle another copy
of the frontend or a browser engine. Further size reductions require
measuring the embedded fonts, rendering assets and server-only modules.

## Offline deck replicas

The app opens the local deck list directly. Open Sync in the deck header or sidebar,
enter the server address and sign in or provide a server API key, then select a deck.
Signing in issues a new device key. A successful connection or download saves its
address and key locally; reopening the preview restores that connection without
enabling automatic sync or asking for the key again. Choose decks explicitly to
enable automatic sync. Reuse Manage decks to change a saved selection.
Read scope allows downloads. Write and review scopes enable the corresponding
uploads. The web page stores only the address in browser storage. HTTP requires explicit
confirmation and exposes credentials and content to network observers.

First download imports an APKG with media into a new local deck. The client checks
note identities and field names against the server listing. A private SQLite table
links each replica to the server, account, local user and deck. Existing decks are
never selected by name. Automatic sync is opt-in for selected downloaded replicas.
Enabling it stores the connection and device key unencrypted in a per-user
`sync-profile-*.json` file inside the private application data directory, not an OS
keychain. The directory is restricted to the current OS user and the file is mode 0600.
Any process or backup with access to that OS user's files can read the device key.
Disconnecting removes the local profile and keeps downloaded decks. Revoke remote keys separately.
The first automatic check is due after 30 seconds. Idle checks and temporary failures
increase the delay to 60, 120, 240 and 300 seconds. A local write or a successful
transfer restores the 30-second interval. Returning to the deck list, focusing the
window or reconnecting does not start a transfer. The deck list shows each replica's
automatic and manual outcomes, attempt times, last success times and the
comparison from the last sync. Local edit counters flag changes since that check. Closing the app allows a
best-effort final attempt for pending changes. See the
[sync plan](../../docs/codex/sync/plan.md) for acceptance criteria.

Isolated acceptance uses temporary SQLite directories and local profiles:

```sh
proof=$(mktemp -d)
CGO_ENABLED=1 go test -c -tags engramclient -o "$proof/core.test" ./cmd/engram
node frontend/e2e/client-sync-macos.mjs "$proof/core.test"
```

Requires Playwright Chromium. It does not launch the packaged Tauri window, access
an OS keychain or access production data.

The updated server advertises its account ID on the deck list. Manual sync compares
existing fields and tags against a saved digest. A conditional write checks the
note and type revision under the store lock. Concurrent edits stay on both devices.
Review history must have a common prefix. The server regrades offline submissions
at their recorded time and checks the expected state version. Concurrent histories
are left separate. A content conflict pauses review transfer for that deck.

Older servers support download only. Use the same key after upgrading to reconnect
a legacy copy for content sync. Legacy APKG review IDs cannot be safely matched,
so review sync requires a fresh download from an updated server. New notes,
deletions, changed schemas, new media, undo and conflict resolution UI are pending.
The preview reads complete note and review snapshots and limits JSON responses to
64 MiB each. Sync is per record and can make partial progress before an interruption.

## iOS client

On Apple Silicon with Xcode, Tauri CLI 2, XcodeGen, CocoaPods and an installed
simulator runtime, run:

```sh
rustup target add aarch64-apple-ios aarch64-apple-ios-sim
npm --prefix frontend ci
./tools/client/build-ios.sh simulator
```

The command builds an unsigned simulator archive. Numeric tags (for example `0.1.0`) trigger the macOS client release workflow. iOS builds are available locally via the build script. Development-signed IPAs are limited to registered devices and the profile expiration date. Both Mac and iPhone builds use the stable `com.engram.client.preview` identifier; incrementing bundle versions lets users install updates over existing copies without losing app data. See the [iOS checklist](../../docs/codex/ios/todo.md) for verification status.
