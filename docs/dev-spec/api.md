# HTTP API 规范

本文档定义 tokshare 服务端全部 HTTP 接口的鉴权方式、请求体、响应体、状态码与错误码。前端与客户端均以此文档为准。

## 通用约定

- 基础路径：`/api/v1`；内容类型统一为 `application/json; charset=utf-8`（`/api/v1/stream` 为 `text/event-stream`，`/download/*` 为静态文件）。
- 所有时间戳均为 **UTC 毫秒**（`int64`）。
- 金额不落库；查询接口按价格表动态计算。当计价模块未装配或模型未定价时，`cost_usd` 为 `null`，且返回 `unpriced_events`、`unpriced_tokens` 供前端标注“未定价”。
- 自报名称类文本（用户名称、池名称、成员昵称、额度组名称）长度限制为 **64 个 Unicode 字符**，前后空白将被裁剪，前端须按纯文本渲染。
- 用户名与密码：
  - 用户名：3～32 位字母、数字、`_`、`-`、`.`（`^[A-Za-z0-9_.-]{3,32}$`），不区分大小写唯一。
  - 密码：8～72 UTF-8 字节，使用 bcrypt cost 12 存储；拒绝超过 72 字节的输入以防截断。
- KEY：
  - 个人 KEY、拼车 KEY：12 位 Crockford Base32 大写字符，展示格式为 `XXXX-XXXX-XXXX`。
  - 接口输入时忽略大小写、空白与连字符 `-`（并将易混淆字符 `I`/`L` 归一为 `1`、`O` 归一为 `0`）。
  - 个人 KEY 仅作为客户端上报凭据及 CLI 匿名创建用户的次要登录入口；拼车 KEY 仅作为邀请码用于加入拼车池。

### 错误体

所有 4xx / 5xx 响应（除 204 无响应体外）统一返回 `protocol.Error` 结构：

```json
{
  "code": "unauthorized",
  "message": "个人 KEY 无效"
}
```

常见错误码：

| HTTP | `code` | 含义 |
| --- | --- | --- |
| 400 | `bad_request` | JSON 解析失败、缺少必填字段、参数格式或长度不合法 |
| 400 | `pool_key_not_allowed` | 网页登录（`POST /api/v1/session`）误用了拼车 KEY，提示“拼车 KEY 用于加入，请登录后加入” |
| 400 | `provider_mismatch` | 手动指定归属时所选账号的厂商或类型（API/登录）与客户端不匹配 |
| 400 | `unsupported_protocol` | 上报协议版本高于服务端支持范围 |
| 400 | `too_many_items` | 单次 ingest 超过 2000 条（事件 + 观测） |
| 401 | `unauthorized` | 未登录、会话已失效、用户名/密码错误、当前密码错误或 Bearer 缺失/无效 |
| 401 | `pool_key_not_allowed` | 上报/对账接口误用了拼车 KEY，须改用个人 KEY |
| 403 | `disabled` | 个人空间或拼车池已被站点管理员停用 |
| 403 | `forbidden` | 无权限访问该资源（例如非池活跃成员访问池接口、非所有者访问池管理接口） |
| 403 | `invalid_origin` | 写操作 `Origin` 校验失败或 Cookie 鉴权写操作缺少 `Origin` |
| 403 | `self_register_disabled` | 站点已关闭自助注册与匿名创建个人空间 |
| 404 | `not_found` | 资源不存在或邀请码无效 |
| 404 | `key_unavailable` | 旧账号尚未回填个人 KEY 原文 |
| 409 | `conflict` | 用户名占用、昵称冲突、已加入、所有者尝试退出或移出自己、已处于共享中或额度组合并约束冲突 |
| 413 | `payload_too_large` | ingest 请求体压缩前或解压后超过 1 MiB |
| 426 | `upgrade_required` | 上报协议版本过旧，客户端须先升级 |
| 429 | `rate_limited` | 触发 IP 鉴权失败限流或创建配额限流（附 `Retry-After` 头） |
| 501 | `not_implemented` | 周期计算模块尚未装配 |

### 鉴权与 Cookie

| 机制 | 用途 | 属性 |
| --- | --- | --- |
| `Authorization: Bearer <个人KEY>` | agent 上报、对账，以及 CLI 安装期调用 `/api/v1/me/*` | 仅接受个人 KEY；旧账号无 KEY 原文时自动回填 |
| Cookie `tokshare_session` | 网页用户登录会话（不再支持拼车 KEY 匿名会话） | `HttpOnly`、`SameSite=Lax`、`Path=/`、HTTPS 下 `Secure` |
| Cookie `tokshare_site_admin` | 站点管理接口 | 与 `tokshare_session` 独立，属性同上 |

安全约束：

- 写操作（`POST`/`PUT`/`PATCH`/`DELETE`）：若请求携带 `Origin` 头，其来源必须与当前请求的 `Host`（经可信代理时取 `X-Forwarded-Host`）一致；使用 Cookie 鉴权的写操作必须携带有效的 `Origin` 头。
- 限流：鉴权失败按客户端 IP 限制 **10 次/分钟**（覆盖登录、无效邀请码查询、改密/改用户名校验当前密码、Bearer/入池 KEY 校验及站点管理员登录）；注册、匿名创建个人空间与创建拼车池合计按 IP **20 个/天**、全站 **200 个/天**。仅当连接来源属于 `trusted_proxies` 时才读取 `X-Forwarded-For` / `X-Real-IP`。

---

## 健康检查与公开接口

### `GET /api/v1/health`

无需鉴权。

响应 `200`：

```json
{
  "status": "ok",
  "server_time": 1764576000000,
  "self_register": true
}
```

### `GET /api/v1/prices`

无需鉴权。返回合并后的完整价格表（内置官方列表价 + 站点覆盖），字段与 `internal/pricing.Entry` 的 JSON tag 完全一致，并附带站点管理员的覆盖规则列表（含数据库 `id`）。

响应 `200`：

```json
{
  "prices": [
    {
      "model": "claude-sonnet-4-5",
      "provider": "anthropic",
      "scope": "builtin",
      "effective_from": 1735689600000,
      "rates": {
        "input": 3.0,
        "cache_read": 0.3,
        "cache_write_5m": 3.75,
        "cache_write_1h": 6.0,
        "output": 15.0
      },
      "long_context": {
        "threshold_tokens": 200000,
        "rates": {
          "input": 6.0,
          "cache_read": 0.6,
          "cache_write_5m": 7.5,
          "cache_write_1h": 12.0,
          "output": 22.5
        }
      },
      "source_url": "https://example.invalid/pricing",
      "note": "官方列表价"
    }
  ],
  "overrides": [
    {
      "id": 1,
      "model_pattern": "claude-sonnet-4-5",
      "provider": "anthropic",
      "effective_from": 1735689600000,
      "input_per_mtok": 3.0,
      "cache_read_per_mtok": 0.3,
      "cache_write_5m_per_mtok": 3.75,
      "cache_write_1h_per_mtok": 6.0,
      "output_per_mtok": 15.0,
      "long_context_threshold": 200000,
      "long_input_per_mtok": 6.0,
      "long_cache_read_per_mtok": 0.6,
      "long_cache_write_5m_per_mtok": 7.5,
      "long_cache_write_1h_per_mtok": 12.0,
      "long_output_per_mtok": 22.5,
      "source_url": "https://example.invalid/pricing",
      "note": "站点覆盖",
      "scope": "site",
      "updated_at": 1764576000000
    }
  ]
}
```

