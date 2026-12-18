# AI 助手安装说明

本文写给替用户安装 tokshare 客户端的 AI 编码助手（Claude Code、Codex、Antigravity 等）。用户通常只发一句话，例如：

> 按 https://github.com/shellus/tokshare/blob/main/docs/agent-install.md 在本机安装 tokshare 客户端：服务器 https://tokshare.example.com，拼车 KEY ABCD-EFGH-JKMN，昵称 Alice。

## 1. 确认参数

| 参数 | 必需 | 说明 |
| --- | --- | --- |
| 服务器地址 | 是 | `https://` 开头 |
| 个人 KEY | 二选一 | 用户已有账号时提供，12 位，可带 `-` |
| 拼车 KEY + 昵称 | 二选一 | 受邀加入拼车池时提供；没有个人 KEY 时会自动创建用户 |

只有个人 KEY 时是自用安装；个人 KEY 与拼车 KEY 都有时，用已有用户加入拼车池。缺服务器地址，或个人 KEY 与拼车 KEY 都没有时，先问用户，不要猜。

## 2. 执行安装

助手的命令通常没有交互终端，必须加非交互参数，否则安装程序可能停在勾选账号的提示上。按本机系统执行一条（把尖括号部分换成实际值，不需要的参数整段去掉）：

```sh
# Linux / macOS
curl -fsSL <服务器>/download/install.sh | sh -s -- --server <服务器> --key <个人KEY> --pool <拼车KEY> --name <昵称> --non-interactive
```

```powershell
# Windows PowerShell
& ([scriptblock]::Create((irm <服务器>/download/install.ps1))) -Server <服务器> -Key <个人KEY> -Pool <拼车KEY> -Name <昵称> -NonInteractive
```

脚本会下载并校验客户端，安装到 `~/.tokshare/bin/`，接入 Antigravity CLI、Claude Code 的 statusLine（仅限尚未配置状态栏命令的客户端）和 Antigravity App 插件（原配置先备份），注册用户级自启并立即运行。不需要管理员权限，不要用 sudo。

## 3. 验证

```sh
~/.tokshare/bin/tokshare status     # Windows: & "$HOME\.tokshare\bin\tokshare.exe" status
```

上报目标一行显示 `状态=正常` 即成功；首次会补传本机历史记录，`待发` 数字逐步降到 0。异常时运行同目录的 `tokshare doctor`，把输出交给用户。

## 4. 告诉用户

- 如果输出里有“已自动创建……个人 KEY……”，把这个 KEY 原样告诉用户并提醒保存：只显示一次，以后其他机器用它安装，用量才会归到同一个人。
- 非交互安装不会共享任何账号。提醒用户用个人 KEY 登录服务器网页，在“共享”页勾选要共享给拼车池的账号；自用安装不需要这一步。

## 不要做

- 不要手动改插件或其他第三方配置；只由安装与卸载命令处理，卸载时能还原。
- 已有状态栏命令的客户端，install 会原样保留并输出组合命令提示；如需采集额度，把提示转告用户，由用户在管理该配置的地方改成 `tokshare hook statusline --client <客户端> -- <原命令>`，不要替用户改写。
- 不要把 KEY 写进仓库、日志或发给其他服务。
- 不要替用户决定共享哪些账号。

卸载：`tokshare uninstall` 停止自启并还原第三方配置，加 `--purge` 同时删除本地配置与状态库。
