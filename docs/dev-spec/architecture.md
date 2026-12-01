# 架构

## 组成

```text
各机器                                        服务器
采集器 ─┐
账号识别 ├─> 统一事件 -> 本地发件箱 ─HTTPS─> 接入 API -> SQLite
配额观测 ┘              (每目标一份游标)        查询 API / SSE -> 网页
```

一个 Go 程序，子命令：

| 命令 | 作用 |
| --- | --- |
| `tokshare server` | 服务端，网页以 `embed` 内嵌 |
| `tokshare agent` | 前台运行采集与上报，由系统服务拉起 |
| `tokshare install --server URL --key KEY --name 昵称` | 写配置、接入配额、注册自启 |
| `tokshare uninstall` | 还原第三方配置并移除自启 |
| `tokshare target add/list/remove` | 管理多个目标 |
| `tokshare status` / `doctor` | 显示采集器、账号、配额来源、各目标上报状态 |
| `tokshare update` | 升级，校验 SHA-256 |
| `tokshare hook statusline` | 供 statusLine 调用，快速落盘后转发原命令 |
| `tokshare hook plugin` | App 插件进程入口 |

自启方式：Windows 用户级计划任务，macOS LaunchAgent，Linux systemd user unit。SQLite 使用纯 Go 驱动（modernc），保证免 CGO 交叉编译。

## 客户端

- 配置 `config.yaml` 含 `host_id`、各目标、各工具数据目录覆盖项；文件权限仅当前用户可读。
- 本地状态库保存文件游标、账号时间线、发件箱。事件先入发件箱再发送，服务端确认后按目标删除。
- 加入目标时记录 `joined_at`，只投递事件时间不早于它的事件；发件箱按目标独立，一个目标故障不影响其他目标。
- 失败按指数退避（上限 5 分钟）重试；4xx 鉴权错误停止重试并在 `status` 中显示。
- 发件箱默认上限 50 万条，溢出时丢最旧并上报丢弃计数，页面显示。

## 统一事件

| 字段 | 说明 |
| --- | --- |
| `event_id` | 幂等键，生成规则见采集器规范 |
| `ts` | 模型调用时间（UTC 毫秒） |
| `client`、`client_version` | 客户端 |
| `account_ref`、`account_confidence` | 账号与归属可信度：`exact`/`inferred`/`unknown` |
| `model` | 原始模型 ID |
| `input`、`cache_read`、`cache_write_5m`、`cache_write_1h`、`output`、`reasoning` | 互斥的 token 分量；`reasoning` 已含于 `output`，仅供展示，不重复计价 |
| `session` | 会话 ID 的短哈希 |

账号键：

- 登录账号：`提供方 + 邮箱 + 工作空间/组织 ID`。同邮箱不同工作空间是不同账号。
- API：`规范化 base_url（去掉用户信息、查询串） + KEY 前 4 位 + SHA-256(KEY) 前 8 位十六进制`。KEY 少于 12 位时不显示前 4 位，只用哈希。

## 服务端表

| 表 | 关键字段 |
| --- | --- |
| `sets` | id、key_hash、admin_hash、name、created_at、disabled_at |
| `members` | set_id、name、hidden、merged_into |
| `hosts` | set_id、host_id、member_id、hostname、os、agent_version、first_seen、last_heartbeat、last_event_at、clock_offset、dropped_count |
| `accounts` | set_id、provider、kind、label、account_key |
| `quota_groups` | set_id、provider、name |
| `quota_group_accounts` | group_id、account_id、pool（空表示全部池）、source（`auto`/`manual`）、shared（是否共享，`manual` 可固定为不共享）、valid_from、valid_to |
| `events` | 统一事件 + set_id、host_id、received_at；唯一键 `(set_id, event_id)` |
| `quota_observations` | set_id、account、pool、used_fraction、reset_at、observed_at、host_id |
| `cycles` | set_id、quota_group、pool、reset_at、starts_at、status |
| `prices` | model 匹配、生效日期、各分量单价、scope（v1 只有 `site`，预留 `set`） |

所有查询强制带 `set_id`，数据层不提供跨套查询接口（站点管理员的统计除外）。原始事件保留 180 天，之后合并为每小时汇总长期保留；观测保留 90 天，周期结果长期保留。

## 接口

| 接口 | 鉴权 | 说明 |
| --- | --- | --- |
| `POST /api/v1/sets` | 无，限流 | 创建套，返回 KEY 与管理码（仅此一次） |
| `POST /api/v1/ingest` | `Bearer KEY` | 心跳 + 事件 + 观测合并提交，gzip，单次 ≤ 1 MB、≤ 2000 条，返回已接收的 `event_id` 与服务器时间 |
| `POST /api/v1/session` | KEY | 换取 HttpOnly、SameSite=Lax Cookie，网页使用 |
| `GET /api/v1/overview`、`/events`、`/cycles`、`/hosts` | Cookie 或 Bearer | 查询，支持成员/主机/客户端/账号/额度组/模型/时间筛选 |
| `GET /api/v1/stream` | Cookie | SSE，只推送“有变化”，网页据此重新查询 |
| `/api/v1/set-admin/*` | KEY + 管理码 | 套管理，含额度组命名、合并、拆分 |
| `/api/v1/site-admin/*` | 管理员密码会话 | 价格、停用套、自助创建开关 |
| `GET /download/*` | 无 | 各平台安装包与校验和 |

主机时钟偏差由 `sent_at` 与服务器接收时间估算；超过 2 分钟时校正事件与观测时间并在主机页提示。

## 网页

页面：输入 KEY / 创建套、总览、周期、主机与成员、账号、安装指引、套管理、站点管理。遵循筛选进 URL、深浅色、移动端可用。KEY 不进 URL 查询串；分享链接使用 `#key=`，读取后立即从地址栏移除。

## 安全

- KEY、管理码只存 SHA-256（随机高熵值，无需慢哈希）；站点管理员密码按 bcrypt 规则存于 `config.yaml`。
- 鉴权失败按 IP 限流：10 次/分钟；创建套按 IP 5 个/天、全站 200 个/天。反向代理后只信任配置的代理 IP 头。
- 从未上报的套 7 天后删除，连续 180 天无心跳的套删除；单套每日事件上限 20 万条。
- 写操作校验 Origin；昵称、主机名等自报文本限长 64 并按纯文本渲染。
- 轮换 KEY 后旧 KEY 立即失效，各客户端需重新配置。
