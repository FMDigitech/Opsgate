#!/bin/sh
# Checks what updater.sh accepts, with a fake docker that only records its calls.
set -eu
script=$(cd "$(dirname "$0")" && pwd)/updater.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin" "$tmp/data" "$tmp/project"
cat >"$tmp/bin/docker" <<'EOF'
#!/bin/sh
echo "$*" >>"$CALLS"
[ "$2" = pull ] && [ -n "${FAIL_PULL:-}" ] && exit 1
[ "$2" = up ] && [ -n "${FAIL_UP:-}" ] && grep -q "^OPSGATE_VERSION=$FAIL_UP\$" .env && exit 1
echo dump
EOF
chmod +x "$tmp/bin/docker"
export CALLS="$tmp/calls" PATH="$tmp/bin:$PATH" DATA="$tmp/data" PROJECT="$tmp/project"

fail() { echo "FAIL: $*" >&2; exit 1; }
request() {
  printf '%s\n' "$1" >"$DATA/update-request"
  : >"$CALLS"
  sh "$script" --once >/dev/null
  [ ! -e "$DATA/update-request" ] || fail "request not consumed"
}
printf 'POSTGRES_PASSWORD=x\nOPSGATE_VERSION=0.9.0\n' >"$PROJECT/.env"

for bad in '0.8.0' '0.9.0' 'latest' '1.0.0; id' '../1.0.0' ''; do
  request "$bad"
  [ ! -s "$CALLS" ] || fail "docker called for '$bad'"
done

export FAIL_PULL=1
request 0.10.0
grep -q '^OPSGATE_VERSION=0.9.0$' "$PROJECT/.env" || fail "version changed although the pull failed"
grep -q 'failed' "$DATA/update-error" || fail "failure not reported"
unset FAIL_PULL

request 0.10.0
grep -q '^OPSGATE_VERSION=0.10.0$' "$PROJECT/.env" || fail "version not saved"
grep -q '^POSTGRES_PASSWORD=x$' "$PROJECT/.env" || fail ".env damaged"
ls "$PROJECT"/backups/pre-0.10.0-*.sql >/dev/null 2>&1 || fail "no database dump"
grep -q 'up -d --no-deps --wait' "$CALLS" || fail "service not restarted"
[ ! -e "$DATA/update-error" ] || fail "stale error left"
[ -e "$DATA/updater.alive" ] || fail "no heartbeat"

# The new version never gets healthy: the old one must come back.
export FAIL_UP=0.12.0
request 0.12.0
grep -q '^OPSGATE_VERSION=0.10.0$' "$PROJECT/.env" || fail "not rolled back"
[ "$(grep -c 'up -d --no-deps --wait' "$CALLS")" = 2 ] || fail "old version not restarted"
grep -q 'failed' "$DATA/update-error" || fail "rollback not reported"
unset FAIL_UP

# A link planted by OpsGate must not be written through.
rm -f "$DATA/update-error"
echo keep >"$tmp/victim"
ln -s "$tmp/victim" "$DATA/update-error"
export FAIL_PULL=1
request 0.11.0
grep -qx keep "$tmp/victim" || fail "wrote through a symlink"
echo ok
