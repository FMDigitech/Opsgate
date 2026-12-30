# Changelog

Versions follow [Semantic Versioning](https://semver.org). While the version starts with `0.`, a minor release may change behaviour; it will be written here.

## 0.1.0

First public release. It is an early version: try it on servers you can afford to lose access to, and please [report what breaks](https://github.com/FMDigitech/Opsgate/issues).

### Included

- **Hosts over SSH**: inventory with folders, groups and tags, encrypted credentials, host-key pinning, parallel commands with a safety policy, web terminal, files over SFTP.
- **MCP server** for AI assistants, with token levels, OAuth and a human approval queue. A built-in assistant works with Anthropic or any OpenAI-compatible endpoint.
- **Docker and Kubernetes**: containers, stacks, pods, logs, statistics, shells and actions. Docker works over SSH or, faster, through the agent.
- **Proxmox**: guests, nodes, storage, VNC console, snapshots, and creating and editing VMs and containers.
- **Backups** of PostgreSQL, MySQL/MariaDB, Docker volumes and folders to local, SFTP or S3 storage, encrypted, with an automatic restore test.
- **Monitoring** with a Linux agent, SNMP and Prometheus `node_exporter`; service discovery, levels, databases, and alerts by email, webhook, Slack, Discord, Telegram and ntfy.
- **Users**: three roles, Active Directory / LDAP sign-in (Kerberos when the domain controller has no certificate), limits per directory group on folders and sections.
- **Installer and updates** from the web UI, going back to the previous image when the new one does not start.

### Known limits

- Tested mostly in containers and small labs. Not yet proven: S3 and MySQL/MariaDB backups against real servers, real SNMP devices, RAID/ZFS/SMART checks on real hardware, the agent behind an HTTPS reverse proxy, sign-in of a person on a Windows Active Directory through Kerberos.
- The latest Proxmox editing options (moving disks, mount points, extra network cards on containers) have only been tested against a simulated server.
- The agent needs Linux with systemd, on amd64 or arm64. SNMPv3 is not supported.
- Kubeconfig files need an embedded token or client certificate: login plugins (EKS, GKE, OIDC) are not supported.
- An automatic rollback restores the image, not the database. The dump taken before the update stays in `/opt/opsgate/backups`.
