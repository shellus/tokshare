# 采集器规范

每个采集器实现：发现数据源、从游标增量读取、输出统一事件、可选输出配额观测。轮询文件大小与修改时间；文件变小或被替换时从头重读，靠 `event_id` 去重。只处理以换行结尾的完整行。安装前已存在的文件全部解析，作为历史补录。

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

statusLine 的限制：仅交互式会话触发，`agy -p` 不触发。同一额度组任一主机的观测都可用于整个拼车池，因此可接受。

App：安装插件，由插件进程读取官方注入的 `ANTIGRAVITY_LS_ADDRESS` 与 `ANTIGRAVITY_CSRF_TOKEN`，请求本机 `GetUserStatus`，取各模型 `quotaInfo`。需验证：App 是否持续拉起插件进程、响应是否含邮箱、5h 与 7d 是否都有。该接口未在公开文档中声明，失败时只丢观测，不影响 token 采集。

### 接入 statusLine

- `install` 备份 `settings.json`，写入 `tokshare hook statusline`，把原 `statusLine` 配置存入 tokshare 状态目录。
- hook 读完 stdin 后追加到本地 spool 文件（按大小轮转，agent 读取入库后清理；不依赖 agent 在运行），再把相同 stdin 交给原命令，原样输出其 stdout 与退出码；没有原命令时把 `stack_with_default` 设为 true 且不输出内容，保留内置状态栏。
- hook 自身耗时预算 50 毫秒，任何错误都不影响原命令。spool 只保留配额、账号、会话 ID 字段。
- `uninstall` 仅在当前值仍为 tokshare 写入的值时还原；已被用户改动则提示，不覆盖。

## Codex

- 根目录 `CODEX_HOME`，默认 `~/.codex`；读取 `sessions/**/*.jsonl` 与 `archived_sessions/`。
- `event_msg` / `token_count`：用 `total_token_usage` 差分；`total_tokens` 未变的重复行跳过；累计值变小视为重置，改用 `last_token_usage`。
- `input_tokens` 包含缓存，普通输入 = 输入 − 缓存读 − 缓存写。模型取最近的 `turn_context`。
- `event_id`：会话 ID + 累计 `total_tokens` + 时间戳。会话 fork/恢复会复制历史，须用夹具验证不重复计数。
- 配额（已验证）：`rate_limits.primary/secondary` 含 `used_percent`、`window_minutes`（300 / 10080）、`resets_at`。窗口长度以 `window_minutes` 为准，`limit_id` 进入池名。
- 账号：解析 `auth.json` 的 ID token 声明取邮箱与工作空间 ID，仅在内存中使用；API 模式按会话 `session_meta` 的 `model_provider` 查 `config.toml` 得 `base_url`；KEY 只在环境变量中而 agent 不可见时，账号键只含 `base_url`。
- `state_5.sqlite` 的 `tokens_used` 无分量，不用作事件来源。

## Claude Code

- 根目录 `CLAUDE_CONFIG_DIR`，默认 `~/.claude`；读取 `projects/**/*.jsonl`。
- 同一 `message.id` 会出现多行，也会跨文件重复（均已验证）。必须全局去重，取 `output_tokens` 最大的一行；`event_id` 为 `message.id`，缺失时用 `uuid`。
- 先到的行可能是中间值，因此服务端对同一 `event_id`（`parser_version` 相同）按分量取较大值更新，而不是忽略。
- 缓存写入按 `cache_creation` 的 5m/1h 分量分别记录。
- 配额：statusLine 的 `rate_limits.five_hour`、`seven_day`（`used_percentage`、`resets_at`），接入方式与 Antigravity 相同，需按[官方文档](https://code.claude.com/docs/en/statusline)核对。
- 账号：`~/.claude.json` 的 `oauthAccount`（邮箱 + 组织 ID，已验证存在）；API 模式优先由 statusLine hook 读取自身继承的 `ANTHROPIC_BASE_URL` 与 KEY 环境变量，就地算出脱敏账号键并绑定会话；其次取 `settings.json` 的 `env`。后台 agent 看不到终端里临时设置的环境变量。

## 账号归属

事件本身不带账号，按以下顺序确定，同时记录可信度：

1. 同会话的 statusLine 观测（按事件时间取之前最近一次；没有则取之后第一次，且其间该客户端无切换）：`exact`。
2. 该客户端的账号时间线。agent 每 10 秒检查账号来源并记录切换时刻，取事件时刻有效的账号：`inferred`。
3. Antigravity CLI 日志的 `applyAuthResult` 行（邮箱 + 时间，已验证存在，格式可能变化）：`inferred`。
4. 安装之后，该主机的该客户端只出现过一个账号：取该账号，`inferred`。不适用于安装前的历史，因为当时可能是别的账号。
5. 以上都没有：`unknown`，单列显示，不猜。只在个人空间可见，不进入任何拼车池；本人可按主机、客户端、时间段指定账号（`manual`），只作用于 `unknown`。

### 中途换账号

成员归属不受影响，换账号只可能影响用量计入哪个账号、哪个周期。

- 事件按发生时间匹配账号，不按上报时间，补报旧用量不会记到新账号上。
- 切换后仍在运行的旧会话可能继续用旧账号，也可能跟随新账号。各客户端的行为在 M0 实测后写成固定规则：不跟随的按会话开始时的账号，跟随的按事件时刻的账号。
- 没有自带账号的配额观测（如 Codex `rate_limits`）若来自切换前已开始的会话，切换后一律丢弃，避免把旧账号的百分比记给新账号。自带 `email` 的观测照常使用。
- agent 停止期间：前后账号相同，视为未切换；不同则先用 Antigravity CLI 日志确定时刻，没有日志的客户端把这段记为 `unknown`。中途换走又换回无法发现，接受此误差。
- 10 秒检查间隔内的切换误差接受。

账号稍后才确定时，agent 可用同一 `event_id` 更新归属，只允许 `unknown → inferred → exact` 提升；采集到更可靠的归属时覆盖 `manual`。
