#!/usr/bin/env bash
set -euo pipefail
umask 077

[[ $# == 2 && "$2" =~ ^[1-9][0-9]{0,17}$ ]] || exit 2
root=$(cd -- "$1" && pwd -P)
[[ "$root" =~ ^/(.*/)?c03_tech_[A-Za-z0-9_]+$ && "$root" == "$1" ]] || exit 2
[[ "${PGHOST:-}" == "$root/socket" && "${PGPORT:-}" == 18984 && "${PGDATABASE:-}" == course03 ]] || exit 2
pg=${COURSE03_PG_BIN:-$(pg_config --bindir)}
export LD_LIBRARY_PATH="${pg%/bin}/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
order_id=$2
audit="$root/restore-audit"
log="$root/evidence"
mkdir "$audit" "$audit/socket"
source_sql() { "$pg/psql" -X -v ON_ERROR_STOP=1 "$@"; }
restore_sql() { "$pg/psql" -X -v ON_ERROR_STOP=1 -h "$audit/socket" -p 18985 "$@"; }
cleanup() {
    if [[ -f "$audit/restored/PG_VERSION" ]] && "$pg/pg_ctl" -D "$audit/restored" status >/dev/null 2>&1; then
        "$pg/pg_ctl" -D "$audit/restored" -m fast -w stop
    fi
}
trap cleanup EXIT

# Compare the whole course schema by ordered table counts and an exact order readback.
snapshot() {
    local endpoint=$1 name=$2
    "$endpoint" -d "$name" -At -v order_id="$order_id" <<'SQL'
SELECT format('SELECT %L, count(*) FROM course03_greening.%I', tablename, tablename)
FROM pg_tables WHERE schemaname = 'course03_greening' ORDER BY tablename
\gexec
SELECT 'selected_order', id, status, accepted_by, acceptance_result,
       assigned_at <= started_at AND started_at <= completed_at AND completed_at <= accepted_at
FROM course03_greening.work_orders WHERE id = :'order_id'::bigint;
SQL
}

snapshot source_sql course03 >"$log/restore-source-snapshot.txt"
[[ $(wc -l <"$log/restore-source-snapshot.txt") -eq 27 ]]
grep -Fxq "selected_order|$order_id|accepted|5|passed|t" "$log/restore-source-snapshot.txt"
"$pg/pg_dump" -Fc -f "$audit/course03.dump"
sha256sum "$audit/course03.dump" | sed 's#  .*/#  #' >"$log/logical-backup.sha256"

source_sql -c 'CREATE SCHEMA course03_restore_probe; CREATE TABLE course03_restore_probe.markers (event text PRIMARY KEY);'
"$pg/pg_basebackup" -D "$audit/base" -Fp -X stream --checkpoint=fast >"$log/basebackup.log" 2>&1
"$pg/pg_verifybackup" "$audit/base" | tee "$log/basebackup-verify.log"
source_sql -Atc "INSERT INTO course03_restore_probe.markers VALUES ('before_target')" >/dev/null
source_sql -Atc "SELECT pg_create_restore_point('course03_technical_cut')" | tee "$log/restore-point-lsn.txt"
source_sql -Atc "INSERT INTO course03_restore_probe.markers VALUES ('after_target')" >/dev/null
wal=$(source_sql -Atc 'SELECT pg_walfile_name(pg_current_wal_insert_lsn())')
[[ "$wal" =~ ^[0-9A-F]{24}$ ]]
source_sql -Atc 'SELECT pg_switch_wal()' >/dev/null
for ((i=0;i<120;i++)); do
    if [[ -f "$root/db/pg_wal/archive_status/$wal.done" && -s "$root/archive/$wal" ]]; then break; fi
    sleep .25
done
[[ -f "$root/db/pg_wal/archive_status/$wal.done" && -s "$root/archive/$wal" ]]
printf '%s\n' "$wal" >"$log/restore-archive-segment.txt"

cp -a -- "$audit/base" "$audit/restored"
cat >>"$audit/restored/postgresql.auto.conf" <<CONF
listen_addresses = ''
port = 18985
unix_socket_directories = '$audit/socket'
unix_socket_permissions = 0700
archive_mode = off
restore_command = 'cp "$root/archive/%f" "%p"'
recovery_target_name = 'course03_technical_cut'
recovery_target_timeline = 'current'
recovery_target_action = 'promote'
CONF
touch "$audit/restored/recovery.signal"
"$pg/pg_ctl" -D "$audit/restored" -l "$log/pitr-postgres.log" -w -t 60 start
# pg_ctl may return once read-only connections are possible, before promotion.
for ((i=0;i<100;i++)); do
    if [[ $(restore_sql -Atc 'SELECT pg_is_in_recovery()' 2>/dev/null || true) == f ]]; then break; fi
    sleep .25
done
[[ $(restore_sql -Atc 'SELECT pg_is_in_recovery()') == f ]]
grep -Fq 'recovery stopping at restore point "course03_technical_cut"' "$log/pitr-postgres.log"
source_sql -Atc 'SELECT event FROM course03_restore_probe.markers ORDER BY event' >"$log/restore-primary-markers.txt"
restore_sql -Atc 'SELECT event FROM course03_restore_probe.markers ORDER BY event' >"$log/restore-pitr-markers.txt"
[[ $(<"$log/restore-primary-markers.txt") == $'after_target\nbefore_target' ]]
[[ $(<"$log/restore-pitr-markers.txt") == before_target ]]
snapshot restore_sql course03 >"$log/restore-pitr-snapshot.txt"
diff -u "$log/restore-source-snapshot.txt" "$log/restore-pitr-snapshot.txt"
printf 'PASS PITR: named target reached, before marker present, after marker absent, 26 table counts and order #%s match\n' "$order_id"

restore_sql -d postgres -c 'CREATE DATABASE course03_logical_restore;'
"$pg/pg_restore" -h "$audit/socket" -p 18985 -d course03_logical_restore --exit-on-error --single-transaction "$audit/course03.dump" >"$log/pg-restore.log" 2>&1
snapshot restore_sql course03_logical_restore >"$log/restore-logical-snapshot.txt"
diff -u "$log/restore-source-snapshot.txt" "$log/restore-logical-snapshot.txt"
printf 'PASS logical restore: 26 table counts and order #%s match\n' "$order_id"
