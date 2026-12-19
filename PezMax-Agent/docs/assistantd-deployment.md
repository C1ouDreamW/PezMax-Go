# 独立 Assistant 服务部署与发布契约（assistantd）

本文定义独立 Agent 服务 **assistantd** 的部署、配置、发布与回滚契约，以及桌面端现有 Assistant v1 API 的兼容边界。它是部署/发布契约，不是已经实现的运行手册：`PezMax-Agent/cmd/assistantd` 的服务入口由后续 service worker 提供，当前仓库中尚不存在该目录，因此本文和 `Dockerfile.agentd` 都不宣称 assistantd 已能启动或已通过容器验证。

## 1. 目标与非目标

- 学习助手作为**独立服务**部署和回滚，默认关闭（`ASSISTANT_ENABLED=false`）。主生产 `k_admin` 后端镜像不再塞入 DSH SDK、Node、学习 bundle 或助手 DLC 数据表。
- 保留桌面端现有 Assistant v1 契约：默认路径仍是 `/datum/assistant`，轮次接口是复数 `turns`，`POST .../turns` 成功接受返回 `202`；所有既有 JSON 字段、pill 提示与错误码行为不变。
- 保留既有 Python Agent / LangGraph / stdio 能力，不删除、不改写其 store/runtime/identity 边界；独立 assistantd 是新增部署面，不是替换既有 Python 模块。
- **源码在同一 Git 仓库不等于同进程。** 同仓库只保证共享契约与审查便利，不意味着 assistantd 与主生产 Go 共享进程、数据库、数据卷、owner 命名空间或发布窗口。

### 1.1 SSOT 与 adapter seam

- 公共 Assistant v1 的 Single Source of Truth（SSOT）是 `spec/assistant/v1.md`、`PezMax-Agent/assistant/{contracts,types,errors}.go` 与桌面端 `PezMax-Desktop/src/renderer/api/assistantDlc.js` 的路径/JSON 契约。部署实现不得通过新增、改名或省略字段改变公开契约。
- `PezMax-Agent/go.mod` 对 GoAdmin 的 `replace => ../k_admin` 与 `db.adapter` / `database/sql` 只是 **adapter seam**，用于兼容连接与事务抽象；它不共享生产 SQL Store，也不共享主业务库的 owner 语义。
- assistantd 的 owner 由其私有数据库从平台 `getInfo` 的 `issuer + subject` 映射为内部 owner ID；不复用主业务 `ptmj_user` 的数字 ID，不把助手表写进主业务 PostgreSQL、MinIO 或 Redis。Lab 可使用独立 assistant PostgreSQL（见 `docker-compose.assistantd.yml` 的 `assistant-postgres`），生产也必须使用独立数据库、独立角色、独立数据卷。

## 2. 桌面端 API 目标与认证边界

- `assistantDlc.js` 默认 `base = /datum/assistant`。未设置 `VITE_ASSISTANT_API_URL` 时，URL、方法、数据与错误处理与改动前完全一致，包括 `conversations/{id}/turns`、`events?after=...&limit=100` 和 `assistantErrorCode`。
- 可选构建期变量 `VITE_ASSISTANT_API_URL` 是有界配置（最大 2048 字符），只在模块加载时从 Vite `import.meta.env` 读取一次，不接受 runtime/model/会话文本传入的目标地址：
  - 相对路径必须是站内路径：以单个 `/` 开头，拒绝 `//host`、反斜杠、点段、query、fragment 与内嵌凭据；
  - 绝对 URL 必须是 HTTPS，且不得内嵌凭据、query 或 fragment；
  - loopback `http://` 仅在显式 Vite dev 模式（`DEV === true`）且主机确为 `localhost`/`*.localhost`/`127.0.0.0/8`/`::1` 时允许；生产构建或外部明文 HTTP 一律拒绝；
  - 非法配置 fail-closed，不静默回退，也不把 bearer 发往任意主机。
