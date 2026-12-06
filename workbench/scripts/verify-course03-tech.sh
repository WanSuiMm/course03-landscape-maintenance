#!/usr/bin/env bash
set -euo pipefail
umask 077

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
[[ "$root" =~ ^/(.*/)?c03_tech_[A-Za-z0-9_]+$ ]] || { echo 'Use a fresh Course 03 technical audit directory' >&2; exit 2; }
mode=${1:-full}
[[ "$mode" == full || "$mode" == db-only || "$mode" == roles-only ]] ||
    { echo 'Use full, db-only, or roles-only mode' >&2; exit 2; }
pg=${COURSE03_PG_BIN:-$(pg_config --bindir)}
export COURSE03_PG_BIN="$pg"
export LD_LIBRARY_PATH="${pg%/bin}/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
export PGHOST="$root/socket" PGPORT=18984 PGDATABASE=course03 PGCONNECT_TIMEOUT=3
export P3_WORKSPACE_LISTEN=127.0.0.1:18983 COURSE03_ROLE_VERIFY=isolated

mkdir "$PGHOST" "$root/archive" "$root/evidence"
log="$root/evidence"
p3_pid=
cleanup() {
    if [[ -n "$p3_pid" ]]; then
        if [[ $(readlink "/proc/$p3_pid/exe" 2>/dev/null || true) == "$root/p3" ]]; then
            kill -TERM "$p3_pid" 2>/dev/null || true
        fi
        wait "$p3_pid" || true
    fi
    if [[ -f "$root/db/PG_VERSION" ]] && "$pg/pg_ctl" -D "$root/db" status >/dev/null 2>&1; then
        "$pg/pg_ctl" -D "$root/db" -m fast -w stop
    fi
}
trap cleanup EXIT
sql() { "$pg/psql" -X -v ON_ERROR_STOP=1 "$@"; }
"$pg/initdb" -D "$root/db" --auth-local=trust --auth-host=reject --encoding=UTF8 --locale=C >"$log/initdb.log" 2>&1
cat >>"$root/db/postgresql.conf" <<CONF
listen_addresses = ''
port = $PGPORT
unix_socket_directories = '$PGHOST'
unix_socket_permissions = 0700
wal_level = replica
archive_mode = on
archive_command = 'test ! -f $root/archive/%f && cp "%p" "$root/archive/%f"'
max_wal_senders = 4
CONF
"$pg/pg_ctl" -D "$root/db" -l "$log/postgres.log" -w start
sql -d postgres -c 'CREATE ROLE course03_p3 LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;'
sql -d postgres -c 'CREATE DATABASE course03;'
sql -Atc 'SELECT version()' >"$log/pg-version.txt"
sql -f "$root/001_schema.sql" >"$log/schema.log" 2>&1
sql -f "$root/002_seed.sql" >"$log/seed.log" 2>&1
sql -v p3_role=course03_p3 -f "$root/permissions.sql" >"$log/service-grants.log" 2>&1
sql -f "$root/010_technical_roles.sql" >"$log/role-grants.log" 2>&1

