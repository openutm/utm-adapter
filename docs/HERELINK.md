# Herelink 1.1 telemetry pilot guide

Herelink 1.1 can be evaluated as a one-way MAVLink source for a companion computer running Digital Airspace Connector. Keep the aircraft paired to the controller and fly through the controller's usual ground station. The adapter has no Android package. A declaration-only workflow uses Flight Spotlight or Flight Blender and needs no adapter.

| Pilot need | What to verify before the trial |
| --- | --- |
| Live tracking | The controller and GCS must forward a fresh autopilot heartbeat and MAVLink 2 GPS with ellipsoid altitude, speed and course. The companion must also reach Flight Blender and have a declaration and telemetry write access. |
| Post-flight history | Start a session on the companion before the flight. The adapter records received GPS locally and can synchronize ended sessions after internet access returns. Samples missed while the controller-to-companion link is down are absent from the archive. |
| Trusted Flight | Requires a separately qualified two-way MAVLink link and supported Trusted Flight firmware. One-way forwarding cannot return permissions, plans or commands to the aircraft. |
| DJI aircraft with DJI Pilot 2 | Use the separate DJI integration where supported. Qualification here requires a compatible MAVLink feed. |

## Connect the companion

1. Connect the controller and companion to an isolated, trusted network. Find the companion's IP address on that network.
2. On the companion, select **Direct MAVLink**, **UDP**, and set the listen address to the companion IP and port, such as `192.168.1.20:14551`. Use your actual companion IP. Allow inbound UDP on that port from the controller in the companion firewall. Keep both live-delivery options off during setup.
3. If your installed QGroundControl exposes **Application Settings → MAVLink → Enable MAVLink forwarding**, enable it and enter the same companion IP and port. This is a one-way feed. If the controller firmware does not expose that option, check CubePilot's documented controller-to-Mission Planner sharing procedure, then use Mission Planner's UDP mirror to feed the adapter on the companion. Verify the exact procedure with your firmware and network before relying on it.
4. Confirm the aircraft system ID and fresh GPS in **Overview**. If the adapter is waiting, check the bind address, firewall, network isolation, forwarding settings and system ID filter. If positions appear but live delivery fails, check the vehicle's MAVLink 2 ellipsoid altitude and Flight Blender API access.

References [CubePilot telemetry sharing](https://github.com/CubePilot/cubepilot-docs/blob/master/herelink/herelink-user-guides/connect-to-mission-planner.md) and [QGroundControl forwarding](https://docs.qgroundcontrol.com/Stable_V5.0/en/qgc-user-guide/settings_view/mavlink.html).

## Qualify the pilot's setup

Start with the controller, firmware, GCS and aircraft already used by the cohort. Record the exact firmware and GCS versions, aircraft/autopilot firmware, connection topology, companion OS, adapter version and required capabilities. Record whether the pilot can carry the companion and whether it can reach Flight Blender while connected to Herelink.

- Bench-test with the aircraft disarmed. Confirm that the GCS receives telemetry normally and the adapter sees the expected aircraft and GPS fields.
- Stop forwarding or disconnect the companion. Confirm the controller still shows vehicle telemetry and normal control indications. Restore forwarding and confirm the adapter sees fresh data again.
- With forwarding active, disconnect only the companion's internet uplink. Confirm GPS continues arriving and an active session records locally. Restore internet, end the session and verify the synchronized archive. If the trial requires live tracking, verify fresh positions against the intended declaration both before and after the outage. Positions missed by live delivery are available through the recorded session only if local recording received them.
- Save the results for that exact hardware and software combination. A passing bench test supports proceeding to a supervised trial. No Herelink 1.1 combination has yet been qualified by this repository.
