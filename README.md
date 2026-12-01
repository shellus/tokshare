# tokshare

自托管的 AI 编码工具用量统计系统。各机器上的客户端采集本机用量并上报，网页按成员、主机、客户端和 AI 账号展示，支持按官方 5h/7d 额度周期计算拼车成员的份额。

状态：v1 已实现，尚未完成全部真机验收，进度见 [v1 实施计划](docs/plans/v1.md)。

## 使用场景

- 自用：一个个人 KEY 汇总自己所有机器的全部用量与历史，只有本人可见。
- 拼车：多人共登一个账号、各用自己的账号加入家庭组，或两者混合，各自把选定的账号共享到拼车池，互相看到各自用量、周期份额和最后上报时间。
- 一个人可加入多个拼车池，也可同时向多台服务器上报。

## v1 支持范围

| 项目 | 范围 |
| --- | --- |
| 平台 | Windows、macOS、Linux |
| 采集 | Antigravity CLI、Antigravity App 2.0、Codex、Claude Code |
| 不含 | Antigravity IDE、托盘界面、每池自定义单价、客户端侧过滤（均列入第二版） |

## 技术栈

Go 单程序（agent 与 server 为子命令）、SQLite、内嵌 React + Vite + Mantine 网页。

## 安装客户端

在服务器网页的“安装指引”复制一行命令，或手动执行：

```sh
# Linux / macOS
curl -fsSL https://你的服务器/download/install.sh | sh -s -- --server https://你的服务器 --key 个人KEY
```

```powershell
# Windows
& ([scriptblock]::Create((irm https://你的服务器/download/install.ps1))) -Server https://你的服务器 -Key 个人KEY
```

安装会备份并接入 Antigravity CLI、Claude Code 的 statusLine 和 Antigravity App 插件，注册用户级自启。`tokshare status`、`tokshare doctor` 查看状态，`tokshare uninstall` 还原第三方配置。

## 部署服务端

见 [deploy/README.md](deploy/README.md)。

## 开发

```sh
cd web && npm ci && npm run build && npm test && cd ..
go vet ./... && go test ./...
```

`scripts/seed-demo.mjs` 可向本地服务端写入合成数据。发布：推送 `v*` 标签，CI 构建、签名清单并发布。

## 文档

- [需求与已定决策](docs/requirements.md)
- [架构、数据模型、接口与安全](docs/dev-spec/architecture.md)
- [代码结构](docs/dev-spec/code-layout.md)
- [HTTP 接口](docs/dev-spec/api.md)
- [采集器规范](docs/dev-spec/collectors.md)
- [周期与份额算法](docs/dev-spec/cycles.md)
- [v1 实施计划](docs/plans/v1.md)

## 来源

采集思路参考 [token-usage-monitor](https://github.com/reymondmeking-dot/token-usage-monitor)（MIT）。移植其代码片段时须保留原版权声明。
