# Monitoring & Alerts

OpsGate monitors Linux hosts with its own agent, network appliances/NAS devices over SNMP, existing Prometheus `node_exporter` endpoints, and application services from a single place. Monitoring does not use SSH.

## Metric Sources

### 1. Agent (Linux)
**Monitoring → Add host → Agent** creates the host and shows one install command. The agent is a single Go program (`cmd/opsgate-agent`) run by systemd, with nothing else to install. It sends a read-only report to OpsGate every interval (60 s by default) and opens no port.

- **Always reported**: CPU, load, memory, swap, every disk with its inodes, disk I/O, network interfaces, uptime.
- **Modules**, chosen per host in OpsGate: systemd services, listening TCP ports, Docker containers, RAID (Linux software arrays and ZFS pools), disk health and temperature (needs `smartmontools` 7 or later on the host).
- **Live changes**: edit the host in OpsGate to change the interval or the modules. The agent takes them with its next report, with no restart. The services of a module switched off are paused and do not alert.
- **No remote commands**: OpsGate can only choose the interval, the built-in modules, the databases to ask and when to update. There is no way to make the agent run anything else, and an update must be signed with the release key. The one exception is **Containers** below, which has to be allowed on the host.
- **Address**: choose how the host reaches OpsGate, a local address (`http://10.0.0.5:8080`) or the public one (`https://opsgate.example.com`). Over plain `http` the token, the data and the downloaded program travel in clear: keep that for trusted networks.
- **Token**: one per host, encrypted at rest and shown once. **Install command** on the page of the host in Monitoring makes a new one, and the previous one stops working.
- **Requirements**: Linux on amd64 or arm64, systemd, `curl` and root to install. The service runs as root with only the capabilities it needs; `CAP_SYS_ADMIN` and `CAP_SYS_RAWIO` are there for `smartctl`.
- **Remove**: `curl -fsSL <address>/api/agent/install.sh | sudo sh -s -- uninstall`
- A host that misses three reports is shown as down. A reverse proxy must let `/api/agent/` through.
- Containers of Swarm and Kubernetes are left out: they get a new name at every start.

