# 架构

## 组成

```text
各机器                                        服务器
采集器 ─┐
账号识别 ├─> 统一事件 -> 本地事件库 ─HTTPS─> 接入 API -> SQLite
配额观测 ┘              (每目标一份确认状态)        查询 API / SSE -> 网页
```

一个 Go 程序，子命令：

| 命令 | 作用 |
| --- | --- |
| `tokshare server` | 服务端，网页以 `embed` 内嵌 |
| `tokshare agent` | 前台运行采集与上报，由系统服务拉起 |
| `tokshare install --server URL [--key 个人KEY] [--pool 拼车KEY --name 昵称]` | 写配置、接入配额、注册自启；可同时建个人空间、入池、勾选共享 |
| `tokshare uninstall` | 还原第三方配置并移除自启 |
| `tokshare target add/list/remove` | 管理多个目标 |
| `tokshare status` / `doctor` | 显示采集器、账号、配额来源、各目标上报状态；`doctor` 先列诊断结论与处理方法，`doctor --fix` 自动处理可修复项（只动 tokshare 自己的进程） |
| `tokshare update` | 立即检查并升级，或设置 `auto`/`notify`/`off` |
| `tokshare hook statusline` | 供 statusLine 调用，快速落盘后转发原命令 |
| `tokshare hook plugin` | App 插件进程入口 |

自启方式：Windows 用户级计划任务，macOS LaunchAgent，Linux systemd user unit。SQLite 使用纯 Go 驱动（modernc），保证免 CGO 交叉编译。

## 客户端

- 配置 `config.yaml` 含 `host_id`、各目标、各工具数据目录覆盖项；文件权限仅当前用户可读。
- 本地状态库保存文件游标、账号时间线、事件库和各目标的确认状态。事件与配额观测先入库再发送。
- 每个目标都收到全部历史，从新到旧补录，实时数据优先。确认状态按目标独立，一个目标故障不影响其他目标。

## 补报与对账

事件来源是各工具写在磁盘上的日志，游标只在事件入本地库后推进，上报以 `event_id` 幂等，因此可以随时重扫、重发。

| 故障 | 处理 |
| --- | --- |
| 断网、服务端停机 | 指数退避重试，上限 5 分钟；恢复后按时间顺序补报 |
| 服务端已入库但响应丢失 | 重发，按 `event_id` 去重 |
| 鉴权失败或反向代理误返回 4xx | 不永久停止，每 10 分钟重试一次，`status` 显示错误 |
| 批次中个别事件非法 | 服务端逐条返回接受或拒绝及原因；被拒事件隔离并计数，不阻塞其余事件 |
| agent 停止期间使用了 AI | 启动后从游标继续读取日志；statusLine hook 独立追加落盘，配额观测不丢 |
| 本地状态库损坏 | 重建后全量重扫，去重后合计不变 |
| 服务端丢数据（如从旧备份恢复） | 对账发现后重发 |
| 协议版本过旧 | 服务端返回 426；事件留在本地，立即触发升级后补报 |

- 本地事件库长期保留，因此已采集的事件不受源日志清理影响，中断多久都能补。agent 停止期间产生、启动前又被工具清理的日志无法恢复（Claude Code 默认清理 30 天前的会话）。
- 对账：启动、连接恢复后、服务端重启后（上报响应的 `boot_id` 变化，覆盖停机短于心跳的快速回滚）以及每 6 小时，agent 按目标提交全部历史每天、每客户端的事件数与 token 合计，服务端返回不一致的日期，agent 重发这些日期的事件。
- 补报的事件按发生时间计入原周期，服务端重算受影响的份额、缺口与可疑区间，原提示随之撤销。“最后用量”取事件时间，“最后心跳”取接收时间。
- App 插件的配额观测无法补取；缺失时段靠同组其他观测，不影响用量补报。
- `uninstall` 默认保留配置与状态，重装沿用 `host_id`，期间用量会补报；`--purge` 才删除。

### 更正

`parser_version` 随事件上报。同一 `event_id`：版本更高的整条覆盖，版本相同的整条取舍（取 `Total` 较大的一条，相等取 `Output` 较大的一条，仍相等按固定字段次序，保证与到达顺序无关），更低的忽略。解析规则修复后，新版 agent 重扫全部仍存在的源日志，与本地事件库比较，发送更正后的事件，并对不应存在的事件发送 `deleted` 标记；源文件已不存在的事件不动。对账合计不含已删除事件。主机页显示更正条数。

## 自动升级（OTA）

```text
CI 构建 -> 签名清单 -> GitHub Releases -> 服务端镜像 /download
agent 心跳得知新版本 -> 下载 -> 验签 + SHA-256 -> 自检 -> 替换重启 -> 健康确认
                                                          └ 失败：回退旧版
```

