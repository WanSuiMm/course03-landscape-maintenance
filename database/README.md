# Topic 03: Urban Greening Maintenance (PostgreSQL)

This folder is an isolated PostgreSQL course-design deliverable. It does not
change the ContentPlatform application schema or its migrations. The database
objects live in the dedicated `course03_greening` schema. The [Go P3 adapter](../workbench/README.md)
reads this schema; `landscape` is a workspace identifier, not a PostgreSQL schema.

## Assignment requirements extracted

The course task book (not redistributed)
defines five business lines: green-space/ancient-tree/plant resources;
maintenance plans, work orders, work logs and material details; pest monitoring
and treatment; irrigation/facility inspection; and adoption/fulfillment/public
feedback. Important rules represented here include nullable work-order plans,
one-way work-order progression, rework as a new linked order, a green-space to
plant-species uniqueness rule, chemical-treatment safety fields and 7–15 day
follow-up, water totals through facilities, typed adoption targets, and feedback
closure evidence.

The task book also calls for a selected DBMS (MySQL 8.0 or another chosen DBMS),
repeatable DDL, at least 10 test rows per table, five multi-relation business
queries, three role-oriented views per business line, at least one trigger or
procedure per line, and two complex query optimizations with equivalent results
and EXPLAIN evidence. It explicitly prohibits invented timings. The seed in this
folder is deterministic and synthetic; its fixture-only names and reserved
`.invalid` contact addresses are not real organizations or people.

The task book gives no repeat-chemical warning interval. The pest trigger emits
a warning only when `course03.repeat_pesticide_warning_days` is explicitly
configured by the deployment; no policy threshold is invented here.

## Contents

- `sql/001_schema.sql`: PostgreSQL 15+ schema, constraints, role-oriented views,
  and business triggers. The six work-order states are
  `pending_dispatch`, `dispatched`, `in_progress`, `completed`, `accepted`, and
  `voided`, corresponding respectively to 待派单, 已派单, 作业中, 已完工, 已验收,
  and 已作废. A new order starts at
  `pending_dispatch`; a plan may be absent for a temporary order, but a team and
  maintenance type are required. `title` may be null for historical rows,
  `detail` defaults to an empty string, and `required_due_at` is nullable at the
  database layer for seed/history rows (the service must require it on creation).
  Dispatch/start/completion timestamps are recorded on transitions.
  Acceptance is never inferred: an authorized reviewer, timestamp, and explicit
  `passed` or `rejected` outcome are required. A rejected completed order can be
  referenced by a new rework order.
- `sql/002_seed.sql`: repeatable fixture data, at least 10 rows in every table.
- `sql/003_business_queries.sql`: five multi-table query examples covering
  joins, aggregates, windows, subqueries, null handling, ordering and paging.
- `sql/004_optimize_irrigation.sql` and `sql/005_optimize_work_orders.sql`:
  two before/after rewrites, result-equivalence checks, and
  `EXPLAIN (ANALYZE, BUFFERS)` statements.
- `sql/006_query_pairs.sql`: three business questions per line, two SQL
  variants per question, duplicate-sensitive result comparison, and optional
  execution plans. The variants show different join/aggregation strategies;
  they are not all proposed as optimizations.
- `sql/007_fixture_checks.sql`: checks all 26 tables for at least ten rows
  each and verifies five rejected changes. Run against a fresh seeded
  database; the probes use fixed fixture IDs and roll back.

### Go P3 adapter mapping

- Sites: `green_spaces`; the work-order site FK is `green_space_id` referencing
  `green_spaces.id`.
- Assets: `irrigation_facilities` for facility assets; inspections:
  `facility_inspections`.
- Work-order API: `id` -> `work_orders.id`; `title` -> nullable `title`;
  `status` -> the six task-book values; `site` -> joined `green_spaces.name`;
  `detail` -> non-null `detail`; `updatedAt` -> `updated_at`.
