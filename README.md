# OpsGate

Server management you can control from an AI, with **backups you know actually work**.

> **Status: early release (0.x), not yet proven in production.** Login, roles and Active Directory / LDAP, encrypted credential vault, audit log, host inventory, SSH with host-key pinning, parallel commands with a safety policy, a web terminal, SFTP files, an **MCP server with token levels and OAuth**, a **human approval queue**, an AI assistant, Docker, Kubernetes, Proxmox, monitoring with alerts and **backups with verified restore**. See what is in it, and its known limits, in the [changelog](CHANGELOG.md).

## Quick start

On a Linux server (amd64 or arm64):

```bash
curl -fsSL https://github.com/FMDigitech/Opsgate/releases/latest/download/install.sh | sudo sh
```

The script checks the system, installs Docker if it is missing (with [get.docker.com](https://get.docker.com)), puts OpsGate in `/opt/opsgate` with a random database password and starts it on port 8080 (`sudo OPSGATE_PORT=9000 sh` changes it). Running it again upgrades.

Open `http://<server>:8080` **right away** and create the administrator account: until you do, anyone who can reach the page can create it. The connection is plain HTTP, so put HTTPS in front (see [docs/mcp.md](docs/mcp.md)) before using it outside a trusted network.

### Updates

Administrators see **Update to X.Y.Z** in the sidebar when GitHub has a newer release. One click saves the database to `/opt/opsgate/backups`, pulls the new image and restarts; if the new version does not become healthy it goes back to the previous one (the database dump stays in `backups/`). This is done by a separate `updater` container: it holds the Docker socket (root on the host), has no network and accepts nothing from OpsGate but a newer version number. To go without it, set `COMPOSE_PROFILES=` in `/opt/opsgate/.env`, run `docker compose --profile updater rm -sf updater`, and upgrade with the install command.

### From source

```bash
git clone https://github.com/FMDigitech/Opsgate && cd Opsgate
docker compose up -d --build
```

Open <http://localhost:8080>. To create the administrator without the web form, set `OPSGATE_ADMIN_PASSWORD` (min. 12 characters) before the first start.

OpsGate runs in two containers: `opsgate` (backend and UI) and `db` (PostgreSQL 18, not published outside the compose network). Data lives in two volumes, `data` (encryption key) and `db18` (database): back up both.

Three roles (admin, operator, read-only), local users and sign-in with Active Directory / LDAP are described in **[docs/users-and-directory.md](docs/users-and-directory.md)**. Forgot the admin password? `docker compose exec opsgate opsgate reset-password admin@opsgate.local`.

## Using the console

Open **Quick search** with `⌘ K` on macOS or `Ctrl K` on Windows and Linux. Search for a page, host name or address, then use the arrow keys and Enter to open a result. On a phone, use the search icon in the top bar.

**Hosts**, **Containers** and **Proxmox** open in card view. Choose the list icon to compare more resources at once. **Filters** opens the available criteria. Click an active filter to remove it. The browser remembers the layout, sort order and page size for each inventory and signed-in user. Collapse the sidebar for extra space. The audit log filters the latest 200 events. Filters in the approvals history leave pending requests visible.

In **Hosts**, choose **Add host** and enter the address and username. Select an existing credential, use **+** to create a key or password, or choose **Set up later**. Hosts saved without credentials stay in the inventory. Use **Set credential** on the row to enable connections.

Create folders, groups and tags in the host form or under **Organize**. Each host can have one folder, one group and several tags. Filtering by folder includes its descendants. Inventory folders are independent of remote directories.

Use **SSH** or **SFTP** on a card or row to connect without leaving the inventory. SSH terminals require an administrator and a trusted host. Select one or more hosts to reveal **Run command**. Select all applies to the current page. Selections persist across pages and filters, so check the list of target hosts in the dialog before running a command.

## Use it from an AI (MCP)

Create a token under **MCP tokens**, then point any MCP client at `http://localhost:8080/mcp`:

```bash
claude mcp add --transport http opsgate http://localhost:8080/mcp --header "Authorization: Bearer ogt_YOUR_TOKEN"
```

Read-only commands run at once; anything that needs `sudo` (or a change on a restricted host) waits in **Approvals** until you approve it. You can keep everything local, or publish it over HTTPS (nginx, Apache, Caddy: port 443 or your choice). See **[docs/mcp.md](docs/mcp.md)**.

## Files and AI assistant

- **Files**: on a host's page, the **Files** tab browses folders over SFTP, previews small text files, downloads and uploads (up to 100 MiB), creates folders and renames. Replacing an existing file, deleting (folders too, with everything inside) and any change on a restricted host wait in **Approvals**; the content of a file waiting for approval (up to 50 MiB) is stored encrypted and erased as soon as the request is decided. Replacements are atomic. Everything is in the audit log.
- **AI Assistant**: chat with your own model (Anthropic, or any OpenAI-compatible endpoint such as OpenAI, Ollama or LM Studio). The answer streams in as it is written. An admin sets the provider and key under **AI Assistant** (the key is stored encrypted, never shown again, and can be removed). Conversations are saved on the server, encrypted, and only their owner can see them. The chat uses the same tools, policy and approvals as the MCP server, limited to your access level; command output is passed to the model as untrusted data. Behind Apache or another proxy, turn response buffering off for `/api/chat` so the text streams.

## Docker and Kubernetes

The **Containers** page remembers **Hide exited** for Docker and **Hide finished** for Kubernetes separately in your browser. The filters hide exited or dead containers and succeeded or failed pods. Search by name or image, then narrow the results by host, Compose stack and state, or by cluster, namespace, node and state. Pods of every connected cluster are listed together. A host or cluster that stops answering keeps its last known workloads on the page, marked as such. Each card opens searchable logs and a **Stats** panel with optional refresh every 15 seconds.

### Docker

OpsGate discovers containers, Compose projects, images and volumes through its [agent](docs/monitoring.md#containers), where it is installed with that permission, or over SSH, where the SSH user needs Docker access. The agent is faster and needs no SSH credential. Stats include CPU, memory, network traffic, disk I/O and process count. Administrators can open an interactive shell on trusted hosts. Administrators start, stop, restart and kill containers directly from the card. **Kill** sends SIGKILL to a container that does not stop. Through MCP or the assistant, stop and restart follow the host profile and kill always waits in **Approvals**. Card actions use the displayed container's ID.

### Kubernetes

Under **Kubernetes**, add a kubeconfig with an embedded token or client certificate and CA data. It is encrypted at rest. External files and authentication plugins are unsupported. New and existing clusters default to read-only. The MCP overview always remains read-only.

- The overview lists namespaces and up to 500 pods. Nodes appear when the account can list them. Pod details need `get` on pods, logs need `get` on `pods/log`, and CPU and memory require `get` on pods in the [Metrics API](https://kubernetes.io/docs/tasks/debug/debug-cluster/resource-metrics-pipeline/). Select a container on multi-container pods to open its shell or current and previous logs.
- In **Cluster settings**, an administrator can select **Enable pod shells, restarts and force delete**. The Kubernetes account also needs the corresponding permissions in the intended namespaces. Interactive access uses [WebSocket exec](https://kubernetes.io/blog/2024/08/20/websockets-transition/) on `pods/exec` (GET, with create permission where required by the server). Restarts require `create` on `pods/eviction`; force delete requires `delete` on `pods`.
- **Restart** replaces the entire pod. OpsGate first checks cluster settings, the pod UID and the controller before requesting an [eviction](https://kubernetes.io/docs/concepts/scheduling-eviction/api-eviction/). The cluster can refuse the request. Replacement is handled by the ReplicaSet, StatefulSet, DaemonSet or ReplicationController. Standalone pods and Jobs are excluded.
- **Force delete** removes a pod that hangs, including one stuck in `Terminating`, with no grace period and no disruption budget. If its node is unreachable the old containers may still be running there, so take care with StatefulSets.

Interactive shells require `/bin/sh` or `/bin/bash` in the image. Commands typed inside a shell do not pass through command approvals. OpsGate records session openings and closings without logging keystrokes.

### Proxmox

Under **Proxmox**, click **Add server**, enter the node address and the root password **once**: OpsGate logs in over SSH, creates a read-only user and a separate operations user with their API tokens (fixed commands, nothing you type reaches the shell), encrypts the tokens and forgets the password. No agent is installed. Prefer to do it yourself? Choose **Enter API tokens instead** and paste tokens you created. In both cases: The monitoring token has only the `PVEAuditor` role. The separate **operations token** enables start, shutdown, reboot, forced stop and snapshot; without it the server is read-only. Guest changes wait in **Approvals** for human review.

- Switch between **Guests**, **Nodes** and **Storage**. With multiple servers, **Clusters** compares reachable clusters and shows connection errors. Select one server for **ISO & templates** and **Backups**. Only opening a file section loads its inventory. The server and section are part of the URL.
- **Stats** shows CPU, memory, network and disk history for a node or guest. The overview uses online nodes for CPU and memory totals. Refresh manually or choose 30 seconds, one minute or five minutes. Automatic refresh pauses while the page is hidden or a dialog is open and skips file sections.
- **Console** opens VNC for administrators on running guests with operations enabled. Use the lower-right corner or its arrow keys to resize. Double-click the title to maximize or restore, or use fullscreen on supported browsers. **Actual size** and **Fit to window** adjust the local display. Closing the window, including by clicking outside it, ends the connection. The same window controls are available for SSH and container shells.

Tokens are encrypted at rest. The TLS certificate (normally self-signed) is pinned by SHA-256 fingerprint. With automatic setup OpsGate checks that the certificate on port 8006 is one of the node's own, read over the SSH session; with manual tokens you can paste the fingerprint, or OpsGate pins the one it sees first. Before running an approved action, OpsGate checks the guest still has the same ID, type and name.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | set by compose | PostgreSQL connection string |
| `OPSGATE_ADMIN_EMAIL` | `admin@opsgate.local` | First admin, created only when there are no users |
| `OPSGATE_ADMIN_PASSWORD` | unset | If not set, the first visitor creates the administrator in the web UI |
| `OPSGATE_SECRET_KEY` | generated in `/data/secret.key` | Base64, ≥ 32 bytes. Encrypts stored credentials and signs sessions |
| `OPSGATE_SESSION_HOURS` | `12` | Session lifetime |
| `OPSGATE_BIND` / `OPSGATE_PORT` | `0.0.0.0` / `8080` | Published address (compose, in `.env`). Set `127.0.0.1` when a reverse proxy on the same machine serves it |
| `OPSGATE_TRUST_PROXY` | `false` | Trust `X-Forwarded-For/Proto` (only behind your own reverse proxy) |

## Security notes

- Credentials (SSH keys, passwords) are encrypted at rest with AES-256-GCM. **Back up the `data` volume**: losing `secret.key` means losing access to the stored credentials.
- Every login (also failed ones) and every change is written to an append-only audit log in PostgreSQL.
- MCP tokens are stored as hashes, have a level (`read` / `exec` / `privileged`) and can be revoked; root commands always need a person's approval, and the sudo password you type is never stored.
- Sessions are HttpOnly cookies; login is rate-limited per IP. Serve OpsGate over HTTPS if it is reachable beyond localhost.

## Help and bugs

Open an [issue](https://github.com/FMDigitech/Opsgate/issues) with the version and the logs (`cd /opt/opsgate && docker compose logs --tail 100 opsgate`), without passwords, tokens or public addresses. Security problems go through [SECURITY.md](SECURITY.md) instead.

To remove OpsGate **and all its data**: `cd /opt/opsgate && docker compose --profile updater down -v`, then delete the folder.

## Development

```bash
# backend (needs a PostgreSQL; integration tests are skipped without DATABASE_URL,
# and create/drop their own temporary schema in the database it points to)
DATABASE_URL=postgres://postgres:test@localhost:5432/opsgate_test?sslmode=disable go test ./...

# frontend
cd web && npm ci && npm run build   # static export in web/out, served by the Go binary
npx playwright install chromium
npm run test:ui  # local browser tests against synthetic data and a local VNC fixture
cd ..
DATABASE_URL=... go run ./cmd/opsgate
```

## License

Apache 2.0
