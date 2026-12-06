# 城市园林绿化智慧养护系统 · 课设 03

独立的数据库课程设计。Electron 提供园林养护工作台，Go/gRPC 负责工单操作，
PostgreSQL 是工单事实来源，ClickHouse 在独立统计配置中按状态和养护类型计算工单快照。
本仓库不是三个简历项目的合并仓库，不包含其历史压测数据。

## 从这里开始

1. [数据库设计与 SQL](database/README.md)：五条业务线、建表、合成样例、查询与两条查询优化。
2. [桌面端依赖与离线入口](client/README.md)、[Go 工作台与 gRPC](workbench/README.md)。
3. [八进程配置](workbench/STACK_EIGHT.md)、[ClickHouse 统计配置](workbench/CLICKHOUSE.md)、
   [权限与恢复复核](workbench/TECHNICAL_ACCEPTANCE.md)。八进程配置与 ClickHouse 桌面统计是两个启动方式。
4. [实测结果与边界](RESULTS.md)：区分功能验收、小样本查询对照和未测试的生产负载。
5. [E-R 底稿与范式论证](design/README.md)、[三维扩展分析](design/EXPANSION.md)、
   [密码模式和工单审计](workbench/PASSWORD_SECURITY.md)、[备份策略](operations/BACKUP_POLICY.md)。
   [AI 辅助设计公开摘要](docs/AI_DESIGN_SUMMARY.md)不含聊天原文和个人分工。

[Electron 工单统计截图](docs/statistics.png)

## 运行说明

先准备独立 PostgreSQL 和桌面 profile。各部署入口要求新的 `c03_*` 服务器目录；
Linux 验收脚本从 `pg_config --bindir` 定位 PostgreSQL，也可设置 `COURSE03_PG_BIN`。
使用已授权的 SSH 目标。工单服务和统计服务使用回环与 SSH 转发，凭据通过私有环境变量传递。
不要把课程部署接到已有业务数据库或浏览器 profile。

`reused/content-go/` 只包含八进程配置所需的内容 API 和 Feed Worker。
老师原件、原始日志、账号配置、构建产物、服务器地址和真实业务数据不随仓库分发。
