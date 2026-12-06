# 03 数据库设计底稿

先看[逐表范式论证](3nf-analysis.md)、[扩展影响分析](EXPANSION.md)和
[新增安全与事件表说明](../workbench/EXTENSION_TABLES.md)。[实测字段字典 CSV](../docs/column-dictionary.csv)
与[约束 CSV](../docs/constraints.csv)来自隔离 PostgreSQL 目录查询；
字段来源和更新频率仍需组员按业务确认。底稿不能替代人工定稿。

These files are review material for the Topic 03 course design, not completed assignment figures. The six `.mmd` files are editable Mermaid source drafts derived from the original 26-table schema in [001_schema.sql](../database/sql/001_schema.sql). They are not a substitute for the student's concept-design decisions.

## Required Student Work

Manually redraw the global ER diagram and the five business-line diagrams in Visio, PowerDesigner, or StarUML. Verify every entity, attribute, primary key, relationship, optionality, and cardinality against the task book and SQL. Resolve the open questions in [3nf-analysis.md](3nf-analysis.md), then update the data dictionary and report. Until that manual redraw and student verification are complete, none of these diagrams may be labeled final or complete.

## Draft Files

- [Global ER source](er-global.mmd): all 26 original tables and declared foreign-key relationships.
- [Resource ER source](er-resource.mmd): districts, units, green spaces, plants, ancient trees, and restoration.
- [Work-order ER source](er-work-orders.mmd): plans, orders, logs, staff, teams, and consumed materials.
- [Pest-control ER source](er-pest-control.mmd): observations, pest types, plants, treatments, pesticides, and staff.
- [Irrigation ER source](er-irrigation.mmd): facilities, logs, inspections, spaces, and operators.
- [Public-service ER source](er-public-service.mmd): adoption, agreements, fulfillment, feedback, and handling actions.
- [Table-by-table 3NF analysis](3nf-analysis.md): declared candidate keys, key-based functional dependencies, normalization judgment, and semantic uncertainties.
- [Expansion study](EXPANSION.md): three growth dimensions, two selected design studies, and current evidence boundaries.

## Scope Boundary

The ER drafts represent only the original 26 tables declared in `database/sql/001_schema.sql`. Later event-ledger and technical-role scripts are separate extensions and are not folded into these original-schema diagrams. The expansion proposals are design-only; they do not alter the baseline schema or imply a migration has been implemented.
