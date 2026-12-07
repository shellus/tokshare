# 待办（线上核对发现）

2026-12-07 对照线上拼车池数据核对时发现的问题，尚未修复。

## 周期

- **提前重置后旧周期仍为进行中**：7d 池官方提前重置时，新观测的 `reset_at` 跳到新值，被当作新周期创建；旧周期没有关闭也没有标 `early_reset`，在其原 `reset_at` 之前和新周期同时显示为 `active`。事件按 cycles.md 第 7 条只计入较晚的周期，金额不受影响，但页面会出现两个进行中的周周期。应在新周期起点早于旧周期 `reset_at` 时把旧周期在新起点关闭并标 `early_reset`，同时补测试和 cycles.md。

## 套餐档位

- **手动档位不带有效期**：`accounts.quota_tier` 是账号级的单值。同一个账号先在家庭组（Ultra）、后自己开 Pro 时，手动设成 Pro 会把它加入合并额度组那段时期的周期也解析成 Pro。目前的规避办法是不给这类账号设手动档位，改用观测到的 `plan_tier` 自动识别。可以考虑在解析周期档位时只认周期内仍在组里的账号，或者给档位加有效期。
- **家庭组成员上报的 plan 为 `Pro`**：Antigravity 家庭组成员账号的 statusLine 套餐名是 `Pro`，`InferQuotaTier` 会把它识别为 `antigravity-pro`。只要合并额度组里有账号手动设了档位，就不受影响；单独使用的成员账号会被误判。

## 采集

- **Antigravity App 用量大面积归不到账号**：好几台车友主机上 `antigravity-app` 的事件绝大多数是 `unknown`，其中有主机从某个时刻起 sidecar 插件就没有再写账号时间线。需要排查插件在 App 重启或升级后是否还活着，并让 `tokshare doctor` 明确提示“App 账号插件未运行”。
- **agent 自动升级不会替换正在运行的 App 插件进程**：`tokshare hook plugin` 是 App language_server 的子进程，agent 升级后它仍然跑着旧版本，直到 App 重启。已有车友主机出现过这种情况：插件停在 v0.1.3，缺少 v0.1.10 新加的 Antigravity 2.x CSRF 头和优先走 HTTP 的逻辑，配额观测一直是 0，账号也从某个时刻起不再更新。修法：插件定期检查磁盘上的可执行文件，发现已被换成新版本就主动退出，由 sidecar 用新版本重新拉起；`tokshare doctor` 同时显示插件进程的版本，与 agent 版本不一致时给出警告。
