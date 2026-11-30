# immich-relay

Modern Go project skeleton (Go 1.27+ / TOML+Env 12-Factor / Distroless Debian 13).

## Structure
- `cmd/immich-relay/`: 程序启动入口与信号控制
- `internal/app/`: 核心业务逻辑与生命周期编排
- `internal/config/`: 默认值 + `config.toml` + 环境变量分层加载
- `internal/plugin/`: 外部适配/扩展驱动
- `assets/dist/`: `//go:embed all:dist` 内嵌产物
- `Containerfile`: 静态编译 + `gcr.io/distroless/static-debian13:nonroot`
- `frontend/`: Deno 2 + Vite + Svelte 5 前端源码

## Dev (Full-Stack)
```bash
# 终端 1: 启动 Go 后端
go run ./cmd/...

# 终端 2: 启动 Svelte 5 热更新 (自动代理 /api 到 :8080)
cd frontend && deno task dev
```
