# 本地起真库跑集成测试

集成测试在真实 PostgreSQL / Redis 上跑“登录 → 拿 token → 文件树”链路，
CI 的 `integration` job 使用同一套环境。

## 前置

- Docker Desktop（或 Docker Engine + Compose v2）
- Go 1.22.10+
- 端口 25432 / 26379 未被占用（仓库根 Compose 默认值）

## 步骤

### 1. 起依赖

在仓库根目录：

```bash
docker compose up -d postgres redis
docker compose ps
```

等到 postgres 和 redis 都是 `healthy`。首次启动会导入
`k_admin/tests/data/admin_pg.sql` 与 `k_admin/sql/ptmj_schema.sql`，
并创建管理员账号 `admin` / `admin`。

### 2. 填 `k_admin/.env`

```dotenv
KADMIN_DB_HOST=127.0.0.1
KADMIN_DB_PORT=25432
KADMIN_DB_USER=postgres
KADMIN_DB_PASSWORD=pezmax_dev_pwd
KADMIN_DB_NAME=pezmax
KADMIN_APP_HOST=127.0.0.1
KADMIN_APP_PORT=9033
KADMIN_APP_DEBUG=true
KADMIN_REDIS_HOST=127.0.0.1
KADMIN_REDIS_PORT=26379
KADMIN_REDIS_PASSWORD=pezmax_redis_pwd
KADMIN_REDIS_DB=0
KADMIN_JWT_SECRET=dev-only-jwt-secret-at-least-32-bytes-long
KADMIN_MINIO_ENABLED=false
```

密码与根目录 `.env` 的 `PEZMAX_DB_PASSWORD` / `PEZMAX_REDIS_PASSWORD` 保持一致。

### 3. 起后端

```bash
cd k_admin
go run .
```

看到 `Listening ... 127.0.0.1:9033` 后，另开一个终端。

### 4. 跑集成测试

```bash
PEZMAX_IT_BASE_URL=http://127.0.0.1:9033 \
PEZMAX_IT_USER=admin \
PEZMAX_IT_PASS=admin \
go test -tags=integration ./internal/integration/... -count=1 -v
```

Windows PowerShell：

```powershell
$env:PEZMAX_IT_BASE_URL='http://127.0.0.1:9033'
$env:PEZMAX_IT_USER='admin'
$env:PEZMAX_IT_PASS='admin'
go test -tags=integration ./internal/integration/... -count=1 -v
```

期望：

```
=== RUN   TestLoginThenFileTree
    login_tree_test.go:47: login ok, tree nodes=N
--- PASS: TestLoginThenFileTree
```

## 环境变量

| 变量 | 必填 | 说明 |
|---|---|---|
| `PEZMAX_IT_BASE_URL` | 是 | 后端地址，如 `http://127.0.0.1:9033` |
| `PEZMAX_IT_USER` | 否 | 默认 `admin` |
| `PEZMAX_IT_PASS` | 否 | 默认 `admin` |

## 测试做了什么

1. `POST /api/auth/login`，校验 `code=0` 并取出 `accessToken`；
2. 带上 Bearer token `GET /datum/file/tree`；
3. 校验 `code=0`、`data` 是数组、`hash` 非空。

失败时会打印状态码和响应前 512 字节，方便定位是登录、权限还是数据库问题。

## 常见问题

| 现象 | 原因 | 处理 |
|---|---|---|
| 连接被拒绝 | 后端没起或端口不是 9033 | 看 `go run .` 日志 |
| 登录 400 / 需要验证码 | 安全策略开了验证码 | 管理后台关闭，或改用接口 token |
| `data is not an array` | 文件树接口返回了错误结构 | 看响应体，确认路由前缀 |
| 503 | Redis 不可用 | `docker compose ps` / 日志 |
| 库是空的 | volume 已存在，初始化 SQL 没重跑 | `docker compose down -v` 后重来（**仅本地**） |

## CI 对应 job

`.github/workflows/ci.yml` 的 `integration` job：

- services：`postgres:16-alpine`、`bitnami/redis:7.2`、`minio/minio:latest`；
- 用 `psql` 导入仓库现有 SQL，不手写 schema；
- 写入临时 `k_admin/.env`；
- 编译并启动后端，`curl /admin` 等到就绪；
- 跑 `go test -tags=integration ./internal/integration/...`；
- 整体限时 15 分钟，失败时打印后端日志。