- `work_orders.id` is the work-order number (generated identity). Create must
  supply `green_space_id`, `maintenance_type`, `assigned_team_id`, and
  `required_due_at`. The schema permits a null due date
  only for fixture/history rows; service creation must reject it. `plan_id` is
  optional. The UI chooses the real team, maintenance type, and deadline.

For the P3 workflow, `trg_guard_work_order_flow` enforces
`pending_dispatch -> dispatched -> in_progress -> completed` (with the task-book
void paths before completion). Each transition may be sent as one SQL `UPDATE`
that changes `status`; the same `BEFORE` trigger fills `assigned_at`,
`started_at`, or `completed_at` with the statement timestamp when the caller did
not supply one. Explicit timestamps are preserved. Moving to `accepted`
requires a separate explicit decision by an active reviewer. A rejected decision
retains `completed` status and a reason; one linked pending rework order may be
created for that original. Existing course schemas can reapply `001_schema.sql`;
if pre-existing duplicate child links prevent the new unique index, reconcile
them explicitly rather than deleting or overwriting history.
The work-order columns are `title text` (nullable),
`detail text NOT NULL DEFAULT ''`, `required_due_at timestamptz` (nullable in SQL;
required by service on create), required `assigned_team_id`, and required
`maintenance_type`.

## Run and verify

Use a disposable PostgreSQL 15+ database, not the ContentPlatform database.
See [the isolated PostgreSQL acceptance record](../RESULTS.md)
for the tested review and rework path. The optimizer
scripts create indexes only inside a transaction and roll them back; run them
against the designated server when performance evidence is authorized. Their
plans and elapsed times depend on the server and its data and are intentionally
not pre-filled.

From the workspace root, load schema and fixtures with `psql`:

```powershell
$dbName = 'course03_greening_test'
psql -X -v ON_ERROR_STOP=1 -d $dbName -f database/sql/001_schema.sql
psql -X -v ON_ERROR_STOP=1 -d $dbName -f database/sql/002_seed.sql
psql -X -v ON_ERROR_STOP=1 -d $dbName -f database/sql/003_business_queries.sql
psql -X -v ON_ERROR_STOP=1 -d $dbName -f database/sql/004_optimize_irrigation.sql
psql -X -v ON_ERROR_STOP=1 -d $dbName -f database/sql/005_optimize_work_orders.sql
psql -X -v ON_ERROR_STOP=1 -d $dbName -f database/sql/007_fixture_checks.sql
psql -X -v ON_ERROR_STOP=1 -v pair_plans=on -v pair_order=ab -d $dbName -f database/sql/006_query_pairs.sql
```

The two optimizer scripts are self-contained: each reports the baseline plan,
creates its candidate index transactionally, reports the rewritten plan, checks
both directions with `EXCEPT ALL`, and rolls back. A zero mismatch count proves
result equivalence for the selected inputs; it does not prove a speedup. Use the
same data snapshot and parameters for both variants, retain the actual server
version/data size/hardware, and report measured medians only after repeated
server-side runs. A small fixture is for correctness, not a performance claim.

The dedicated server helper `verify-isolated.sh` takes copies of the five SQL
inputs it reads (001, 002, 003, 006, 007) in a fresh course-only directory. It
starts a private Unix socket, reruns DDL and fixtures, alternates pair execution
order, and stops its PostgreSQL instance. It does not deploy Electron or P3.
See [the SQL pair audit](../RESULTS.md) for measured
medians, execution plans, observed coverage, and limitations.

## Scope still outside this database-only delivery

ER diagrams, the Go/Java persistence layer, application authentication and
session handling, production role provisioning, backup execution/PITR, screenshots,
the AI-use log, and measured server plans/timings remain course-team or
server-side work. The schema includes the audit-relevant business records and
least-privilege-oriented views. In deployment, grant application roles access to
their views and withhold direct base-table access; this folder does not create
cluster roles or claim a complete security/backup deployment.
