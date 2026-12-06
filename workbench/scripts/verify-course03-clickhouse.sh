#!/usr/bin/env bash
set -euo pipefail
umask 077

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
[[ "$root" =~ ^/(.*/)?c03_ch_[A-Za-z0-9_]+$ ]]
mode=${1:-full}
[[ "$mode" == full || "$mode" == engine-only || "$mode" == desktop ]]
pg=${COURSE03_PG_BIN:-$(pg_config --bindir)}
ch="$root/runtime/clickhouse"
export LD_LIBRARY_PATH="${pg%/bin}/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
export PGHOST="$root/socket" PGPORT=19084 PGDATABASE=course03 PGCONNECT_TIMEOUT=3
export P3_WORKSPACE_LISTEN=127.0.0.1:19083 COURSE03_STACK_VERIFY=isolated
export COURSE03_CLICKHOUSE_URL=http://127.0.0.1:19085
log="$root/evidence"
mkdir "$PGHOST" "$log" "$root/ch"
p3_pid= ch_pid= stats_pid=

stop_child() {
    local pid=$1 binary=$2
    if [[ -n "$pid" ]]; then
        if [[ $(readlink "/proc/$pid/exe" 2>/dev/null || true) == "$binary" ]]; then
            kill -TERM "$pid" 2>/dev/null || true
        fi
        wait "$pid" || true
    fi
}
cleanup() {
    stop_child "$stats_pid" "$root/course03-clickhouse"
    stop_child "$p3_pid" "$root/p3"
    stop_child "$ch_pid" "$ch"
    if [[ "$mode" == desktop ]]; then
        rm -f -- "$root/desktop.ready" "$root/rpc.token" "$root/stats.token"
    fi
    if [[ -f "$root/db/PG_VERSION" ]] && "$pg/pg_ctl" -D "$root/db" status >/dev/null 2>&1; then
        "$pg/pg_ctl" -D "$root/db" -m fast -w stop
    fi
}
trap cleanup EXIT
trap 'exit 130' HUP INT TERM
sql() { "$pg/psql" -X -v ON_ERROR_STOP=1 "$@"; }
token() { python3 -c 'import secrets; print(secrets.token_hex(32))'; }
report() { printf '%s\n' "$*" | tee -a "$log/acceptance.log"; }

"$pg/initdb" -D "$root/db" --auth-local=trust --auth-host=reject --encoding=UTF8 --locale=C >"$log/initdb.log" 2>&1
"$pg/pg_ctl" -D "$root/db" -l "$log/postgres.log" -w start -o "-c listen_addresses='' -c unix_socket_directories=$PGHOST -c unix_socket_permissions=0700 -p $PGPORT"
sql -d postgres -c 'CREATE ROLE course03_p3 LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;'
sql -d postgres -c 'CREATE DATABASE course03;'
sql -f "$root/001_schema.sql" >"$log/schema.log" 2>&1
sql -f "$root/002_seed.sql" >"$log/seed.log" 2>&1
sql -v p3_role=course03_p3 -f "$root/permissions.sql" >"$log/p3-grants.log" 2>&1
sql -f "$root/011_clickhouse_reader.sql" >"$log/ch-reader-grants.log" 2>&1
for probe in 'SELECT title FROM course03_greening.work_orders LIMIT 1' 'UPDATE course03_greening.work_orders SET status = status WHERE false'; do
    if sql -U course03_clickhouse_reader -v VERBOSITY=verbose -c "$probe" >"$log/pg-denial.tmp" 2>&1; then
        echo 'Unexpected PostgreSQL permission' >&2; exit 1
    fi
    grep -q '42501:' "$log/pg-denial.tmp"
    cat "$log/pg-denial.tmp" >>"$log/pg-denials.log"
done
report 'PASS PostgreSQL reader cannot modify orders or read title'

export P3_DATABASE_URL="postgresql:///course03?host=$PGHOST&port=$PGPORT&user=course03_p3"
export P3_WORKSPACE_TOKEN COURSE03_PG_DSN COURSE03_CLICKHOUSE_USER=default COURSE03_CLICKHOUSE_PASSWORD
P3_WORKSPACE_TOKEN=$(token)
COURSE03_CLICKHOUSE_PASSWORD=$(token)
COURSE03_PG_DSN="postgresql:///course03?host=$PGHOST&port=$PGPORT&user=course03_clickhouse_reader"
password_hash=$(printf %s "$COURSE03_CLICKHOUSE_PASSWORD" | sha256sum | cut -d ' ' -f1)
cat >"$root/ch/config.xml" <<CONF
<clickhouse>
    <logger><level>warning</level><console>true</console></logger>
    <listen_host>127.0.0.1</listen_host>
    <http_port>19085</http_port>
    <path>$root/ch/data/</path>
    <tmp_path>$root/ch/tmp/</tmp_path>
    <user_files_path>$root/ch/user_files/</user_files_path>
    <format_schema_path>$root/ch/format_schemas/</format_schema_path>
    <user_directories><users_xml><path>$root/ch/config.xml</path></users_xml></user_directories>
    <background_schedule_pool_size>16</background_schedule_pool_size>
    <background_buffer_flush_schedule_pool_size>2</background_buffer_flush_schedule_pool_size>
    <background_message_broker_schedule_pool_size>2</background_message_broker_schedule_pool_size>
    <background_distributed_schedule_pool_size>2</background_distributed_schedule_pool_size>
    <background_pool_size>16</background_pool_size>
    <max_server_memory_usage>1073741824</max_server_memory_usage>
    <profiles><default><max_threads>2</max_threads></default></profiles>
    <users><default><password_sha256_hex>$password_hash</password_sha256_hex><networks><ip>127.0.0.1</ip></networks><profile>default</profile><quota>default</quota></default></users>
    <quotas><default/></quotas>
