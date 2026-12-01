# Digital Airspace Connector

Digital Airspace Connector (`utm-adapter`) links MAVLink telemetry from QGroundControl, Mission Planner or a direct vehicle connection to Flight Blender. You can monitor a vehicle, record flight sessions locally, and send live positions for an existing declaration. The optional Aerobridge integration links fleet records and supports Trusted Flight workflows on compatible firmware.

## Get started

1. [Download and verify a desktop package](docs/INSTALLATION.md) for macOS, Windows x64 or Linux x64.
2. [Connect Flight Blender and your aircraft](docs/QUICKSTART.md) using your ground station or a direct MAVLink feed.
3. Confirm the vehicle and API status in **Overview** before enabling live delivery.

![Connector Overview showing a simulated vehicle and Flight Blender connection status](docs/screenshots/overview.png)

The screenshot uses synthetic MAVLink telemetry and a local Flight Blender test endpoint.

## Where it fits

The ground station controls the aircraft and forwards telemetry to the connector. Flight Blender handles declarations, live delivery and restrictions. Optional fleet workflows use Aerobridge. The diagram shows the integration with open-source ground stations.

![System diagram linking aircraft and ground station to the UTM adapter, Flight Blender and fleet management](docs/diagrams/utm-adapter.png)

## Documentation

| Guide | Use it for |
| --- | --- |
| [Headless command](docs/HEADLESS.md) | Service operation, CI preflight and logs |
| [Herelink 1.1](docs/HERELINK.md) | Controller forwarding and pilot qualification |
| [Configuration](docs/CONFIGURATION.md) | Settings, credentials and local files |
| [Operations](docs/OPERATIONS.md) | Recording, synchronization, maps and recovery |
| [Aerobridge Trusted Flight](docs/TRUSTED_FLIGHT.md) | Fleet setup, firmware contract and validation |
| [Compatibility](COMPATIBILITY.md) | Package targets and tested integrations |
| [Architecture](docs/ARCHITECTURE.md) and [development](DEVELOPING.md) | System design, builds, tests and release CI |

Licensed under [Apache 2.0](LICENSE).