- `PezMax-Desktop/scripts/assistant-dev.mjs check` 也对 `.env.development` 中可选的 `VITE_ASSISTANT_API_URL` 执行同样的边界校验（本文件即显式 dev 例外，仅允许 loopback HTTP；外部明文 HTTP、任意目标、query/hash/凭据均拒绝）。
- 前端继续复用普通平台 bearer，不把模型 API Key 当作平台 token，不把任何 key/token/密码写入 env.example、builder 或前端 storage。模型 API Key 只提交到后端，由 assistantd 私有库/加密逻辑处理。
- 不改变目录 API 的 owner/auth 语义；不改动 UI 视觉、复制消息、编辑后重发等现有流程。

## 3. 与主生产 Go 的对接边界

生产现有平台已经提供以下固定端点，因此独立 assistantd 可以**零后端改动对接**：

- `GET /datum/user/getInfo`：仅用于后端校验桌面端传入的普通平台 bearer 并取得身份；
- `GET /datum/file/list`、`GET /datum/ebook/list`、`GET /datum/bookmark/list`：仅由后端以同一平台 bearer 访问固定目录端点，筛选参数与分页受控，模型不能指定 URL/header/owner。

主生产 Go 只在必要时做**最小鉴权/转发**（例如边界网关需要额外校验或反向代理）；不在主后端进程中启动 DSH worker，不把助手表或模型 master key 迁移进主业务库/镜像。assistantd 独立部署、独立回滚，主生产 Go 的发布不等待助手运行时。

### 3.1 平台 URL 与 token 传输

- `ASSISTANT_PLATFORM_BASE_URL` 是固定部署配置（不是模型/用户输入），生产必须是 HTTPS 且指向已批准的平台主机；不得以明文 HTTP 向远端传入 bearer。
- 仅受控 lab/loopback fixture 可显式设置 `ASSISTANT_ALLOW_LOOPBACK=true`；默认 `false`。开启时也只允许 loopback，不允许明文 HTTP 外网地址。
- 平台 bearer 只在服务端到固定平台端点之间使用；不进入公开事件、日志、错误响应或前端持久化。

## 4. 镜像、运行时与配置契约

### 4.1 Dockerfile.agentd

- 文件：`PezMax-Agent/deploy/Dockerfile.agentd`；**build context = 仓库根**。构建命令模板：
  `docker build -f PezMax-Agent/deploy/Dockerfile.agentd -t pezmax-assistantd:<image-sha> .`
- 构建阶段固定 `FROM golang:1.22-bookworm`；运行阶段固定 `FROM node:24-bookworm-slim`。
- 运行阶段安装固定 `@deepseek-ai/dsh@0.3.0-rc.4`：使用两个彼此独立的空 npm 配置文件（`--userconfig` 与 `--globalconfig` 分别指向不同空文件）、隔离 `HOME`、`--ignore-scripts`，避免读取构建机用户 npm 凭据或执行包生命周期脚本；安装后用 Node 读取包 manifest 校验包名必须为 `@deepseek-ai/dsh`、版本必须精确为 `0.3.0-rc.4`。
- 将 `PezMax-Agent/dsh` 学习 bundle 复制到服务预期位置 `ASSISTANT_BUNDLE_DIR=/opt/assistantd/bundle`；DSH 包路径为 `ASSISTANT_DSH_PACKAGE=/opt/dsh/node_modules/@deepseek-ai/dsh`，Node 为 `ASSISTANT_NODE_BIN=/usr/local/bin/node`。
- **主入口匹配点**：`Dockerfile.agentd` 在 `WORKDIR /src/PezMax-Agent` 下构建 `./cmd/assistantd`，与 `PezMax-Agent/cmd/assistantd` 对应；当前仓库没有该目录，服务尚未实现，因此本文件只完成部署契约，不能把镜像构建或服务启动说成可用。后续 service worker 必须实现该入口，并在启动时校验 DSH manifest/version、bundle 清单和私有 DSH home。
- 运行镜像设置 `ASSISTANT_ENABLED=false` 默认值、`EXPOSE 9034`、非 root 用户（`node`）与 `/readyz` 健康检查；不映射宿主 `~/.dsh` 或 `auth.json`。