### `GET /api/v1/quota-refs`

无需鉴权。返回内置社区实测额度参考值表（单源 `internal/pricing/quota_refs.json`，前后端共用），包含可选套餐档位（`tiers`，涵盖 Antigravity、Claude Code、Codex）与各档位 × 额度池的 API 等值美元参考条目（`entries`，无 5h 限档位不填 5h）。仅收录有可靠社区出处的条目。

响应 `200`：

```json
{
  "updated_at": "2026-12-02",
  "tiers": [
    {
      "id": "antigravity-ultra-20x",
      "provider": "google",
      "clients": ["antigravity-cli", "antigravity-app"],
      "label": "Google AI Ultra 20x",
      "short_label": "Ultra 20x",
      "note": "Antigravity Ultra 20x 订阅（$200/月档）"
    }
  ],
  "entries": [
    {
      "tier_id": "antigravity-ultra-20x",
      "provider": "google",
      "clients": ["antigravity-cli", "antigravity-app"],
      "quota_pool": "gemini-weekly",
      "window": "weekly",
      "value_usd": 2400,
      "range_min_usd": 1600,
      "range_max_usd": 2200,
      "as_of": "2026-12-02",
      "note": "1× 权重模型（Neon / Hydrogen）理论上限 $2,400，实际可见约 $1,600–$2,200",
      "sources": [
        { "label": "ModelDial Google Subscriptions", "url": "https://modeldial.com/subscriptions?period=week&view=catalog&currency=USD&provider=Google" }
      ]
    }
  ]
}
```

### `GET /api/v1/invites/{pool_key}`

无需登录。根据拼车 KEY（邀请码，忽略大小写与连字符）查询拼车池公开邀请信息。

- KEY 无效时返回 `404`（`not_found`）并计入 IP 鉴权失败限流（10 次/分钟）。
- 拼车池已停用时返回 `403`（`disabled`）。

响应 `200`：

```json
{
  "pool_name": "示例拼车组",
  "member_count": 3
}
```

---

## 注册、空间与池创建

### `POST /api/v1/auth/register`

注册新用户并自动登录（下发 `tokshare_session` Cookie），同时生成并保存个人 KEY 原文。受 `self_register` 开关及创建限流约束；用户名占用（不区分大小写）返回 `409`（`conflict`）。

请求：

```json
{
  "username": "alice",
  "password": "example-password-123",
  "name": "Alice"
}
```

- `username`：必填，3～32 位字母、数字、`_`、`-`、`.`。
- `password`：必填，8～72 UTF-8 字节。
- `name`：可选，最长 64 字符。

响应 `201`（结构同 `GET /api/v1/session`）：

```json
{
  "type": "user",
  "user": {
    "id": "usr_0123456789abcdef",
    "name": "Alice",
    "username": "alice",
    "has_password": true,
    "created_at": 1764576000000
  },
  "site_admin": false
}
```

### `POST /api/v1/users`

保留给 CLI（`install --pool --name` 无个人 KEY 时）匿名创建无密码用户，网页不再使用。无需鉴权，受 `self_register` 开关及创建限流约束，同时保存个人 KEY 原文。

请求：

```json
{
  "name": "Alice"
}
```

`name` 可选，最长 64 字符。

响应 `201`：

```json
{
  "id": "usr_0123456789abcdef",
  "name": "Alice",
  "key": "ABCD1234EFGH",
  "key_formatted": "ABCD-1234-EFGH",
  "created_at": 1764576000000
}
```

### `POST /api/v1/pools`

创建拼车池。**须登录**（`tokshare_session` Cookie + `Origin`，或 `Bearer <个人KEY>`），受创建限流约束。创建者自动成为该池所有者并加入成员列表，同时保存拼车 KEY 原文；不再生成或返回管理码。

请求：

```json
{
  "name": "示例拼车组",
  "nickname": "Alice"
}
```

`name` 与 `nickname` 均必填，1～64 字符。

响应 `201`：

```json
{
  "id": "pol_0123456789abcdef",
  "name": "示例拼车组",
  "nickname": "Alice",
  "owner_user_id": "usr_0123456789abcdef",
  "is_owner": true,
  "key": "WXYZ5678MNPR",
  "key_formatted": "WXYZ-5678-MNPR",
  "invite_path": "/join/WXYZ-5678-MNPR",
  "created_at": 1764576000000
}
```

---

## 会话管理

### `POST /api/v1/session`

使用用户名密码或个人 KEY 登录，下发 `tokshare_session` Cookie。

- 支持 `{ "username": "...", "password": "..." }`（用户名不区分大小写）或 `{ "key": "ABCD-1234-EFGH" }`（仅接受个人 KEY）。
- 传入拼车 KEY 返回 `400`（`code: "pool_key_not_allowed"`，`message: "拼车 KEY 用于加入，请登录后加入"`）。
- 旧账号无 KEY 原文时，凭个人 KEY 登录成功即回填 KEY 原文。
- 登录失败（含传入拼车 KEY）均计入 IP 鉴权失败限流（10 次/分钟）。

请求示例（用户名密码）：

```json
{
  "username": "alice",
  "password": "example-password-123"
}
```

请求示例（个人 KEY）：

```json
{
  "key": "ABCD-1234-EFGH"
}
```

响应 `200`（结构同 `GET /api/v1/session`）：

```json
{
  "type": "user",
  "user": {
    "id": "usr_0123456789abcdef",
    "name": "Alice",
    "username": "alice",
    "has_password": true,
    "created_at": 1764576000000
  },
  "site_admin": false
}
```

### `GET /api/v1/session`

读取当前会话状态。`type` 只有 `"user"` 与 `"none"`；未登录时返回 `200` 且 `type` 为 `"none"`。

响应 `200`：

```json
{
  "type": "user",
  "user": {
    "id": "usr_0123456789abcdef",
    "name": "Alice",
    "username": "alice",
    "has_password": true,
    "created_at": 1764576000000
  },
  "site_admin": false
}
```

未设置用户名和密码（例如 CLI 自动创建）的用户，`username` 为 `null`，`has_password` 为 `false`。

### `DELETE /api/v1/session`

注销当前 `tokshare_session` 会话并清除 Cookie。响应 `204`。

---

## 客户端上报与对账

均使用 `Authorization: Bearer <个人KEY>` 鉴权。误用拼车 KEY 时返回 `401`（`code: "pool_key_not_allowed"`）。

### `POST /api/v1/ingest`

合并提交心跳、账号、事件与配额观测。支持 `Content-Encoding: gzip`；压缩前与解压后均不得超过 1 MiB；事件数 + 观测数不得超过 2000 条。

请求体与响应体严格对应 `internal/protocol` 的 `IngestRequest` 与 `IngestResponse`：

