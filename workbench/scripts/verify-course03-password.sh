#!/usr/bin/env bash
set -euo pipefail
umask 077

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
case "$root" in */c03_auth_*) ;; *) echo 'Use a fresh c03_auth_ directory' >&2; exit 2;; esac
pg=${COURSE03_PG_BIN:-$(pg_config --bindir)}
export LD_LIBRARY_PATH="${pg%/bin}/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
export PGHOST="$root/socket" PGPORT=19124 PGDATABASE=course03 PGCONNECT_TIMEOUT=3
export P3_WORKSPACE_LISTEN=127.0.0.1:19123 P3_PASSWORD_AUTH_LISTEN=127.0.0.1:19125
export COURSE03_PASSWORD_VERIFY=isolated COURSE03_TEST_ADMIN_DSN
COURSE03_TEST_ADMIN_DSN="postgresql:///course03?host=$PGHOST&port=$PGPORT&user=$(id -un)"
unset P3_WORKSPACE_TOKEN P3_VIEWER_TOKEN P3_DISPATCHER_TOKEN P3_REVIEWER_TOKEN P3_REVIEWER_ID
mkdir "$PGHOST" "$root/evidence"
log="$root/evidence"
p3_pid=
cleanup() {
    if [[ -n "$p3_pid" ]]; then
        if [[ $(readlink "/proc/$p3_pid/exe" 2>/dev/null || true) == "$root/p3" ]]; then
            kill -TERM "$p3_pid" 2>/dev/null || true
        fi
        wait "$p3_pid" || true
    fi
    if "$pg/pg_ctl" -D "$root/db" status >/dev/null 2>&1; then
        "$pg/pg_ctl" -D "$root/db" -m fast -w stop
    fi
}
trap cleanup EXIT
trap 'exit 130' HUP INT TERM
sql() { "$pg/psql" -X -v ON_ERROR_STOP=1 "$@"; }
"$pg/initdb" -D "$root/db" --auth-local=trust --auth-host=reject --encoding=UTF8 --locale=C >"$log/initdb.log" 2>&1
"$pg/pg_ctl" -D "$root/db" -l "$log/postgres.log" -w start \
    -o "-c listen_addresses='' -c unix_socket_directories=$PGHOST -c unix_socket_permissions=0700 -p $PGPORT"
sql -d postgres -c 'CREATE ROLE course03_p3 LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;'
sql -d postgres -c 'CREATE DATABASE course03;'
sql -Atc 'SELECT version()' >"$log/pg-version.txt"
for name in 001_schema.sql 002_seed.sql permissions.sql 010_technical_roles.sql 012_password_auth.sql 013_work_order_audit.sql; do
    sql -v p3_role=course03_p3 -f "$root/$name" >"$log/$name.log" 2>&1
done
sql --csv -c "SELECT c.table_name,c.column_name,c.data_type,
    coalesce(c.character_maximum_length::text,'') AS max_length,
    coalesce(c.numeric_precision::text,'') AS numeric_precision,
    coalesce(c.numeric_scale::text,'') AS numeric_scale,
    c.is_nullable,c.column_default,c.is_identity
    FROM information_schema.columns c JOIN information_schema.tables t USING (table_schema,table_name)
    WHERE c.table_schema='course03_greening' AND t.table_type='BASE TABLE'
    ORDER BY c.table_name,c.ordinal_position" >"$log/column-dictionary.csv"
sql --csv -c "SELECT r.relname AS table_name,c.conname AS constraint_name,
    pg_catalog.pg_get_constraintdef(c.oid) AS constraint_definition
    FROM pg_catalog.pg_constraint c JOIN pg_catalog.pg_class r ON r.oid=c.conrelid
    JOIN pg_catalog.pg_namespace n ON n.oid=r.relnamespace
    WHERE n.nspname='course03_greening' ORDER BY r.relname,c.conname" >"$log/constraints.csv"
export P3_DATABASE_URL="postgresql:///course03?host=$PGHOST&port=$PGPORT&user=course03_p3"
"$root/p3" >"$log/p3.log" 2>&1 &
p3_pid=$!
for ((i=0;i<50;i++)); do
    if grep -q 'controller listening on' "$log/p3.log"; then break; fi
    kill -0 "$p3_pid"; sleep .2
done
grep -q 'controller listening on' "$log/p3.log"
"$root/p3-test" -test.v -test.run '^TestCourse03PasswordAcceptance$' | tee "$log/acceptance.log"
