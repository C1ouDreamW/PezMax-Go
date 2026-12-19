# 独立 Assistant 服务身份核验与集成契约

本文件定义 `PezMax-Agent` 独立 assistant 服务接入 PezMax 生产平台时的身份核验、owner 映射、只读目录与私有状态边界。实现位于 `assistant/identity`（`go -C PezMax-Agent test ./assistant/identity` 验收），本变更不修改生产网关、生产业务数据库、Docker/系统配置，也不删除既有 Python LangGraph/RAG 能力。

## 1. 总体链路与硬边界

```text
真实用户 -> 平台登录/现有 token 校验 -> /datum/user/getInfo
        -> assistant.Identity{Issuer, Subject}
        -> assistant 私有 owner 映射（issuer + subject -> ownerID）
        -> DSH worker（仅使用该 owner 的私有 DSH_HOME/profile）
```

- 用户身份只来源于**真实用户 token 向固定平台核验**的结果；不得信任模型/客户端提供的 `userId`、`owner`、URL、HTTP 方法或请求头（除调用者真实的 `Authorization: Bearer` 凭据外）。服务端不接受请求体、查询参数或模型工具参数中的身份字段。
- 平台根 URL 由部署配置固定，不接受每次请求或模型传入的根地址。默认必须是 HTTPS；仅测试或内网部署显式开启 `AllowInsecureHTTP` 后允许 HTTP。
- 只向该固定平台的 `/datum/user/getInfo` 发送调用者原始 Bearer；不跟随 HTTP 重定向，不继承环境代理（`HTTP_PROXY`/`HTTPS_PROXY`），不向其它主机、模型、DSH 日志或数据库转发该 token。
- 不绕过平台鉴权：不复用或读取 `auth.json`、SSH key、用户现有 DSH profile，不伪造会话，不调用生产库直接查用户。
- 默认不连接真实生产、远程模型或任意外部服务；本轮测试只使用 `httptest` 本机替身。
- 目录只读且固定接口，不做“复制全库/全量导出”，不同步全站数据库，不提供任意 URL 抓取或任意路径读取。

## 2. Agent 私有 DB 与状态存储

独立 assistant 服务必须拥有自己的数据库、数据卷与私有 DSH 存储，不能把生产业务表当作自己的状态库：

- **生产平台（只读事实来源）**：`ptmj_user`（身份与账号状态）、`ptmj_file` / `ptmj_ebook` / `ptmj_bookmark`（只读目录）。平台 token 会话仍由生产现有认证机制校验（Redis 中的 opaque bearer，见 `k_admin/internal/kadmin/datum_user_auth.go`）。生产库只通过既有只读 HTTP 接口访问，不直接连接、迁移或复制其业务表。
- **Assistant 私有 DB**：保存 owner 映射、学习画像、会话、请求去重、公开事件、模型设置（含加密 Key）等 assistant 自身状态。不得把生产 `ptmj_*` 业务表整表复制到私有 DB，也不得把私有状态写回生产库。建议的 owner 映射最小结构（服务可适配自有 SQL 方言）：

  ```sql
  CREATE TABLE assistant_owner (
    owner_id bigint PRIMARY KEY,
    issuer   text   NOT NULL,
    subject  text   NOT NULL,
    UNIQUE (issuer, subject)
  );
  ```

  `owner_id` 为 assistant 内部正整数，由私有 DB 稳定分配；`(issuer, subject)` 唯一，保证不同 issuer 上的相同数值用户 ID 不会合并。`issuer` 是规范化平台根 URL，`subject` 是平台 `userId` 的十进制正整数文本。
- **DSH 私有状态**：按 `owner_id` 与会话 ID 隔离，只写入助手私有目录（独立 `DSH_HOME` 等）；不读/写用户现有 `~/.dsh`、`DSH_PROFILE_DIR`、`auth.json` 或 SSH key。原始 DSH 日志是服务恢复依据，公开 API/事件只暴露脱敏投影。

## 3. 生产现有接口事实与只读目录

现有生产代码已经提供本契约需要的接口，**本轮不修改也不要求生产网关补丁**：

- 身份：`GET /datum/user/getInfo` 复用 `requireDatumAuth`（opaque bearer 校验 + 账号状态检查），成功响应 `code: 0`，`data.user` 形状来自 `datumGetInfo`：
  - `userId`：正整数平台用户 ID（`ptmj_user.user_id`，bigint）；
  - `status`：`"1"` 正常、`"0"` 封禁/停用（见 `datum_user_auth.go` 与 `datum_user_admin.go` 的状态语义）。
