# 平台用户密码脱敏与头像治理说明（R3）

本文档说明 `ptmj_user` 平台用户管理链路在密码隐私、默认头像生成、历史旧头像 URL 兼容以及管理后台列表按需加载策略上的设计与约束。

## 1. 为什么平台用户列表不做全量头像墙

管理后台的平台用户页（`/platform-users`）每页展示 20–100 条记录，列表默认**只显示 MinIO 地址文本（或「未设置」占位）并提供「预览」按钮按需单张懒加载**，不直接渲染全量 `<img>` 头像墙，原因在于双层带宽与限流约束：

1. **应用层出站 QoS 共享桶约束**：
   `k_admin/internal/kadmin/qos.go` 将头像/封面读取路径（`/api/uploads/`、`/api/files/`）与试卷/电子书下载（`/datum/download/`）划入同一个 `bulk` 共享令牌桶（生产环境未显式声明上行时默认按 `10Mbps × 80% = 0.95MB/s` 限流）。若后台列表翻页一次性触发数十张头像并发读取，会直接挤占桌面端用户的资料下载令牌。
2. **边缘网关 Nginx 出口预算与连接限速**：
   `deploy/nginx.conf.template` 与 `.env.example` 配置了共享出口预算（默认 `KADMIN_EDGE_EGRESS_RATE=8mbit`、突发 `32KiB`）及每连接速率限制。除了专用审核工作台（`FileAuditView`）需要高频审阅内容外，常规 CRUD 管理页若并发拉取全量头像，极易触发网关排队或限流导致页面响应迟滞。

因此，列表默认保持**零图片网络请求**；管理员仅在核查特定账号时点击「预览」发起单张请求，若对象不存在或网络异常则自动回退首字母占位图。

## 2. 默认头像与 MinIO 降级策略

- **建号自动生成**：通过桌面端注册（`POST /datum/user/register`）、管理端接口（`POST /datum/user`）或平台用户页（`POST /api/platform-users`）新建账号且未传入 `avatar` 时，后端 `internal/kadmin/platform/avatar` 使用 Go 标准库 `image/png` 生成 64×64 纯色人像剪影 PNG，上传至 MinIO `avatars/datum/default/<YYYYMMDD>/<random>.png`，并在 `ptmj_user.avatar` 中写入**纯公网 MinIO URL**（`<KADMIN_MINIO_PUBLIC_BASE>/<bucket>/<objectKey>`），不再拼接任何本地后端地址。
- **故障降级不阻断建号**：当 MinIO 未启用或写入失败时，记录告警日志并将 `avatar` 降级为空串 `""`（同时通过响应字段 `avatarWarning` 提示管理端），绝不阻断用户注册或后台建号；若后续数据库插入失败，自动清理已上传的默认头像对象，避免产生孤儿文件。

## 3. 历史旧头像 URL 兼容策略（读时解析 + 写时统一）

为避免批量刷库改坏存量链接，历史头像采用渐进式兼容：

- **读时非破坏性解析（`avatar.ResolveForRead` / `fileurl.Parse`）**：
  - 识别历史「本地地址/反代前缀 + MinIO 地址」拼接形态（如 `http://127.0.0.1:8080/http://minio:9000/ptmj/...`、`/dev-api/http://...`）以及 `minio://bucket/key` 协议，提取真实 `(bucket, objectKey)` 并按当前公网基址返回可访问的纯 MinIO URL；
  - 对历史本地相对路径（如 `/api/uploads/...`、`/profile/upload/...`）剥离 `/dev-api` 等冗余前缀后原样保留，确保旧链接继续可读。
- **写时统一（`avatar.NormalizeForWrite`）**：
  当旧账号通过资料修改或后台编辑写回数据库时，自动将拼接形态、内网主机名（`minio`）或 `minio://` 协议归一化为标准纯公网 MinIO URL 落库。

## 4. 平台用户密码保护契约

- **读侧零暴露**：`GET /api/platform-users` 与 `GET /api/platform-users/{id}` 的 SQL 投影直接排除 `password` 列，响应中 `password` 恒为空串 `""`，前端密码列固定展示掩码 `******`，同时禁止通过 `keyword` 或 `password` 参数对密码列做模糊查询探测。
- **写侧安全哈希与留空保留**：新建用户必须提供 5–64 位密码并以 `bcrypt.DefaultCost` 哈希落库；编辑用户时密码留空（或传入掩码 `******`）代表**不修改原密码**，仅当显式输入新密码时才重新计算 BCrypt 哈希更新。
