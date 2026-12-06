#!/usr/bin/env bash
set -euo pipefail
umask 077

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
[[ "$root" =~ ^/(.*/)?c03_stack8_[A-Za-z0-9_]+$ ]] || { echo 'Use a dedicated Course 03 stack directory' >&2; exit 2; }
script="$root/stack-eight-server.sh"
cd -- "$root"
pg=${COURSE03_PG_BIN:-$(pg_config --bindir)}
export LD_LIBRARY_PATH="${pg%/bin}/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
export PGHOST="$root/socket" PGPORT=18874 PGDATABASE=course03
export PGCONNECT_TIMEOUT=3
export P3_WORKSPACE_LISTEN=127.0.0.1:18873 SF_GO_ADDRESS=127.0.0.1:18875
export SF_GO_SCHEMA=course03_content SF_GO_FEED_WORKERS=1
export SF_GO_FEED_POLL_INTERVAL_SECONDS=1
roles=(p4 p5 p6 p7 p8)
executables=(p3 content-api feed-worker course03-events course03-events)

sql() { "$pg/psql" -X -v ON_ERROR_STOP=1 "$@"; }
dsn() { printf 'postgresql:///%s?host=%s&port=%s&user=%s' "$1" "$PGHOST" "$PGPORT" "$2"; }
running() {
    local pid=$1 exe=$2
    [[ "$pid" =~ ^[1-9][0-9]*$ ]] && [[ $(readlink "/proc/$pid/exe" 2>/dev/null) == "$root/bin/$exe" ]]
}
report() {
    local i pid seen=' '
    [[ -f "$root/ready" ]] || return 1
    for i in "${!roles[@]}"; do
        read -r pid <"$root/${roles[i]}.pid" || return 1
        running "$pid" "${executables[i]}" || return 1
        [[ "$seen" != *" $pid "* ]] || return 1
        seen+="$pid "
        printf '%s %s\n' "${roles[i]}" "$pid"
    done
    curl -fsS --max-time 2 "http://$SF_GO_ADDRESS/readyz" >/dev/null
    sql -Atc 'SELECT 1' | grep -qx 1
}
clean() {
    local pid i
    rm -f -- "$root/ready"
    for i in "${!roles[@]}"; do
        if [[ -f "$root/${roles[i]}.pid" ]] && read -r pid <"$root/${roles[i]}.pid" &&
           running "$pid" "${executables[i]}"; then
            kill -TERM "$pid"
        fi
    done
    wait || true
    if [[ -f "$root/db/PG_VERSION" ]] && "$pg/pg_ctl" -D "$root/db" status >/dev/null 2>&1; then
        "$pg/pg_ctl" -D "$root/db" -m fast -w stop
    fi
}
launch() {
    local role=$1 exe=$2
    shift 2
    "$root/bin/$exe" "$@" >"$root/$role.log" 2>&1 &
    printf '%s\n' "$!" >"$root/$role.pid"
}

case "${1:-}" in
    serve)
        # A run directory is single-use; preserve its database and logs on exit.
        mkdir "$root/socket"
        trap clean EXIT
        trap 'exit 0' TERM INT
        "$pg/initdb" -D "$root/db" -A trust --encoding=UTF8 --locale=C >"$root/initdb.log" 2>&1
        "$pg/pg_ctl" -D "$root/db" -l "$root/postgres.log" \
            -o "-p $PGPORT -c listen_addresses= -c unix_socket_directories=$PGHOST -c unix_socket_permissions=0700" -w start
        sql -d postgres <<'SQL'
