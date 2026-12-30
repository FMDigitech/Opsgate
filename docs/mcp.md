# Connecting an AI to OpsGate (MCP)

OpsGate is an [MCP](https://modelcontextprotocol.io) server: an AI assistant (Claude, or any MCP client) can list your servers, run commands and read logs through OpsGate. **The backend decides what is allowed, not the model**: every call goes through the same safety policy, approval queue and audit log as the web UI.

You choose how the AI reaches OpsGate:

| | Where the MCP endpoint lives | Good for |
|---|---|---|
| **[A. Local only](#a-local-only-nothing-exposed)** | `http://localhost:8080/mcp` (nothing exposed) | Claude Code, Cursor, desktop clients running on the same machine or LAN |
| **[B. HTTPS on port 443](#b-publish-it-over-https)** | `https://opsgate.example.com/mcp` behind nginx, Apache or Caddy | Clients that call your server from the internet (e.g. web-based assistants), or use from anywhere |

Both options use the same endpoint and the same tokens; the only difference is whether OpsGate is reachable from outside.

> **What leaves your network.** With option A the OpsGate server stays local, but whatever the AI reads (command output, logs, host names) becomes part of the conversation with the AI provider. Only a local model (Ollama, LM Studio) keeps everything on your side.

## How it works

1. In the web UI open **MCP tokens** and create a token. Pick a **level**:
   - `read`: inventory and read-only commands.
   - `exec`: also changes. On *trusted* hosts they run immediately; on *restricted* hosts they wait for approval.
   - `privileged`: the AI may also *ask* for root (`sudo`). A person always approves it.
2. Give the token to the client. It is shown only once; only its hash is stored. Revoke it any time.
3. Commands are classified by the policy: `rm`, `dd`, `mkfs`, `shutdown` and similar are **always refused**, whatever the level.
4. When a command needs approval the AI gets `pending_approval` and an `approval_id` (it must not retry). You approve or deny it in **Approvals**; for `sudo` you type the sudo password there. The password is used for that run only and never stored or logged. The AI then polls `get_job`.
5. Everything (calls, approvals, results) is in the **Audit log**.

Approvals expire after 1 hour. A token of a read-only user can never run anything, whatever its level.

### Tools

| Tool | What it does |
|---|---|
| `list_hosts` | Servers, groups, tags, profile |
| `check_command` | Dry run: how a command would be handled |
| `run_command`, `run_on_hosts` | Run a command on one or many hosts (parallel) |
| `host_stats` | Uptime, memory, disk of a host |
| `get_job`, `list_pending_approvals` | State of approval requests and their result |
| `get_logs` | Recent commands and output of a host |
| `list_dir`, `read_file` | Browse a directory / read a small text file over SFTP (read level) |
| `write_file`, `make_dir`, `rename_path` | Create a new file or folder, rename (exec level; rename never replaces; on restricted hosts they wait for approval) |
| `write_file` with `overwrite` | Replace an existing file: always waits for approval (privileged level), written atomically |
| `delete_path` | Delete a file or folder (`recursive` for non-empty folders): always waits for approval (privileged level) |
| `list_containers`, `container_logs` | Docker containers, stacks, images and volumes on every host (or one), and a container's last log lines (read level) |
| `container_action` | `start` (exec level; restricted hosts wait for approval); `stop` and `restart` always wait for approval (privileged level) |
| `k8s_overview` | Kubernetes, read-only: without arguments lists the registered clusters, with `cluster` shows nodes, namespaces and pods |
| `pve_overview` | Proxmox VE, read-only: without arguments lists the registered servers, with `server` shows nodes, VMs, LXC containers and storage with status and usage (read level) |
| `pve_media` | Proxmox: ISO images and container templates available on the storages (read level) |
| `pve_networks` | Proxmox: bridges of every node and SDN networks a network card can use (read level) |
| `pve_guest_config` | Proxmox: current configuration of a VM/container (`vmid`): CPU, RAM, swap, machine, BIOS, tags and every network card (read level) |
| `pve_stats` | Proxmox: history (hour, day, week, month, year) of CPU, memory, network and disk of a VM/container (`vmid`) or of a node (`node`) (read level) |
| `pve_backups` | Proxmox: backup files on the storages, newest first (read level) |
| `pve_action` | `start`, `shutdown`, `reboot`, `backup` (exec level) and `stop` (forced), `snapshot`, `clone`, `config` (vCPUs, RAM, name, network card, CPU type and flags, swap, start at boot, tags, description, protection, DNS, hotplug, startup order; `extra_disks` and `extra_nics` add disks and cards to a VM; `remove` takes a disk or card away — a disk is only detached, Proxmox keeps it as an unused disk — or clears a setting such as `tags`), `delete` (privileged level; delete needs `confirm` = the exact name and a stopped guest): every action always waits for approval |
| `pve_create` | Proxmox: create a VM or an LXC container with network (bridge, VLAN, card model, static IP), machine type, UEFI/TPM (EFI and TPM state on a storage of your choice), disks on scsi, virtio, sata or ide, CPU model and flags, watchdog, random number generator, guest agent, nesting and start options (privileged level); always waits for approval |
| `audit_recent` | Recent audit log entries |

`pve_overview` with `server: "all"` returns every registered cluster in one answer; one that does not respond carries its `error`.

## A. Local only (nothing exposed)

For this option set `OPSGATE_BIND=127.0.0.1` in `.env` (compose publishes on all interfaces by default), so nothing is reachable from outside the machine. Create a token in the UI, then:

**Claude Code** (tested):

```bash
claude mcp add --transport http opsgate http://localhost:8080/mcp \
  --header "Authorization: Bearer ogt_YOUR_TOKEN"
```

**Other clients** that support HTTP MCP servers with custom headers (Cursor, VS Code, ...): use the URL `http://localhost:8080/mcp` and the header `Authorization: Bearer ogt_YOUR_TOKEN`. The exact JSON differs per client, for example in Cursor:

```json
{ "mcpServers": { "opsgate": { "url": "http://localhost:8080/mcp", "headers": { "Authorization": "Bearer ogt_YOUR_TOKEN" } } } }
```

**Clients that only speak stdio** (such as Claude Desktop's config file) can use the [`mcp-remote`](https://www.npmjs.com/package/mcp-remote) bridge. With the header form below it is from its README; the OAuth form (no `--header`, a browser opens once for consent) was tested with OpsGate and works:

```json
{ "mcpServers": { "opsgate": {
  "command": "npx",
  "args": ["-y", "mcp-remote", "http://localhost:8080/mcp", "--header", "Authorization:${OPSGATE_AUTH}"],
  "env": { "OPSGATE_AUTH": "Bearer ogt_YOUR_TOKEN" }
} } }
```

To use it from another machine on your LAN, leave the default bind and prefer option B, or a VPN such as WireGuard or Tailscale, so the token does not travel in clear text.

Quick check from a terminal:

```bash
curl -s http://localhost:8080/mcp -H "Authorization: Bearer ogt_YOUR_TOKEN" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

## B. Publish it over HTTPS

Put a reverse proxy in front of OpsGate and expose **port 443** (or any port you prefer; the MCP URL is then `https://your.domain[:port]/mcp`). Keep OpsGate itself on `127.0.0.1:8080`: only the proxy should be public.

### Before you start

- A domain name pointing to the server, and ports 80 (certificate issuance and redirect) and 443 open in the firewall.
- A certificate, for example from [Let's Encrypt](https://letsencrypt.org) (`certbot`) or your own CA. The examples use the certbot paths.
- In `.env` next to `docker-compose.yml`:

  ```bash
  OPSGATE_TRUST_PROXY=true
  ```

  Then `docker compose up -d`. This makes OpsGate trust `X-Forwarded-For` / `X-Forwarded-Proto` (real client IP in the audit log, `Secure` cookies). **Set it only when a proxy you control is in front**: otherwise anyone could forge their IP.

Every proxy must: pass the original `Host` header (OpsGate rejects cross-origin writes otherwise), pass the client IP, allow **WebSocket** upgrades (the web terminal), not buffer responses, and allow long reads (commands can run up to 10 minutes).

### nginx

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name opsgate.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl;
    http2 on;
    server_name opsgate.example.com;

    ssl_certificate     /etc/letsencrypt/live/opsgate.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/opsgate.example.com/privkey.pem;
    ssl_protocols       TLSv1.2 TLSv1.3;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host              $http_host;  # keeps the port when you do not use 443
        proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade           $http_upgrade;
        proxy_set_header Connection        $connection_upgrade;
        proxy_buffering    off;
        proxy_read_timeout 660s;
    }
}
```

Save it as `/etc/nginx/conf.d/opsgate.conf`, then `nginx -t && systemctl reload nginx`.

### Apache

Enable the modules once: `a2enmod ssl proxy proxy_http proxy_wstunnel rewrite headers`.

```apache
<VirtualHost *:80>
    ServerName opsgate.example.com
    Redirect permanent / https://opsgate.example.com/
</VirtualHost>

<VirtualHost *:443>
    ServerName opsgate.example.com

    SSLEngine on
    SSLCertificateFile    /etc/letsencrypt/live/opsgate.example.com/fullchain.pem
    SSLCertificateKeyFile /etc/letsencrypt/live/opsgate.example.com/privkey.pem

    ProxyPreserveHost On
    RequestHeader set X-Forwarded-Proto "https"

    # web terminal (WebSocket)
    RewriteEngine On
    RewriteCond %{HTTP:Upgrade} =websocket [NC]
    RewriteRule ^/api/(.*)$ ws://127.0.0.1:8080/api/$1 [P,L]

    ProxyPass        / http://127.0.0.1:8080/ timeout=660
    ProxyPassReverse / http://127.0.0.1:8080/
</VirtualHost>
```

Then `apachectl configtest && systemctl reload apache2` (or `httpd`). Apache adds `X-Forwarded-For` by itself.

### Caddy (automatic certificates)

```caddyfile
opsgate.example.com {
    reverse_proxy 127.0.0.1:8080 {
        flush_interval -1
    }
}
```

Caddy gets and renews the certificate on its own and handles WebSocket without extra settings.

### Other ways

Any proxy that meets the list above works (Traefik, HAProxy, a cloud load balancer). Tunnels such as Cloudflare Tunnel or Tailscale Funnel also work and need no open port, but they make OpsGate publicly reachable just the same: follow the checklist below.

### Connect a client

- **Claude Code and similar:** same as option A, with `https://opsgate.example.com/mcp` as URL.
- **Claude.ai (web) and ChatGPT:** both use OAuth, which OpsGate implements (discovery, dynamic client registration, PKCE). Add a custom connector with just the URL `https://opsgate.example.com/mcp` and leave any client ID/secret fields empty. Your browser opens OpsGate: sign in, choose the access level (read / execute / privileged) and click Allow. Revoke it any time from the *MCP tokens* page. Not tested against Claude.ai or ChatGPT themselves (they need a public URL); tested with the `mcp-remote` OAuth client. Set `OPSGATE_TRUST_PROXY=true`, otherwise OpsGate advertises `http://` URLs in its OAuth metadata.

### Security checklist for an exposed instance

- HTTPS only; never expose port 8080 directly.
- Use the **lowest token level** that does the job, one token per client, and revoke tokens you no longer use.
- Use the `restricted` profile for hosts the AI should not change on its own, and a non-privileged SSH user on every host. The command policy is a safety net, not a sandbox.
- Anyone with a valid token can drive the AI-facing tools within its level, so treat tokens like passwords. Consider restricting `/mcp` by source IP at the proxy if your client has a fixed address.
- Rate-limit at the proxy if you like (nginx `limit_req`, Apache `mod_evasive`). OpsGate sets no artificial request quota on MCP, by design; protection comes from approvals.
- Keep the admin password strong: the web UI is on the same address.
- Check the **Audit log** regularly: every MCP call, approval and token event is there.
