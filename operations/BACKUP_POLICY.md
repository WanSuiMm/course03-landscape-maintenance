# PostgreSQL 17 Backup Policy

## 中文实施/状态摘要

- 本文是园林养护课设的备份策略与运维流程设计稿，尚未部署；本次没有创建计划任务、运行备份或访问受保护数据。
- 拟定北京时间每天 02:00 执行一次物理基备份：周一至周六做增量备份，周日做每周全量备份，**周日全量替代当晚增量，不重复执行**。WAL 应持续归档，另在每天 08:00 检查归档完整性和异地确认延迟。
- 拟定 PITR 保留目标为 35 天；全量、所依赖的完整增量链及所需 WAL 至少保留 49 天，并按依赖关系决定何时可清理。RPO 15 分钟、RTO 4 小时是待演练验证的目标，不是实测结果。
- 现有证据仅证明隔离环境中 PostgreSQL 17.11 基础备份校验、具名恢复点 PITR，以及单独的逻辑备份恢复通过；尚未证明增量链恢复、定时执行或异地加密访问。AWS 和实际异地目的地均未配置。

**Status: proposed design only.** This policy has not been deployed. No backup schedule, WAL archiver, offsite destination, AWS account/bucket, encryption key, or restore credentials have been provisioned by this change. Do not interpret the targets below as measured service levels.

## Scope and evidence

This policy covers the complete PostgreSQL cluster used by the landscape-maintenance coursework, including physical backups and WAL needed for point-in-time recovery (PITR). PostgreSQL 17 incremental backups are cluster-level backups, not per-database or per-table backups.

The isolated 2026-12-06 PostgreSQL 17.11 technical acceptance reports a successful base-backup integrity check and a PITR restore to the named point `course03_technical_cut`; markers on either side of that point and selected application data were checked. It also reports a separate `pg_dump` restore whose 26 table row counts and selected order record matched. See the [acceptance summary](../RESULTS.md), [backup verification log](../RESULTS.md), [PITR server log](../RESULTS.md), and [logical restore snapshot](../RESULTS.md). The logical restore is not a WAL-based PITR source. These are isolated checks, not evidence of a recurring backup service, incremental-chain restore, offsite recovery, production load, or a measured RPO/RTO.

## Recovery objectives

| Objective | Proposed target | Status |
| --- | --- | --- |
| PITR lookback | At least 35 days | Policy target; not currently provided |
| RPO for loss of the primary host | At most 15 minutes of committed data, based on WAL durably confirmed at the offsite destination | Design objective; not measured |
| RTO | Service restored and validated within 4 hours of recovery decision | Design objective; not measured |

These targets must be revisited after destination selection, data-volume measurement, and timed restore drills. A locally queued WAL file does not count toward the offsite RPO: count only WAL whose remote durable write and integrity check have succeeded.

## Proposed schedule

Times below use Asia/Shanghai. They are a design schedule only; no timers or jobs are being created.

| When | Required action |
| --- | --- |
| Continuously | Archive each completed WAL segment and required timeline-history file. Transfer it to the offsite store promptly; confirm durable remote receipt and integrity before reporting the archive operation successful. Retry failures, alert on a growing queue or a remote-confirmed WAL gap, and never silently discard a segment. |
| Monday-Saturday, 02:00 | Run one `pg_basebackup` incremental each night, referencing the immediately preceding successful backup manifest. Publish an inventory record linking it to its parent. |
| Sunday, 02:00 | Run one new full `pg_basebackup`; it replaces that night's incremental and begins a fresh chain. Do not run an additional incremental on Sunday. Upload only after the backup has completed and passed verification. |
| Daily, by 08:00 | Review the previous backup result, parent-chain inventory, latest remotely confirmed WAL position, archive errors/lag, and offsite copy verification. Treat any missing run, broken chain, or WAL gap as a failed protection objective and escalate; do not prune older recovery material. |
| After each full or incremental | Verify the backup artifact and manifest with PostgreSQL 17 tools; confirm the offsite object is readable and matches the uploaded checksum. A successful upload alone is not a restore test. |
| Monthly | Restore a selected point from the offsite copy into an isolated PostgreSQL 17 environment. Validate startup, target reached, and application-level invariants; record actual elapsed time and evidence. |
| Quarterly | Exercise recovery credentials and encryption-key retrieval from the separate recovery identity, then complete an offsite restore drill. Record access failures and actual RPO/RTO. |

WAL must be archived continuously, not collected in one daily batch: daily review is an audit cadence, not the WAL transfer cadence. To meet the proposed 15-minute offsite RPO even during low write activity, select and validate a WAL segment-switch/archival interval (for example, evaluate `archive_timeout`) and monitor remote-confirmed lag. Do not apply a setting from this document without measuring its storage and transfer effects.

