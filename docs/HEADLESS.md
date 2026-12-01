# Run the adapter headlessly

The headless command uses the same MAVLink, Flight Blender delivery and archive synchronization code as the desktop app. Build it with the Go version in `go.mod`. It needs no display server, browser runtime or desktop credential store.

```sh
CGO_ENABLED=0 go build -o bin/utm-adapter-cli ./cmd/utm-adapter
bin/utm-adapter-cli --help
```

Use a separate configuration directory for the service, especially if you also run the desktop app. The service stores its database and optional Aerobridge files beside the selected `product.json`. Keep the directory writable and persistent. Each instance needs its own listener addresses and local database.

## Configuration

All connection settings use the [desktop JSON schema](CONFIGURATION.md#connection-settings). Omitted keys use the same defaults as the desktop app, with automatic GCS setup off by default. Set `autoConfigureGCS` explicitly to opt in. Configure remote GCS forwarding on the machine or controller running the GCS. Optional Aerobridge PRO settings use the existing [separate file](TRUSTED_FLIGHT.md). Session start/end, pilot selection and manual Trusted Flight actions are desktop workflows. The daemon can deliver telemetry for existing active sessions and synchronize ended sessions in its database. For unattended live delivery to a single existing declaration, use the following explicit assignment.

Save as `product.json`, substituting your Flight Blender URL, declaration, operator, vehicle serial and MAVLink system ID.

```json
{
  "baseURL": "https://blender.example.org",
  "authMode": "bearer",
  "source": "direct",
  "transport": "udp",
  "address": "127.0.0.1:14551",
  "bridgeAddress": "",
  "publish": true,
  "systemID": 1,
  "declarationID": "123e4567-e89b-12d3-a456-426614174000",
  "vehicleID": "my-aircraft",
  "operatorID": "my-operator"
}
```

Supply credentials from your shell or service manager using the following variables. The command neither reads the OS credential store nor persists these values.

| Environment variable | Purpose |
| --- | --- |
| `UTM_ADAPTER_CONFIG` | Configuration path if `--config` is omitted. Otherwise the command uses the platform's default application config path. |
| `UTM_ADAPTER_TOKEN` | Required for Flight Blender bearer authentication. |
| `UTM_ADAPTER_CLIENT_SECRET` | Required for Flight Blender OAuth client credentials. Set `tokenURL`, `clientID` and `scope` in JSON. |
| `UTM_ADAPTER_AEROBRIDGE_TOKEN` | Required for enabled Aerobridge session synchronization. Trusted Flight uses the separate Passport configuration. |

Run the following after injecting the appropriate credentials. The GCS or vehicle should already be streaming to the configured listener.

```sh
bin/utm-adapter-cli --config ./product.json --check --timeout 30s
bin/utm-adapter-cli --config ./product.json --log-format json
```

| Flag | Behavior |
| --- | --- |
| `--config PATH` | Load the given JSON file. An explicit path must exist. |
| `--check` | Run a bounded preflight and exit. Opens the MAVLink link and makes Flight Blender read requests. Skips publishing, archive synchronization, GCS configuration and local record creation. |
| `--timeout DURATION` | Initial health check deadline. Defaults to `20s`. |
| `--status-interval DURATION` | Maximum time between runtime status logs. Defaults to `15s`. Status changes also appear between intervals. |
| `--log-level LEVEL` | `debug`, `info` (default), `warn` or `error`. |
| `--log-format FORMAT` | `text` (default) or `json`, written to stderr. |
| `--help` | Print supported options. |

## Health and exit codes

The startup summary and periodic logs show MAVLink, Flight Blender reachability, API read access and delivery as separate fields. MAVLink is connected when the adapter receives a fresh autopilot heartbeat from a matching system. Flight Blender reachability checks `/ping`. API access checks the configured declaration or the declaration list using the selected credentials. Successful preflight establishes read access. Actual write access is verified when telemetry is accepted, as shown by the delivery status and sent counter. In daemon mode, a failed link check logs a warning and the adapter continues checking and recovering. SIGINT or SIGTERM shuts the service down.

| Exit code | Meaning |
| --- | --- |
| 0 | Successful preflight, help printed or orderly shutdown. |
| 2 | Invalid flags, configuration, credentials missing locally, or local storage setup error. |
| 3 | Fatal startup error such as a port already in use. |
| 4 | Preflight received no fresh vehicle heartbeat. |
| 8 | Preflight could not verify Flight Blender reachability or authenticated read access. |
| 12 | Both preflight checks failed. |

- **MAVLink waiting**. Check the UDP bind interface and forwarding destination, source, firewall and system ID. TCP requires a streaming server. Serial requires correct device permissions and baud. Use `--log-level debug` to include the last parse error.
- **UTM unreachable**. Check the base URL, DNS, network path and TLS trust from the host or container.
- **UTM access error**. Check the token, OAuth credentials and read scope. HTTP 404 on a specific declaration can mean the ID is missing or inaccessible.
- **Delivery error with both links healthy**. Check that fresh MAVLink 2 GPS carries ellipsoid altitude, speed and course. Verify declaration state and the write scope for HTTP 400 or 403.

## Docker and CI

For a Linux Docker host, build the binary with a Go image for the same architecture. In `product.json`, bind UDP to `0.0.0.0:14551` for port forwarding into the container. Use a Flight Blender URL reachable from the container and set `bridgeAddress` to an empty string if the desktop maps are unused.

```sh
docker run --rm -v "$PWD:/src" -w /src golang:1.26 \
  env CGO_ENABLED=0 go build -o bin/utm-adapter-linux ./cmd/utm-adapter

docker run --rm -p 127.0.0.1:14551:14551/udp \
  -e UTM_ADAPTER_TOKEN \
  -v "$PWD/bin/utm-adapter-linux:/usr/local/bin/utm-adapter:ro" \
  -v "$PWD/adapter-data:/data" \
  golang:1.26 /usr/local/bin/utm-adapter --config /data/product.json --log-format json
```

Place `product.json` in `adapter-data` for this example. Use a base image with a CA bundle trusted by your Flight Blender endpoint for HTTPS. For CI, aim your simulated MAVLink source at the exposed UDP port and add `--check --timeout 30s` to the container command. Assert exit code 0 and inspect the independent status fields on failure.