- 只读目录：`GET /datum/file/list`、`GET /datum/ebook/list`、`GET /datum/bookmark/list`（与 `src/pezmax_agent/catalog.py` 的固定 `GET ${base}/datum/{kind}/list` 一致）。只允许既有筛选查询（`keyword`、`pageSize`、`pageNum`、`fileSubject`/`fileSchool`/`fileType`/`yearFrom`/`yearTo`、ebook/bookmark 的 `subject`），只读取已上架记录元数据；模型不能选择 host、路径、HTTP 方法、`userId`、`status` 或任意 header。目录请求同样禁止重定向与代理继承。
- 若未来某部署确实缺少某个只读接口，只能提出**最小只读补丁**（新增或既有路由的只读投影），不得顺手增加写接口、改变现有鉴权、扩大队列/数据库范围或做 broad refactor。

## 4. Platform Identity Resolver 契约

实现：`assistant/identity.NewPlatformResolver(PlatformConfig)`，返回 `*PlatformResolver`，实现 `assistant.IdentityResolver`：

```go
type PlatformConfig struct {
    RootURL           string        // 固定平台根 URL；HTTPS 默认
    AllowInsecureHTTP bool          // 仅测试/内网的显式 HTTP opt-in
    Timeout           time.Duration // 默认 10s，最大 60s
    MaxResponseBytes  int64         // 默认 1 MiB，最大 8 MiB
}

func NewPlatformResolver(PlatformConfig) (*PlatformResolver, error)
func (*PlatformResolver) Resolve(ctx context.Context, token string) (assistant.Identity, error)
```

### 4.1 配置与 URL 固定

- `RootURL` 必须为绝对 `http(s)` URL，禁止内嵌凭据（`user:pass@`）、query、fragment、opaque/转义路径与 `.`/`..` 段；协议 `http` 仅在 `AllowInsecureHTTP=true` 时允许。
- 根路径若存在会被规范化：合并重复斜杠、去掉尾斜杠（如 `https://host//api//v1/` -> `https://host/api/v1`），最终端点固定为 `<规范化根>/datum/user/getInfo`，不会出现重复斜杠。
- `Identity.Issuer` 为规范化平台根 URL（小写 scheme/host，含规范化路径前缀）；`Identity.Subject` 为 `userId` 的十进制正整数字符串。二者均为服务内部事实，不进入模型参数或公开 API 响应；返回的 `Identity` 不保留 Bearer token。

### 4.2 请求与传输边界

- 固定 `GET <root>/datum/user/getInfo`，查询串为空；headers 只有 `Authorization: Bearer <原始 token>` 与 `Accept: application/json`。
- token 为空、含空白/控制字符、非可见 ASCII 或超过 8192 字节时直接返回 `ErrUnauthenticated`，不发起平台请求。
- 使用独立 `http.Transport`：`Proxy: nil` 不继承环境代理；`CheckRedirect` 返回 `http.ErrUseLastResponse` 禁止重定向；`DisableCompression: true` 防止压缩膨胀绕过体积上限；限制响应头大小（64 KiB）；TLS 最低 1.2。
- 请求总时长受配置 `Timeout` 与调用者 `ctx` 共同约束（含连接、响应头与响应体读取）；响应体流式读取上限为 `MaxResponseBytes`（默认 1 MiB，硬上限 8 MiB）。
- 不记录、不回显 token 或原始响应体；错误信息只包含固定类别与必要状态/固定端点信息。

### 4.3 响应校验与精度

- HTTP 状态必须为 `200`；HTTP `401/403` 归类为 `ErrUnauthenticated`，其他非 200（包括未跟随的 `3xx`、`404`、`429`、`5xx`）归类为 `ErrUnavailable`。
- JSON 顶层必须是对象，使用 `json.Decoder` + `UseNumber()` 解析，拒绝尾随数据。响应 `code` 仅接受 `0` 或 `200`（数字或对应字符串形式）；`code=401/403` 归类为 `ErrUnauthenticated`，其他值/缺失为 `ErrInvalidIdentity`。
- 要求 `data.user` 存在且为对象；缺失、`null` 或类型错误均拒绝。
- `userId` 仅接受正 bigint：JSON 数字或字符串都经 `json.Number` 保留原始字面量，不经过 `float64`；拒绝 `0`、负数、浮点（如 `7.0`/`7e0`）、非十进制、`null`/布尔、缺失以及超出 int64 的值。合法大整数（如 `9007199254740993` 与 `9223372036854775807`）保持精确。
- `status` 仅接受启用形式 `"1"`/`1`/`"1.0"`（与现有平台状态域一致）；停用形式 `"0"`/`0`/`"0.0"` 返回 `ErrUnauthenticated`；缺失、`null` 或其他未知状态返回 `ErrInvalidIdentity`（fail closed，不假设启用）。

