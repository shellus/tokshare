# tokshare Web

React + Vite + TypeScript + Mantine 前端应用，构建产物输出到 `web/dist/`，由 `web/embed.go` 内嵌进 `tokshare` Go 二进制中。

## 构建命令（CI / 本地发布）

在执行 `go build` 之前先构建网页产物：

```bash
cd web
npm ci
npm run build
```

构建会自动清空并生成 `web/dist/`，同时保留 `web/dist/.gitkeep`（`web/dist/*` 不入库）。

## 开发与校验

```bash
cd web
npm install
npm run dev        # 默认代理 /api 与 /download 到 http://127.0.0.1:8080
npm run typecheck  # TypeScript 类型检查
npm test           # Vitest 单元测试
npm run build      # 类型检查 + 生产打包
```