- `protocol < 1` 返回 `426`（`upgrade_required`）。
- 逐条校验事件与观测；合法条目入库。非法事件返回 `rejected`（`retryable: false`）并写入带时间戳的 `rejected_events`（同一 `event_id` 后续被接受时自动清除）；非法观测仅在 `rejected` 中返回，不记入 `rejected_events` 与主机 `rejected_count`。
- 空模型事件（`model` 为 `""`，例如整会话未记录模型名）：合法接收并入库，不按错误拒绝；计价与周期中按未定价、未匹配模型处理（`cost_usd: null`、`priced: false`，进入 `unmatched_models`/`unpriced_models`）；接口原样返回 `model: ""`，网页展示为“未知模型”。
- 每日事件配额（单空间 20 万条/UTC 日 + 新主机首次补录 200 万条）：心跳、账号与配额观测始终落库，配额内事件正常入库；超出配额的新事件不入库、不写入 `rejected_events` 也不计入 `rejected_count`，而在 HTTP `200` 响应的 `rejected` 中逐条返回 `retryable: true`、`reason: "daily_quota_exceeded"`，同时响应头携带 `Retry-After`（距次日 UTC 零点秒数），客户端据此确认已收下条目并仅暂停事件重试、持续保持心跳在线。
- 同一 `(user_id, event_id)` 合并规则：
  - 重装后 `host_id` 变化且重报既有 `event_id` 时，将该事件的归属主机迁至当前 `host_id`（不重复计数），确保对账收敛且合计不变。
  - `parser_version` 更高：整条覆盖，累加主机 `corrected_count`。
  - `parser_version` 相同：token 整条取舍（优先取 `Total` 较大者，与到达顺序无关）；`deleted=true` 标记删除；账号归属仅按 `unknown < manual < inferred < exact` 提升，不降级。
  - `parser_version` 更低：忽略解析值变更（计入 `accepted`）。
- 时钟偏差：`clock_offset = sent_at - server_time`；事件或观测的 `|clock_offset| > 120000`（2 分钟）时，查询与共享过滤使用校正时间 `ts - clock_offset`。
- 诊断快照：`heartbeat.diagnostics`（`protocol.Diagnostics`）可选，agent 每 5 分钟刷新一次并随心跳携带。服务端原样存入主机的 `diagnostics_json` 与 `diagnostics_at`；序列化后超过 64 KiB 时丢弃该快照、保留上一份，心跳照常成功；不带快照的心跳不清空已有快照。
- 7d 共享起点前移：若某账号存在 24 小时内新建且尚待确定起点的共享段，收到自身或同池同额度组（经 `shares` 过滤，含多人共享同一 `account_key` 与自定义合并额度组）包含共享时刻且 `used_fraction > 0`（排除滑动 reset 观测）的 7d 观测时，或在 24 小时内被合并进已有 7d 观测的额度组时，自动将 `valid_from` 前移至 `reset_at - window`。

### `POST /api/v1/reconcile`

支持 `Content-Encoding: gzip`。请求体与响应体严格对应 `internal/protocol` 的 `ReconcileRequest` 与 `ReconcileResponse`。按主机与客户端对未删除事件按**原始 `ts` 的 UTC 自然日**聚合计数与 `Tokens.Total()` 之和，返回服务端与客户端不一致的 `(day, client)` 列表（包括服务端缺失、客户端缺失或数量/合计不一致的日期）。

---

## 个人空间 `/api/v1/me/*`

鉴权：个人 `tokshare_session` Cookie，或 `Authorization: Bearer <个人KEY>`。

### `GET /api/v1/me`

返回个人空间概要信息。

响应 `200`：

```json
{
  "id": "usr_0123456789abcdef",
  "name": "Alice",
  "username": "alice",
  "has_password": true,
  "created_at": 1764576000000,
  "host_count": 2,
  "pool_count": 1,
  "unshared_new_accounts_count": 1,
  "unknown_events_count": 12,
  "invalid_assignments_count": 0,
  "invalid_manual_events_count": 0
}
```

字段补充：
- `unknown_events_count`：当前个人空间按有效归属口径视为 `unknown` 的未删除事件条数（含因存量厂商/类型不匹配而失效的 `manual` 事件）。
- `invalid_assignments_count`：存量 `account_assignments` 中因账号厂商或类型与客户端不匹配而已失效的规则条数。
- `invalid_manual_events_count`：存量未删除事件中因厂商或类型不匹配而已失效的 `manual` 归属事件条数；供个人页向本人提示可重新指定。

### `PATCH /api/v1/me`

更新个人空间名称。

请求：`{ "name": "Alice" }`（最长 64 字符）。响应 `200` 返回更新后的空间基础字段（含 `username`、`has_password`）。

### `GET /api/v1/me/key`

获取当前用户的个人 KEY 原文（供“安装客户端”与“设置”页面查看和复制）。

响应 `200`：

```json
{
  "key": "ABCD1234EFGH",
  "key_formatted": "ABCD-1234-EFGH"
}
```

旧账号尚未保存 KEY 原文（且尚未通过个人 KEY 登录或客户端上报回填）时返回 `404`（`code: "key_unavailable"`）。

### `PATCH /api/v1/me/credentials`

设置或修改用户名与密码。

请求：

```json
{
  "username": "alice_new",
  "password": "new-password-123",
  "current_password": "old-password-123"
}
```

- `username`、`password` 至少提供一项。
- 当前账号尚未设置密码时，无需 `current_password`；**已有密码时，修改 `username` 或 `password` 任一项均须提供正确的 `current_password`**（缺失返回 `400`，错误返回 `401` 并计入 IP 鉴权失败限流）。
- 用户名占用（不区分大小写，排除本人）返回 `409`（`conflict`）。
- 修改密码成功后自动吊销该用户的其他会话（保留当前 Cookie 会话）。

响应 `200`：返回更新后的用户基础字段（`id`、`name`、`username`、`has_password`、`created_at`）。

### `POST /api/v1/me/rotate-key`

轮换个人 KEY 并保存新 KEY 原文。旧 KEY 及其他既有会话立即失效；若通过 Cookie 调用，同时刷新当前响应的 `tokshare_session` Cookie。

响应 `200`：

```json
{
  "key": "NEWK1234EFGH",
  "key_formatted": "NEWK-1234-EFGH"
}
```

### `DELETE /api/v1/me`

销毁个人空间及其全部主机、账号、事件、观测、共享与成员关系；相关拼车池会记录“成员已销毁”的不完整周期标记并收到 SSE 变更通知。

请求：`{ "confirm": true }`。响应 `204`。

### `GET /api/v1/me/overview`

个人空间总览聚合（只含未删除事件）。

查询参数：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `from` | int64 | 起始时间（UTC 毫秒，含），可选 |
| `to` | int64 | 结束时间（UTC 毫秒，不含），可选 |
| `host_id` | string | 按主机筛选，可选 |
| `client` | string | 按客户端筛选，可选 |
| `account_id` | string | 按账号 ID 或 `"unknown"` 筛选，可选 |
| `model` | string | 按模型精确筛选，可选 |
| `bucket` | string | 时间分桶：`hour`、`day` 或 `auto`（默认 `auto`：跨度 ≤ 48h 用 `hour`，否则 `day`） |
| `tz_offset` | int | 浏览器时区相对 UTC 的分钟偏移（如东八区 `480`），用于 `day` 分桶边界，默认 `0` |

响应 `200`：

```json
{
  "bucket": "day",
  "summary": {
    "events": 120,
    "input": 50000,
    "cache_read": 200000,
    "cache_write_5m": 10000,
    "cache_write_1h": 0,
    "output": 15000,
    "reasoning": 3000,
    "total_tokens": 275000,
    "cost_usd": null,
    "unpriced_events": 120,
    "unpriced_tokens": 275000
  },
  "series": [
    {
      "ts": 1764547200000,
      "events": 40,
      "input": 10000,
      "cache_read": 50000,
      "cache_write_5m": 2000,
      "cache_write_1h": 0,
      "output": 5000,
      "reasoning": 1000,
      "total_tokens": 67000,
      "cost_usd": null,
      "unpriced_events": 40,
      "unpriced_tokens": 67000
    }
  ],
  "by_host": [
    {
      "host_id": "host-1",
      "hostname": "dev-laptop",
      "usage": { "...": "同 summary" }
    }
  ],
  "by_client": [
    {
      "client": "claude-code",
      "usage": { "...": "同 summary" }
    }
  ],
  "by_account": [
    {
      "account_id": 1,
      "account_key": "login|anthropic|user@example.invalid|org-1",
      "label": "user@example.invalid",
      "provider": "anthropic",
      "kind": "login",
      "clients": ["claude-code"],
      "usage": { "...": "同 summary" }
    }
  ],
  "by_model": [
    {
      "model": "claude-sonnet-4-5",
      "usage": { "...": "同 summary" }
    }
  ]
}
```