### 4.2 ASSISTANT_* 配置（placeholder-only）

所有独立服务配置使用清楚区分的 `ASSISTANT_...` 变量；示例值只能是占位符或空值：

| 变量 | 默认/示例 | 边界 |
| --- | --- | --- |
| `ASSISTANT_ENABLED` | `false` | 默认 OFF；只有精确 `true` 才启动服务、连接助手 DB/DSH/模型。 |
| `ASSISTANT_IMAGE_SHA` | `<immutable-git-sha-placeholder>` | 发布必须引用不可变镜像 SHA，不部署可变 `latest` 或未记录 SHA 的构建。 |
| `ASSISTANT_LISTEN_ADDR` | `0.0.0.0:9034` | 容器内监听 9034；默认不向宿主机发布端口。 |
| `ASSISTANT_ALLOW_LOOPBACK` | `false` | 仅受控 lab/loopback 显式 opt-in；生产保持 `false`。 |
| `ASSISTANT_PLATFORM_BASE_URL` | `https://platform.example.invalid` | 固定平台基址；生产 HTTPS，不接受 runtime/model 文本控制。 |
| `ASSISTANT_DB_HOST` / `ASSISTANT_DB_PORT` | `assistant-postgres` / `5432` | 独立助手数据库地址，不能指向主业务 DB。 |
| `ASSISTANT_DB_NAME` / `ASSISTANT_DB_USER` | `assistantd` / `assistantd` | 独立库与角色，不能复用主业务库/角色。 |
| `ASSISTANT_DB_PASSWORD` | `<local-db-password-placeholder-never-commit>` | 仅占位符；真实值只在目标主机未跟踪环境文件中。 |
| `ASSISTANT_DB_SSLMODE` | `disable`（lab） | 生产按数据库边界配置 TLS/校验；不共享主业务数据库。 |
| `ASSISTANT_MODEL_MASTER_KEY` | `<64-hex-placeholder-never-commit>` | 模型密钥加密主密钥，仅后端使用；不提交真值，不进入前端 env/构建器/storage。 |
| `ASSISTANT_DSH_HOME` | `/var/lib/assistantd/dsh` | 专用私有卷；不映射宿主 `~/.dsh` 或 `auth.json`。 |
| `ASSISTANT_BUNDLE_DIR` | `/opt/assistantd/bundle` | 镜像内固定学习 bundle 位置，禁止指向宿主现有 profile。 |
| `ASSISTANT_DSH_PACKAGE` | `/opt/dsh/node_modules/@deepseek-ai/dsh` | 已校验包名/版本的固定 DSH 包位置；worker 不接收任意 CLI 路径。 |
| `ASSISTANT_DSH_VERSION` | `0.3.0-rc.4` | 版本 pin；启动时需再次校验。 |
| `ASSISTANT_NODE_BIN` | `/usr/local/bin/node` | 固定 Node 24 运行时路径。 |

### 4.3 Compose 示例与容器最小权限

`PezMax-Agent/deploy/docker-compose.assistantd.yml`：

- 使用可选 `assistant` profile；默认不启动，且 `ASSISTANT_ENABLED` 默认 `${ASSISTANT_ENABLED:-false}`。
- 助手 DB 是独立 `assistant-postgres` 服务，使用独立库/角色/网络/命名卷 `assistant_pgdata`；不使用主业务 PostgreSQL、MinIO、Redis 或它们的 volume。
- 容器 expose 9034，只写 `expose: ["9034"]`，不默认 host publish；发布需另行审查的 override/反向代理。
- DSH home 使用专用命名卷 `assistant_dsh_home:/var/lib/assistantd/dsh`，不 bind 宿主 `~/.dsh` 或 `auth.json`。
- 根文件系统 `read_only: true`；`/tmp` 使用可写 tmpfs；`cap_drop: [ALL]`、`no-new-privileges:true`、非 root 运行，保证只保留助手私有卷与 `/tmp` 可写。

## 5. 生产发布、备份与回滚前置条件

**本任务不连接、不部署任何真实生产环境，也不提交真实主机/账号/Token/密码。** 在真正生产部署前，部署负责人必须书面明确并记录：

