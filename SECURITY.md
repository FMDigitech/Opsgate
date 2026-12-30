# Security policy

OpsGate runs commands on your servers and stores their credentials, so security reports come first.

## Reporting a vulnerability

Please **do not open a public issue**. Use [Report a vulnerability](https://github.com/FMDigitech/Opsgate/security/advisories/new), which only the maintainers can read. Include the version, the steps to reproduce it and what an attacker gains. Remove real addresses, tokens and passwords.

## Supported versions

Only the latest release gets fixes.

## What to know before exposing it

- Create the administrator account right after the installation: until then, anyone who reaches the page can.
- Put HTTPS in front of it ([how](docs/mcp.md)). Without it, passwords and tokens travel in clear.
- The command policy is a safety net against mistakes, not a sandbox: an administrator, or a token allowed to change a trusted host, can do whatever the SSH user can.
- The optional `updater` container holds the Docker socket, which means root on that machine. The README explains how to go without it.
- Back up `/opt/opsgate/.env` and the `data` volume, which holds the encryption key, and keep them private.