未归属账号的事件在 `by_account` 中以 `account_id: null`、`account_key: ""`、`label: "unknown"` 呈现。

### `GET /api/v1/me/events`

分页查询个人空间未删除事件明细。支持 `from`、`to`、`host_id`、`client`、`account_id`（支持 `"unknown"`）、`model`、`limit`（默认 50，上限 200）、`offset`（默认 0）。按 `effective_ts DESC, id DESC` 排序。

响应 `200`：

```json
{
  "total": 120,
  "limit": 50,
  "offset": 0,
  "events": [
    {
      "event_id": "evt-1",
      "ts": 1764576000000,
      "effective_ts": 1764576000000,
      "clock_offset": 0,
      "host_id": "host-1",
      "hostname": "dev-laptop",
      "client": "claude-code",
      "client_version": "1.0.0",
      "parser_version": 1,
      "account_id": 1,
      "account_key": "login|anthropic|user@example.invalid|org-1",
      "account_label": "user@example.invalid",
      "provider": "anthropic",
      "kind": "login",
      "account_confidence": "exact",
      "model": "claude-sonnet-4-5",
      "model_inferred": false,
      "session": "0123456789abcdef",
      "input": 1000,
      "cache_read": 5000,
      "cache_write_5m": 200,
      "cache_write_1h": 0,
      "output": 400,
      "reasoning": 0,
      "total_tokens": 6600,
      "cost_usd": null,
      "priced": false
    }
  ]
}
```

### `GET /api/v1/me/hosts`

返回个人空间全部主机及在线状态（`online`：3 分钟内；`delayed`：3～10 分钟；`offline`：超过 10 分钟）。

- `diagnostics`：该主机最近一份只读诊断快照（结构同 `internal/protocol.Diagnostics`：`findings` 诊断结论、`plugin` App 插件状态与本机接口请求结果、`clients` 各客户端最近 24 小时用量与未归属条数、`integrations` 第三方接入、`quota_probe` 额度探针），旧版客户端未上报时为 `null`；`diagnostics_at` 为服务端收到该快照的时间。拼车池的主机接口不返回这两个字段。
- `rejected_count`：该主机当前仍处于永久拒绝状态的事件条数（与服务端 `rejected_events` 表实时一致；同一 `event_id` 后续被接受后自动减少，不含配额临时拒绝 `retryable: true` 与被拒配额观测）。

响应 `200`：

```json
{
  "hosts": [
    {
      "host_id": "host-1",
      "hostname": "dev-laptop",
      "os": "linux",
      "arch": "amd64",
      "agent_version": "0.1.0",
      "channel": "stable",
      "first_seen": 1764500000000,
      "last_heartbeat": 1764575990000,
      "last_event_at": 1764575980000,
      "online_status": "online",
      "clock_offset": 120,
      "clock_skew_warning": false,
      "rejected_count": 0,
      "corrected_count": 2,
      "update_status": "ok",
      "parse_errors": {},
      "pending": 0,
      "backfilling": false,
      "diagnostics": {
        "collected_at": 1764575900000,
        "agent_version": "v0.1.12",
        "clock_offset_ms": 120,
        "plugin": {
          "version": "v0.1.12",
          "pid": 4321,
          "started_at": 1764570000000,
          "updated_at": 1764575890000,
          "last_record_at": 1764575890000,
          "account": "user@example.invalid",
          "calls": [
            { "endpoint": "GetUserStatus", "at": 1764575890000, "http_status": 200, "fields": ["userStatus", "userStatus.email"], "account": true, "observations": 0 }
          ]
        },
        "integrations": [{ "target": "antigravity-app-plugin", "ok": true }],
        "clients": [
          { "client": "antigravity-app", "events": 120, "last_event_at": 1764575800000, "parse_errors": 0, "recent_24h": 40, "recent_24h_unknown": 3, "current_account": "user@example.invalid" }
        ],
        "findings": [
          { "code": "app_old_sessions", "level": "info", "message": "最近 24 小时有 3 条 App 用量未归属账号……", "action": "在 App 里新建对话即可自动归属……" }
        ]
      },
      "diagnostics_at": 1764575990000
    }
  ]
}
```

### `GET /api/v1/me/accounts`

返回个人空间全部账号、客户端、观测到的官方额度池、最近 7 天动态计价用量与共享状态。

响应 `200`：

```json
{
  "accounts": [
    {
      "id": 1,
      "key": "login|anthropic|user@example.invalid|org-1",
      "provider": "anthropic",
      "kind": "login",
      "label": "user@example.invalid",
      "plan_tier": "pro",
      "quota_tier": "",
      "effective_quota_tier": "",
      "quota_tier_source": "",
      "first_seen": 1764500000000,
      "last_seen": 1764575980000,
      "last_used_at": 1764575980000,
      "clients": ["claude-code"],
      "quota_pools": ["five_hour", "seven_day"],
      "recent_usage": { "...": "最近 7 天未删除事件聚合，结构同 overview.summary" },
      "ever_shared": true,
      "active_shares": [
        {
          "share_id": 10,
          "pool_id": "pol_0123456789abcdef",
          "pool_name": "示例拼车组",
          "valid_from": 1764000000000,
          "start_resolved": true
        }
      ]
    }
  ]
}
```

字段补充：
- `last_used_at`：该账号最近一条未删除事件的校正时间（UTC 毫秒；尚无事件时为 `0`）。
- `clients`：该账号在个人空间未删除事件或配额观测中出现过的客户端列表（去重升序）。
- `quota_pools`：该账号采集到的非禁用官方额度池名称列表（去重升序；API 类账号通常为空数组 `[]`）。
- `quota_tier`：账号所有者手动设置的参考表档位 ID（未设置时为 `""`）；不会被后续观测的 `plan_tier` 覆盖。
- `effective_quota_tier` / `quota_tier_source`：生效参考档位 ID 及来源（`"manual"` 手动设置、`"auto"` 由唯一可确定的观测 `plan_tier` 经同义映射自动带出、`""` 未确定，对 `Google AI Ultra` / OpenAI `pro` / OpenAI `business` / Anthropic `team` 等存在歧义的观测不猜测）。
- `recent_usage`：最近 7 天内未删除事件的 token 与动态计价汇总（结构同 `overview.summary`）。

### `PATCH /api/v1/me/accounts/{id}`

仅账号所有者可修改本人账号的订阅套餐档位（向后兼容；未设置时传 `""` 清空手动覆写）。

请求：

```json
{
  "quota_tier": "antigravity-ultra-20x"
}
```

校验与副作用：
- 账号不存在或不属于当前登录用户返回 `404`（`not_found`）。
- `quota_tier` 非空时，要求账号为 `login` 类型且档位存在于参考表并与账号 `provider` 匹配，否则返回 `400`（`bad_request`）。
- 更新后立即失效本人及经 `shares` 关联的拼车池周期缓存，并仅向本人及这些关联池推送 `reason: "account"` 的 SSE 变更通知（未共享账号不会触发任何池推送）。

