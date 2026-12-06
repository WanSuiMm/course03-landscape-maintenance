# 03 城市园林绿化智慧养护：P3 工作台

可选的 [八进程配置](STACK_EIGHT.md) 以独立模式启动本地三角色与服务器五角色。
可选的 [ClickHouse 工单统计](CLICKHOUSE.md) 单独运行，不改变这套配置或工单写入。
下文保留原单工作台模式的接口与联调范围，不将旧实验当作八进程的实测证据。

这是接入既有 Electron 浏览器的第一轮课程设计代码，非最终提交材料。不增加独立 Web 界面，不改原 CreatorDesk 创作业务，不替换 Agent 执行链。现有 Go 社区服务、Feed Worker、搜索和简历证据保留；本轮未测它们的端到端性能。

## 调用与职责

```text
Electron renderer -> sandboxed preload IPC -> Electron main
  -> workspace.v1.WorkspaceService over gRPC -> P3 Controller
  -> landscape adapter -> PostgreSQL course03_greening

Electron original Agent UI -> original desktop Agent runtime (unchanged)
```

- 通用 Controller 负责工作台注册、资源和写入能力校验、有界列表、统一错误；不知道园林表结构。
- 园林适配器覆盖绿地、古树、工单、病虫害、灌溉、巡检和公众服务的业务视图。回传认养和反馈列表时不包含联系人、联系方式和反馈人的姓名。分页以更新时间和 ID 排序；并发变更期间不是快照分页。
- 工单从绿地、同单位的可选班组和作业类型创建。待派单、已派单、作业中、已完工按预期前态更新，禁止跳步和回退。完工后由操作者选择有效验收人员并填写结论：通过进入已验收，不通过必须填写原因并保留原单；返工创建一张关联原单的新工单，需重新填写未来的完成时间。工单写入由操作者提交，不由 Agent 自动执行。
- 当前 gRPC 入口使用课程工作台共享令牌；选择有验收资格的人员是业务记录，不等于已实现每位验收人员的独立登录或身份签名。
- P3 是独立的 Go 工作台入口，同一进程可注册其他适配器。不要求加入 ClickHouse。现有社区、Feed 和检索不是首版园林工单写入的依赖，也不把试用分支叫成现有五进程部署已经全部联通。

建议沿用现有进程角色来部署，而不是为每个课设模块启动新进程：

| 角色 | 现有入口 | 03 接入位置 |
| --- | --- | --- |
| Agent 执行 | micro-DSH TypeScript Harness | 保留原执行，园林记录可由操作者加入草稿 |
| Agent 调度 | micro-DSH Go runtime | 保留会话、队列和事件；原桌面执行入口不被替换 |
| 业务工作台 | 本目录 P3 | 同一 gRPC 服务挂载园林适配器 |
| 社区与搜索 | ContentPlatform Go API | 保留原功能；未来只接经过审核的园林发布内容 |
| 异步分发 | ContentPlatform Go Feed Worker | 保留原任务与收据；目前不消费工单 |

这是角色分工，不是已运行的五进程验收回执。PostgreSQL 是公共基础设施，不计入上表的应用进程。

## 启动和联调

1. 按 [数据库脚本说明](../database/README.md) 在指定验收服务器上创建**隔离课程数据库**并应用当前迁移。Web、社区和科研数据库均不应作为连接目标。
2. 为已有的专用非管理员登录用 [permissions.sql](permissions.sql) 授权（`psql -X -v ON_ERROR_STOP=1 -v p3_role=course03_p3 -f permissions.sql`）。通过服务器私有环境设置 `P3_DATABASE_URL` 和随机的 `P3_WORKSPACE_TOKEN`（至少 24 字节）。从本目录构建 `go build ./cmd/p3`，再在服务器运行编译产物。默认只监听 `127.0.0.1:8743`。
3. 跨机使用登记的 SSH 别名转发 P3 回环端口：`ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8743:127.0.0.1:8743 COURSE_SSH_ALIAS`。Electron 主进程读取 `P3_WORKSPACE_ADDRESS` 和同一个 `P3_WORKSPACE_TOKEN`，不向页面传令牌。不要把令牌写入终端命令记录或提交。
4. 从已有桌面入口打开「园林养护」，核对绿地和各业务台账。验收应覆盖有效工单、错误班组、过期时间、同一状态重复提交、越级操作、缺失令牌和服务掉线，同时确认原 Agent 仍可打开。

开发接口见 [workspace.proto](api/workspace.proto)。变更接口后从本目录运行 `protoc --go_out=paths=source_relative:. --go-grpc_out=paths=source_relative:. api/workspace.proto`；已采用 `protoc-gen-go v1.36.9` 与 `protoc-gen-go-grpc v1.5.1`。开发环境中给 Electron 安装其桌面包中声明的 gRPC 依赖；使用原桌面打包脚本时，生产依赖目录须同时包含 `@grpc/grpc-js` 和 `@grpc/proto-loader`，加 `--workspace-proto=当次的workspace.proto路径` 将同版协议放到安装包内。

## 课设核验边界

任务书要求覆盖五条业务线，至少两条复杂查询须真实记录优化前后执行计划和多次耗时中位数。优化脚本和历史简历压测材料是不同证据，不能混用。联调、优化的实际执行回执及老师要求的图、报告、人工复核和答辩材料不由第一轮源码替代。

2026-12-03 AI 使用记录（本轮真实条目）：以任务书和既有三个项目为输入，生成通用 gRPC 工作台合同、园林持久层和桌面页面草案。采用独立主题 schema 和按前态更新，依据任务书的五业务线和工单单向约束；拒绝复用简历数字作为课设优化结果。人工核验待小组进行，不代签，不补写未发生的日志。
