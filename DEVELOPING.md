# Developing Digital Airspace Connector

This guide covers building, testing, and changing Digital Airspace Connector. For installation and everyday use, see the [user guide](docs/QUICKSTART.md). Read the [architecture and integration contracts](docs/ARCHITECTURE.md) for system diagrams, concurrency, SQLite schema, retry semantics, API contracts and extension rules. The [configuration reference](docs/CONFIGURATION.md) documents all settings.

The desktop implements the session, telemetry and GCS integration work described in [flight-blender#218](https://github.com/openutm/flight-blender/issues/218). It uses Go, Wails v3, and Svelte 5. A separate Python prototype is outside this repository.

## Prerequisites

- Go 1.26 or newer, as declared in [go.mod](go.mod).
- Node.js 24 and npm, matching CI. Use the committed `frontend/package-lock.json`.
- Wails CLI **v3.0.0-beta.34**, matching the Go module and frontend runtime.
- Native desktop build tools and libraries for your target platform. Run `wails3 doctor` to inspect your setup.

Install the pinned CLI and check the host:

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0-beta.34
wails3 doctor
```

Ensure Go's binary installation directory is on `PATH`.

On Ubuntu 24.04, install native build dependencies:

```sh
sudo apt-get install build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev libx11-dev
```

Desktop runs need a graphical session and tray support. Credential persistence requires macOS Keychain, Windows Credential Manager, or Linux Secret Service. Backend tests construct services without accessing the OS credential store and do not require a live Flight Blender server or vehicle.

## Build and run

Run commands from the repository root unless stated otherwise.

```sh
wails3 dev
```

The development configuration in [build/config.yml](build/config.yml) builds the Go application, starts the Vite frontend, and runs the desktop app. Closing its window hides it; use **Quit Digital Airspace Connector** in the tray to exit.

Build a desktop package on the host platform:

```sh
wails3 package
```

The build tasks install locked frontend dependencies, generate TypeScript bindings from the Go services, build the frontend, and embed its output in the application. Do not edit generated files in `frontend/bindings/` or `frontend/dist/`.

| Target | Command | Output |
| --- | --- | --- |
| macOS, host architecture | `wails3 package` | `bin/utm-adapter.app` |
| macOS, Apple Silicon and Intel | `wails3 task darwin:package:universal` | `bin/utm-adapter.app` with a universal executable |
| Windows, native host | `wails3 build` | `bin/utm-adapter.exe` |
| Linux, native host | `wails3 build` | `bin/utm-adapter` |

macOS packaging ad-hoc signs and verifies the bundle. This is not Developer ID signing or notarization. Platform-specific tasks live under `build/darwin/`, `build/windows/`, and `build/linux/`; the root [Taskfile.yml](Taskfile.yml) dispatches to them. Docker and server-mode task scaffolding also exists, but the supported user workflow documented here is the desktop app.

The Go entry point embeds `frontend/dist`, so a raw `go build` from a fresh checkout is insufficient. Use the Wails build tasks to prepare the frontend first. Finish frontend production builds before compiling or testing packages that embed it: Vite replaces the asset directory during its build, so concurrent Go compilation can fail with missing embedded files.

## Isolate local settings

| Environment variable | Behavior |
| --- | --- |
| `UTM_ADAPTER_CONFIG` | Selects a separate configuration file instead of the OS default. Use an absolute path for a stable credential-store identity. |
| `UTM_ADAPTER_START_HIDDEN=1` | Starts the window hidden in the tray. |
| `WAILS_VITE_PORT` | Overrides the frontend port when using `wails3 task dev`; the task default is `9245`. |

For example, on macOS or Linux:

```sh
UTM_ADAPTER_CONFIG="${TMPDIR:-/tmp}/utm-adapter-dev/product.json" wails3 dev
```

The root `product.json` is ignored by Git. The example uses a separate temporary directory because `records.sqlite` and `exports/` belong to the configuration directory; different filenames within one directory share the same database. Temporary directories can be removed by the OS; use a persistent private directory when you need to retain test records. Keep local test data out of commits. Configuration uses an atomic temporary-file replacement and excludes tokens and client secrets. Secrets are stored under credential service `org.openutm.adapter`, keyed by the configuration path. Choosing another path also chooses another credential-store entry.

A second application launch opens the existing instance, even when a different config path is supplied. Quit the first instance before switching configurations. The application starts connections on launch using its saved configuration; for local testing, leave delivery disabled and select **Direct MAVLink** to avoid automatic ground station changes.

## Test without a vehicle

1. Start the adapter with the local test configuration.
2. Select **Direct MAVLink**, UDP, listen address `127.0.0.1:14551`, and MAVLink system ID `0` or `1`.
3. Keep **Enable telemetry delivery** off and click **Save & connect**.
4. Start the synthetic sender:

```sh
go run ./cmd/telemetry-demo
```

The sender emits disarmed MAVLink 2 heartbeat, GPS, and global-position messages for system 1, component 1, once per second. Stop it with Ctrl+C. The UI should show position, altitude, speed, and a 3D fix; after stopping the sender, freshness should expire.

To exercise QGroundControl forwarding, configure QGC to forward to the adapter on port 14551, then send the demo to QGC instead:

```sh
go run ./cmd/telemetry-demo --address 127.0.0.1:14550
```

Synthetic data can satisfy the delivery guards. Keep delivery off for UI-only tests; use a dedicated test server and declaration when testing publishing.

The telemetry card shows the parse-error count and the latest parser diagnostic.
An invalid magic byte means the input did not begin with a MAVLink header;
ArduPilot SITL can produce this when console startup text shares the telemetry
output. A skipped-byte diagnostic reports unread data from the previous UDP
datagram, which can contain console text or additional frames. A checksum error
reports a rejected MAVLink frame. Valid telemetry continues to be processed after
these errors; reconnecting clears the count and diagnostic. For SITL validation,
keep its console output separate from the MAVLink feed.

For a built ArduPilot checkout, set `ARDUPILOT_ROOT` to its absolute path and
start SITL from a scratch directory so its parameter storage stays isolated:

```sh
mkdir -p /tmp/utm-adapter-sitl
cd /tmp/utm-adapter-sitl
"$ARDUPILOT_ROOT/build/sitl/bin/arducopter" --model quad --home 47.5,19.0,120,0 --serial0 tcp:5770 --defaults "$ARDUPILOT_ROOT/Tools/autotest/default_params/copter.parm"
```

In another terminal, use MAVProxy's dedicated MAVLink output and explicitly
request telemetry streams. Configure the adapter to listen on UDP port 14551:

```sh
mavproxy.py --master tcp:127.0.0.1:5770 --out udp:127.0.0.1:14551 --streamrate 5 --mav20 --non-interactive --no-state
```

Allow time for simulated GPS initialization. MAVProxy parses the console-facing
connection and forwards MAVLink messages to the adapter. This avoids feeding
SITL's raw console output directly into its UDP listener.

## Automated checks

These commands match the checks in the [Tests workflow](.github/workflows/tests.yml):

```sh
go test -race ./internal/...
go vet ./internal/...
npm --prefix frontend ci
npm --prefix frontend run check
npm --prefix frontend test
```

For a focused test while changing an integration:

```sh
go test ./internal/adapter -run TestUDPToFlightBlender -v
```

The backend suite covers UDP-to-HTTP delivery, direct TCP reception, GPS/altitude guards, credential persistence behavior, authentication failures, redirects, QGC settings preservation, local forwarding targets, and Mission Planner plugin opt-in and removal. Frontend checks validate Svelte and TypeScript, including test sources. `npm --prefix frontend test` renders the real Svelte component in jsdom with a mocked Wails service boundary and exercises status updates, retries, source selection, fleet choices and session start/end/export. This does not exercise native Wails window/tray integration.

Before changing a native integration, also exercise it on the relevant OS. Compilation and mocked tests do not establish that a ground station or hardware connection works at runtime.

## Code layout and data flow

| Location | Responsibility |
| --- | --- |
| [main.go](main.go) | Wails application, service registration, embedded frontend, single-instance behavior, window and tray lifecycle. |
| [internal/adapter/config.go](internal/adapter/config.go) | Configuration defaults, validation, loading, and secret-free persistence. |
| [internal/adapter/service.go](internal/adapter/service.go) | Connection lifecycle, credential storage, MAVLink consumption, vehicle state, snapshots, periodic checks, and publishing loop. |
| [internal/adapter/blender.go](internal/adapter/blender.go) | Flight Blender HTTP client, bearer/OAuth authentication, access checks, and telemetry payloads. |
| [internal/adapter/discovery.go](internal/adapter/discovery.go) | Ground station process detection and known installation/settings locations. |
| [internal/adapter/gcsconfigure.go](internal/adapter/gcsconfigure.go) | QGC forwarding configuration, backups, and generated Mission Planner C# plugin installation/removal. |
| [internal/adapter/records.go](internal/adapter/records.go) | SQLite schema, sample sequences, durable batches, cursors and document history. |
| [internal/adapter/sessions.go](internal/adapter/sessions.go), [sync.go](internal/adapter/sync.go) | Session lifecycle, export, archive orchestration, declaration cache and Aerobridge integration. |
| [internal/adapter/restrictions.go](internal/adapter/restrictions.go) | Restriction conversion/cache and loopback GeoJSON bridge. |
| [frontend/src/App.svelte](frontend/src/App.svelte) | Overview, flight sessions, ground station options, settings, and service calls. |
| [cmd/telemetry-demo/main.go](cmd/telemetry-demo/main.go) | Synthetic local UDP sender. |
| `build/` and `.github/workflows/` | Platform build tasks, application assets, CI checks, and binary artifacts. |

The Wails service owns a gomavlib node and a background loop. Incoming frames update vehicle state keyed by MAVLink system ID. The frontend polls `GetSnapshot()` once per second; snapshots contain status and credential-presence flags, never secret values. `ApplyConfig()` validates and saves settings and restarts connections. `Start()` and `Stop()` control connections; `ClearCredentials()` pauses them and disables legacy publishing and Aerobridge; it does not clear the session-delivery flag.

Ground station discovery, setup, server health, and API read checks run roughly every ten loop iterations. Publishing is attempted on a one-second ticker. HTTP calls and discovery can delay that cadence, so these are approximate intervals.

## MAVLink and delivery contract

- The receiver uses the ArduPilotMega dialect and accepts MAVLink 1/2. It ignores GCS heartbeats and only tracks autopilot component 1. System ID `0` disables filtering for monitoring; publishing requires a system ID from `1` to `255`.
- UDP expects one frame per datagram; TCP and serial handle streams. Heartbeat transmission and stream requests are disabled. No vehicle commands are sent.
- `HEARTBEAT` supplies armed state and heartbeat freshness. `GPS_RAW_INT` supplies the delivery position, GPS freshness, fix, speed, course, and MAVLink 2 ellipsoid altitude. `GLOBAL_POSITION_INT` supplies displayed MSL/relative altitude and a position fallback before GPS arrives.
- Delivery requires heartbeat and GPS no more than five seconds old, a new GPS sample after the last successful send, and populated position, WGS84 altitude, speed, and course. GPS fix types 3–8 are accepted. Unknown speed/course sentinels and missing or zero ellipsoid altitude block delivery; MSL is never substituted for WGS84 altitude.
- Delivery sends one observation with one current state for the configured declaration, vehicle serial, and operator. Operational status is `Undeclared`; unknown accuracy and unavailable vertical-speed/pressure-altitude values use the sentinels in `Blender.Publish`. Changing these mappings requires checking the receiving Flight Blender contract.
- A successful send advances the last-sent sample and accepted count. A failed send can be retried while the sample remains fresh. This legacy live path has no historical replay. Session recording has an independent durable archive queue. Vehicle state and counters reset when connections restart.

The HTTP client uses these endpoints relative to the configured base URL:

| Request | Purpose |
| --- | --- |
| `GET /ping` | Unauthenticated reachability check. |
| `GET /flight_declaration_ops/flight_declaration?page_size=1` | Authenticated read access check when no declaration is configured. |
| `GET /flight_declaration_ops/flight_declaration/{UUID}` | Authenticated read access check for the selected declaration. |
| `PUT /flight_stream/set_telemetry` | Telemetry delivery; successful read access alone does not prove write permission. |

Requests have a six-second timeout, reject redirects, and limit response reads to 8 MiB. OAuth uses client credentials with HTTP Basic client authentication and caches access tokens until 30 seconds before expiry. A missing expiry defaults to 300 seconds; HTTP 401 clears the cached token for a subsequent retry.

## Ground station changes

Automatic setup only configures local UDP forwarding, skips direct mode, and waits until the relevant GCS is closed before writing. Discovery uses known paths and process names; custom installations may require manual setup.

QGC configuration updates `forwardMavlink=true` and `forwardMavlinkHostName` under `[General]` in `QGroundControl.ini`. The adjacent `.utm-adapter-target` file records an adapter-managed destination so future updates can preserve unrelated forwarding settings.

Mission Planner plugin installation requires explicit opt-in. The generated `plugins/OpenUTMAdapter.cs` forwards received packets to the adapter and follows all Mission Planner connections. Files without the managed-plugin marker are preserved. Removal disables the opt-in and renames the managed plugin to an unloaded backup.

Changed existing files are backed up with `.utm-adapter-backup-<timestamp>`. Disabling automatic configuration does not undo earlier changes. See the [user guide's rollback instructions](docs/QUICKSTART.md#settings-credentials-and-undoing-setup).

## CI and preview distribution

[Tests](.github/workflows/tests.yml) runs on pull requests, pushes to `main`, and manual dispatch. It checks Go tests with the race detector, Go vet, and Svelte/TypeScript on Ubuntu 24.04 and Windows 2025. It does not publish binaries.

[Desktop binaries](.github/workflows/desktop.yml) runs on tag pushes and manual dispatch. Branch pushes and pull requests do not automatically build binaries. To request a build for a branch:

```sh
gh workflow run desktop.yml --ref <source-branch>
```

GitHub exposes manual dispatch once the workflow is present on the default branch. The binary workflow tests the backend, builds the app, checks the frontend, and uploads macOS universal, Windows amd64, and Linux amd64 archives with SHA-256 checksums. Preview artifacts are retained for 30 days. Push a `vX.Y.Z` tag matching the repository version metadata to publish verified desktop archives, the Windows NSIS installer, the Linux AppImage and their checksums on [GitHub Releases](https://github.com/openutm/utm-adapter/releases). GCS builds run independently and append their packages, integration sources and checksums to the same release after their checks pass. A failed GCS job can be rerun without rebuilding the desktop downloads.

Linux CI installs native dependencies through [build/ci/install-linux-deps.sh](build/ci/install-linux-deps.sh), using Ubuntu's official HTTPS repositories. Package downloads are cached, indexes refresh each run, and cache keys rotate weekly or when the script changes.

## Validation boundaries

Local validation includes actual Flight Blender and Aerobridge application contracts, macOS UI/Keychain/session export, virtual serial, Linux executable startup under emulation, and a clean SITL → MAVProxy → parser GPS stream. See [COMPATIBILITY.md](COMPATIBILITY.md) for scope and remaining gaps. Isolated local services do not establish production authentication or deployment readiness.

Physical autopilots, serial hardware, interactive Windows/GCS operation, native Linux adapter AppImage launch and production identity-provider behavior still need trials. Windows CI compiles, loads, initializes and unloads the packaged Mission Planner DLL; this does not prove connected-aircraft or map interaction. Record the adapter/server commit, OS, GCS version, transport, authentication mode and test procedure when extending coverage.

Declaration creation and planning remain external. Publisher signing, auto-updates and login startup remain outside this release. Session archives, optional Aerobridge registry/log integration, map overlays, compiled custom QGC distribution and installer packaging are implemented in 0.2.0.

## Session workflow and integration verification (0.2.0)

`records.go` owns the private SQLite database beside `product.json`. Each immutable session assignment binds a MAVLink system to an aircraft, declaration and pilot. The receiver records every incoming GPS sample while that session is active. `sessions.go` handles start/end, streamed JSON export and synchronization. `sync.go` caches declaration versions and integrates the optional Aerobridge registry/log APIs. `restrictions.go` caches geofences and serves a credential-free loopback GeoJSON feed.

Archive workers persist exact pending payloads before sending, then advance separate Flight Blender / Aerobridge cursors after acknowledgement. Flight Blender stores sequences idempotently. Aerobridge lacks native idempotency keys, so the adapter reconciles `raw_log.adapterBatchKey` before retrying POSTs. This relies on read-after-write visibility and a single adapter owning a session. Active sessions persist through a restart. Ended sessions remain exportable; there is no automatic retention/deletion policy.

Deploy the companion Flight Blender changes and apply `alembic upgrade head`. Its owner-isolated endpoints require read scope for GET and write scope for PUT. Records are owned by token issuer and subject, so use the same service identity for retries. Then run:

```sh
# Two real UDP aircraft -> durable sessions -> outage -> restart ->
# authenticated archive/log services -> restriction bridge and JSON export.
go test -race ./internal/adapter -run '^TestFlightSessionIntegration$' -count=1 -v

# Real UDP -> actual Flight Blender FastAPI + SQLAlchemy -> exported report, isolated
# in a temporary directory. Requires the sibling server's installed Python environment and companion API.
FLIGHT_BLENDER_ROOT=../flight-blender scripts/test-flight-blender.sh

node scripts/check-version.mjs
```

The cross-repository script uses a local JWT-verification bypass only in its isolated server process; Flight Blender's own tests separately enforce real RSA token verification, missing-token failures and wrong-scope failures. It creates schema from ORM metadata; the migration is tested separately in the Flight Blender suite.

For QGC 5.1.4, prepare a **new** custom directory inside its source checkout:

```sh
python3 scripts/prepare-qgc.py /path/to/qgroundcontrol
# Configure/build QGC following its native instructions, adding:
# -DQGC_CUSTOM_DIR=custom-openutm-adapter
```

This keeps the GCS map native and reads only the adapter's local GeoJSON feed. The preparation script refuses to overwrite an existing directory. To test its native QML component with Qt 6.8+ and Qt Location / Positioning installed:

```sh
qmllint integrations/qgroundcontrol/AdapterRestrictions.qml
qmltestrunner -platform offscreen -input integrations/qgroundcontrol/tests
python3 -m unittest discover -s scripts -p 'test_*.py'
```

Changing the bridge address requires updating the QML `endpoint` or regenerating the installed Mission Planner plugin through the adapter. The generated Mission Planner source contains its forwarding and map integration; connected-vehicle and interactive Windows map validation remains required. See [COMPATIBILITY.md](COMPATIBILITY.md) for exact coverage.

The Tests workflow accepts an optional `flight-blender-ref` on manual dispatch to run the same real-server contract against a branch containing the companion API. Default checks run the two-aircraft UDP/restart integration test on Linux and Windows, plus native Qt map tests on Linux and generated Mission Planner plugin compilation on Windows.

## GCS build and release CI

The [GCS workflow](.github/workflows/gcs.yml) builds QGroundControl from the commit
in `build/gcs-versions.json` using that commit's own Qt/dependency/build actions.
It packages and boots a macOS universal DMG, Windows x64 installer and Linux x64
AppImage. Upstream is checked out at the workspace root because its composite
actions resolve nested actions and scripts relative to that directory; this
adapter is checked out into `adapter/`.

The packaged-app integration test first runs upstream's boot verification, then
starts the real application event loop with temporary configuration directories
and requires the custom overlay to fetch a restriction polygon from a local HTTP
fixture. This catches missing custom resources in otherwise bootable packages.

The Windows job downloads the checksum-pinned Mission Planner ZIP, compiles the
same C# source used by the application, creates a plugin ZIP, then loads that
ZIP's DLL and checks its version, initialization and unload using Windows
PowerShell/.NET Framework. This does not replace a connected-aircraft/UI trial.
To reproduce its packaging from a Windows developer shell:

```powershell
./scripts/build-mission-planner.ps1 -MissionPlannerDirectory C:/MissionPlanner -OutputDirectory bin/mission-planner
python scripts/package-gcs.py --component missionPlanner --target windows-amd64 --input bin/mission-planner --output bin/gcs --adapter-commit (git rev-parse HEAD)
powershell.exe -NoProfile -File scripts/test_mission_planner_package.ps1 -Archive (Get-ChildItem bin/gcs/*.zip).FullName -MissionPlannerDirectory C:/MissionPlanner
```

Dispatch **GCS builds** for integration packages alone, or **Desktop binaries**
for the complete release set without publishing. Its `packages` input also accepts
`adapter`, `gcs`, `qgroundcontrol` or `mission-planner` for focused builds.
QGC builds default to every platform; `gcs-target` selects one platform for manual
retests (for example `-f packages=qgroundcontrol -f gcs-target=windows-amd64`).
Full manual runs verify the combined release checksums and assemble integration sources.
Relevant pull requests also run
GCS builds. A matching `v<version>` tag runs both matrices and publishes only
after every job succeeds. All packages and their provenance manifests have
SHA-256 checksums. No signing secrets are required; macOS uses ad-hoc signing.
Update the upstream pins and compatibility matrix together when upgrading a GCS.

## Verification matrix

Run the checks appropriate to the changed boundary. Default `go test` runs skip environment-dependent checks when their prerequisites are absent; a green default suite does not imply those checks ran.

| Boundary | Check | Prerequisites / limits |
| --- | --- | --- |
| Core backend | `go test -race ./internal/...` and `go vet ./internal/...` | No live services/hardware. Covers auth failures, conversion guards, GCS preservation and parser recovery. |
| Durable store | `go test -race ./internal/adapter -run 'TestRecordsRestartAndCursors\|TestDocumentHistoryAndExport' -count=1` | Temporary SQLite; sequences, retry cursors, declaration history and export. |
| Multi-aircraft integration | `go test -race ./internal/adapter -run '^TestFlightSessionIntegration$' -count=1 -v` | Real UDP, two aircraft, fixture HTTP services, outage/restart, archive/log recovery, bridge and export. |
| Actual Flight Blender | `FLIGHT_BLENDER_ROOT=../flight-blender scripts/test-flight-blender.sh` | Installed sibling `.venv`, companion API, Go on PATH; optional `FLIGHT_BLENDER_PYTHON` overrides Python. Temporary SQLite/server, loopback port, `curl`; no production endpoint needed. |
| Frontend interaction | `npm --prefix frontend test` | Real Svelte DOM; mocked Wails calls. Status/freshness/errors, registered GCS, fleet selection, session lifecycle/export. |
| Frontend types | `npm --prefix frontend ci` then `npm --prefix frontend run check` | Includes Svelte/TypeScript; not interaction coverage. |
| Version consistency | `node scripts/check-version.mjs` | Keep release/application/frontend versions aligned. |
| Packaging helpers | `python3 -m unittest discover -s scripts -p 'test_*.py'` | Use a current Python; package-smoke tooling requires modern Python annotations. |
| QGC native map | `qmllint` and `qmltestrunner` commands above | Qt Location/Positioning, Qt 6.8+; use `QSG_RHI_BACKEND=software` if offscreen graphics need it. |
| Mission Planner compilation | `TestMissionPlannerPluginCompilation` | Windows CI supplies `UTM_TEST_MP_DIRECTORY`, `UTM_TEST_MP_CSC`, `UTM_TEST_MP_FRAMEWORK`; without them this test skips. |
| Packaged GCS | GCS workflow | Boots packaged QGC and requires real event-loop feed fetch; Windows loads/init/unloads the packaged plugin DLL. |
| Desktop/hardware acceptance | Manual target-OS trial | Install, tray, restart, credential store, real telemetry, map interaction and server authentication. Record results separately. |

The real Flight Blender script starts only an isolated local server, uses temporary data, and cleans it up on exit. It intentionally bypasses JWT signature verification in that process. Run the companion server's API tests for RSA verification, scope/owner isolation and Alembic upgrade/downgrade; ORM metadata creation in the adapter script does not exercise migrations. Actual Aerobridge was additionally checked locally with authentication enforcement disabled; fixture tests remain the repeatable default and do not replace production identity-provider validation.

## Maintaining releases and documentation

For a focused GCS build or the full package set:

```sh
gh workflow run gcs.yml --ref <source-branch> -f component=mission-planner
gh workflow run desktop.yml --ref <source-branch> -f packages=qgroundcontrol -f gcs-target=windows-amd64
gh workflow run desktop.yml --ref <source-branch> -f packages=all
# Optional actual-server contract against companion changes:
gh workflow run tests.yml --ref <source-branch> -f flight-blender-ref=<companion-branch>
```

Manual dispatch builds artifacts without publishing. Full manual Desktop runs also assemble and verify the complete release set; focused selections do not run that aggregate release job. GCS artifacts include provenance manifests and checksums. Update [build/gcs-versions.json](build/gcs-versions.json), compatibility notes, integration installation instructions and expected package tests together when changing an upstream pin.

Before tagging, align versions using the version check, verify both matrices and aggregate checksum checks, review runtime gaps in the compatibility matrix, and confirm the companion server migration is available to users. A matching `v<version>` tag triggers the publish path: create a draft, upload verified packages, then publish. A passing manual build does not validate actual publication permissions or the tag-triggered publish condition. Developer ID/notarization and publisher signing are not configured by this workflow.

When changing options, update [CONFIGURATION.md](docs/CONFIGURATION.md) and the user workflow. When changing persistence, concurrency, payloads or retries, update [ARCHITECTURE.md](docs/ARCHITECTURE.md), receiving-service contracts and relevant integration tests. Keep observed validation results distinct from configured CI checks and pending hardware trials.

See the [shared Go/DJI session archive contract](docs/SESSION_ARCHIVE.md) for schema version 2, completion receipts, compatibility and the cross-client integration harness.

See [issue #218 acceptance](docs/ISSUE_218_ACCEPTANCE.md) for requirement evidence, remaining scope decisions and the field/release procedure.