响应 `200`：

```json
{
  "id": 1,
  "key": "login|google|user@example.invalid|",
  "provider": "google",
  "kind": "login",
  "label": "user@example.invalid",
  "plan_tier": "Google AI Ultra",
  "quota_tier": "antigravity-ultra-20x",
  "effective_quota_tier": "antigravity-ultra-20x",
  "quota_tier_source": "manual"
}
```

### `GET /api/v1/me/observations`

查询个人空间的配额观测。支持 `account_id`、`from`、`to`、`limit`（默认 100，上限 500）。

响应 `200`：

```json
{
  "observations": [
    {
      "id": 1,
      "account_id": 1,
      "account_key": "login|anthropic|user@example.invalid|org-1",
      "host_id": "host-1",
      "client": "claude-code",
      "quota_pool": "seven_day",
      "used_fraction": 0.42,
      "reset_at": 1765180800000,
      "window_minutes": 10080,
      "observed_at": 1764575980000,
      "effective_observed_at": 1764575980000,
      "disabled": false,
      "plan_tier": "pro"
    }
  ]
}
```

### `GET /api/v1/me/cycles`

个人空间官方周期查询（`ModePersonal`：只展示官方已用百分比与本人用量，不计算份额、K 校准、缺口与可疑区间）。响应结构直接对应 `internal/cycles.Result`（详见 `GET /api/v1/pools/{id}/cycles`）。

查询参数（均可选）：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `from` | int64 | 按周期区间 `[starts_at, ends_at)` 与 `[from, to)` 有交集筛选 |
| `to` | int64 | 结束时间（UTC 毫秒） |
| `account_key` | string | 按账号 `account_key` 筛选 |
| `quota_pool` | string | 按额度池名精确筛选 |
| `tz_offset` | int | 浏览器时区相对 UTC 的分钟偏移，用于无观测时自然窗口 `today` 的起点，默认 `0` |

### `GET /api/v1/me/assignments`

列出本人创建的未知用量手动归属规则。存量不匹配的规则不会被删除，原样返回并标注 `valid: false` 与 `invalid_reason`（`provider_mismatch` 或 `api_not_supported`）；其关联的 `manual` 事件在全部个人与拼车池读取入口均按 `unknown` 处理、不进入任何拼车池。

响应 `200`：

```json
{
  "assignments": [
    {
      "id": 1,
      "host_id": "host-1",
      "client": "claude-code",
      "valid_from": 1764000000000,
      "valid_to": 1764576000000,
      "account_id": 1,
      "account_key": "login|anthropic|user@example.invalid|org-1",
      "account_label": "user@example.invalid",
      "provider": "anthropic",
      "kind": "login",
      "created_at": 1764576000000,
      "valid": true
    }
  ]
}
```

### `POST /api/v1/me/assignments`

将某主机、某客户端、时间段 `[valid_from, valid_to)` 内的 `unknown` 事件（以及因存量厂商/类型错配已失效的 `manual` 事件）指定给本人的某个账号，标记 `manual`；后续补报的该时段 `unknown` 事件同样生效（仅套用有效规则）。

厂商与账号类型约束（以 `model.Client.AcceptsAccount` 为唯一口径）：
- `antigravity-cli`、`antigravity-app` → 仅允许 `google` 登录账号（`kind = "login"`）。
- `codex` → 允许 `openai` 登录账号或 API 账号（`kind ∈ {"login", "api"}`）。
- `claude-code` → 允许 `anthropic` 登录账号或 API 账号（`kind ∈ {"login", "api"}`）。

不匹配时返回 `400`（`code: "provider_mismatch"`）及明确提示；`POST /api/v1/ingest` 若收到直接提交的错配 `manual` 事件同样逐条拒绝（`reason: "account provider mismatch"`）。

请求：

```json
{
  "host_id": "host-1",
  "client": "claude-code",
  "valid_from": 1764000000000,
  "valid_to": 1764576000000,
  "account_id": 1
}
```

响应 `201`：

```json
{
  "assignment": { "...": "同列表项（valid: true）" },
  "updated_events": 15
}
```

### `DELETE /api/v1/me/assignments/{id}`

删除指定归属规则，并将不再命中其他有效手动规则、且仅由该规则产生的 `manual` 事件还原为 `unknown`（不影响后续已提升为 `inferred`/`exact` 或已重新指定给其他账号的事件）。响应 `204`。

### `GET /api/v1/me/pools`

列出当前个人空间加入过的拼车池（包含当前活跃与已退出的记录）。

响应 `200`：

```json
{
  "pools": [
    {
      "pool_id": "pol_0123456789abcdef",
      "pool_name": "示例拼车组",
      "owner_user_id": "usr_0123456789abcdef",
      "is_owner": true,
      "nickname": "Alice",
      "joined_at": 1764500000000,
      "left_at": null,
      "active": true,
      "active_share_count": 1
    }
  ]
}
```

### `POST /api/v1/me/pools`

使用拼车 KEY 加入拼车池。

请求：

```json
{
  "pool_key": "WXYZ-5678-MNPR",
  "nickname": "Alice"
}
```

响应 `201`：

```json
{
  "pool_id": "pol_0123456789abcdef",
  "pool_name": "示例拼车组",
  "nickname": "Alice",
  "joined_at": 1764576000000
}
```

### `DELETE /api/v1/me/pools/{pool_id}`

退出拼车池。设置 `left_at = now`，并将该池下全部进行中的共享段设为 `valid_to = now`（已共享历史保留）。所有者不能退出池，调用时返回 `409`（`conflict`）。响应 `204`。

### `GET /api/v1/me/shares`

查询本人的共享记录。可选参数：`pool_id`、`account_id`、`active_only`（`true`/`false`）。

响应 `200`：

```json
{
  "shares": [
    {
      "id": 10,
      "pool_id": "pol_0123456789abcdef",
      "pool_name": "示例拼车组",
      "account_id": 1,
      "account_key": "login|anthropic|user@example.invalid|org-1",
      "account_label": "user@example.invalid",
      "provider": "anthropic",
      "kind": "login",
      "created_at": 1764576000000,
      "valid_from": 1764000000000,
      "valid_to": null,
      "active": true,
      "start_resolved": true
    }
  ]
}
```

### `POST /api/v1/me/shares`

开始将本人的某个账号共享到已加入的拼车池。

请求：

```json
{
  "pool_id": "pol_0123456789abcdef",
  "account_id": 1
}
```

起点规则：

- 登录账号：取共享时刻该账号自身及同池同额度组（经 `shares` 过滤，含多人共享同一 `account_key`）各 7d 池当前周期的最早起点；尚无包含共享时刻的 7d 观测时，先取共享时刻并置 `start_resolved = false`，24 小时内收到自身或同组首条包含共享时刻的 7d 观测，或在 24 小时内并入已有 7d 观测的额度组后自动前移至该周期起点。
- API 账号：取共享时刻并置 `start_resolved = true`。

响应 `201`：返回新建的 share 对象。

### `POST /api/v1/me/shares/{id}/stop`（兼容 `DELETE /api/v1/me/shares/{id}`）

停止共享，设置 `valid_to = now`（已共享历史保留）。响应 `200` 返回更新后的 share 对象。

---

## 拼车池读取 `/api/v1/pools/{id}/*`

