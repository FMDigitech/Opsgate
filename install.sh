#!/bin/sh
# OpsGate installer and upgrader for Linux:
#   curl -fsSL https://github.com/FMDigitech/Opsgate/releases/latest/download/install.sh | sudo sh
# Optional: OPSGATE_PORT, OPSGATE_BIND (first install only), OPSGATE_DIR (default /opt/opsgate).
set -eu

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

# Everything runs from main, called on the last line: a half-downloaded script does nothing.
main() {
  version=${OPSGATE_VERSION:-@VERSION@} # stamped by the release workflow
  dir=${OPSGATE_DIR:-/opt/opsgate}
  project=${COMPOSE_PROJECT_NAME:-opsgate}
  base=${OPSGATE_BASE_URL:-https://github.com/FMDigitech/Opsgate/releases/download/v$version}
  port=${OPSGATE_PORT:-8080}

  printf '%s' "$version" | grep -Eqx '[0-9]+\.[0-9]+\.[0-9]+' || die "no version: run the install.sh attached to a release"
  [ "$(uname -s)" = Linux ] || die "this installer is for Linux; elsewhere use docker compose (see README)"
  case $(uname -m) in x86_64 | amd64 | aarch64 | arm64) ;; *) die "unsupported CPU: $(uname -m) (amd64 and arm64 only)" ;; esac
  [ "$(id -u)" = 0 ] || die "run as root:  curl -fsSL <url> | sudo sh"
  command -v curl >/dev/null || die "curl is required"

  if ! command -v docker >/dev/null; then
    say "Docker not found: installing it with https://get.docker.com"
    curl -fsSL https://get.docker.com | sh
    command -v docker >/dev/null || die "Docker installation failed: install it by hand and run this again"
  fi
  if ! docker info >/dev/null 2>&1; then
    if command -v systemctl >/dev/null; then systemctl enable --now docker; fi
    docker info >/dev/null 2>&1 || die "the Docker daemon is not running"
  fi
  docker compose version >/dev/null 2>&1 || die "Docker Compose v2 is missing (package docker-compose-plugin)"

  if [ -f "$dir/.env" ]; then
    old=$(sed -n 's/^OPSGATE_VERSION=//p' "$dir/.env")
    newest=$(printf '%s\n%s\n' "$old" "$version" | sort -t. -k1,1n -k2,2n -k3,3n | tail -n1)
    [ "$newest" = "$version" ] || die "OpsGate $old is installed: downgrading to $version is not supported"
    say "Updating OpsGate $old -> $version in $dir"
  else
    # A new random password would not open an existing database.
    ! docker volume inspect "${project}_db18" >/dev/null 2>&1 ||
      die "an OpsGate database already exists (volume ${project}_db18) but $dir/.env is missing: restore that file"
    if command -v ss >/dev/null && [ -n "$(ss -ltnH "sport = :$port" 2>/dev/null)" ]; then
      die "port $port is in use: run again with OPSGATE_PORT=<free port>"
    fi
    free=$(df -Pk /var/lib | awk 'NR == 2 { print $4 }')
    [ "$free" -ge 2000000 ] || die "less than 2 GB free on /var/lib"
    say "Installing OpsGate $version in $dir"
  fi

  mkdir -p "$dir/docker"
  cd "$dir"
  curl -fsSL "$base/docker-compose.yml" -o docker-compose.yml.new || die "cannot download from $base"
  curl -fsSL "$base/updater.sh" -o docker/updater.sh.new || die "cannot download from $base"
  mv docker-compose.yml.new docker-compose.yml
  mv docker/updater.sh.new docker/updater.sh

  if [ -f .env ]; then
    if docker compose ps --status running -q db 2>/dev/null | grep -q .; then
      say "Saving the database to $dir/backups"
      (umask 077 && mkdir -p backups && docker compose exec -T db pg_dump -U opsgate opsgate >"backups/pre-$version-$(date +%Y%m%d%H%M%S).sql")
    fi
    sed "s/^OPSGATE_VERSION=.*/OPSGATE_VERSION=$version/" .env >.env.tmp
    cat .env.tmp >.env
    rm .env.tmp
  else
    password=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
    (umask 077 && cat >.env <<EOF
COMPOSE_PROJECT_NAME=$project
COMPOSE_PROFILES=updater
OPSGATE_VERSION=$version
POSTGRES_PASSWORD=$password
OPSGATE_PORT=$port
OPSGATE_BIND=${OPSGATE_BIND:-0.0.0.0}
EOF
    )
  fi

  say "Downloading images"
  docker compose pull
  say "Starting"
  docker compose up -d --wait --wait-timeout 180 || die "OpsGate did not start: cd $dir && docker compose logs"
  docker compose restart updater >/dev/null 2>&1 || true # loads a new updater.sh

  port=$(sed -n 's/^OPSGATE_PORT=//p' .env)
  ip=$(hostname -I 2>/dev/null | awk '{ print $1 }')
  say "OpsGate $version is running: http://${ip:-<server address>}:${port:-8080}"
  cat <<EOF

  New install: open that address NOW and create the administrator account.
  Until you do, anyone who can reach it can create it.
  Traffic is plain HTTP: put HTTPS in front before using it outside a trusted network.
  Files are in $dir. Back up its .env and the ${project}_data and ${project}_db18 volumes.
EOF
}

main "$@"
