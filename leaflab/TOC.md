# LeafLab — TOC

Plant and environment monitoring firmware and data pipeline.

## Local Development

- [Tiltfile](Tiltfile) — Start RabbitMQ with MQTT plugin for local sensor testing (`cd leaflab && tilt up`)

## Start Here

- [README.md](README.md) — What LeafLab is, quick start commands, relationship to `//firmware`
- [PRODUCT.md](PRODUCT.md) — Product brief: vision, personas, load-bearing decisions, and a jump table to the current state, capability map, and milestone roadmap. Read before scoping or designing any leaflab milestone. Rendered by `krill/render` from krill prod (Product `leaflab`); do not hand-edit — see [krill/render/README.md](../krill/render/README.md)
- [ARCHITECTURE.md](ARCHITECTURE.md) — Link-seam board config pattern, dynamic sensor factory, pipeline overview
- [DATA.md](DATA.md) — ER diagram, sensor identity model, SCD2 convention, config push flow, reading write path, mux_path format, analytical views reference
- [EXPORT.md](EXPORT.md) — Exporting CSV/Parquet readings from notebooks via `/api/v1/export`, creating/revoking notebook credentials, query parameters, and finding IDs
- [AGENT-LOGIN-CLIENT.md](AGENT-LOGIN-CLIENT.md) — Owner-applied argok8s patch and steps for the `leaflab-agent-{dev,prod}` Keycloak login client that agent and export grants need; read to turn that access on or verify it cannot write
- [SETUP-HELP.md](SETUP-HELP.md) — Per-environment setup-help wiring and steps (Keycloak client/role, whagent allowlist, UpdateAgent, network, JWKS, env vars, enablement gate) and each missing dependency's page/log/trace symptom
- [SUPPORT-ACCESS.md](SUPPORT-ACCESS.md) — Audited admin support access: the web-UI-only support-view path, the owner's trail and notice, and the local Tilt dev verification (psql admin grant, dev user cookie, smoke script)
- [ENV.md](ENV.md) — Domain-level environment variables; currently just the `leaflab-data` Postgres MCP plugin's tilt/dev/prod connection vars

## Projects

- [models/README.md](models/README.md) — Packaged enclosure catalogue: model metadata, `.scad` scripts with local libraries, and Bazel-built default STLs
- [enclosures/smart_pot/README.md](enclosures/smart_pot/README.md) — Parametric fluted outer pot shell: chamfered base-first print, fused bottom sensor box with vented lid, side-port TCA9548A bay with cable blanks, optional rim mounts
- [enclosures/smart_pot/HOWTO.md](enclosures/smart_pot/HOWTO.md) — Smart pot print, assembly, wiring, and troubleshooting manual
- [enclosures/breakout_box/README.md](enclosures/breakout_box/README.md) — Parametric mux and sensor breakout enclosures with tape/Command-strip mounting tabs
- [enclosures/breakout_carrier/README.md](enclosures/breakout_carrier/README.md) — Parametric 2×8 cm strip-perfboard generator plus a carrier box that turns four 5.08 mm screw blocks on the board into four lidded sensor ports
- [enclosures/sensor_hub/README.md](enclosures/sensor_hub/README.md) — Fused mux-and-sensors hub: one body with a TCA9548A bay and two SHT31-D/BH1750 pods joined by internal wire tunnels, with a Ø6 bus hole or a 4-way screw-terminal tower
- [sensorboard/README.md](sensorboard/README.md) — Build, flash and extend the sensorboard firmware; CLI flash/provision/re-enrol targets and the browser flash path; how to add sensors and board configs
- [sensorboard/CLAUDE.md](sensorboard/CLAUDE.md) — Agent instructions: flash/validate workflow, I2C hardware notes, config push, DB validation
- [enclosures/sensors/README.md](enclosures/sensors/README.md) — OpenSCAD models of the sensor breakouts (SHT31-D, CCS811, TCA9548A, capacitive soil moisture, BH1750), pinned and bare variants, with placement notes (venting, light window, soil keep-dry line) for enclosure work
- [ui/README.md](ui/README.md) — `leaflab-ui`: HTMX/templ web app, OIDC sign-in, DB-backed sessions, `leaflab_user` resolution, gRPC-only data access, browser flash page; browser flashing needs a release published with a complete flash set and promoted
- [ui/ENV.md](ui/ENV.md) — `leaflab-ui` environment variables (auth, session, OIDC client, `leaflab-api` address)
- [deviceapi/README.md](deviceapi/README.md) — `leaflab-device-api`: device-facing HTTPS JSON service (board enrolment, ownership rule)
- [deviceapi/ENV.md](deviceapi/ENV.md) — `leaflab-device-api` environment variables
- [deviceapi/DEPLOY.md](deviceapi/DEPLOY.md) — `leaflab-device-api` production wiring: public host, RSA Let's Encrypt cert, OpenBao transit key and policy, JWKS URL
- [mcp/README.md](mcp/README.md) — `leaflab-mcp`: connecting an agent over HTTPS, sign-in discovery flow, read-back, configuration and multiplexer wiring planning tools, credential revocation, and when to use `leaflab-mcp` vs `leaflab-data`
- [mcp/ENV.md](mcp/ENV.md) — `leaflab-mcp` environment variables (addr, Postgres store, `leaflab-api` URL, OIDC discovery, OTEL exporter)
- [emulator/README.md](emulator/README.md) — `leaflab-emulator`: dev-only board simulator; read when doing local dev without physical hardware, or exercising the MQTT write (config push) path
- [emulator/ENV.md](emulator/ENV.md) — `leaflab-emulator` environment variables (MQTT broker, scenario dir, `EMULATOR_BOARDS`, publish interval, random seed)
- [boards/README.md](boards/README.md) — Board knowledge data package: per-board-type YAML descriptions under `boards/data`, including per-part wiring tables, loaded for board lookup, wiring lookup, completeness validation and troubleshooting

## Related Docs

- [firmware/README.md](../firmware/README.md) — ISensor, SensorReading, II2CBus, MQTTWriter, test doubles, adding sensors
- [tools/firmware/README.md](../tools/firmware/README.md) — Bazel toolchain, esp32_firmware() macro, flashing, WSL2 USB setup