## Retention and chain integrity

- Preserve at least 35 days of PITR coverage. Retain full backups, every incremental backup required to reconstruct any retained point, and the required WAL for **at least 49 days**. The extra 14 days cover the weekly-full boundary and a missed or delayed cycle; extend retention whenever dependency analysis requires it.
- Model each weekly chain as `Sunday full -> Monday incremental -> ... -> Saturday incremental -> next Sunday full`. Each incremental references the immediately preceding successful backup. A new Sunday full starts a new chain; never treat a missing incremental as a valid link.
- Record each backup's unique ID, timestamp/time zone, PostgreSQL major/minor version, system identifier, timeline, start/end LSN, backup type, parent backup ID and manifest checksum, verification result, offsite object ID, and remote-confirmation time. Keep this inventory and the manifests with access controls and versioning separate from the database host.
- Retention is dependency-aware, not a simple age-based delete. Do not remove a full backup while any retained incremental depends on it; do not remove an intermediate incremental while a retained descendant depends on it; do not remove WAL or timeline-history files needed by any retained recovery point. Delete a chain only after no point in the PITR window can depend on it and the 49-day minimum has elapsed.
- Keep WAL timeline-history files longer than the WAL-segment retention where inexpensive. On a missing segment, unknown parent, invalid manifest, or failed verification, stop pruning and mark the affected recovery window unavailable until repaired and tested.

## Offsite storage and access controls

The offsite destination is **not provisioned**. AWS/S3 is not configured or selected as an actual destination. Before enabling this policy, choose a separate failure domain and provision a private destination with:

- Encryption in transit (TLS) and at rest, using either client-side encryption or a managed key whose recovery path is independent of the database host. Test key retrieval as part of restore drills.
- Separate, least-privilege identities for backup writes, routine verification/restore reads, and retention administration. Require MFA for human access, audit access, and protect deletion/retention controls from the routine backup identity.
- Versioning or equivalent recovery from accidental overwrite/deletion, and immutable retention where supported and approved. WAL uploads must be idempotent: an existing object name is acceptable only when its contents match; a conflict is an error.
- A verified restore path that downloads both the required backup chain and WAL using the separate recovery identity. A local copy on the database host or the same storage/control plane is not an offsite copy.

Do not place credentials, access tokens, private keys, or decrypted backup data in this repository, command history, or routine logs. Until the destination, key custody, and access test exist, report offsite protection as **not available**, not as protected.

## PostgreSQL 17 prerequisites and restore procedure

Before scheduling incremental backups, verify on the target server that `summarize_wal` is enabled and that `wal_level` is not `minimal`; PostgreSQL 17 needs WAL summaries to produce incrementals. Set `wal_summary_keep_time` long enough to cover the interval between a successful parent backup and the next incremental, including retry/outage margin. WAL archiving must be working before the first physical backup. Missing WAL summaries require a new full baseline rather than a claimed incremental success.

For a restore, use PostgreSQL 17 utilities and an isolated target. Identify the latest usable backup at or before the requested recovery point; retrieve its full backup and every required incremental ancestor in order, plus a continuous set of archived WAL and timeline-history files. Verify the artifacts, then use `pg_combinebackup` from oldest to newest to reconstruct a synthetic full backup. Configure archive retrieval and the intended recovery target, start with `recovery.signal`, and keep application access blocked until recovery reaches the target and validation succeeds. Check database readiness, expected restore-point boundary markers, and application-level invariants; record the selected chain, target time/timeline, remote copy identifiers, errors, and elapsed time. Never restore over the source as part of a drill.

`pg_verifybackup` checks a backup against its manifest but is not a substitute for a server restore. `pg_combinebackup` checks chain relationships but does not track retention dependencies or prove each input is intact. Both integrity checks and isolated restore drills are required.

## PostgreSQL references

- [PostgreSQL 17 `pg_basebackup`](https://www.postgresql.org/docs/17/app-pgbasebackup.html) - full and incremental backup options, manifests, WAL collection, and checksums.
- [PostgreSQL 17 continuous archiving and PITR](https://www.postgresql.org/docs/17/continuous-archiving.html) - WAL archive continuity, incremental-backup requirements, and recovery procedure.
- [PostgreSQL 17 `pg_combinebackup`](https://www.postgresql.org/docs/17/app-pgcombinebackup.html) - reconstructing an incremental chain and its dependency limits.
- [PostgreSQL 17 `pg_verifybackup`](https://www.postgresql.org/docs/17/app-pgverifybackup.html) - manifest-based backup integrity checks and their limits.
- [PostgreSQL 17 WAL configuration](https://www.postgresql.org/docs/17/runtime-config-wal.html) - `archive_timeout`, WAL archiving, and WAL summarization settings.
