#!/usr/bin/env bash
# Standalone PostgreSQL test fixture. It never uses an inherited database DSN,
# starts no TCP listener and removes only its own freshly created directory.
set -euo pipefail

for bin in initdb pg_ctl psql go; do
  command -v "$bin" >/dev/null || { echo "Missing local test executable: $bin" >&2; exit 1; }
done
if [ "$(id -u)" -eq 0 ]; then
  echo "Run the isolated PostgreSQL test as an unprivileged user." >&2
  exit 1
fi
root="$(mktemp -d /tmp/steady-chat-billing-pg.XXXXXXXX)"
chmod 700 "$root"
data="$root/data"
socket="$root/socket"
mkdir -m 700 "$socket"
cleanup() {
  local rc=$?
  trap - EXIT
  if [ -f "$data/postmaster.pid" ]; then
    if ! pg_ctl -D "$data" -w -t 20 -m fast stop >/dev/null 2>&1; then
      echo "Could not stop isolated fixture. Preserved directory: $root" >&2
      exit 1
    fi
  fi
  case "$root" in /tmp/steady-chat-billing-pg.*) rm -rf -- "$root";; *) exit 1;; esac
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
# Socket directory is private to this process owner. Trust is never enabled
# for a TCP listener; no existing PostgreSQL cluster is touched.
unset PGHOST PGHOSTADDR PGPORT PGDATABASE PGUSER PGPASSWORD PGSERVICE PGSERVICEFILE PGOPTIONS PGSSLMODE PGCONNECT_TIMEOUT
initdb -D "$data" --username=steady_billing_test --auth-local=trust --auth-host=reject --encoding=UTF8 --locale=C >/dev/null
pg_ctl -D "$data" -w -t 20 -l "$root/postgres.log" \
  -o "-c listen_addresses='' -k '$socket' -p 55439 -c fsync=on" start >/dev/null
export DEEIX_TEST_DATABASE_DSN="host=$socket port=55439 user=steady_billing_test dbname=postgres sslmode=disable"
psql "$DEEIX_TEST_DATABASE_DSN" -X -v ON_ERROR_STOP=1 -Atc "SELECT current_setting('listen_addresses') = '' AND current_user = 'steady_billing_test' AND current_database() = 'postgres'" | grep -qx t
echo "Isolated PostgreSQL fixture ready (private Unix socket, no TCP)."
go test -p 1 -v -count=1 -timeout=90s -run '^Test(ExternalBillingPostgresConcurrency|ReserveUsageBalanceSerializesConcurrentPostgresRequests|QuotaWindowsSerializeConcurrentPostgresRequests|WalletOverflowNeverNegativeOnPostgres)$' ./internal/infra/persistence/postgres/billing
