# 采集器规范

每个采集器实现：发现数据源、从游标增量读取、输出统一事件、可选输出配额观测。轮询文件大小与修改时间；文件变小或被替换时从头重读，靠 `event_id` 去重。只处理以换行结尾的完整行。安装前已存在的文件全部解析，作为历史补录。

字段“已验证”指用 Windows 与 Linux（gvm）实机数据核对过；标“据官方文档”的项未在对应平台实机验证；标“未实测”的项因不改动真实登录态或 App 配置而采用保守规则。

## Antigravity CLI 与 App

| 项 | 规则 | 状态 |
| --- | --- | --- |
| 根目录 | CLI `~/.gemini/antigravity-cli`，App `~/.gemini/antigravity`；macOS 同路径（据官方文档 `antigravity.google/docs/cli/reference`、`docs/sidecars`） | Windows/Linux 已实测（无头 Linux 无 App 目录）；macOS 据官方文档 |
| token 来源 | `brain/<会话>/.system_generated/logs/transcript.jsonl` 中带 `output_tokens` 的行；时间字段 `created_at`（RFC3339 UTC） | CLI 已大量验证（57 会话 / 3174 去重事件）；App 本机仅 1 条样本（多轮/子代理/CHECKPOINT 未实测） |
| 分量 | `input_tokens` 不含 `cache_read_tokens`；两者相加才是总输入 | 已验证 |
| 排除 | 同目录 `transcript_full.jsonl` 是重复记录，不得读取 | 已验证 |
| `event_id` | `client + 会话ID + step_index`，同 step 重复时整条取舍（`Total` 较大→`Output` 较大→固定次序，与到达顺序无关） | 已验证（本机 3 组重复 step 与取后值/取最大 output 100% 一致，且避免逐分量拼接多算 `input`） |
| CHECKPOINT 与无模型行 | CHECKPOINT 及少数无映射名的 `PLANNER_RESPONSE` 有 token 但无 `model`；归入同会话最近模型并标 `model_inferred`，整会话均无模型时留空 | 已验证（23 条 CHECKPOINT、75 条无模型名 `PLANNER_RESPONSE`） |
| 思考 token | `transcript.jsonl` 无独立字段；`gen_metadata` 中思考与可见输出两字段之和 100%（3152/3152）等于 `output_tokens`，确认已含于 `output_tokens`（`reasoning` 置 0） | 已验证 |
| 子代理会话 | 子代理有独立 `brain/<会话>/.../transcript.jsonl`（DB 含 `parent_references`），与父会话零重叠，直接全扫不重复计数 | CLI 已验证；App 未实测 |
| 额度耗尽后用量 | 开启 `useG1Credits` 后走 Google One AI 点数，否则暂停至重置（据官方文档 `docs/plans`、`docs/cli/credits`）；transcript 无标记，服务端按 99.5% 规则单列 | 据官方文档验证 |

`conversations/<会话>.db` 的 `gen_metadata` 表是 protobuf（按生成序号索引而非 `step_index`）。实测与 `transcript.jsonl` 逐条吻合率 99.21%（相对 `gen_metadata` 为 99.90%），差异主要是 `gen_metadata` 缺少 CHECKPOINT 记录（23 条），因此以 transcript 为主，`gen_metadata` 只用于核对。

旧版 `.pb` 会话不解析。

### 配额与账号

