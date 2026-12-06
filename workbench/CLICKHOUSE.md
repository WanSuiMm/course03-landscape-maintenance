# 03 工单统计：PostgreSQL + ClickHouse

[ZeroTier 服务器实测结果](../RESULTS.md)

PostgreSQL 是工单的唯一事实来源：创建、派发、完工、验收和返工继续由原 P3
处理。可选的 `course03-clickhouse` 命令从 PostgreSQL 读取当前工单的
状态和养护类型，将快照发到 ClickHouse；统计的分组和计数在 ClickHouse
执行。快照不含标题、人员、备注或联系方式。

这是**当前工单分布**，不是工单事件流、时延指标或原八进程 P8 的事件统计。
命令显式刷新；刷新前看到的是上一份已发布的快照，不是实时数据库状态。
ClickHouse 不参与工单事务、不会反写 PostgreSQL，也不替换八进程演示里的 P8。

## 使用

1. 在专用于 03 的 PostgreSQL 数据库用管理员执行 [只读授权](sql/011_clickhouse_reader.sql)，
   用这个角色的连接串配置 `COURSE03_PG_DSN`。已有同名角色时先核对权限，
   不要通过重复执行脚本覆盖已有角色。
2. 配置独立 ClickHouse 的 `COURSE03_CLICKHOUSE_URL` 和专用账号
   `COURSE03_CLICKHOUSE_USER`、`COURSE03_CLICKHOUSE_PASSWORD`。
   在同一服务器只绑定回环地址；跨机使用受保护的 HTTPS，不在命令行写入凭据。
   每个 ClickHouse 实例的 `course03_statistics` 只连接一个 PostgreSQL 来源。
3. 从本目录运行 `go build ./cmd/course03-clickhouse`，将二进制放到服务器。
   运行 `course03-clickhouse sync` 发布快照，再运行
   `course03-clickhouse stats`。输出为三列 TSV：状态、养护类型、工单数。
   统计命令不需要 PostgreSQL 连接串。没有后台自动刷新。

## Electron 统计页

[实际界面和 ZeroTier 实测](../RESULTS.md)。

使用独立的 [启动器](scripts/Start-Course03Statistics.ps1)。先用
`Test-Course03ClickHouse.ps1 -DeployOnly` 将程序部署到新的验收目录，再把同一
`SshTarget`、`RemoteRoot`，以及 Electron 可执行文件和全新的本机
`ProfileDirectory` 交给启动器。`-VerifyOnly` 自动验证快照和刷新，正常启动不带该参数。

在「园林养护」选择「工单统计」。打开页面只读当前 ClickHouse 快照；「刷新」
从 PostgreSQL 重建快照，再从 ClickHouse 返回按状态、养护类型分组的计数。
园林工单仍使用现有 P3 的 gRPC 接口；统计服务走同一 ZeroTier SSH 连接的另一个
本机回环转发，凭据留在 Electron 主进程。旧八进程启动入口不启用统计页。

## 服务器验收

入口：[Test-Course03ClickHouse.ps1](scripts/Test-Course03ClickHouse.ps1)。
用 `-SshTarget` 指定 ZeroTier 目标，`-RemoteRoot` 指向
`/path/to/c03_ch_...` 下未使用的新目录，另传 `-GoPath` 和
`-StageDirectory`。验收会下载并校验固定版本的
[ClickHouse 官方软件包](https://packages.clickhouse.com/)，启动新的隔离实例；
不使用系统级安装，不使用既有演示数据库，结束后关闭临时进程。