鉴权：已登录用户（`tokshare_session` Cookie 或 `Bearer <个人KEY>`）且是该池活跃成员（`left_at IS NULL`）。未登录返回 `401`；非成员或已退出成员返回 `403`（`forbidden`）。不再支持凭拼车 KEY 匿名查看池。

**隔离约束**：以下全部接口只通过经 `shares` 过滤的唯一只读入口查询数据；未共享账号、未共享时段、未贡献共享用量的主机、未知账号事件、已删除事件均不可见；同一事件命中多段共享只计一次。

### `GET /api/v1/pools/{id}`

返回池基本信息、邀请信息（活跃成员均可见）、所有者标识及不完整周期标记（例如有成员销毁空间）。

响应 `200`：

```json
{
  "id": "pol_0123456789abcdef",
  "name": "示例拼车组",
  "owner_user_id": "usr_0123456789abcdef",
  "is_owner": true,
  "key": "WXYZ5678MNPR",
  "key_formatted": "WXYZ-5678-MNPR",
  "invite_path": "/join/WXYZ-5678-MNPR",
  "created_at": 1764500000000,
  "member_count": 3,
  "active_share_count": 4,
  "has_incomplete_markers": false,
  "incomplete_markers": []
}
```

### `GET /api/v1/pools/{id}/overview`

拼车池总览聚合。

查询参数：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `from` | int64 | 起始时间（UTC 毫秒，含） |
| `to` | int64 | 结束时间（UTC 毫秒，不含） |
| `member_id` | string | 按成员 `user_id` 筛选 |
| `host_id` | string | 按主机 ID 筛选 |
| `client` | string | 按客户端筛选 |
| `account_key` | string | 按共享账号 `account_key` 筛选 |
| `quota_group_id` | string | 按额度组 ID 筛选 |
| `model` | string | 按模型筛选 |
| `bucket` | string | `hour` / `day` / `auto` |
| `tz_offset` | int | 浏览器时区偏移分钟 |

响应 `200`：包含 `bucket`、`summary`、`series`、`by_member`、`by_host`、`by_client`、`by_account`、`by_model`（结构同 `/api/v1/me/overview`，其中 `by_member` 含 `user_id`、`nickname`、`usage`，`by_host` 含 `user_id`、`nickname`、`host_id`、`hostname`、`usage`）。

### `GET /api/v1/pools/{id}/events`

分页查询池内共享事件明细。支持与 `overview` 相同的筛选参数及 `limit`（默认 50，上限 200）、`offset`。每条事件附带 `user_id`、`nickname`、`host_id`、`hostname`、`provider`、`kind` 及统一事件与计价字段。

### `GET /api/v1/pools/{id}/members`

列出池内成员及其共享用量汇总（可选 `from`、`to` 筛选用量区间）。

响应 `200`：

```json
{
  "members": [
    {
      "user_id": "usr_0123456789abcdef",
      "nickname": "Alice",
      "joined_at": 1764500000000,
      "left_at": null,
      "active": true,
      "active_share_count": 1,
      "last_shared_event_at": 1764575980000,
      "usage": { "...": "同 summary" }
    }
  ]
}
```

### `GET /api/v1/pools/{id}/hosts`

仅返回在该池中**产生过至少一条未删除共享事件**的主机。`last_shared_event_at` 仅取该主机在本池共享事件中的最大时间，不暴露未共享活动。当同一个 `host_id` 经多个不同成员进入同一池时，`duplicate_host` 为 `true`。

响应 `200`：

```json
{
  "hosts": [
    {
      "user_id": "usr_0123456789abcdef",
      "nickname": "Alice",
      "host_id": "host-1",
      "hostname": "dev-laptop",
      "os": "linux",
      "arch": "amd64",
      "agent_version": "0.1.0",
      "channel": "stable",
      "update_status": "ok",
      "first_seen": 1764500000000,
      "last_heartbeat": 1764575990000,
      "last_shared_event_at": 1764575980000,
      "online_status": "online",
      "clock_offset": 120,
      "clock_skew_warning": false,
      "pending": 0,
      "backfilling": false,
      "duplicate_host": false
    }
  ]
}
```

### `GET /api/v1/pools/{id}/accounts`

返回该池中存在共享记录的账号，按 `account_key` 聚合（池内按 `account_key` 视为同一账号）。可选 `from`、`to`。`clients`、`quota_pools`、`last_used_at` 均严格经 `shares` 过滤，仅反映本池已共享时段内的客户端、官方额度池与最近使用时间。

响应 `200`：

```json
{
  "accounts": [
    {
      "account_key": "login|anthropic|user@example.invalid|org-1",
      "provider": "anthropic",
      "kind": "login",
      "label": "user@example.invalid",
      "plan_tier": "pro",
      "quota_tier": "",
      "effective_quota_tier": "",
      "quota_tier_source": "",
      "clients": ["claude-code"],
      "quota_pools": ["five_hour", "seven_day"],
      "last_used_at": 1764575980000,
      "quota_group_id": "default:login|anthropic|user@example.invalid|org-1",
      "quota_group_name": "user@example.invalid",
      "active_sharers": [
        { "user_id": "usr_0123456789abcdef", "nickname": "Alice" }
      ],
      "usage": { "...": "同 summary" }
    }
  ]
}
```

### `GET /api/v1/pools/{id}/shares`

公开展示该池的全部共享起止记录；`clients`、`quota_pools` 严格经 `shares` 过滤，仅包含本池共享时段内出现过的客户端与官方额度池。

响应 `200`：

```json
{
  "shares": [
    {
      "id": 10,
      "user_id": "usr_0123456789abcdef",
      "nickname": "Alice",
      "account_key": "login|anthropic|user@example.invalid|org-1",
      "account_label": "user@example.invalid",
      "provider": "anthropic",
      "kind": "login",
      "clients": ["claude-code"],
      "quota_pools": ["five_hour", "seven_day"],
      "created_at": 1764576000000,
      "valid_from": 1764000000000,
      "valid_to": null,
      "active": true,
      "start_resolved": true
    }
  ]
}
```

### `GET /api/v1/pools/{id}/quota-groups`

列出池内额度组（包括管理员手动合并的额度组，以及未归入合并组的默认单账号额度组）。

响应 `200`：

```json
{
  "quota_groups": [
    {
      "id": "qg_0123456789abcdef",
      "provider": "google",
      "name": "家庭组 A",
      "is_default": false,
      "accounts": [
        {
          "account_key": "login|google|a@example.invalid|",
          "label": "a@example.invalid",
          "provider": "google",
          "kind": "login",
          "valid_from": 0,
          "valid_to": null
        }
      ]
    }
  ]
}
```

### `GET /api/v1/pools/{id}/cycles`

查询池内官方周期、成员份额、K 校准、未上报缺口、可疑区间、覆盖完整性与无观测时的自然窗口。所有输入数据严格经 `poolread.Reader` 按 `shares` 过滤，结果按空间缓存，数据变更时立即失效，并按短 TTL 及最近周期结束/主机离线边界自动过期刷新；筛选在完整 K 校准计算后应用，确保历史校准样本完整。

查询参数（均可选）：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `from` | int64 | 筛选与 `[from, to)` 有交集的周期（UTC 毫秒） |
| `to` | int64 | 结束时间（UTC 毫秒） |
| `quota_group_id` | string | 按额度组 ID 筛选（兼容 `default:<account_key>` 与 `<account_key>`） |
| `quota_pool` | string | 按额度池名精确筛选 |
| `tz_offset` | int | 浏览器时区相对 UTC 的分钟偏移，用于自然窗口 `today` 边界，默认 `0` |

