# tokshare

自托管的 AI 编码工具用量统计。每台机器装一个小客户端，自动把 Antigravity、Codex、Claude Code 的 token 用量和额度上报到你自己的服务器，网页按用户、主机、工具和 AI 账号查看。多人拼车共用一份订阅额度时，能看到每个成员在当前 5h/7d 额度周期里用了多少、占几成。

- **自用**：一个个人 KEY 汇总自己所有主机的用量与历史，只有本人可见；可为订阅账号选择套餐档位，按社区实测参考值查看周期折算美元与 tokshare 统计覆盖率。
- **拼车**：一个拼车池对应一份官方额度（建池时指定厂商，池管理员在池上设置套餐档位）。多人共登一个账号、家庭组各用各的账号，或两者混合，都直接共享进同一个拼车池并合并计算份额。每人自己勾选把哪些同厂商登录账号共享到拼车池，没勾选的账号和 API KEY 账号别人看不到。
- 一个用户可以加入多个拼车池，也可以同时向多台服务器上报。

## 只采集什么

只上报用量数字：时间、工具、模型、token 数、额度百分比、账号名称，外加一份只读诊断（版本、计数、错误摘要、本机接口的字段名，仅本人与站点管理员可见，用于远程排查）。**不采集对话内容、会话标题、工作目录和代码**，不上传任何登录凭据；API KEY 只以“前 4 位 + 哈希前 8 位”的形式出现。客户端只读第三方工具的数据，唯一会改的第三方配置是 statusLine 与插件接入，安装前备份，卸载时还原；已配置状态栏命令的客户端不改动，可自行把命令改为 `tokshare hook statusline --client <客户端> -- <原命令>` 串接采集。对于只使用 `agy -p` 等无界面模式的 Antigravity CLI 主机，agent 仅在活跃且额度观测过期时于后台无头伪终端空闲启动一次 `agy` 触发 statusLine 后立即结束（不输入提示词、不创建会话、不消耗 token，可在 `config.yaml` 通过 `quota_probe.enabled: false` 关闭）。

## 支持范围

| 项目 | 范围 |
| --- | --- |
| 平台 | Windows、macOS、Linux |
| 采集 | Antigravity CLI、Antigravity App 2.0、Codex、Claude Code |
| 暂不支持 | Antigravity IDE、托盘界面、每池自定义单价、客户端侧过滤 |

## 使用

### 1. 拿到 KEY

打开服务器网页：

- 自用：注册用户，在网页查看**个人 KEY**。
- 池管理员：注册登录后创建拼车池（选定厂商与套餐档位），得到**拼车 KEY**（邀请码），发给其他成员。
- 受邀成员：不用先注册，安装时带上拼车 KEY 会自动创建用户并加入拼车池。

### 2. 每台机器执行一行命令

网页的“安装指引”能按系统和场景生成命令，也可以手写：

```sh
# Linux / macOS，自用
curl -fsSL https://你的服务器/download/install.sh | sh -s -- --server https://你的服务器 --key 个人KEY

# Linux / macOS，受邀加入拼车池（已有个人 KEY 就再加 --key）
curl -fsSL https://你的服务器/download/install.sh | sh -s -- --server https://你的服务器 --pool 拼车KEY --name 昵称
```

```powershell
# Windows PowerShell，自用
& ([scriptblock]::Create((irm https://你的服务器/download/install.ps1))) -Server https://你的服务器 -Key 个人KEY

# Windows PowerShell，受邀加入拼车池（已有个人 KEY 就再加 -Key）
& ([scriptblock]::Create((irm https://你的服务器/download/install.ps1))) -Server https://你的服务器 -Pool 拼车KEY -Name 昵称
```

受邀安装会显示新建的**个人 KEY**，务必保存：以后其他机器用 `--key` 安装，用量才归到同一个人。安装时可勾选共享哪些账号，没勾的稍后在网页“共享”页勾选。

客户端装在 `~/.tokshare/`，注册为用户级自启，不需要管理员权限，按签名自动升级。

### 让 AI 助手代装

把下面一句话发给 Claude Code、Codex 等编码助手，换成你的服务器和 KEY 即可（网页“安装指引”可一键复制填好的版本）：

```text
按 https://github.com/shellus/tokshare/blob/main/docs/agent-install.md 在本机安装 tokshare 客户端：服务器 https://你的服务器，拼车 KEY 拼车KEY，昵称 你的昵称。
```

自用时把“拼车 KEY……昵称……”换成“个人 KEY 个人KEY”。助手按 [AI 助手安装说明](docs/agent-install.md) 执行、验证，并把新建的个人 KEY 告诉你。

### 3. 常用命令

| 命令 | 作用 |
| --- | --- |
| `tokshare status` | 查看采集与上报状态 |
| `tokshare doctor` | 列出诊断结论与处理方法，以及采集器、额度来源、解析失败等明细；加 `--fix` 自动处理可修复项 |
| `tokshare target add --server URL --key 个人KEY` | 同时上报到另一台服务器 |
| `tokshare update --status` | 查看自动升级状态 |
| `tokshare uninstall` | 停止自启并还原第三方配置，加 `--purge` 删除本地数据 |

## 部署服务端

Go 单程序 + SQLite，网页内嵌，Docker 部署，见 [deploy/README.md](deploy/README.md)。

## 开发

技术栈：Go（agent 与 server 为同一程序的子命令）、SQLite、React + Vite + Mantine。

```sh
cd web && npm ci && npm run build && npm test && cd ..
go vet ./... && go test ./...
```

`scripts/seed-demo.mjs` 可向本地服务端写入合成数据。发布：推送 `v*` 标签，CI 构建、签名清单并发布；不带 `-` 后缀的标签进入 stable 通道。

## 文档

- [术语表](GLOSSARY.md)
- [需求与已定决策](docs/requirements.md)
- [架构决策：一个拼车池只对应一份额度](docs/adr/0001-one-pool-one-quota.md)
- [AI 助手安装说明](docs/agent-install.md)
- [架构、数据模型、接口与安全](docs/dev-spec/architecture.md)
- [代码结构](docs/dev-spec/code-layout.md)
- [HTTP 接口](docs/dev-spec/api.md)
- [采集器规范](docs/dev-spec/collectors.md)
- [周期与份额算法](docs/dev-spec/cycles.md)
- [v1 实施计划](docs/plans/v1.md)
- [待办](docs/plans/backlog.md)

## 来源

采集思路参考 [token-usage-monitor](https://github.com/reymondmeking-dot/token-usage-monitor)（MIT）。移植其代码片段时须保留原版权声明。
