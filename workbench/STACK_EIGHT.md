# 园林养护八进程配置

这是原 Electron 浏览器的独立课程配置，不替换原浏览器、Agent 或离线演示快捷方式。
P1-P8 指应用职责，不包括 Chromium 渲染器、SSH 隧道、PostgreSQL 或启动器。

| 位置 | 角色 | 入口 |
| --- | --- | --- |
| Windows | P1 Electron 控制与界面 | `client/desktop/start.mjs --course03-stack` |
| Windows | P2 桌面 Agent 任务运行 | Electron 子进程，复用原 Harness；原浏览器授权检查留在 P1 |
| Windows | P3 园林工作台客户端 | Electron 子进程，经 SSH 转发访问 P4 |
| 服务器 | P4 园林工作台服务 | 原 Go/gRPC `cmd/p3`，只绑定回环 |
| 服务器 | P5 内容服务 | 原 Go `cmd/content-api`，使用独立课程内容库 |
| 服务器 | P6 Feed Worker | 原 Go `cmd/feed-worker`，使用与 P5 相同的课程内容库 |
| 服务器 | P7 工单事件转发 | `cmd/course03-events relay` |
| 服务器 | P8 工单事件统计 | `cmd/course03-events analytics` |

园林链路是 P1 → P3 → P4 → PostgreSQL → P7 → P8。P2 保留浏览器
Agent，不自动提交工单。P5/P6 保留原项目内容链路，**不接收或发布园林工单**。
本八进程配置的 P8 仍用 PostgreSQL，统计的是工单事件，不是原社区压测指标。
另有独立的 [ClickHouse 工单快照统计](CLICKHOUSE.md)，不会替换本配置。

## 部署

用 [Build-Course03Eight.ps1](scripts/Build-Course03Eight.ps1) 为服务器目标
`linux/amd64` 编译四个二进制。需要 Go 1.26 或更新版本和新的 D 盘构建目录；
内容服务缺少的第三方校验项只在该目录的模块副本中解析，不改原仓库锁定文件。

| 工作目录 | 构建入口 | 二进制 |
| --- | --- | --- |
| `workbench` | `./cmd/p3` | `p3` |
| 同上 | `./cmd/course03-events` | `course03-events` |
| `reused/content-go` | `./cmd/content-api` | `content-api` |
| 同上 | `./cmd/feed-worker` | `feed-worker` |

在已配置可信主机密钥的 ZeroTier SSH 连接上，用
[Deploy-Course03Eight.ps1](scripts/Deploy-Course03Eight.ps1) 传输构建产物并启动。
需提供 `SshTarget`、一个新的 `RemoteRoot` 和 `BinaryDirectory`。
服务器脚本创建独立 PostgreSQL 实例与两个数据库，不连接已有科研、社区或课程验收库；
五个应用进程任一退出，监督器会关闭本次隔离实例。日志与数据库文件保留。
同一台服务器的固定课程端口仅支持一套此配置同时运行。

用 [Start-Course03Eight.ps1](scripts/Start-Course03Eight.ps1) 开桌面，给出同一组
`SshTarget`、`RemoteRoot`，再提供 Electron 开发运行时的 `ElectronPath` 和独立的
`ProfileDirectory`。请先按原桌面说明准备生产依赖。启动器只在 Electron
会话期间维护 SSH 隧道；不把工作台令牌放在启动参数或收据里。

`-VerifyOnly` 必须用新桌面配置目录，会创建并派发一张合成课程工单，
记录三个本地 PID 和工单 ID，不配置模型、不运行 Agent 任务。
服务器端由 [stack-eight-server.sh](scripts/stack-eight-server.sh) 使用
`status` 输出五个经过可执行文件核对的 PID；用同一脚本的 `stop` 停止此部署。
仅凭 PID 不等于业务链路通过：课程验收应另核对工单、事件转发及统计记录。

角色凭据与备份恢复另见[技术验收](TECHNICAL_ACCEPTANCE.md)。此前常用桌面
演示仍是独立共享令牌配置，不把其登录能力与角色验收实例混为一谈。