### 4.4 稳定错误分类

全部 sentinel 定义在 `assistant/identity`，可用 `errors.Is` 判断：

| 错误 | 含义 |
| --- | --- |
| `ErrUnauthenticated` | token 缺失/非法、平台 `401/403`、响应 `code` 为 `401/403`、账号停用（status=0） |
| `ErrUnavailable` | 网络连接失败、超时/调用者取消、响应体读取失败、未跟随的重定向、非 `401/403` 的非 200 HTTP 状态；owner 私有存储故障 |
| `ErrInvalidIdentity` | 非法/尾随 JSON、响应 code 不被接受、无用户或 user 非对象、非法/缺失 `userId`、缺失/未知 `status`、响应体超限 |
| `ErrInvalidConfig` | 构造 resolver/owner mapper 时的配置错误（URL/超时/上限/缺失 store） |

## 5. OwnerMapper 对接签名（供 service 复用）

`assistant/contracts.go` 已定义接口：

```go
type Identity struct { Issuer, Subject string }
type IdentityResolver interface {
    Resolve(context.Context, string) (Identity, error)
}
type OwnerMapper interface {
    EnsureOwner(context.Context, Identity) (int64, error)
}
```

`assistant/identity` 提供 service 可直接复用的私有存储接缝：

```go
// service 用自有私有 DB 实现；以 (issuer, subject) 为复合唯一键，
// 返回稳定正整数 owner_id；不得读取生产业务表。
type OwnerStore interface {
    EnsureOwner(ctx context.Context, issuer, subject string) (int64, error)
}

func NewOwnerMapper(store OwnerStore) (*OwnerMapper, error)
func (*OwnerMapper) EnsureOwner(ctx context.Context, identity assistant.Identity) (int64, error)
```

- 构造时 `store == nil` 直接 `ErrInvalidConfig`，不提供内存降级或平台 user_id 冒充 owner。
- `EnsureOwner` 先校验 `issuer` 为非空规范字符串（无首尾空白/控制字符、长度 ≤ 2048）且 `subject` 为十进制正 int64；非法返回 `ErrInvalidIdentity` 且不触达 store。
- store 调用失败原样保留原因并归类 `ErrUnavailable`；store 返回非正 owner ID 归类 `ErrInvalidIdentity`。
- 相同 `issuer + subject` 多次调用稳定返回同一 owner；相同数值 `subject` 在不同 `issuer` 上必须得到不同 owner。

推荐的 service 组合方式：

```go
resolver, err := identity.NewPlatformResolver(identity.PlatformConfig{RootURL: platformRoot})
mapper, err := identity.NewOwnerMapper(privateOwnerStore)
platformIdentity, err := resolver.Resolve(ctx, callerBearer)
ownerID, err := mapper.EnsureOwner(ctx, platformIdentity)
// 之后所有画像/会话/事件/DSH 存取只使用 ownerID。
```

## 6. 既有能力保留与验证边界

- **保留**：Python 侧 LangGraph 图（`src/pezmax_agent/graph.py` 等）、知识库/RAG、MCP、既有桌面 stdio v1 与既有平台知识库能力均不删除、不降级；Go assistant 服务是增量独立部署形态。
- **本轮已实现/验证**：`assistant/identity` 的 resolver、owner mapper 接缝、私有 HTTP 传输边界、错误分类与完整 httptest 单元测试（`go -C PezMax-Agent test ./assistant/identity`）。测试只访问本机 `httptest` 替身，不连接生产、远程模型或外部服务。
- **尚未验证/不在本轮范围**：真实生产登录与 HTTPS 链路、真实平台 `/datum/user/getInfo` 联调、真实 PostgreSQL/私有 DB 的 `OwnerStore` 实现、独立 service HTTP 路由/worker 装配、真实 DSH 进程与容器部署；这些需要显式授权后在独立环境完成。生产网关当前已有上述只读接口，本轮未修改生产网关。
