# 代码结构

| 包 | 职责 |
| --- | --- |
| `internal/model` | 统一事件、账号键、KEY 脱敏、token 分量 |
| `internal/protocol` | 上报与对账载荷 |
| `internal/config` | 客户端 `config.yaml`、`host_id` 与 `~/.tokshare` 目录布局 |
| `internal/collect` | 采集器、账号来源、切换日志的接口；`collect/<客户端>` 为实现 |
| `internal/hook` | statusLine 与插件载荷的解析、spool 读写 |
| `internal/attribution` | 账号归属的唯一实现 |
| `internal/diag` | 只读诊断快照与诊断结论的唯一实现，agent 上报与 `doctor` 共用 |
| `internal/agent` | 配置、本地状态库、扫描循环、上报、补录、对账 |
| `internal/ota`、`cmd/tokshare-launcher` | 签名清单、下载、替换、健康确认、回退 |
| `internal/install` | 自启、第三方配置接入与还原、安装流程 |
| `internal/server` | 服务端存储、鉴权、接口、SSE、池读取唯一入口 |
| `internal/cycles` | 周期与份额，纯函数，不访问数据库 |
| `internal/pricing` | 价格表与计价，纯函数 |
| `internal/sqlitedb` | SQLite 打开与迁移的唯一入口 |
| `web` | React + Vite + Mantine，产物由服务端内嵌 |

`cmd/tokshare` 只做参数解析与组装，每个子命令一个文件，用 `register` 注册。
跨包共享的类型只放 `model`、`protocol`、`collect`；不得另建重复类型。