The image carries the agent for both architectures in `/app/agent`. When running OpsGate from source, build it with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o bin/agent/opsgate-agent-linux-amd64 ./cmd/opsgate-agent` (`OPSGATE_AGENT_DIR` changes the folder).

#### Containers
Tick **Manage Docker containers through the agent** when you create the install command, and the **Containers** page reaches that host through its agent instead of SSH: list with statistics, logs, start, stop, restart, kill and the shell. The SSH user no longer needs access to Docker.

- **Allowed on the host**: the choice is the word `containers` at the end of the install command. OpsGate cannot turn it on by itself; to take it back, install again without it.
- **Fixed operations**: the agent accepts those above and the name of a container, nothing else, and checks both itself. Roles, approvals, the trusted-host rule for the shell and the audit log are the same as over SSH (`"channel": "agent"` in the audit details). A shell runs as the user of the container.
- **Requirements**: agent version 4, a host of the inventory linked to the monitored one, and an address of OpsGate that is either `https` or, over plain `http`, a private IP address (local network, VPN, Tailscale). It is decided by the address, with nothing to set. Over `http` whoever is on that network can read the token and the orders: use it inside a VPN or a network you trust. Public addresses and names need `https`.
- **Connection**: the agent keeps one WebSocket open to OpsGate, plus one for each shell. A reverse proxy must let WebSockets through on `/api/agent/`.
- **When the agent is not connected** the host is reached over SSH, if it has a credential. An action already sent is never repeated over SSH.
- Commands typed by hand or by an assistant (`docker compose …`), files, the terminal of the host and backups still use SSH. Pods use the API of their cluster.

#### Databases
On the page of an agent host in Monitoring, **Databases → Add database** watches a PostgreSQL, MySQL or MariaDB server that the host can reach. It gives three services: the database itself, its connections (% of the maximum) and, on a replica, how far behind it is. They are monitored at once, with levels like any other service.

- **User**: make one for monitoring, with no rights on the data. PostgreSQL: `CREATE USER opsgate PASSWORD '…';`. MySQL: `CREATE USER opsgate@'localhost' IDENTIFIED BY '…';`, plus `GRANT REPLICATION CLIENT ON *.* TO …` (MariaDB: `GRANT REPLICA MONITOR`) on a replica to follow the replication.
- **Password**: encrypted in OpsGate and never shown again. It goes to the agent of that host only, which keeps it in memory, and only if the agent was installed with the `https` address of OpsGate. Changing the address or port of a database asks for it again.
- **TLS**: used when the database offers it. For a database on another machine tick **Require TLS with a valid certificate**, otherwise somebody on the network could pose as the database.
- When a database does not answer there is one alert, not one for each of its services.

#### Updates
When OpsGate brings a newer agent, the Monitoring list and the page of the host there show **Update**. An administrator starts it; nothing updates by itself. The agent downloads the program, checks its signature against the public key it was built with, tries the new version with a real report, and only then replaces itself. If anything fails it keeps running the old one and the reason is shown. A server without the private key, even one that was broken into, cannot put another program on the hosts through an update.

To sign the agent, once per project:

1. `go run ./cmd/agent-sign keygen ~/opsgate-agent.key` makes the key and adds the public half to `internal/agentapi/release.pub`, to be committed.
2. Store the content of the private file as the GitHub Actions secret `AGENT_SIGNING_KEY`, keep a copy offline and delete the file. Without a copy, a lost key means a new install command on every host.
3. For an image built by hand: `docker build --secret id=agent_signing_key,src=<private-key-file> .`

A build without the key works, but offers no updates: use a new install command. Agents installed from a build made before step 1 do not know the key and need one too.

#### Hosts that were monitored over SSH
The upgrade turns them into agent hosts and keeps their history, services and levels. They are listed apart, under **Agent not installed**, and are neither monitored nor alerting until the first report: press **Install agent**, then **Install command**, and run it on the host. Checks of a systemd unit over SSH become the service of that unit on the same host, also waiting for the agent. Checks of timers, sockets and other units that are not services are removed. The disk shown in the list is `/` again.

### 2. SNMP (NAS, Routers, Switches)
Pure-Go SNMPv2c / SNMPv1 client over UDP (`161` by default). Community strings are encrypted at rest with AES-256-GCM and never returned by the API.
Standard MIBs polled automatically:
- **System MIB**: `sysName`, `sysDescr`, `sysUpTime`
- **HOST-RESOURCES-MIB**: `hrProcessorLoad` (average CPU %), `hrStorageTable` (RAM + mounted volumes/disks)
- **UCD-SNMP-MIB** fallback: `laLoad`, `ssCpuIdle`, `memTotalReal` / `memAvailReal` / `memBuffer` / `memCached`
- **IF-MIB**: 64-bit `ifHCInOctets` / `ifHCOutOctets` (with 32-bit `ifInOctets` / `ifOutOctets` fallback), excluding loopback interfaces

> Tip for Synology / TrueNAS / QNAP: enable SNMPv2c read-only on the NAS, set a custom community string, restrict access to the OpsGate host IP, and optionally set **Primary disk mount** to e.g. `/volume1` or `/mnt/tank`.

### 3. Prometheus `node_exporter` (Optional)
If `node_exporter` is already deployed on a host, point OpsGate at its `/metrics` URL (optional Basic auth or Bearer token encrypted at rest). OpsGate parses CPU, RAM, disk, load, network rates, uptime, and `node_systemd_unit_state` when enabled.

## Services and Levels
Every source is split into services, each with its own state (OK, warning, critical, unknown): host, CPU, load per core, memory, swap, each disk, its inodes, disk I/O, each network interface and the failed systemd services. Every active systemd unit, listening TCP port, running container, RAID array and disk health is a service too, as are the databases added to a host. What is available depends on the source: SNMP and `node_exporter` give less than the agent.

### Discovery
Each report looks for services again. Only the host itself (up or down) is monitored at once: everything else is **new** and waits for a decision.

- **Review** on the page of the host in Monitoring lists the new services with the state they would have. Monitor or disable them one by one, or press **Monitor all**. The button above the list does it for every host.
- Nobody is notified about a service that is still new. The Monitoring page shows how many are waiting.
- **Vanished** services are monitored but no longer found, such as a disk that was unplugged. They keep alerting until you remove them. If they come back, they are new again.
- **Disabled** services are hidden and never alert. The choice is kept even if the service goes away and comes back.
- Idle or failed units and links that are down are not proposed. A failed unit still shows up in the overall systemd service.

### Levels and rules
- **Choose services** on the page of the host in Monitoring: tick what to watch and set own warning and critical levels, for example 95 % on one disk only.
- **Settings → Service rules**: disable services, or set their levels, by name and host with `*` as a wildcard, for example every disk `/var/lib/docker/*` on hosts `web-*`. They apply at once to services already monitored too. The first rule that matches wins. The rules created with OpsGate hide removable disks (`/media/*`) and login sessions (`user@*`): delete them if you want those.
- Own levels win over the rules, and the rules over the default levels.
- **Settings → Default levels**: levels for all hosts, and how many reports in a row are needed before a problem is notified. The state shown follows every report, so a short spike is visible but notifies nobody. Recovery is notified at once.
- Changes of state are recorded in **History** and sent to the enabled channels, with no rule to write. HTTP and TCP checks alert in the same way when they go down.
- **Upgrading**: hosts already monitored get their services as new at the first poll, and nothing notifies until you accept them. A custom rule on the same metric then notifies as well: remove it if you do not need it.

## Service Checks
Configure independent checks that run on their own interval:
- **HTTP / HTTPS**: method (`GET` / `HEAD`), expected status code, optional response substring match, latency measurement.
- **TCP**: port reachability and connect latency.

## History, Thresholds & Notifications
- Samples are stored in PostgreSQL (`metric_samples`) and pruned automatically after 30 days.
- History charts support `1h`, `6h`, `24h`, `7d`, and `30d` timeframes.
- **Custom rules** (optional, in Settings) evaluate metric thresholds (`cpu_pct`, `mem_pct`, `disk_pct`, `load1`, `net_rx_bps`, `net_tx_bps`), `target_down`, or `service_down` with configurable consecutive breach count, cooldown, severity, and automatic recovery (`resolved`) notifications. A rule on all hosts or checks keeps a separate count and state for each of them.
- **Notification channels**:
  - **Webhook**: JSON `POST` payload, optional custom headers, optional HMAC-SHA256 `X-OpsGate-Signature: sha256=<hex>` header.
  - **Discord**: webhook URL and, optionally, the ID of a role to tag. It is tagged for critical alerts and failed backups, not for warnings or recoveries. **Test** tags it too, to check the role.
  - **Email (SMTP)**: STARTTLS (`587`), implicit TLS (`465`), or local relay (`none`), encrypted SMTP password.
  - All channel types include a **Test** button in the UI (`POST /api/monitoring/channels/{id}/test`).

## MCP Tools (Read-Only)
- `fleet_overview` — fleet-wide status of monitored targets, service checks, firing alerts, hosts, and backup jobs.
- `metric_history` — historical samples for a target or host over `1h` / `6h` / `24h` / `7d` / `30d`.
- `recent_errors` — consolidated firing alerts, unreachable targets, down checks, failed commands, and failed backups.
- `list_services` — configured checks plus discovered systemd units and listening TCP ports.
- `list_alerts` — alert rules and recent firing/resolved events with channel delivery outcomes.