</clickhouse>
CONF
start_ch() {
    CLICKHOUSE_WATCHDOG_ENABLE=0 "$ch" server --config-file="$root/ch/config.xml" >>"$log/clickhouse.log" 2>&1 &
    ch_pid=$!
    for ((i=0;i<100;i++)); do
        if curl --fail --silent --max-time 1 "$COURSE03_CLICKHOUSE_URL/ping" >/dev/null; then return; fi
        kill -0 "$ch_pid"; sleep .25
    done
    echo 'ClickHouse did not become ready' >&2; return 1
}
start_p3() {
    "$root/p3" >"$log/p3.log" 2>&1 &
    p3_pid=$!
    for ((i=0;i<40;i++)); do
        if grep -q 'listening on' "$log/p3.log"; then return; fi
        kill -0 "$p3_pid"; sleep .25
    done
    echo 'P3 did not become ready' >&2; return 1
}
run_stats() { env -u COURSE03_PG_DSN "$root/course03-clickhouse" stats; }
expected() {
    sql -At -F $'\t' -c 'SELECT status, maintenance_type, count(*) FROM course03_greening.work_orders GROUP BY 1,2 ORDER BY status COLLATE "C", maintenance_type COLLATE "C"'
}
start_ch
"$ch" server --version >"$log/clickhouse-version.txt"
sql -Atc 'SELECT version()' >"$log/pg-version.txt"
if [[ "$mode" == engine-only ]]; then
    report 'PASS isolated PostgreSQL and ClickHouse started'
    exit 0
fi
"$root/course03-clickhouse" sync >"$log/initial-sync.log"
expected >"$log/baseline-pg.tsv"
run_stats >"$log/baseline-ch.tsv"
diff -u "$log/baseline-pg.tsv" "$log/baseline-ch.tsv"
report 'PASS baseline ClickHouse aggregation equals PostgreSQL reference without a PG DSN for stats'

if [[ "$mode" == desktop ]]; then
    start_p3
    export COURSE03_STATS_LISTEN=127.0.0.1:19086 COURSE03_STATS_TOKEN
    COURSE03_STATS_TOKEN=$(token)
    printf '%s\n' "$P3_WORKSPACE_TOKEN" >"$root/rpc.token"
    printf '%s\n' "$COURSE03_STATS_TOKEN" >"$root/stats.token"
    "$root/course03-clickhouse" serve >"$log/stats-service.log" 2>&1 &
    stats_pid=$!
    ready=0
    for ((i=0;i<40;i++)); do
        if printf 'header = "Authorization: Bearer %s"\n' "$COURSE03_STATS_TOKEN" |
            curl -K - --fail --silent --max-time 1 'http://127.0.0.1:19086/statistics' >"$log/initial-api.json"; then
            ready=1; break
        fi
        kill -0 "$stats_pid"; sleep .25
    done
    [[ "$ready" == 1 ]]
    [[ $(curl --silent --max-time 2 -o /dev/null -w '%{http_code}' 'http://127.0.0.1:19086/statistics') == 401 ]]
    report 'PASS stats API starts on loopback and denies missing credentials'
    touch "$root/desktop.ready"
    while [[ ! -f "$root/desktop.stop" ]]; do
        kill -0 "$stats_pid" "$p3_pid" "$ch_pid"
        sleep 1
    done
    expected >"$log/final-pg.tsv"
    run_stats >"$log/final-ch.tsv"
    exit 0
fi

stop_child "$ch_pid" "$ch"
ch_pid=
if "$root/course03-clickhouse" sync >"$log/offline-sync.log" 2>&1; then
    echo 'ClickHouse sync unexpectedly succeeded while offline' >&2; exit 1
fi
start_p3
"$root/p3-test" -test.v -test.run '^TestCourseEightWorkspace$' | tee "$log/work-order.log"
order_id=$(sed -n 's/.*COURSE03_VERIFY_ORDER_ID=\([0-9][0-9]*\).*/\1/p' "$log/work-order.log")
[[ "$order_id" =~ ^[1-9][0-9]*$ ]]
[[ $(sql -Atc "SELECT status FROM course03_greening.work_orders WHERE id=$order_id") == dispatched ]]
printf '%s\tdispatched\n' "$order_id" >"$log/work-order-pg.tsv"
expected >"$log/final-pg.tsv"
if cmp -s "$log/baseline-pg.tsv" "$log/final-pg.tsv"; then
    echo 'The committed test order did not change PostgreSQL totals' >&2; exit 1
fi
report "PASS P3 created and dispatched order #$order_id while ClickHouse was offline"

start_ch
run_stats >"$log/before-refresh-ch.tsv"
diff -u "$log/baseline-ch.tsv" "$log/before-refresh-ch.tsv"
"$root/course03-clickhouse" sync >"$log/recovery-sync.log"
run_stats >"$log/final-ch.tsv"
diff -u "$log/final-pg.tsv" "$log/final-ch.tsv"
"$root/course03-clickhouse" sync >"$log/repeat-sync.log"
run_stats >"$log/repeated-ch.tsv"
diff -u "$log/final-ch.tsv" "$log/repeated-ch.tsv"
report 'PASS snapshot persisted through restart, refreshed correctly, and replay did not double count'
