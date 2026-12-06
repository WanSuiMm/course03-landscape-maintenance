#!/usr/bin/env bash
set -euo pipefail
umask 077

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
case "$root" in */c03_accept_*) ;; *) echo "Use a dedicated course acceptance directory" >&2; exit 2;; esac
pg=${COURSE03_PG_BIN:-$(pg_config --bindir)}
export LD_LIBRARY_PATH="${pg%/bin}/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
export PGHOST="$root/socket" PGPORT=18744 PGDATABASE=course03
listen=127.0.0.1:18743

sql() { "$pg/psql" -X -v ON_ERROR_STOP=1 "$@"; }

case "${1:-}" in
  start)
    [[ ! -e "$root/db" && ! -e "$root/socket" ]]
    mkdir "$root/socket"
    "$pg/initdb" -D "$root/db" -A trust --encoding=UTF8 --locale=C >"$root/initdb.log" 2>&1
    "$pg/pg_ctl" -D "$root/db" -l "$root/postgres.log" -o "-p $PGPORT -c listen_addresses= -c unix_socket_directories=$PGHOST -c unix_socket_permissions=0700" -w start
    sql -d postgres -c 'CREATE DATABASE course03;'
    sql -c 'CREATE ROLE course03_p3 LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;'
    sql -f "$root/001_schema.sql" >"$root/schema.log" 2>&1
    sql -f "$root/002_seed.sql" >"$root/seed.log" 2>&1
    sql -v p3_role=course03_p3 -f "$root/permissions.sql" >"$root/permissions.log" 2>&1
    sql -c 'SELECT version();' >"$root/pg-version.txt"
    sql -c 'SELECT count(*) AS seed_orders FROM course03_greening.work_orders;'
    python3 -c 'import secrets; print(secrets.token_urlsafe(32))' >"$root/rpc.token"
    export P3_WORKSPACE_LISTEN="$listen"
    export P3_WORKSPACE_TOKEN="$(<"$root/rpc.token")"
    export P3_DATABASE_URL="postgresql:///course03?host=$PGHOST&port=$PGPORT&user=course03_p3"
    nohup "$root/course03-p3-linux" >"$root/p3.log" 2>&1 </dev/null &
    printf '%s\n' "$!" >"$root/p3.pid"
    for ((i=0;i<50;i++)); do
      if grep -Fq 'listening on' "$root/p3.log"; then
        printf 'P3 ready at %s (pid %s)\n' "$listen" "$(<"$root/p3.pid")"
        exit 0
      fi
      sleep .1
    done
    tail -15 "$root/p3.log" >&2
    exit 1
    ;;
  audit)
    [[ ${2:-} =~ ^[A-Za-z0-9_-]+$ ]]
    sql -v title="$2" <<'SQL'
SELECT id, title, status, (assigned_at IS NOT NULL AND started_at IS NOT NULL
       AND completed_at IS NOT NULL AND assigned_at <= started_at
       AND started_at <= completed_at) AS ordered_timestamps
FROM course03_greening.work_orders WHERE title = :'title' ORDER BY id;
SQL
    ;;
  review-audit)
    [[ ${2:-} =~ ^[A-Za-z0-9_-]+$ ]]
    sql -v title="$2" <<'SQL'
SELECT p.id, c.id AS child_id, p.acceptance_result AS original_review, c.status AS child_status,
       (p.status = 'completed' AND p.acceptance_result = 'rejected' AND p.accepted_by IS NOT NULL
        AND c.status = 'accepted' AND c.acceptance_result = 'passed' AND c.accepted_by IS NOT NULL
        AND p.assigned_at <= p.started_at AND p.started_at <= p.completed_at
        AND p.completed_at <= p.accepted_at AND p.accepted_at <= c.created_at
        AND c.created_at <= c.assigned_at AND c.assigned_at <= c.started_at
        AND c.started_at <= c.completed_at AND c.completed_at <= c.accepted_at
        AND c.green_space_id = p.green_space_id AND c.assigned_team_id = p.assigned_team_id
        AND c.maintenance_type = p.maintenance_type) AS verified
FROM course03_greening.work_orders p
JOIN course03_greening.work_orders c ON c.rework_of_order_id = p.id
WHERE p.title = :'title' ORDER BY p.id;
SQL
    ;;
  optimize)
    [[ ${2:-} =~ ^[1-9][0-9]*$ ]]
    count=$2
    mkdir "$root/query-evidence"
    sql -At -c "SELECT 'work_orders=' || count(*) FROM course03_greening.work_orders UNION ALL SELECT 'irrigation_logs=' || count(*) FROM course03_greening.irrigation_logs UNION ALL SELECT 'work_logs=' || count(*) FROM course03_greening.work_logs;" >"$root/query-evidence/rows.txt"
    lscpu >"$root/query-evidence/cpu.txt"
    for ((i=1;i<=count;i++)); do
      for item in 004_optimize_irrigation 005_optimize_work_orders; do
        sql -f "$root/$item.sql" >"$root/query-evidence/$item-$i.log" 2>&1
      done
    done
    ;;
  stop)
    if [[ -f "$root/p3.pid" ]]; then
      pid=$(<"$root/p3.pid")
      if [[ "$pid" =~ ^[1-9][0-9]*$ ]] && [[ "$(readlink "/proc/$pid/exe" 2>/dev/null || true)" == "$root/course03-p3-linux" ]]; then
        kill -TERM "$pid"
        for ((i=0;i<50;i++)); do
          [[ ! -e "/proc/$pid/exe" ]] && break
          sleep .1
        done
      fi
    fi
    if [[ -f "$root/db/PG_VERSION" ]] && "$pg/pg_ctl" -D "$root/db" status >/dev/null 2>&1; then
      "$pg/pg_ctl" -D "$root/db" -m fast -w stop
    fi
    if [[ -f "$root/rpc.token" ]]; then rm -- "$root/rpc.token"; fi
    ;;
  *)
    echo 'usage: accept-isolated.sh start|audit TITLE|review-audit TITLE|optimize ROUNDS|stop' >&2
    exit 2
    ;;
esac
