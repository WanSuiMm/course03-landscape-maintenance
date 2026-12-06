#!/usr/bin/env bash
set -euo pipefail
umask 077

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
case "$root" in */c03_sql_pairs_*) ;; *) echo 'Use a fresh SQL pair audit directory' >&2; exit 2;; esac
pg=${COURSE03_PG_BIN:-$(pg_config --bindir)}
export LD_LIBRARY_PATH="${pg%/bin}/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
export PGHOST="$root/socket" PGPORT=18754 PGDATABASE=course03_audit
mkdir "$PGHOST" "$root/evidence"
log="$root/evidence"

cleanup() {
    if "$pg/pg_ctl" -D "$root/db" status >/dev/null 2>&1; then
        "$pg/pg_ctl" -D "$root/db" -m fast -w stop
    fi
}
trap cleanup EXIT
sql() { "$pg/psql" -X -v ON_ERROR_STOP=1 "$@"; }
"$pg/initdb" -D "$root/db" -A trust --encoding=UTF8 --locale=C >"$log/initdb.log" 2>&1
"$pg/pg_ctl" -D "$root/db" -l "$log/postgres.log" \
    -o "-p $PGPORT -c listen_addresses= -c unix_socket_directories=$PGHOST -c unix_socket_permissions=0700" -w start
sql -d postgres -c 'CREATE DATABASE course03_audit;'
sql -Atc 'SELECT version()' >"$log/pg-version.txt"
lscpu >"$log/cpu.txt"
for pass in 1 2; do
    sql -f "$root/001_schema.sql" >"$log/schema-$pass.log" 2>&1
    sql -f "$root/002_seed.sql" >"$log/seed-$pass.log" 2>&1
    sql -f "$root/007_fixture_checks.sql" >"$log/fixtures-$pass.log" 2>&1
done
sql -f "$root/003_business_queries.sql" >"$log/business-queries.log" 2>&1
for round in 1 2 3 4 5 6; do
    order=ab
    if (( round % 2 == 0 )); then order=ba; fi
    printf '%s %s\n' "$round" "$order"
    sql -v pair_plans=on -v pair_order="$order" -f "$root/006_query_pairs.sql" >"$log/pairs-$round.log" 2>&1
done
cleanup
trap - EXIT
printf '%s\n' 'SQL pair audit complete; isolated PostgreSQL stopped.'