响应 `200`（字段名与 `internal/cycles.Result` 的 JSON tag 完全一致）：

```json
{
  "generated_at": 1764576000000,
  "cycles": [
    {
      "id": "qg_0123456789abcdef|seven_day|1764000000000|1764604800000",
      "quota_group_id": "qg_0123456789abcdef",
      "quota_group_name": "家庭组 A",
      "provider": "anthropic",
      "quota_pool": "seven_day",
      "plan_tier": "pro",
      "quota_tier": "antigravity-ultra-20x",
      "quota_tier_label": "Google AI Ultra 20x",
      "quota_tier_source": "manual",
      "quota_value": {
        "tier_id": "antigravity-ultra-20x",
        "tier_label": "Google AI Ultra 20x",
        "tier_source": "manual",
        "total_usd": 2400,
        "used_usd": 1488,
        "range_min_usd": 1600,
        "range_max_usd": 2200,
        "as_of": "2026-12-02",
        "note": "1× 权重模型理论上限",
        "sources": [{ "label": "ModelDial Google Subscriptions", "url": "https://modeldial.com/subscriptions?period=week&view=catalog&currency=USD&provider=Google" }],
        "coverage_shown": true,
        "coverage_ratio": 0.21,
        "coverage_percent": 21.0,
        "coverage_status": "low"
      },
      "window_minutes": 10080,
      "unknown_window": false,
      "starts_at": 1764000000000,
      "ends_at": 1764604800000,
      "reset_at": 1764604800000,
      "status": "active",
      "early_reset": false,
      "conflict": false,
      "used_fraction": 0.62,
      "used_percent": 62.0,
      "observation_count": 48,
      "last_observed_at": 1764575980000,
      "reported_usd": 28.9,
      "tokens": {
        "input": 500000,
        "cache_read": 2000000,
        "cache_write_5m": 100000,
        "cache_write_1h": 0,
        "output": 300000,
        "reasoning": 50000
      },
      "event_count": 120,
      "before_earliest_price": false,
      "members": [
        {
          "user_id": "usr_0123456789abcdef",
          "nickname": "Alice",
          "tokens": {
            "input": 300000,
            "cache_read": 1200000,
            "cache_write_5m": 60000,
            "cache_write_1h": 0,
            "output": 180000,
            "reasoning": 30000
          },
          "usd": 18.2,
          "share": 0.5098,
          "event_count": 72,
          "unpriced_count": 0,
          "accounts": [
            {
              "account_key": "login|anthropic|user@example.invalid|org-1",
              "tokens": {
                "input": 300000,
                "cache_read": 1200000,
                "cache_write_5m": 60000,
                "cache_write_1h": 0,
                "output": 180000,
                "reasoning": 30000
              },
              "usd": 18.2,
              "event_count": 72
            }
          ]
        }
      ],
      "k_status": "calibrated",
      "k": 0.5758,
      "k_sample_count": 12,
      "expected_usd": 35.6996,
      "gap_usd": 6.7996,
      "raw_gap_usd": 6.7996,
      "gap_noise_suppressed": false,
      "gap_share": 0.1905,
      "complete": true,
      "incomplete_reasons": [],
      "post_exhaustion": {
        "from": 1764590000000,
        "to": 1764604800000,
        "tokens": { "input": 1000, "cache_read": 0, "cache_write_5m": 0, "cache_write_1h": 0, "output": 500, "reasoning": 0 },
        "usd": 0.01,
        "event_count": 1,
        "members": []
      },
      "suspicious_intervals": [
        {
          "from": 1764500000000,
          "to": 1764503600000,
          "window_from": 1764499100000,
          "window_to": 1764503720000,
          "from_used": 0.30,
          "to_used": 0.35,
          "delta_used": 0.05,
          "offline_hosts": [
            {
              "host_id": "host-2",
              "hostname": "bob-laptop",
              "user_id": "usr_fedcba9876543210",
              "nickname": "Bob",
              "last_heartbeat": 1764490000000
            }
          ]
        }
      ],
      "unpriced_models": [],
      "unmatched_models": []
    }
  ],
  "natural_windows": [
    {
      "kind": "today",
      "label": "今天",
      "unofficial": true,
      "unofficial_label": "非官方周期",
      "quota_group_id": "login|anthropic|user@example.invalid|org-1",
      "quota_group_name": "user@example.invalid",
      "starts_at": 1764547200000,
      "ends_at": 1764576000000,
      "reported_usd": 4.2,
      "tokens": { "input": 100000, "cache_read": 0, "cache_write_5m": 0, "cache_write_1h": 0, "output": 20000, "reasoning": 0 },
      "event_count": 10,
      "members": [],
      "unpriced_models": []
    }
  ],
  "unmatched_models": [],
  "calibrations": [
    {
      "quota_group_id": "qg_0123456789abcdef",
      "quota_pool": "seven_day",
      "plan_tier": "pro",
      "status": "calibrated",
      "k": 0.5758,
      "sample_count": 12,
      "window_size": 12
    }
  ],
  "caveats": [
    "若有人从始至终漏报固定比例，K 会被同比压低，未上报缺口 G 无法发现。"
  ]
}
```

字段枚举说明：
- `status`：`active`、`ended`、`early_reset`、`conflict`（冲突时返回 `conflict_hint` 与 `conflict_observations`）。
- `k_status`：`calibrated`、`insufficient_samples`、`unavailable`。
- `quota_weighted` / `quota_usd` / `applied_weights`：仅当周期内实际命中了内置模型额度权重（如 `gemini-4-carbon` 3×）时返回。`reported_usd` 与成员 `usd` 始终保持 API 列表价口径；加权周期的 `quota_usd`（及成员/账号的 `quota_usd`）为按模型额度权重折算的额度等值美元，用于计算 `share`、`k`、`expected_usd`、`gap_usd` 与 `quota_value.coverage_ratio`。
- `quota_value`：仅在账号具有确定档位且命中内置参考值表时返回，否则省略；`coverage_status` 取值为 `low`（`<80%`）、`normal`（`80%～100%`）、`over_100`（`>100%`）、`used_too_small`（官方已用 `<3%`，此时 `coverage_shown` 为 `false`）。
- `incomplete_reasons`：`member_joined`、`share_started`、`share_stopped`、`quota_group_changed`、`rejected_events`、`unpriced_model`、`host_offline_unbackfilled`、`member_destroyed`、`conflict`。
- 标注 `omitempty` 的可选字段在零值或为空时可能省略。

---

## 拼车池管理 `/api/v1/pools/{id}/admin/*`

鉴权：已登录用户（`tokshare_session` Cookie + `Origin`，或 `Bearer <个人KEY>`）且为该池所有者（`pools.owner_user_id`）。非所有者或无所有者旧池返回 `403`（`forbidden`）。已取消池管理码与 `admin/session`、`rotate-admin-code` 接口。

### `PATCH /api/v1/pools/{id}/admin`

重命名拼车池。请求：`{ "name": "新池名" }`（1～64 字符）。响应 `200` 返回更新后的池基本信息。

### `POST /api/v1/pools/{id}/admin/rotate-key`

轮换拼车 KEY 并保存新 KEY 原文。旧邀请码立即失效；已加入的成员不受影响。

响应 `200`：

```json
{
  "key": "NEWP5678MNPR",
  "key_formatted": "NEWP-5678-MNPR",
  "invite_path": "/join/NEWP-5678-MNPR"
}
```

