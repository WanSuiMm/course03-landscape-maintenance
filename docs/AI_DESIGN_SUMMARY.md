# AI 辅助设计公开摘要

本摘要概括有公开代码或验收支撑的技术取舍，不转载私人聊天或组员记录。
编号对应课程内整理用索引，不代表个人分工或人工核验签字。

| 编号 | 技术取舍与可核对结果 |
| --- | --- |
| G01 | 选园林养护五条业务线，与原简历项目分开。[数据库说明](../database/README.md) |
| G02 | 选择 Electron 工作台，保留原 Agent 入口；未把初始化当作模型任务验收。[桌面](../client/README.md) |
| G03 | gRPC 合同与园林 SQL 分开，操作按前态约束。[接口](../workbench/api/workspace.proto) |
| G04 | 查询对照使用隔离 PostgreSQL，保留小样本限制，不引用简历性能数字。[结果](../RESULTS.md) |
| G05 | 离线演示与联网验收分开，避免共享真实业务库。[桌面配置](../client/README.md) |
| G06 | 用独立客户端和数据库读回检验工单持久化。[工作台](../workbench/README.md) |
| G07 | 验收失败保留原单，另开关联返工单，重复请求受约束。[结果](../RESULTS.md) |
| G08 | 园林事件链与内容 Feed 不混用，按进程职责验收。[八进程配置](../workbench/STACK_EIGHT.md) |
| G09 | 区分任务书全项与 SQL 已验收项目，未运行的场景不算通过。[SQL](../database/README.md) |
| G10 | 用角色拒绝用例和恢复点前后标记验证隔离与恢复。[技术验收](../workbench/TECHNICAL_ACCEPTANCE.md) |
| G11 | PostgreSQL 持有工单事务，ClickHouse 统计不可用时不阻断派单。[统计](../workbench/CLICKHOUSE.md) |
| G12 | Electron 页面先读已发布快照，显式刷新后对账。[截图](statistics.png) |
| G13 | 03 单独成项目，对外不发布原简历证明和原始数据。[目录入口](../README.md) |
| G14 | 公开版发布前只保留可复建源码与脱敏摘要；不是向教师提交。 |

原 26 表的[范式论证](../design/3nf-analysis.md)与六份[可编辑 E-R 底稿](../design/README.md)
均不替代小组人工定稿。公开版不证明会议、个人分工或确认过的人工核验。