CLI：使用官方 [statusLine](https://antigravity.google/docs/cli/statusline/)。实机（`--settings` 会话级注入，未改真实配置）验证：
- stdin JSON 含 `quota.<池>.remaining_fraction`、`reset_time`（RFC3339 UTC）、`reset_in_seconds`，可选 `disabled`。实测池名含 `gemini-5h`、`gemini-weekly`、`3p-5h`、`3p-weekly`，5h 与 7d 均齐全。池名视为不透明字符串。
- `email` 在启动认证阶段（`agent_state="authenticating"`）缺失，进入 `idle` 后出现；`quota` 随后异步出现；`plan_tier` 可选（实测可缺省）；`conversation_id`/`session_id` 在首条消息前为空字符串。缺失时沿用规则见“账号归属”。
- 触发频率：状态变化时触发，官方限流至多每 300ms 一次（实测启动后 10 秒内触发 11 次），且子进程继承父 shell 环境变量。

statusLine 的限制：仅交互式会话触发，`agy -p` / `stream-json` / ACP 等无界面运行不触发且输出中不含额度字段。为此 `tokshare agent` 内置**额度探针**（默认开启，可在 `config.yaml` 中设 `quota_probe.enabled: false` 关闭）：
- 仅在 `install` 已为 Antigravity CLI 接入 statusLine 且 `settings.json` 中命令仍指向 tokshare 时激活；找不到 `agy`、未登录或停留在登录/交互界面时安静超时放弃并按 5m→2h 指数退避，绝不修改 `agy` 的配置、登录态与会话，也不发送任何提示词（不产生 `brain` 会话、不消耗 token）。
- 调度条件：本机 Antigravity CLI 最近 20 分钟内有新事件（活跃），且对应账号最近 15 分钟内无额度观测（过期），并受 15 分钟最小冷却与最大并发 1 约束；不活跃时不探。
- 跨平台无头启动：Linux/macOS 通过纯 Go PTY（`/dev/ptmx` + 独立会话/进程组）、Windows 通过 ConPTY + Job Object（兼容 `proxy-shim/agy.cmd`）在后台无可见窗口启动 `PATH` 中的 `agy`；探针经与正常 statusLine 完全相同的 spool 入口收到已归属配额观测（短暂等待 500ms 收齐同批多池）或到达 30 秒超时即立即终止整个进程树。
- 最近探测时间与结果持久化于本地 `state.db` `meta`，在 `tokshare status` 与 `tokshare doctor` 展示；也可通过 `tokshare agent --probe` 手动执行一次探针验证。

App：官方 App 2.x 支持 Sidecar（`~/.gemini/config/sidecars/` 或插件 `~/.gemini/config/plugins/tokshare/sidecars/quota/sidecar.json`，需在 `~/.gemini/config/config.json` 启用 `sidecars."tokshare/quota".enabled = true`，App 自动拉起并重启；已按官方文档 `docs/sidecars`、`schemas/v1/plugin.json` 与 `agy plugin validate --strict` 核对）。插件进程（`tokshare hook plugin`）只读取 App 注入的 `ANTIGRAVITY_LS_ADDRESS` 与 `ANTIGRAVITY_CSRF_TOKEN`（仅连环回地址，同时携带 `X-Antigravity-Csrf-Token` 与 `X-Codeium-Csrf-Token`，每 20 秒轮询，**待真机启用插件实测**，不改动真实 App 登录态）：
- `GetUserStatus` 的 `clientModelConfigs[].quotaInfo` 仅按单个模型返回 `remainingFraction`/`resetTime`，不区分 5h 与 7d（也不能靠 `resetTime - now` 反推，7d 临近重置时同样 ≤5h），且与 CLI 分组池名（`gemini-5h`/`gemini-weekly`/`3p-5h`/`3p-weekly`）无法可靠归并。为避免误建按模型的“未知窗口”或重复周期，`GetUserStatus` **仅提取账号（`email`/`planTier`），不产出配额观测**。
- 插件观测到的账号（无会话 ID）落入本地 spool，经 `agent` 写入 `antigravity-app` 的客户端账号时间线（`source="plugin"`，与其余客户端 10 秒轮询的 `AccountSource` 同等地位，产出 `inferred` 归属；停机或插件停止期间换号插入 `gap` 未知区间），并按既有升级规则把规则允许范围内的既有 `unknown` App 事件提升为 `inferred`；插件未运行或安装前的历史事件仍为 `unknown`。transcript 与本机 LS 响应均无会话 ID 到账号的绑定，不硬升 `exact`。
- 插件每轮轮询后把自身状态原子写入 `~/.tokshare/plugin-status.json`：版本、进程号、启动与更新时间、最近识别的账号与套餐名，以及每个本机接口最近一次请求的 HTTP 状态码、错误摘要、是否识别到账号、产出的观测数和响应 JSON 的字段路径（只含字段名，不含任何值，最多 120 项、4 层）；额度接口另记各分组池的 `bucketId` 与 `window` 原值（最多 20 项，不含额度数值），用于核对与 CLI 池名是否一致。agent 读取该文件并随诊断快照上报。
- 插件启动时记下自身可执行文件的大小与修改时间，每轮轮询前检查；被 OTA 替换后写入 `exit_reason: "binary_replaced"` 并以非零码退出，由 sidecar 的 `on-failure` 策略用新版本重新拉起。替换过程中文件暂时不存在时不判为替换。
- 仅当接口返回带明确分组池名与窗口的 `RetrieveUserQuotaSummary`（当前结构为 `response.groups[].buckets[]`，早期为平铺的 `groups[]`；含 `bucketId` 与可判定的 5h/weekly 窗口：`window` 为 `5h`/`7d`/`weekly` 等简写、含 `FIVE_HOUR`/`WEEKLY` 的枚举名或 `18000s`/`604800s` 时长，否则从 `bucketId` 中的 `5h`/`weekly` 判定）时才产出观测，池名直接取 `bucketId` 与 CLI 归并到同一池；窗口不明确的分组一律丢弃。失败时只丢观测，不影响 token 采集，App 配额默认依赖同拼车池或同账号的 CLI 观测。

### 接入 statusLine

- 状态栏归用户或其配置工具管理，tokshare 不接管已有命令。`install` 仅在 `statusLine` 没有命令时备份 `settings.json` 并写入 `tokshare hook statusline`（Antigravity CLI 同时设 `stack_with_default: true`，不输出内容，保留内置状态栏）。
- 已有其他命令时 install 不改动文件，只提示组合命令 `tokshare hook statusline --client <客户端> -- <原命令>`，由用户在管理该配置的地方改写；已有命令本身包含 tokshare hook（外部组合）时只在安装清单登记 `external`，供状态检查与额度探针识别，uninstall 不还原。
- hook 读完 stdin 后追加到本地 spool 文件（按大小轮转，agent 读取入库后清理；不依赖 agent 在运行），再把相同 stdin 交给下游命令，原样输出其 stdout 与退出码。下游命令取 `--` 之后的参数（按空格拼接交给 shell，含空格的参数需在原命令中自行引用）；未给出时沿用旧版 install 保存在 `install/hook-<client>.json` 的原命令；都没有时不输出内容。Windows Antigravity CLI 的 `hook-agy.cmd` 包装透传 `%*`。
- hook 自身耗时预算 50 毫秒，任何错误都不影响原命令。spool 只保留配额、账号、会话 ID 字段。
- `uninstall` 仅在当前值仍为 tokshare 写入的值时还原；已被用户改动则提示，不覆盖。

## Codex

- 根目录 `CODEX_HOME`，默认 `~/.codex`（Windows 与 Linux gvm 均已实测；macOS 据官方文档同位于用户主目录）；读取 `sessions/**/*.jsonl` 与 `archived_sessions/**/*.jsonl`。
- `event_msg` / `token_count`（已验证）：用 `total_token_usage` 差分；`total_tokens` 未变的重复行跳过（可一并过滤 `last_token_usage` 各分量为 0 而 `total>0` 的刷新行，gvm 实测 243 条）；累计值变小视为重置，改用 `last_token_usage`。`info` 为空的行仍可携带 `rate_limits` 观测。实测同文件 `token_usage_record` 与非重复 `token_count` 逐条一致（300/300），仍以 `token_count` 为准。
- 分量（已验证）：`input_tokens` 包含 `cached_input_tokens`（Windows 301/301、Linux 17,023/17,023）与 `cache_write_input_tokens`，普通输入 = `max(0, input - cached - cache_write)`；`reasoning_output_tokens` 已含于 `output_tokens`（301/301 满足 `total == input + output`）。模型取最近的 `turn_context`。
- `event_id` 与 fork/恢复防重复（已验证）：`event_id` 为 `codex + 会话ID + 累计 total_tokens + 时间戳`。
  - `codex resume`（0.172.0 实测）：向原文件追加，累计值平滑递增，无重复。
  - 新版 `codex fork`（0.172.0 实测，`history_base` 非空）：不复制父历史行，但子会话首条 `token_count` 的 `total_token_usage` 继承父会话累计值（大于 `last_token_usage`）；文件首条若 `total_tokens > last_token_usage.total_tokens > 0`，改用 `last_token_usage` 作为增量并记录 `total_token_usage` 为基线。
  - 旧版 `codex fork`（0.145.0 存量实测，`forked_from_id` 非空且无 `history_base`）：会复制父会话全部 `token_count` 行并把时间戳重写为 fork 创建瞬间（实测 267 行全部落在 `session_meta` 后 `3ms–60ms` 内，首轮真实新调用在 `25s` 后）。不依赖父会话文件是否存在，采集器跳过 `session_meta.timestamp` 起 `2 秒` 内（含早于 `session_meta`）的初始回放 `token_count` 行（仅推进 `PrevTotal` 基线，不产出事件与旧 `rate_limits` 观测），自首条超出 2 秒窗口的新轮次起正常差分。误判边界：① 极长历史回放若因慢盘超过 2 秒，尾部复制行会漏过滤；② 若非交互脚本在 fork 后 2 秒内完成首轮极速调用，首轮会被误跳过。
- 配额（已验证）：`rate_limits.primary/secondary` 含 `used_percent`、`window_minutes`（300 / 10080；单窗口时 `primary` 也可能为 10080）、`resets_at`（Unix 秒）。窗口长度以 `window_minutes` 为准，`limit_id` 进入池名；`plan_type` 记入 `plan_tier`。`credits` 字段指示超额点数状态，耗尽后用量由服务端按 99.5% 规则单列。
- 账号（已验证结构）：解析 `auth.json` 的 `tokens.id_token` JWT 声明取 `email` 与工作空间 ID（`https://api.openai.com/auth.chatgpt_account_id`，缺省回退 `tokens.account_id`），仅在内存中使用；`session_meta.creator_account_id` 不含邮箱，不能单独证明账号。API 模式按 `session_meta.model_provider`（缺省取 `config.toml` 顶层 `model_provider`）查 `[model_providers.<name>].base_url`；KEY 仅在环境变量时账号键只含 `base_url`。
- `state_5.sqlite` 的 `tokens_used` 无分量，不用作事件来源。

## Claude Code

- 根目录 `CLAUDE_CONFIG_DIR`，默认 `~/.claude`（Windows 与 Linux gvm 均已实测；macOS 据官方文档同位于用户主目录）；读取 `projects/**/*.jsonl`（含 `subagents/*.jsonl`）。
- 同一 `message.id` 会出现多行，也会跨文件重复（已验证：实测 22,286 行去重为 10,916 条，27 个跨文件重复）。必须全局去重，按整条取舍规则（`Total` 较大→`Output` 较大→固定次序，实测 7,613 组重复与取后值/取最大 `output_tokens` 100% 一致）；`event_id` 为 `message.id`，缺失时用 `uuid`。`model == "<synthetic>"` 且全 0 token 的占位行跳过。
- 先到的流式行可能是中间值（已验证：实测存在中间行 `output_tokens=0`、终行 `output_tokens=661`），因此采集器、本地库与服务端对同一 `event_id`（`parser_version` 相同）统一按 `model.Tokens.Max` 整条取舍，与到达顺序无关。
- 缓存写入按 `cache_creation.ephemeral_5m_input_tokens` / `ephemeral_1h_input_tokens` 分别记录（缺失子对象时回退 `cache_creation_input_tokens` 至 `cache_write_5m`）；`output_tokens_details.thinking_tokens` 记入 `reasoning`（含于 `output_tokens`）。
- 配额与 statusLine（已验证官方文档 + Windows/Linux 实机捕获）：stdin JSON 含 `session_id`、`transcript_path`、`rate_limits.five_hour`、`rate_limits.seven_day`（`used_percentage` 0~100、`resets_at` Unix 秒）；仅带 unified rate-limit 响应头时在首次 API 响应后出现，启动首帧缺失，且从不包含 `email`。实测子进程完整继承父 shell 及 `settings.json` `env` 里的 `ANTHROPIC_BASE_URL`/`ANTHROPIC_API_KEY` 等环境变量（运行时改 `settings.json` 下一轮即同步更新）。
- 账号（已验证）：默认目录 `~/.claude` 下登录态在 `~/.claude.json` 的 `oauthAccount`（`emailAddress` + `organizationUuid`）；自定义 `CLAUDE_CONFIG_DIR` 时 gvm 实测读写位置为 `$CLAUDE_CONFIG_DIR/.claude.json`。API 模式优先由 statusLine hook 读取自身继承的 `ANTHROPIC_BASE_URL` 与 `ANTHROPIC_API_KEY`/`ANTHROPIC_AUTH_TOKEN`，就地算出脱敏账号键并绑定会话；其次取 `settings.json` 的 `env`。后台 agent 看不到终端里临时设置的环境变量。

## 账号归属

事件本身不带账号，按以下顺序确定，同时记录可信度：

1. 同会话的 statusLine 观测（按事件时间取之前最近一次——若客户端跟随切换且其间已发生切换则旧观测失效；没有可用先前观测则取之后第一次，且其间该客户端无切换）：`exact`。
2. 该客户端的账号时间线。agent 每 10 秒检查 `AccountSource`（Antigravity App 由 sidecar 插件 `tokshare hook plugin` 轮询本机 LS 写入时间线）并记录切换时刻，取匹配时刻有效的账号：`inferred`。
3. Antigravity CLI 日志的 `applyAuthResult`（邮箱 + 时间）与 `Logging out current user`（登出）行（已验证存在，glog 格式无年份且为本地时区，按文件名年份换算 UTC；缓存各日志文件大小与修改时间避免重复全扫）：`inferred`。
4. 安装之后，该主机的该客户端只出现过一个账号：取该账号，`inferred`。不适用于安装前的历史，因为当时可能是别的账号。
5. 以上都没有：`unknown`，单列显示，不猜。只在本人账号下可见，不进入任何拼车池；本人可按主机、客户端、时间段指定账号（`manual`），只作用于 `unknown`（及已失效的存量错配 `manual`）。手动指定必须与客户端厂商及支持的账号类型匹配（`antigravity-cli`/`antigravity-app` → `google` 登录账号；`codex` → `openai` 登录/API 账号；`claude-code` → `anthropic` 登录/API 账号，统一以 `model.Client.AcceptsAccount` 为准）；存量不匹配的 `manual` 指定不删除原记录，但在所有归属读取入口视为无效（事件按 `unknown` 处理、不进入拼车池），并在个人页提示本人重新指定。

### 中途换账号

成员归属不受影响，换账号只可能影响用量计入哪个账号、哪个周期。

- 事件按发生时间匹配账号，不按上报时间，补报旧用量不会记到新账号上。
- 各客户端运行中换账号行为（gvm Linux 实测 + 推断结论，固化在 `collect.PolicyOf` 与各客户端常量中）：

| 客户端 | 实测版本 | 运行中换账号旧会话跟随新账号 | 会话自身能否证明账号 | 证据级别与说明 |
| --- | --- | --- | --- | --- |
| `claude-code` | `2.1.333` | **是**（按事件时刻归属） | 仅 API 模式能（statusLine 继承环境变量 + `session_id`） | **实测**：OAuth `.credentials.json` 与 `settings.json` `env` 切换均在旧会话下一轮立即生效；OAuth 模式 statusLine 无 `email` |
| `codex` | `0.172.0` | **否**（按会话开始时刻归属） | 否 | **实测**：API Key 与 ChatGPT OAuth 均不跟随外部 `auth.json` 切换。**已知误差**：常驻 `codex app-server`（如 managed-daemon / IDE 插件）在外部改写 `auth.json` 未重启前，其内新开会话仍沿用旧凭据，采集器无法感知，接受此误差 |
| `antigravity-cli` | `1.5.18` / `1.5.20` | **否**（按会话开始时刻归属） | 能（交互式 statusLine 含 `email` + `conversation_id`） | **实测（单账号磁盘凭据移除）+ 推断（双账号跨终端切换）**：单进程内存持有凭据，旧会话不随磁盘变化；双真实账号跨终端切换待用户复核 |
| `antigravity-app` | — | **否**（保守默认） | 否 | **待真机验证**：transcript 无账号；账号来源为 App sidecar 插件（`tokshare hook plugin`）观测写入客户端时间线，证据级别 `inferred`（无会话级绑定，不升 `exact`），按不跟随保守处理；插件未运行时段与安装前历史维持 `unknown` |

- 没有自带账号的配额观测：
  - **不跟随切换的客户端**（如 Codex `rate_limits`）若来自切换前已开始的会话（或会话起点未知且此前发生过切换），切换后一律丢弃，避免把旧账号百分比记给新账号。
  - **跟随切换的客户端**（如 Claude Code OAuth `rate_limits`）切换后旧会话立即使用新账号，其无账号观测按观测时刻归属新账号而不丢弃（落入停机未知区间时记为未知待定）。
  - 自带 `email`/API 账号的观测照常使用。
- agent 停止期间：前后账号相同，视为未切换；不同则先用 Antigravity CLI 日志确定时刻，没有日志的客户端把这段记为 `unknown`。中途换走又换回无法发现，接受此误差。
- 10 秒检查间隔内的切换误差接受。

账号稍后才确定时，agent 可用同一 `event_id` 更新归属，只允许 `unknown → inferred → exact` 提升；采集到更可靠的归属时覆盖 `manual`。