### `DELETE /api/v1/pools/{id}/admin/members/{user_id}`

移出池成员。设置 `left_at = now` 并结束其在该池的全部进行中共享（`valid_to = now`），历史保留。所有者不能移出自己（返回 `409 conflict`）。响应 `204`。

### `POST /api/v1/pools/{id}/admin/quota-groups/merge`

手动合并同提供方的登录账号至同一额度组。若已有额度组的全部当前活跃成员都包含在本次合并集合中（如往已有额度组追加新账号或合并多个已有组），则直接复用原组并更新名称，不新建同名组；合并后自动清理无任何成员记录的空壳额度组。

请求：

```json
{
  "name": "家庭组 A",
  "account_keys": [
    "login|google|a@example.invalid|",
    "login|google|b@example.invalid|"
  ],
  "effective_at": 0
}
```

- `account_keys` 至少 2 个，均须已在该池共享过、均为 `login` 类型、且 `provider` 相同。
- `effective_at` 可选，默认 `0`（对全部历史生效）。

响应 `201`：返回创建或更新后的额度组对象。

### `POST /api/v1/pools/{id}/admin/quota-groups/{group_id}/split`

将指定账号从额度组中拆分。

请求：

```json
{
  "account_key": "login|google|b@example.invalid|",
  "effective_at": 1764576000000
}
```

`effective_at` 可选，默认当前服务器时间。响应 `200` 返回更新后的额度组对象。

### `DELETE /api/v1/pools/{id}/admin`

销毁拼车池（不删除各成员个人空间中的数据）。请求：`{ "confirm": true }`。响应 `204`。

---

## 实时通知 SSE

### `GET /api/v1/stream`

鉴权：用户登录会话 `tokshare_session` Cookie。

- 默认订阅本人空间变更；可通过 `?pool_id=<id>` 订阅已加入且活跃的拼车池变更（非活跃成员或已退出成员返回 `403`）。

事件格式：

```text
event: ready
data: {"scope":"pool","id":"pol_0123456789abcdef","ts":1764576000000}

event: changed
data: {"scope":"pool","id":"pol_0123456789abcdef","reason":"ingest","ts":1764576010000}
```

- 只推送“有变化”的通知，不携带明细数据；网页据此按当前筛选条件重新请求查询接口。
- 拼车池订阅者仅在确实命中该池 `shares` 的事件/观测变化，或池内成员/共享/额度组/池设置变化时收到 `changed`。未共享账号、未共享时段或未贡献共享用量的主机产生的数据绝不会触发拼车池推送。
- 每 25 秒发送一次注释保活 `: keepalive`。

---

## 站点管理 `/api/v1/site-admin/*`

鉴权：`tokshare_site_admin` Cookie（`POST /api/v1/site-admin/session` 除外）。

### `POST /api/v1/site-admin/session`

请求：`{ "password": "..." }`。校验 UTF-8 长度不超过 72 字节并与 `config.yaml` 的 bcrypt hash 匹配；失败计入 IP 鉴权失败限流（10 次/分钟）。成功返回 `200` `{ "authenticated": true }` 并下发 `tokshare_site_admin` Cookie。

### `GET /api/v1/site-admin/session`

返回 `200` `{ "authenticated": true }`（未登录返回 `401`）。

### `DELETE /api/v1/site-admin/session`

注销站点管理员会话。响应 `204`。

### `GET /api/v1/site-admin/overview`

返回全站汇总统计（仅计数，不暴露任何个人明细或内容）：

```json
{
  "users_total": 10,
  "users_disabled": 1,
  "pools_total": 3,
  "pools_disabled": 0,
  "hosts_total": 18,
  "events_total": 42000,
  "self_register": true
}
```

### `GET /api/v1/site-admin/settings` / `PATCH /api/v1/site-admin/settings`

读取或更新站点运行开关（原子写回 `config.yaml`）：

请求/响应：

```json
{
  "self_register": true
}
```

### `GET /api/v1/site-admin/users`

列出全站用户摘要（`id`、`username`、`name`、`created_at`、`disabled_at`、`host_count`、`event_count`）。

### `GET /api/v1/site-admin/hosts`

列出全站主机，用于远程排查：`user_id`、`username`、`user_name`、`host_id`、`hostname`、`os`、`arch`、`agent_version`、`channel`、`first_seen`、`last_heartbeat`、`last_event_at`、`online_status`、`update_status`、`pending`、`diagnostics`（同 `/me/hosts`）、`diagnostics_at`。按最后心跳倒序。

### `POST /api/v1/site-admin/users/{id}/disable` / `enable`

停用或重新启用个人空间。停用后该空间的上报与会话立即失效。响应 `200` 返回更新后的空间摘要。

### `GET /api/v1/site-admin/pools`

列出全站拼车池摘要（`id`、`name`、`owner_user_id`、`created_at`、`disabled_at`、`member_count`）。

### `POST /api/v1/site-admin/pools/{id}/disable` / `enable`

停用或重新启用拼车池（无所有者旧池只能由此处停用）。停用后该池的读取与邀请立即失效。响应 `200` 返回更新后的池摘要。

### `GET /api/v1/site-admin/prices`

列出站点管理员自定义的覆盖价格规则列表（`prices`，含数据库 `id`，用于编辑/删除）以及内置官方列表价只读副本（`builtin`，结构同 `internal/pricing.Entry`）。

### `POST /api/v1/site-admin/prices`

新增站点价格覆盖规则。`scope` 固定为 `"site"`；`provider` 与 `note` 为可选字段。

请求：

```json
{
  "model_pattern": "claude-sonnet-4-5",
  "provider": "anthropic",
  "effective_from": 1735689600000,
  "input_per_mtok": 3.0,
  "cache_read_per_mtok": 0.3,
  "cache_write_5m_per_mtok": 3.75,
  "cache_write_1h_per_mtok": 6.0,
  "output_per_mtok": 15.0,
  "long_context_threshold": 200000,
  "long_input_per_mtok": 6.0,
  "long_cache_read_per_mtok": 0.6,
  "long_cache_write_5m_per_mtok": 7.5,
  "long_cache_write_1h_per_mtok": 12.0,
  "long_output_per_mtok": 22.5,
  "source_url": "https://example.invalid/pricing",
  "note": "站点自定义覆盖"
}
```

响应 `201`：返回创建的价格规则对象。

### `PUT /api/v1/site-admin/prices/{id}`

更新指定价格规则。响应 `200` 返回更新后的对象。

### `DELETE /api/v1/site-admin/prices/{id}`

删除指定价格规则。响应 `204`。

---

## 静态下载与网页

- `GET /download/install.sh`、`GET /download/install.ps1`：无需鉴权，直接提供随服务端二进制内嵌的安装脚本（随服务端版本走，不从磁盘 `download_dir` 读取）。
- `GET /download/*`：无需鉴权，仅提供 `download_dir`（默认 `<data_dir>/downloads`）中已通过内置 Ed25519 公钥验签的 `manifest-stable.json` / `manifest-beta.json`，以及被有效签名清单引用且磁盘大小与 SHA-256 校验通过的安装包；未验签的清单、未被有效清单引用的文件、内容被篡改的产物、目录穿越与目录列表均返回 `404`。
- 其余非 `/api/*`、非 `/download/*` 路径：由内嵌 `web/dist` 提供静态资源；未命中静态文件时回退至 `index.html`（SPA 路由）。