1. **主机**：目标主机/网络区域、入口域名、TLS 终止点与固定平台 URL；
2. **授权窗口**：变更窗口、审批人、回滚负责人、禁止在未经批准时打开 profile 或发布端口；
3. **镜像 SHA**：不可变镜像 SHA/摘要，与构建记录对应，不能只写 `latest`；
4. **ready/health check**：独立服务需提供及验证 `GET /healthz`（进程存活）与 `GET /readyz`（启用、DB 可连/迁移完成、Node/DSH 包名与 `0.3.0-rc.4` 版本、bundle 清单、私有 DSH home 可写；任一失败返回非 2xx），并验证容器/边缘代理探活；
5. **备份**：独立 assistant DB 与私有 DSH home 卷的备份策略、恢复演练与保留期；不得把主业务库备份当作助手备份；
6. **回滚**：上一不可变镜像 SHA、DB/卷恢复点、回滚触发条件与验证步骤；回滚独立于主生产 Go 发布。

assistantd 与主生产 Go 分别发布、分别回滚；必要时主生产 Go 只做最小鉴权/转发变更。

## 6. Lab/template 验证命令（不冒充已执行）

以下命令只用于 lab/template 验证，不代表生产部署，也不得把未执行的 `docker build` 写成成功：

```powershell
# 本地离线契约测试（不连接生产/模型、不启动 GUI 或容器）
node --test PezMax-Desktop/tests/assistant-ui.test.mjs PezMax-Desktop/tests/assistant-dev-config.test.mjs
node --test PezMax-Agent/deploy/*.test.mjs

# 以下仅作为 lab/template 命令模板，本任务未执行：
# docker build -f PezMax-Agent/deploy/Dockerfile.agentd -t pezmax-assistantd:<sha> .
# docker compose -f PezMax-Agent/deploy/docker-compose.assistantd.yml config
# docker compose -f PezMax-Agent/deploy/docker-compose.assistantd.yml --profile assistant up -d
```

本任务执行环境没有可用的 Docker CLI（Windows 工作区），且 `PezMax-Agent/cmd/assistantd` 尚未由 service worker 提供，因此**没有执行 `docker build`、镜像拉取或容器启动**；这些命令不是构建成功证据。Lab 若明确启用，使用 compose 中独立的 `assistant-postgres` 与独立数据卷。

本次实际执行的两条验收命令及结果：`node --test PezMax-Desktop/tests/assistant-ui.test.mjs PezMax-Desktop/tests/assistant-dev-config.test.mjs` → 退出码 0；`node --test PezMax-Agent/deploy/*.test.mjs` → 退出码 0。它们只证明上述离线契约与静态配置测试通过。

## 7. 验证分级与尚未实现的部分

- **已验证（本任务实际运行的离线契约测试）**：桌面端默认 `/datum/assistant` 契约、`turns` 复数与 202 载荷/错误码、HTTPS 与站内路径支持、外部 HTTP/任意目标拒绝、loopback 仅显式 dev 允许；部署文件静态约束（镜像 pin、npm 隔离配置、包名校验、bundle 路径、`ASSISTANT_*` 占位符、独立 DB/卷、expose 9034、不 host publish、只读根与权限收敛、文档前置条件）。具体命令与退出码以交付记录为准。
- **尚未实现（明确缺失）**：`PezMax-Agent/cmd/assistantd` 主入口、独立服务 worker、DB schema/migration、getInfo/catalog 客户端代码、`/healthz` 与 `/readyz` 端点实现；`Dockerfile.agentd` 是对未来入口的构建契约，当前缺少入口时构建必然失败。
- **未验证（推测/需目标环境验证）**：实际 `docker build` 与镜像内 npm 安装/DSH 包布局、容器运行/只读根卷权限、真实平台 `getInfo` + 目录端点联网、TLS/证书、真实模型供应商、备份恢复演练、生产容量与延迟。以上只能由部署负责人在获准的 lab/预发/生产窗口验证；离线测试通过不等于容器或生产链路已成功。