CREATE ROLE course03_p3 LOGIN;
CREATE ROLE course03_content LOGIN;
CREATE ROLE course03_relay LOGIN;
CREATE ROLE course03_analytics LOGIN;
CREATE DATABASE course03;
CREATE DATABASE course03_social OWNER course03_content;
SQL
        sql -f "$root/sql/001_schema.sql" >"$root/schema.log" 2>&1
        sql -f "$root/sql/002_seed.sql" >"$root/seed.log" 2>&1
        sql -v p3_role=course03_p3 -f "$root/sql/permissions.sql" >"$root/permissions.log" 2>&1
        sql -f "$root/sql/008_course03_events.sql" >"$root/events-schema.log" 2>&1
        python3 -c 'import secrets; print(secrets.token_urlsafe(32))' >"$root/rpc.token"
        P3_DATABASE_URL=$(dsn course03 course03_p3) P3_WORKSPACE_TOKEN=$(<"$root/rpc.token") launch p4 p3
        SF_GO_DATABASE_URL=$(dsn course03_social course03_content) launch p5 content-api -migrate
        for ((i=0;i<80;i++)); do
            if curl -fsS --max-time 1 "http://$SF_GO_ADDRESS/readyz" >/dev/null 2>&1; then break; fi
            sleep .25
        done
        curl -fsS --max-time 2 "http://$SF_GO_ADDRESS/readyz" >/dev/null
        SF_GO_DATABASE_URL=$(dsn course03_social course03_content) launch p6 feed-worker
        COURSE03_EVENTS_DATABASE_URL=$(dsn course03 course03_relay) launch p7 course03-events relay
        COURSE03_EVENTS_DATABASE_URL=$(dsn course03 course03_analytics) launch p8 course03-events analytics
        for ((i=0;i<40;i++)); do
            if grep -q 'listening on' "$root/p4.log"; then break; fi
            sleep .25
        done
        grep -q 'listening on' "$root/p4.log"
        for ((i=0;i<40;i++)); do
            if grep -q 'ready worker=relay' "$root/p7.log" &&
               grep -q 'ready worker=analytics' "$root/p8.log"; then break; fi
            sleep .25
        done
        grep -q 'ready worker=relay' "$root/p7.log"
        grep -q 'ready worker=analytics' "$root/p8.log"
        sleep 1
        touch "$root/ready"
        report
        # A critical process exit tears down only this isolated stack.
        wait -n
        ;;
    start)
        [[ ! -e "$root/supervisor.pid" && ! -e "$root/socket" && ! -e "$root/db" ]]
        nohup bash "$script" serve >"$root/supervisor.log" 2>&1 </dev/null &
        printf '%s\n' "$!" >"$root/supervisor.pid"
        for ((i=0;i<140;i++)); do
            if report >/dev/null 2>&1; then report; exit 0; fi
            kill -0 "$(<"$root/supervisor.pid")" 2>/dev/null || break
            sleep .5
        done
        echo 'Stack startup failed or timed out; inspect isolated logs' >&2
        exit 1
        ;;
    status) report ;;
    verify-events)
        [[ ${2:-} =~ ^[1-9][0-9]{0,17}$ ]] || exit 2
        report >/dev/null
        for ((i=0;i<30;i++)); do
            verified=$(sql -At -v work_id="$2" <<'SQL'
WITH linked AS (
    SELECT o.event_type, o.from_status, o.to_status, o.relayed_at,
           l.outbox_event_id AS ledger_id, rr.outbox_event_id AS relay_id, a.outbox_event_id AS applied_id
    FROM course03_greening.work_order_event_outbox o
    LEFT JOIN course03_greening.work_order_event_ledger l ON l.outbox_event_id = o.event_id
    LEFT JOIN course03_greening.work_order_event_relay_receipts rr ON rr.outbox_event_id = o.event_id
    LEFT JOIN course03_greening.work_order_event_analytics_applied a ON a.outbox_event_id = o.event_id
    WHERE o.work_order_id = :'work_id'::bigint
), expected AS (
    SELECT (l.occurred_at AT TIME ZONE 'UTC')::date AS event_day, l.event_type,
           coalesce(l.from_status, '') AS from_status, l.to_status, count(*) AS event_count
    FROM course03_greening.work_order_event_ledger l
    JOIN course03_greening.work_order_event_analytics_applied a USING (outbox_event_id)
    GROUP BY 1, 2, 3, 4
), actual AS (
    SELECT event_day, event_type, from_status, to_status, event_count
    FROM course03_greening.work_order_event_analytics_counts
), diff AS (
    (TABLE expected EXCEPT ALL TABLE actual)
    UNION ALL
    (TABLE actual EXCEPT ALL TABLE expected)
)
SELECT (SELECT status FROM course03_greening.work_orders WHERE id = :'work_id'::bigint) = 'dispatched'
       AND count(*) = 2
       AND count(*) FILTER (WHERE event_type = 'work_order.created' AND to_status = 'pending_dispatch') = 1
       AND count(*) FILTER (WHERE event_type = 'work_order.status_changed'
                           AND from_status = 'pending_dispatch' AND to_status = 'dispatched') = 1
       AND bool_and(relayed_at IS NOT NULL AND ledger_id IS NOT NULL
                    AND relay_id IS NOT NULL AND applied_id IS NOT NULL)
       AND NOT EXISTS (SELECT FROM diff)
FROM linked;
SQL
)
            if [[ "$verified" == t ]]; then
                printf 'P4 order %s dispatched; P7 relay and P8 analytics verified: 2 events\n' "$2"
                exit 0
            fi
            sleep .3
        done
        echo 'The work-order event flow did not reconcile within the verification window' >&2
        exit 1
        ;;
    verify-social)
        report >/dev/null
        python3 - "$SF_GO_ADDRESS" <<'PY'
import json
import secrets
import sys
import time
from urllib.request import Request, urlopen

base = "http://" + sys.argv[1]
suffix = secrets.token_hex(5)
author_id, reader_id = "course03_author_" + suffix, "course03_reader_" + suffix

def request(path, body=None, token=None, key=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    if key:
        headers["Idempotency-Key"] = key
    data = json.dumps(body).encode() if body is not None else None
    with urlopen(Request(base + path, data=data, headers=headers), timeout=4) as response:
        return json.load(response)

def register(user_id):
    return request("/v1/users", {"user_id": user_id, "display_name": "Course fixture",
                                 "password": secrets.token_urlsafe(24)})["access_token"]

author, reader = register(author_id), register(reader_id)
request("/v1/follows", {"followee_id": author_id}, reader)
published = request("/v1/content", {"body": "Course 03 synthetic content fixture"}, author, suffix)
content_id = published["content"]["content_id"]
for _ in range(25):
    items = request("/v1/feed?limit=20", token=reader)["items"] or []
    if any(item["content_id"] == content_id for item in items):
        print(json.dumps({"p5Publish": True, "p6FeedReadback": True}, sort_keys=True))
        break
    time.sleep(.4)
else:
    raise SystemExit("Course follower feed did not receive the synthetic post")
PY
        ;;
    stop)
        read -r pid <"$root/supervisor.pid"
        [[ "$pid" =~ ^[1-9][0-9]*$ ]] &&
            [[ $(readlink -f "/proc/$pid/cwd" 2>/dev/null) == "$root" ]] &&
            grep -Fzxq -- "$script" "/proc/$pid/cmdline" &&
            grep -Fzxq -- serve "/proc/$pid/cmdline"
        kill -TERM "$pid"
        for ((i=0;i<60;i++)); do
            if ! "$pg/pg_ctl" -D "$root/db" status >/dev/null 2>&1; then exit 0; fi
            sleep .25
        done
        echo 'Shutdown not confirmed' >&2
        exit 1
        ;;
    *) echo 'usage: stack-eight-server.sh start|status|verify-social|verify-events ORDER_ID|stop' >&2; exit 2 ;;
esac
