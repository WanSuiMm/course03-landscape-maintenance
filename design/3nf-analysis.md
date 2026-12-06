# 原 26 张业务表的逐表范式论证

依据：[DDL](../database/sql/001_schema.sql)、[字段字典](../docs/column-dictionary.csv)、
[实测约束清单](../docs/constraints.csv)。新增认证与事件表见[增量表](../workbench/EXTENSION_TABLES.md)。

所有 26 张基线表主键均为 `id`。表中列出其余候选键和需要确认的非键依赖；每个候选键决定该行所有属性。
“满足”指在**当前有据可查的依赖**下满足 3NF，不是因为用了自增 ID 就自动满足。
`(id, green_space_id)` 是配合复合外键的超键，不是额外候选键；可空的返工父单也不是全表候选键。

| 表 | 键、依赖与范式判断 |
| --- | --- |
| `administrative_districts` | `code →` 区名等，另有候选键 `code`；满足，不假定区名全局唯一。 |
| `maintenance_units` | `code →` 单位名称、所属区；满足，不复制区名。 |
| `maintenance_teams` | `code →` 班组名称、单位、活动状态；满足，不复制单位属性。 |
| `staff_members` | `staff_code →` 显示名、人员类别、所属单位；满足，不以名称当键。 |
| `green_spaces` | `code →` 绿地、行政区、养护单位等。若规定单位不能跨区作业，则 `maintenance_unit_id → district_id` 构成传递依赖；现有 DDL 未作该规定，须确认管理语义。 |
| `plant_species` | `code →` 物种属性；满足，不凭名称假定唯一。 |
| `plant_configurations` | `(green_space_id,plant_species_id) →` 数量、面积、时间和状态；依赖完整组合键，满足。 |
| `ancient_trees` | `code →` 古树档案；`restoration_count` 是复壮明细派生缓存，由触发器刷新，需对账；可改用实时聚合视图。 |
| `tree_restoration_records` | `id →` 古树、执行单位、复壮时间和记录；满足，古树不能决定某次复壮。 |
| `maintenance_plans` | `code →` 计划绿地、班组、作业类型、周期等；满足。 |
| `work_orders` | `id →` 工单属性。有计划时 `plan_id → green_space_id`，是条件性冗余；为了也支持临时工单而统一存绿地，由复合外键防止不一致。严格去冗余可拆有计划与临时工单来源。 |
| `work_logs` | `id →` 工单、作业人、工时与当次作业条件；满足，不把工单编号当日志键。 |
| `materials` | `code →` 物料字典属性；满足，实际领用与该行相互独立。 |
| `work_order_materials` | `id →` 作业记录、物料、领用数量、记录单位与单价。单价是发生时事实；如果制度要求单位永远与物料字典完全相同，则单位是可消除的重复，须确认。 |
| `pest_types` | `code`、`common_name` 各决定种类属性；按现行唯一性满足。 |
| `pesticides` | `code →` 药剂字典属性；满足，实际药量不属于药剂字典。 |
| `pest_observations` | `id →` 场所、物种、病虫害、发生量、监测人和时间；满足，未假定同地同日只监测一次。 |
| `pest_treatments` | `id →` 来源监测、方式、药剂、实际剂量、安全间隔与复核。按当次记录语义满足；若间隔由有效规则唯一决定，应改引用药剂规则版本。 |
| `irrigation_facilities` | `code →` 设施类型、绿地、覆盖和运行状态；满足。状态跨表一致性另由巡检规则维护。 |
| `irrigation_logs` | `id →` 设施、用水、开始结束时间、用水来源及执行人；满足，不重复存绿地。 |
| `facility_inspections` | `id →` 设施、巡检人、问题、处理、费用和完结时间；满足。 |
| `adoption_applications` | `id →` 申请、对象及审批。对象类型与三个互斥外键存在条件冗余，以 CHECK 保持一致；也可改为统一对象超类型，防止无外键的“裸编号”。 |
| `adoption_agreements` | `code`、`application_id` 各决定协议属性；满足，不把签署金额当成申请金额的无条件派生值。 |
| `fulfillment_records` | `(agreement_id,period_number) →` 履约时间、方式、内容、确认人；依赖完整组合键，满足。 |
| `public_feedback` | `id →` 反馈内容、提交人、位置、处理状态及当前回复。按现有依赖满足；当前回复与历史动作可能重叠，须明确哪个是展示快照、哪个是历史事实。 |
| `feedback_actions` | `id →` 反馈单、动作、时间、处理人和说明；满足，一个反馈可以有多次动作。 |

**反例供组员核验**

1. 把物料明细压平到工单，同时在每条物料行复制班组和工时：一单两种物料时，会出现改班组要改多行、统计工时翻倍。现有查询先分别汇总，再关联。[多表查询脚本](../database/sql/003_business_queries.sql)
2. 用一列存绿地的物种列表：不能给单个物种设置完整外键。当前模型把物种配置拆为关系表，重复组合的反例已在[负例测试](../RESULTS.md)被拒绝。
3. 工单在 B 地却关联 A 地计划：去掉复合外键后，派工与资源报表的绿地归属可能互相矛盾。这个例子是**从 DDL 推导的设计反例**，不冒充已有运行证据。

逐表结论仍须组员确认并签字；特别应确认跨区养护、历史物料单位、药剂规则版本及反馈快照语义。
