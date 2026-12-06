# 课程桌面端

- `desktop/` 是 Electron 入口、园林工作台与 ClickHouse 统计页面。gRPC 协议从课设自己的 `workbench/api` 加载。
- `service/` 与 `src/` 是保留原浏览器和 Agent 所需的运行代码。`browser-ui/` 与 `web-bot/` 是原运行代码引用的辅助页面，不是园林应用的 Web 版。
- 目录使用课程应用名，在线演示启动器要求单独的桌面数据目录。不要把课程指向原浏览器的 profile。

使用 Node 和 lockfile 指定的 pnpm。分别在 `client/` 和 `client/desktop/` 运行
`pnpm install --frozen-lockfile`，然后在 `client/` 运行 `pnpm build`。
可在 `client/desktop/` 运行 `pnpm exec electron . --landscape-demo` 打开离线课设演示；
离线演示不启用 ClickHouse。在线统计使用[课程专用启动器](../workbench/CLICKHOUSE.md#electron-统计页)。
依赖、生成目录、浏览器缓存和运行配置不纳入源码快照。
