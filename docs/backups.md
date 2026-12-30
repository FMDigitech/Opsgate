# Backups & Verified Restores

OpsGate runs encrypted backups over SSH to **Local**, **SFTP**, or **S3-compatible** storage, and verifies that backups actually restore inside isolated Docker containers on an independent schedule.

## Prerequisites

- **Source host**: registered in **Hosts** with a working SSH credential. For PostgreSQL/MySQL inside Docker or Docker volumes, the SSH user needs permission to run `docker`.
- **Verification host** *(optional, required for automated restore verification)*: any SSH host in **Hosts** where the SSH user can run `docker`. It can be a dedicated test machine or an existing Docker host. Verification containers always run with `--network none` and are removed automatically when done.

## Setup in 3 steps

### 1. Add a storage target (**Backups → Add target**)

- **Local**: relative path stored under OpsGate's data directory (`/data/backups/<path>`), or an absolute path mounted into the container (e.g. `/mnt/backups`).
- **SFTP host**: pick an existing inventory host and a remote directory (e.g. `/var/backups/opsgate`). Reuses the host's encrypted SSH credential and pinned host key.
- **S3-compatible**: endpoint URL, region, bucket, optional prefix, access key and secret key (encrypted at rest). Works with AWS S3, MinIO, Cloudflare R2, Garage and Backblaze B2.

Use **Test** in the **Targets** tab to confirm write access before scheduling jobs.

### 2. Create a backup job (**Backups → New job**)

- **Source**:
  - **PostgreSQL** (`pg_dump --no-owner --no-acl`) or **MySQL / MariaDB** (`mysqldump` / `mariadb-dump`): set **Docker container** if the DB runs in Docker, or leave it empty if the dump tool runs directly on the host. Database passwords are encrypted at rest and sent over SSH `stdin`, never in command arguments or logs.
  - **Docker volume**: streams a `tar.gz` archive using a read-only ephemeral container (`alpine:3.20` by default).
  - **Directory**: streams `tar -czf -` of any absolute path on the host.
- **Schedule, retention & encryption**:
  - Standard 5-field cron in UTC (e.g. `0 2 * * *` = daily at 02:00 UTC) or leave empty for manual runs.
  - **Keep last N backups**: older successful archives are automatically deleted from the destination and marked `pruned`.
  - **Encrypt archive (AES-256-GCM)**: enabled by default (`OGBK1` chunked authenticated encryption derived from OpsGate's master key). **Keep `/data/secret.key` (or `OPSGATE_SECRET_KEY`) backed up** — without it, encrypted archives cannot be decrypted.
- **Independent restore verification**:
  - Enable **Verify restores automatically** and pick a **Dedicated Docker verify host**.
  - Set a **Verification schedule** independent of the backup schedule (e.g. daily backups at `0 2 * * *`, weekly restore verification Sunday at `0 4 * * 0`).
  - Optionally customize the Docker image and integrity check (custom SQL query for databases, or minimum file count / required relative path for volumes and directories).

### 3. Run and inspect reports

Click **Backup** on a job to take an immediate snapshot, then **Verify** (or **Verify restore** on any run in the **Backups** tab). Open **Verifications → Report** to inspect the three stages:

1. **Decrypt & SHA-256**: confirms archive decryption and bit-for-bit integrity against the digest recorded at backup time.
2. **Isolated restore**: restores SQL or extracts the tarball inside a throwaway `--network none` container.
3. **Integrity check**: runs the SQL check query or verifies extracted file count and required path.

## Permissions & MCP tools

- **Admin**: create, edit, test and delete targets and jobs; run backups and verifications.
- **Operator**: view everything; trigger manual backups and restore verifications.
- **Read-only**: view jobs, runs and verification reports.
- **MCP tools**: `list_backup_jobs`, `list_backups`, `get_backup_verifications` (`read` level); `run_backup`, `verify_backup` (`exec` level).
