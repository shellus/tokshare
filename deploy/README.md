# 服务端部署与数据库备份恢复

## 1. Docker 部署

1. 在 `deploy/` 目录下准备配置、数据与备份目录：

   ```sh
   mkdir -p config data backups
   cp ../config.example.yaml config/config.yaml
   cp compose.example.yaml compose.yaml
   ```

2. 编辑 `config/config.yaml`：
   - 容器内将 `listen` 设为 `"0.0.0.0:8080"`、`data_dir` 设为 `"/data"`；
   - 将 `trusted_proxies` 设为实际反向代理所在网段或 IP（例如 `"127.0.0.1/32"`、`"172.16.0.0/12"`）；
   - 修改 `admin.password`（支持首次启动明文自动升级为 bcrypt cost 12 原子回写，UTF-8 不超过 72 字节；或直接填入 bcrypt hash）；
   - 如需启用 OTA 客户端镜像同步，将 `ota.sync_enabled` 设为 `true`，按需填写 `ota.github_repo` 与 `ota.proxy_url`。
3. 容器以非 root 用户（UID/GID `10001`）运行，确保挂载目录可写：

   ```sh
   chown -R 10001:10001 config data backups
   ```

4. 构建并启动服务：

   ```sh
   docker compose up -d --build
   ```

5. 反向代理（Nginx / Caddy 等）将 HTTPS 流量转发至 `http://127.0.0.1:8080`，需透传 `Host`、`X-Forwarded-For`、`X-Forwarded-Proto`，并为 `/api/v1/stream`（SSE）关闭代理缓冲（如 Nginx `proxy_buffering off;`、`proxy_read_timeout 3600s;`）。

> 提示：`compose.example.yaml` 挂载的是整个配置目录 `./config:/etc/tokshare` 而非单文件，以便服务端首次密码升级和运行时切换 `self_register` 时执行同目录临时文件原子 `rename`。

## 2. OTA 客户端镜像同步与离线导入

- 在线同步：在 `config.yaml` 中启用 `ota.sync_enabled: true` 后，服务端按 `ota.sync_interval` 定时从 GitHub Releases 拉取签名清单与产物，使用客户端同源内置 Ed25519 公钥验签并校验产物哈希后原子落盘。
- 离线导入：若服务器无法访问 GitHub，可将已签名的清单与对应安装包传至服务器后执行：

  ```sh
  # 宿主机直接运行
  tokshare server release import --config /path/to/config.yaml /path/to/manifest-stable.json

  # Docker 容器内运行
  docker compose exec tokshare tokshare server release import --config /etc/tokshare/config.yaml /data/import/manifest-stable.json
  ```

- 安全边界：`/download/install.sh` 与 `/download/install.ps1` 内嵌于服务端二进制随版本发布；`/download/*` 只对外提供通过内置 Ed25519 公钥验签的清单，以及被有效清单引用且磁盘大小与 SHA-256 校验通过的产物。

## 3. SQLite 在线备份、保留与恢复

### 在线备份

服务端采用 SQLite WAL 模式，直接 `cp` 数据库文件可能得到不一致副本。请使用内置命令执行在线备份：

```sh
# 宿主机直接运行
tokshare server backup --config /path/to/config.yaml /path/to/backups/tokshare-$(date -u +%Y%m%d-%H%M%S).db

# Docker 容器内运行
docker compose exec tokshare tokshare server backup --config /etc/tokshare/config.yaml /backups/tokshare-$(date -u +%Y%m%d-%H%M%S).db
```

命令内部通过 `VACUUM INTO` 导出完整一致性快照，以只读模式重新打开并校验 `PRAGMA quick_check`、`user_version` 与表结构，通过后原子落盘为 `0600` 权限文件，无需停机。

### 备份保留建议

建议通过宿主机 `cron` 或 `systemd timer` 每日定时执行一次在线备份，并按以下保留策略清理旧文件（示例保留最近 14 天每日备份及每月 1 日归档，至少 3 份异地/离线副本）：

```sh
# 示例：每日 03:15 UTC 执行在线备份并删除 14 天前的旧备份
15 3 * * * docker compose -f /path/to/deploy/compose.yaml exec -T tokshare \
  tokshare server backup --config /etc/tokshare/config.yaml /backups/tokshare-$(date -u +\%Y\%m\%d).db \
  && find /path/to/deploy/backups -name 'tokshare-*.db' -mtime +14 -delete
```

建议将备份目录定期同步到对象存储或其他主机，避免单盘故障。

### 从备份恢复

1. 停止服务端进程或容器，确保不再有写入：

   ```sh
   docker compose down
   ```

2. 移走现有数据库及其 WAL 伴随文件（切勿残留旧的 `-wal` / `-shm`，否则启动后会重放旧日志导致损坏或回退失败）：

   ```sh
   mv data/tokshare.db data/tokshare.db.before-restore
   rm -f data/tokshare.db-wal data/tokshare.db-shm
   ```

3. 拷入目标备份文件并保持权限与属主一致：

   ```sh
   cp backups/tokshare-YYYYMMDD.db data/tokshare.db
   chown 10001:10001 data/tokshare.db
   chmod 600 data/tokshare.db
   ```

4. 重新启动服务并检查 `/api/v1/health`：

   ```sh
   docker compose up -d
   curl -fsS http://127.0.0.1:8080/api/v1/health
   ```

5. 客户端连接恢复或下次对账（启动/重连/每 6 小时）会自动发现备份时刻之后缺失的日期并补发事件，去重后合计自动收敛。
