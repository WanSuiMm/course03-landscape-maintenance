# 增量表的范式和数据边界

这里只讨论八进程事件和密码模式新增的 8 张 PostgreSQL 表。
原 26 张业务表见[逐表分析](../design/3nf-analysis.md)。

| 表 | 候选键及主要函数依赖 | 判断与边界 |
| --- | --- | --- |
| `workspace_accounts` | `id`、`username` 各可确定密码哈希、角色、绑定的验收人员、活动状态与锁定状态。 | 不存验收人员姓名等由人员编号决定的属性；在现有最小依赖集合下满足 3NF。角色为验收员当且仅当验收人员 ID 非空，不表示角色决定具体人员。 |
| `workspace_sessions` | `token_hash → account_id, created_at, last_seen_at`。 | 同一账号可多会话；不复制角色或密码，角色实时取自账号表。当前依赖下满足 3NF。 |
| `work_order_audit` | `id → account_id, database_login, recorded_at, work_order_id, action, changed_fields, before_values, after_values`。 | 审计不是订单主表。字段数组与 JSON 是保留历史的快照载荷，不按原子列模型宣称严格 1NF/3NF；如要按字段值做常规查询，可拆审计头/审计字段明细。 |
| `work_order_event_outbox` | `event_id → work_order_id, event_type, from_status, to_status, occurred_at, relayed_at`。 | 工单号不能唯一标识事件。状态前后值描述事件瞬间，不是工单当前状态。 |
| `work_order_event_ledger` | `outbox_event_id →` 事件内容及记录、投影时间。 | 行内按键存储；事件内容跨表复制是留存副本，不能从“行内满足主键依赖”推出跨表没有冗余。 |
| `work_order_event_relay_receipts` | `outbox_event_id → relayed_at`。 | 主键限制每个事件最多一张转发收据。 |
| `work_order_event_analytics_applied` | `outbox_event_id → applied_at`。 | 按事件唯一约束防止重复应用。 |
| `work_order_event_analytics_counts` | `(event_day,event_type,from_status,to_status) →` 计数及首次/末次时间。 | 聚合是可重建的派生数据，不是业务事实，不能独立于事件账本改写。 |

ClickHouse 的工单快照是独立分析副本，不纳入 PostgreSQL 关系模式的 3NF 判定。
主库 26 表、事件扩展 5 表、账号审计扩展 3 表不是同一时点或每个部署必装的表数。
