# 采集器规范

每个采集器实现：发现数据源、从游标增量读取、输出统一事件、可选输出配额观测。轮询文件大小与修改时间；文件变小或被替换时从头重读，靠 `event_id` 去重。只处理以换行结尾的完整行。加入前已存在的文件也要解析，但由 `joined_at` 过滤。

字段“已验证”指在 2026-12-01 用 Windows 实机数据核对过；其余是实施时必须验证的假设。

## Antigravity CLI 与 App

| 项 | 规则 | 状态 |
| --- | --- | --- |
| 根目录 | CLI `~/.gemini/antigravity-cli`，App `~/.gemini/antigravity` | 已验证 |
| token 来源 | `brain/<会话>/.system_generated/logs/transcript.jsonl` 中带 `output_tokens` 的行 | CLI 已大量验证，App 只有 1 条样本 |
| 分量 | `input_tokens` 不含 `cache_read_tokens`；两者相加才是总输入 | 已验证 |
| 排除 | 同目录 `transcript_full.jsonl` 是重复记录，不得读取 | 已验证 |
| `event_id` | `client + 会话ID + step_index`，同 step 重复时取后出现的值 | 有少量重复 step |
| CHECKPOINT | 有 token 但无 `model`，归入同会话最近的模型并标记 | 已验证存在 |
| 思考 token | 样本无独立字段；`gen_metadata` 有，是否已含于 `output_tokens` 待确认 | 待验证 |

`conversations/<会话>.db` 的 `gen_metadata` 表是 protobuf。实测与 transcript 逐条吻合率约 99%，但缺少 CHECKPOINT 的记录，因此以 transcript 为主，`gen_metadata` 只用于测试核对。

旧版 `.pb` 会话不解析。

### 配额与账号

CLI：使用官方 [statusLine](https://antigravity.google/docs/cli/statusline/)。stdin JSON 含 `quota.<池>.remaining_fraction`、`reset_time`、`disabled`、`email`、`conversation_id`、`transcript_path`、`plan_tier`。除文档示例外，部分字段并非每次出现，缺失时沿用规则见“账号归属”。池名视为不透明字符串。

statusLine 的限制：仅交互式会话触发，`agy -p` 不触发。同账号任一主机的观测都可用于全套，因此可接受。

App：安装插件，由插件进程读取官方注入的 `ANTIGRAVITY_LS_ADDRESS` 与 `ANTIGRAVITY_CSRF_TOKEN`，请求本机 `GetUserStatus`，取各模型 `quotaInfo`。需验证：App 是否持续拉起插件进程、响应是否含邮箱、5h 与 7d 是否都有。该接口未在公开文档中声明，失败时只丢观测，不影响 token 采集。

### 接入 statusLine

- `install` 备份 `settings.json`，写入 `tokshare hook statusline`，把原 `statusLine` 配置存入 tokshare 状态目录。
- hook 读完 stdin 后原子写入本地快照，再把相同 stdin 交给原命令，原样输出其 stdout 与退出码；没有原命令时把 `stack_with_default` 设为 true 且不输出内容，保留内置状态栏。
- hook 自身耗时预算 50 毫秒，任何错误都不影响原命令。快照只保留配额、账号、会话 ID 字段。
- `uninstall` 仅在当前值仍为 tokshare 写入的值时还原；已被用户改动则提示，不覆盖。

## Codex

- 根目录 `CODEX_HOME`，默认 `~/.codex`；读取 `sessions/**/*.jsonl` 与 `archived_sessions/`。
- `event_msg` / `token_count`：用 `total_token_usage` 差分；`total_tokens` 未变的重复行跳过；累计值变小视为重置，改用 `last_token_usage`。
- `input_tokens` 包含缓存，普通输入 = 输入 − 缓存读 − 缓存写。模型取最近的 `turn_context`。
- `event_id`：会话 ID + 累计 `total_tokens` + 时间戳。会话 fork/恢复会复制历史，须用夹具验证不重复计数。
- 配额（已验证）：`rate_limits.primary/secondary` 含 `used_percent`、`window_minutes`（300 / 10080）、`resets_at`。窗口长度以 `window_minutes` 为准，`limit_id` 进入池名。
- 账号：解析 `auth.json` 的 ID token 声明取邮箱与工作空间 ID，仅在内存中使用；API 模式取 `config.toml` 的 `base_url` 与 KEY。
- `state_5.sqlite` 的 `tokens_used` 无分量，不用作事件来源。

## Claude Code

- 根目录 `CLAUDE_CONFIG_DIR`，默认 `~/.claude`；读取 `projects/**/*.jsonl`。
- 同一 `message.id` 会出现多行，也会跨文件重复（均已验证）。必须全局去重，取 `output_tokens` 最大的一行；`event_id` 为 `message.id`，缺失时用 `uuid`。
- 先到的行可能是中间值，因此服务端对同一 `event_id` 按分量取较大值更新，而不是忽略。
- 缓存写入按 `cache_creation` 的 5m/1h 分量分别记录。
- 配额：statusLine 的 `rate_limits.five_hour`、`seven_day`（`used_percentage`、`resets_at`），接入方式与 Antigravity 相同，需按[官方文档](https://code.claude.com/docs/en/statusline)核对。
- 账号：`~/.claude.json` 的 `oauthAccount`（邮箱 + 组织 ID，已验证存在）；API 模式取 `ANTHROPIC_BASE_URL` 与 KEY。

## 账号归属

事件本身不带账号，按以下顺序确定，同时记录可信度：

1. 同会话的 statusLine 观测（按事件时间取之前最近一次）：`exact`。
2. 该客户端的账号时间线。agent 每 10 秒检查账号来源并记录切换时刻，取事件时刻有效的账号：`inferred`。
3. Antigravity CLI 日志的 `applyAuthResult` 行（邮箱 + 时间，已验证存在，格式可能变化）：`inferred`。
4. 该主机的该客户端至今只出现过一个账号：取该账号，`inferred`。
5. 以上都没有：`unknown`，单列显示，不猜。成员合计仍包含它，但不进入任何周期，周期页按成员显示未归属金额。

账号稍后才确定时，agent 可用同一 `event_id` 更新归属，只允许 `unknown → inferred → exact` 提升。