- 信任：清单用 Ed25519 签名，公钥内置于客户端（主、备两把），服务端只是镜像，没有私钥。agent 拒绝签名无效、版本不高于当前、平台不符的包，因此被攻破的服务器或他人搭建的服务器不能向客户端下发程序。私钥只放 CI 密钥与离线备份。
- 下载源：依次尝试各目标服务器的 `/download`，最后 GitHub Releases。服务端定时从 GitHub 同步并验签，支持配置 HTTP 代理，也可用 `tokshare server release import` 离线导入。
- 触发：心跳响应携带当前版本号；无心跳时每 6 小时自查。随机延迟 0～10 分钟后升级。
- 通道：`stable`（默认）与 `beta`，先用 beta 在自有机器验证再转 stable。
- 策略：默认 `auto`，安装时说明；可本机设为 `notify` 或 `off`。服务端不能强制更改。
- 结构：系统服务拉起很小的 `tokshare-launcher`，由它启动 `bin/tokshare agent`；statusLine 等 hook 始终调用固定路径 `bin/tokshare`，升级不改第三方配置。
- 替换：旧文件改名为 `.prev` 后放入新文件（Windows 允许改名运行中的程序），agent 退出，launcher 重启。launcher 自身同法更新，下次启动生效。
- 健康确认：新版 2 分钟内完成打开状态库、读配置、扫描一轮并写健康标记；不要求联网成功。未完成或连续崩溃 3 次则 launcher 换回 `.prev`，该版本记入本机黑名单，并在心跳中上报失败原因。
- 迁移状态库前先备份，回退时一并恢复；多扫的部分靠去重。
- 要退回旧功能时发布更高版本号，不允许降级。
- 兼容：先升级服务端再发客户端；服务端至少兼容最近两个协议版本，且 426 响应不影响下载升级。
- 主机页显示客户端版本、通道、最近一次升级结果。服务端自身不走 OTA，按部署流程升级。

## 统一事件

| 字段 | 说明 |
| --- | --- |
| `event_id` | 幂等键，生成规则见采集器规范 |
| `ts` | 模型调用时间（UTC 毫秒） |
| `client`、`client_version`、`parser_version` | 客户端与解析规则版本 |
| `clock_offset` | 采集时的主机时钟偏差；补报时用它校正，不用上报时的偏差 |
| `deleted` | 更正用的删除标记 |
| `account_ref`、`account_confidence` | 账号与归属可信度：`exact`/`manual`/`inferred`/`unknown` |
| `model` | 原始模型 ID |
| `input`、`cache_read`、`cache_write_5m`、`cache_write_1h`、`output`、`reasoning` | 互斥的 token 分量；`reasoning` 已含于 `output`，仅供展示，不重复计价 |
| `session` | 会话 ID 的短哈希 |

账号键：

- 登录账号：`提供方 + 邮箱 + 工作空间/组织 ID`。同邮箱不同工作空间是不同账号。
- API：`规范化 base_url（去掉用户信息、查询串） + KEY 前 4 位 + SHA-256(KEY) 前 8 位十六进制`。KEY 少于 12 位时不显示前 4 位，只用哈希。

## 服务端表

| 表 | 关键字段 |
| --- | --- |
| `users` | id、key_hash、key_plain、username（不区分大小写唯一，可空）、password_hash、name、created_at、disabled_at |
| `pools` | id、key_hash、key_plain、owner_user_id、name、created_at、disabled_at |
| `pool_members` | pool_id、user_id、nickname（池内唯一）、joined_at、left_at |
| `shares` | pool_id、user_id、account_id、valid_from、valid_to |
| `hosts` | user_id、host_id、hostname、os、agent_version、first_seen、last_heartbeat、last_event_at、clock_offset、rejected_count、corrected_count、update_status、diagnostics_json、diagnostics_at（最近一份诊断快照，仅本人与站点管理员可读） |
| `accounts` | user_id、provider、kind、label、account_key；池内按 `account_key` 视为同一账号 |
| `account_assignments` | user_id、host_id、client、from、to、account_id；本人对未知用量的指定 |
| `quota_groups` | pool_id、provider、name |
| `quota_group_accounts` | group_id、account_key、valid_from、valid_to |
| `events` | 统一事件 + user_id、host_id、received_at；唯一键 `(user_id, event_id)` |
| `quota_observations` | user_id、account、quota_pool、used_fraction、reset_at、observed_at、host_id |
| `cycles` | pool_id、quota_group、quota_pool、reset_at、starts_at、status |
| `prices` | model 匹配、生效日期、各分量单价、scope（v1 只有 `site`，预留 `pool`） |

事件与观测只存一份，属于个人空间。数据层只有两种读取方式：

- 个人：`user_id = 本人`。
- 池：经 `shares` 连接，账号与时间落在有效共享段内。同一事件命中多段共享只计一次。池的所有接口只能走这一个入口，不得直接查事件表。

两种方式都没有跨空间查询接口（站点管理员的统计除外）。事件与观测长期保留，不做汇总删除。

## 接口