allow() {
    local actor=$1 view
    shift
    for view in "$@"; do
        sql -U "$actor" -Atc "SELECT count(*) FROM course03_greening.$view" >/dev/null
        printf 'PASS %s SELECT %s\n' "$actor" "$view"
    done
}
deny() {
    local actor=$1 probe=$2 statement=$3 output
    if output=$(sql -U "$actor" -v VERBOSITY=verbose -c "$statement" 2>&1); then
        printf 'FAIL %s %s was allowed\n' "$actor" "$probe" >&2; exit 1
    fi
    if ! grep -Fq '42501:' <<<"$output"; then
        printf 'FAIL %s %s expected SQLSTATE 42501\n%s\n' "$actor" "$probe" "$output" >&2; exit 1
    fi
    printf 'PASS %s %s denied (42501)\n' "$actor" "$probe"
}
{
    allow course03_db_admin v_green_space_resource_summary v_work_order_queue
    allow course03_db_resource v_green_space_resource_summary v_ancient_tree_health v_plant_configuration
    allow course03_db_crew v_work_order_queue v_crew_work_order_performance v_work_order_material_cost
    allow course03_db_plant v_pest_incidence_summary v_pest_treatment_followup v_pest_annual_trend
    allow course03_db_facility v_green_space_water_monthly v_irrigation_facility_status v_open_facility_repairs
    allow course03_db_agency v_adoption_public_register v_adoption_fulfillment_summary v_public_feedback_queue
    allow course03_db_public v_published_adoptions
    deny course03_db_resource cross_line 'SELECT id FROM course03_greening.work_orders WHERE false'
    deny course03_db_crew direct_write 'UPDATE course03_greening.work_orders SET status = status WHERE false'
    deny course03_db_plant cross_line 'SELECT * FROM course03_greening.v_open_facility_repairs WHERE false'
    deny course03_db_facility cross_line 'SELECT * FROM course03_greening.v_pest_incidence_summary WHERE false'
    deny course03_db_agency contact 'SELECT reporter_contact FROM course03_greening.public_feedback WHERE false'
    deny course03_db_public nonpublic_view 'SELECT * FROM course03_greening.v_adoption_public_register WHERE false'
    deny course03_db_public contact 'SELECT applicant_contact FROM course03_greening.adoption_applications WHERE false'
    deny course03_p3 contact 'SELECT reporter_contact FROM course03_greening.public_feedback WHERE false'
    public_count=$(sql -U course03_db_public -Atc 'SELECT count(*) FROM course03_greening.v_published_adoptions')
    expected=$(sql -Atc 'SELECT count(*) FROM course03_greening.adoption_agreements WHERE is_public')
    total=$(sql -Atc 'SELECT count(*) FROM course03_greening.adoption_agreements')
    [[ "$public_count" == "$expected" && "$expected" -gt 0 && "$total" -gt "$expected" ]]
    printf 'PASS public rows %s of %s agreements\n' "$public_count" "$total"
} | tee "$log/db-role-checks.log"
if [[ "$mode" == db-only ]]; then exit 0; fi

export P3_DATABASE_URL="postgresql:///course03?host=$PGHOST&port=$PGPORT&user=course03_p3"
new_token() { python3 -c 'import secrets; print(secrets.token_urlsafe(32))'; }
export P3_VIEWER_TOKEN P3_DISPATCHER_TOKEN P3_REVIEWER_TOKEN P3_REVIEWER_ID=5 P3_WORKSPACE_TOKEN
P3_VIEWER_TOKEN=$(new_token)
P3_DISPATCHER_TOKEN=$(new_token)
P3_REVIEWER_TOKEN=$(new_token)
P3_WORKSPACE_TOKEN=$(new_token)
"$root/p3" >"$log/p3.log" 2>&1 &
p3_pid=$!
for ((i=0;i<40;i++)); do
    if grep -q 'listening on' "$log/p3.log"; then break; fi
    kill -0 "$p3_pid"; sleep .25
done
grep -q 'listening on' "$log/p3.log"
"$root/p3-tech-test" -test.v -test.run '^TestCourse03RoleAcceptance$' | tee "$log/app-role-checks.log"
order_id=$(sed -n 's/.*COURSE03_ROLE_ORDER_ID=\([0-9][0-9]*\).*/\1/p' "$log/app-role-checks.log")
[[ "$order_id" =~ ^[1-9][0-9]*$ ]]
unset P3_VIEWER_TOKEN P3_DISPATCHER_TOKEN P3_REVIEWER_TOKEN P3_WORKSPACE_TOKEN
sql -At -v order_id="$order_id" <<'SQL' | tee "$log/order-check.log"
SELECT id, status, accepted_by, acceptance_result, completed_at <= accepted_at
FROM course03_greening.work_orders WHERE id = :'order_id'::bigint;
SQL
grep -Fxq "$order_id|accepted|5|passed|t" "$log/order-check.log"
if [[ "$mode" == roles-only ]]; then exit 0; fi
bash "$root/verify-course03-restore.sh" "$root" "$order_id" | tee "$log/restore-summary.log"
