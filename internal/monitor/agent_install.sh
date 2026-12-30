#!/bin/sh
# OpsGate agent installer. Usage: sh -s -- <opsgate-url> <token> [containers] | sh -s -- uninstall
# The agent only reads the state of this machine and sends it to OpsGate: it opens no port and runs nothing it is told to.
# With "containers", and only then, OpsGate can also list, start, stop, restart and kill the Docker containers of this
# machine, read their logs and open a shell in them. Install again without it to take that back.
# OpsGate can offer it a newer version of itself; it takes only one signed with the release key of the project.
set -eu

die() { echo "opsgate-agent: $*" >&2; exit 1; }

main() {
  [ "$(id -u)" = 0 ] || die "run this as root (sudo)"
  if [ "${1:-}" = uninstall ]; then
    systemctl disable --now opsgate-agent.service 2>/dev/null || true
    rm -rf /etc/opsgate-agent /usr/local/lib/opsgate-agent /etc/systemd/system/opsgate-agent.service
    systemctl daemon-reload
    echo "OpsGate agent removed."
    return
  fi
  containers=false
  if [ $# -eq 3 ] && [ "$3" = containers ]; then containers=true; else [ $# -eq 2 ] || die "usage: <opsgate-url> <token> [containers]"; fi
  case "$1$2" in *[!]A-Za-z0-9:/._~[-]*) die "unexpected characters in the URL or token" ;; esac
  command -v curl >/dev/null 2>&1 || die "curl is required"
  [ -d /run/systemd/system ] || die "systemd is required"
  case "$(uname -s)-$(uname -m)" in
    Linux-x86_64) arch=amd64 ;;
    Linux-aarch64) arch=arm64 ;;
    *) die "no agent for $(uname -s) $(uname -m)" ;;
  esac

  dir=/usr/local/lib/opsgate-agent
  mkdir -p "$dir"
  new=$dir/.opsgate-agent.new
  curl -fsS --max-time 600 -o "$new" "$1/api/agent/binary/$arch" || die "could not download the agent from $1"
  chmod 755 "$new"
  "$new" version >/dev/null || die "the downloaded agent does not run on this machine"
  mv -f "$new" "$dir/opsgate-agent" # a running agent keeps its old copy until the restart

  umask 077
  mkdir -p /etc/opsgate-agent
  printf '{"url": "%s", "token": "%s", "containers": %s}\n' "$1" "$2" "$containers" > /etc/opsgate-agent/config.json

  # ReadWritePaths is the folder where an update replaces the program, and nothing else.
  # RAWIO and SYS_ADMIN are what smartctl needs to ask SATA and NVMe disks for their health.
  cat > /etc/systemd/system/opsgate-agent.service <<'UNIT'
[Unit]
Description=OpsGate monitoring agent
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/lib/opsgate-agent/opsgate-agent
Restart=always
RestartSec=10
NoNewPrivileges=yes
ProtectSystem=full
ReadWritePaths=/usr/local/lib/opsgate-agent
ProtectHome=read-only
CapabilityBoundingSet=CAP_DAC_READ_SEARCH CAP_SYS_PTRACE CAP_SYS_RAWIO CAP_SYS_ADMIN

[Install]
WantedBy=multi-user.target
UNIT
  chmod 644 /etc/systemd/system/opsgate-agent.service

  "$dir/opsgate-agent" once || die "OpsGate did not accept the first report: check the address and the token"
  systemctl daemon-reload
  systemctl enable opsgate-agent.service >/dev/null 2>&1
  systemctl restart opsgate-agent.service
  echo "OpsGate agent installed: this machine now reports to $1"
  [ "$containers" = false ] || echo "OpsGate can manage the Docker containers of this machine."
  command -v smartctl >/dev/null 2>&1 || echo "Optional: install smartmontools to follow the health of the disks."
}

main "$@" # last line: an interrupted download runs nothing
