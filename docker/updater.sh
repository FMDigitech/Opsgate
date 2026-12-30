#!/bin/sh
# Runs in the "updater" container: the only one with the Docker socket (root on the host), with no network.
# OpsGate asks for an update by writing a version number to $DATA/update-request. Nothing else is accepted,
# and only a newer version, so a compromised OpsGate cannot choose the image or roll back to an old one.
#
# shortcut: only the image changes. A release that needs a new docker-compose.yml must be installed by
# rerunning install.sh; automate it when the first such release appears.
set -u
DATA=${DATA:-/data}
PROJECT=${PROJECT:-/project}
cd "$PROJECT" || exit 1

current() { sed -n 's/^OPSGATE_VERSION=//p' .env; }

is_newer() { # is_newer NEW OLD
  [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -t. -k1,1n -k2,2n -k3,3n | tail -n1)" = "$1" ]
}

set_version() { # set_version X
  if grep -q '^OPSGATE_VERSION=' .env; then
    sed "s/^OPSGATE_VERSION=.*/OPSGATE_VERSION=$1/" .env >.env.tmp && cat .env.tmp >.env && rm .env.tmp
  else
    echo "OPSGATE_VERSION=$1" >>.env
  fi
}

update() {
  new=$1 old=$(current)
  is_newer "$new" "$old" || { echo "$new is not newer than $old"; return 1; }
  OPSGATE_VERSION=$new docker compose pull opsgate || return 1
  # Migrations only go forward: keep a copy of the database from before them.
  (umask 077 && mkdir -p backups && docker compose exec -T db pg_dump -U opsgate opsgate >"backups/pre-$new-$(date +%Y%m%d%H%M%S).sql") || return 1
  set_version "$new" || return 1
  docker compose up -d --no-deps --wait --wait-timeout 180 opsgate && return 0
  # The new version did not become healthy: put the old one back (its image is still local).
  # shortcut: only the image is rolled back, not the database; if the new migrations broke the old
  # version too, restore backups/pre-$new-*.sql by hand. Automate when a release changes the schema incompatibly.
  echo "$new did not start: rolling back to $old"
  set_version "$old" && docker compose up -d --no-deps --wait --wait-timeout 180 opsgate
  return 1
}

run_once() {
  # $DATA is writable by OpsGate: never write through a link it may have planted there.
  [ -h "$DATA/updater.alive" ] && rm -f "$DATA/updater.alive"
  touch "$DATA/updater.alive"
  [ -f "$DATA/update-request" ] || return 0
  version=$(head -n1 "$DATA/update-request")
  rm -f "$DATA/update-request" "$DATA/update-error"
  if ! printf '%s' "$version" | grep -Eqx '[0-9]+\.[0-9]+\.[0-9]+'; then
    echo "ignored a malformed update request"
  elif update "$version"; then
    echo "updated to $version"
  else
    rm -f "$DATA/update-error"
    (set -C && echo "update to $version failed: see 'docker compose logs updater'" >"$DATA/update-error")
  fi
}

if [ "${1:-}" = --once ]; then run_once; exit; fi
trap 'exit 0' TERM
while :; do
  run_once
  sleep 5
done