| 接口 | 鉴权 | 说明 |
| --- | --- | --- |
| `POST /api/v1/auth/register` | 无，受开关与限流约束 | 用户名密码注册并自动登录，同时生成并保存个人 KEY 原文 |
| `POST /api/v1/users` | 无，受开关与限流约束 | 保留给 CLI 匿名创建无密码个人空间，返回个人 KEY |
| `POST /api/v1/pools` | 登录会话 / Bearer，限流 | 创建拼车池，创建者成为所有者并自动加入，返回池信息与拼车 KEY |
| `POST /api/v1/ingest` | `Bearer 个人KEY` | 心跳 + 事件 + 观测合并提交，gzip，单次 ≤ 1 MB、≤ 2000 条，逐条返回接受或拒绝，以及服务器时间、当前客户端版本号；旧账号无 KEY 原文时自动回填 |
| `POST /api/v1/reconcile` | `Bearer 个人KEY` | 提交按日合计，返回不一致的日期 |
| `POST /api/v1/session` | 用户名密码或个人 KEY | 换取 HttpOnly、SameSite=Lax Cookie；仅支持用户会话，传拼车 KEY 返回 `400 pool_key_not_allowed`；旧账号凭 KEY 登录时自动回填原文 |
| `GET /api/v1/invites/{pool_key}` | 无，失败限流 | 按拼车 KEY 查询公开邀请信息（池名称与活跃成员数） |
| `/api/v1/me/*` | 用户会话 / Bearer | 本人数据、主机、账号、未知用量指定、查看个人 KEY（`/me/key`）、设置或修改用户名密码（`/me/credentials`）、轮换与销毁 |
| `/api/v1/me/pools`、`/api/v1/me/shares` | 用户会话 / Bearer | 加入（提交拼车 KEY）、退出（所有者不可退出，返回 409）、共享与停止共享 |
| `GET /api/v1/pools/{id}/*` | 已加入该池的活跃成员会话 / Bearer | 池信息（含邀请码、邀请路径与所有者标识）、总览、周期、成员、主机、账号、共享记录；支持成员/主机/客户端/账号/额度组/模型/时间筛选 |
| `/api/v1/pools/{id}/admin/*` | 池所有者会话 / Bearer | 改名、轮换拼车 KEY、额度组合并拆分、移出成员（不可移出自己）、销毁池；已取消管理码 |
| `GET /api/v1/stream` | 用户会话 Cookie | SSE，只推送“有变化”，网页据此重新查询；`?pool_id=` 仅允许活跃成员订阅且只推送与共享数据有关的变化 |
| `/api/v1/site-admin/*` | 管理员密码会话 | 价格、停用用户与池（含无所有者旧池）、自助注册开关 |
| `GET /download/*` | 无 | 各平台安装包、签名清单 |

主机时钟偏差由 `sent_at` 与服务器接收时间估算；超过 2 分钟时按各事件采集时的偏差校正事件与观测时间并在主机页提示。

## 网页

页面：登录/注册（含“用个人 KEY 登录”次要入口）、公开邀请页 `/join/:poolKey`、公开安装指引 `/install`、站点管理 `/site-admin/*`；登录后在同一面板外壳内管理个人数据（`/me/*`：总览、周期、主机、账号与未知用量指定、共享、拼车池、安装客户端、设置）与已加入的拼车池（`/pools/:id/*`：总览、周期、成员、账号、共享、邀请，所有者多一个“管理”）。个人空间的周期只显示官方百分比与本人用量，不算份额和缺口。遵循筛选进 URL、深浅色、移动端可用。

## 安全

- 用户密码（8～72 字节）使用 bcrypt cost 12 存储；站点管理员密码按同样 bcrypt 规则存于 `config.yaml`。
- 个人 KEY 与拼车 KEY 在数据库保存 SHA-256 摘要用于查表鉴权，同时保存原文以供登录用户在界面查看与复制；旧账号在首次凭个人 KEY 登录或客户端上报时用已验证的 KEY 自动回填原文。
- 鉴权失败按 IP 限流：10 次/分钟（含登录、无效邀请码查询、修改凭据时的当前密码校验、Bearer/入池 KEY 校验、站点管理员登录）；注册、匿名创建用户与创建拼车池合计按 IP 20 个/天、全站 200 个/天。反向代理后只信任配置的代理 IP 头。
- 从未上报且不拥有拼车池的个人空间、无成员无共享的池 7 天后删除；已有数据的空间不自动删除。单空间每日事件上限 20 万条，超出在 `200` 响应中标为 `retryable: true` 并在次日继续；新主机首次补录另给 200 万条。
- 写操作校验 Origin；昵称、主机名等自报文本限长 64 并按纯文本渲染。
- 远程排查只靠客户端主动上报的只读诊断快照（状态、计数、版本、错误摘要、本机接口的响应字段名），不提供任何远程执行命令或读取文件的通道；快照不含对话内容、会话标题、工作目录、代码与凭据，也不含其他上报目标的地址；只有本人（`/me/hosts`）与站点管理员（`/site-admin/hosts`）能读，任何拼车池接口都不返回。
- 轮换后旧 KEY 立即失效；已加入池的成员不受拼车 KEY 轮换影响；修改密码后吊销其他会话。
- 提供同池成员视角的隔离测试：非成员与已退出成员全部拒绝，任何池接口与 SSE 都不得返回未共享账号、未共享时段或未贡献共享用量的主机。
