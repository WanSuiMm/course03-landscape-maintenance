# 03 密码登录与工单审计

## 部署边界

密码模式是**独立的部署模式**。不修改原八进程演示，不把原共享令牌转换为账号或复用。
按 [原数据库说明](../database/README.md) 创建独立 PostgreSQL 库，配置专用
非超级用户后，依次应用 `permissions.sql`、`sql/010_technical_roles.sql`、
`sql/012_password_auth.sql`、`sql/013_work_order_audit.sql`。带服务角色变量的迁移使用
`psql -X -v ON_ERROR_STOP=1 -v p3_role=course03_p3 -f <文件>`。
先准备课设专用账号，再启用 `P3_PASSWORD_AUTH_LISTEN`，例如单独的
`127.0.0.1:19125`；原 gRPC 地址用 `P3_WORKSPACE_LISTEN` 配置，例如
`127.0.0.1:19123`。不要同时配置旧角色令牌。PostgreSQL 连接通过私有
`P3_DATABASE_URL` 提供，不使用管理员 DSN 运行 P3。

在本机用 ZeroTier 经 SSH 分别转发登录 HTTP 和工单 gRPC 的回环端口。
可用 [Start-Course03Password.ps1](scripts/Start-Course03Password.ps1)
连接已启动的密码模式服务；提供 ZeroTier SSH 目标、Electron 可执行文件及一个新的桌面 profile 目录。
桌面端使用 `--course03-stack --course03-password` 加独立
`COURSE03_ELECTRON_PROFILE`，通过 `P3_WORKSPACE_ADDRESS` 和
`COURSE03_AUTH_URL` 指向两个本机转发地址，不把服务端配置发给渲染页。
不要在公网监听明文 HTTP/gRPC 或把账号密码写入脚本、Git、截图或终端历史。

## 账号与权限

- 密码以独立随机盐的 bcrypt 哈希保存，不存明文。首次账号或重置密码由授权数据库管理员执行，不开放自助注册。
- 连续五次失败后锁定 15 分钟；此时正确密码也不能登录。仅当合法工单 API 调用通过鉴权时才续记活动；闲置 30 分钟会话过期。
- 只读、派单、验收三类角色继续区分动作，验收必须绑定账号自己的验收人员。退出后会话失效。不要把应用角色误写成 PostgreSQL 全部业务角色或生产级单点登录。

从 `workbench/` 构建 `go build ./cmd/course03-password-hash`。在受信任终端
用隐藏输入将 12–72 字节的密码送到标准输入，工具只输出 bcrypt 哈希。
例如 Windows PowerShell：`Read-Host -MaskInput | .\course03-password-hash.exe`。
哈希也要当敏感配置对待。在管理员 psql 会话中让 `\prompt` 读入哈希，
用下面的参数化 psql 变量语法建账号；普通账号的 `reviewer_id` 为 NULL。

```sql
\prompt 'bcrypt hash: ' hash
INSERT INTO course03_greening.workspace_accounts (username, password_hash, role, reviewer_id)
VALUES ('course_dispatcher', :'hash', 'dispatcher', NULL);
\unset hash
```

## 敏感操作审计

数据库触发器与工单写入同一事务提交；失败或回滚不留下伪成功事件。
记工单号、服务器时间、服务账号对应的用户 ID、操作类型、修改字段，
并保存状态、班组、验收结论和业务时间等结构化字段的前后值。
标题、详情和自由文本验收意见只记改动字段名，不复制正文。

应用数据库账号不能改审计日志，只有数据库所有者及获授权管理角色查看；
对服务连接缺失经过认证的操作者 ID 的写入，触发器拒绝。
数据库所有者能管理其数据库，并不等价于防管理员篡改存档。
本实现覆盖当前工作台的敏感工单写操作，不声称覆盖尚未接入该工作台的其他业务写路径。

验收入口：[Test-Course03Password.ps1](scripts/Test-Course03Password.ps1)。
使用新的 `c03_auth_*` 服务器目录和独立 PostgreSQL；它会生成合成账号测试，
不安装永久服务、不改现有演示。真实的备份周期与异地策略见[备份运行方案](../operations/BACKUP_POLICY.md)。
现有服务器功能证据见[密码模式验收](../RESULTS.md)。
