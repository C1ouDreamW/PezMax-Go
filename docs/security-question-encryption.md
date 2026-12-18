# 密保问题加密、密钥轮换与后台脱敏说明（R3）

本文档说明 `ptmj_security` 密保模块的加密实现、环境变量密钥管理与轮换机制、历史明文兼容路径以及管理后台默认脱敏契约。

## 1. 加密模型与统一封装

- **密保答案（`answer`）**：保持单向 `bcrypt.DefaultCost` 哈希（三题以 `|` 分隔），后台列表与详情查询均排除 `answer` 列，前端固定显示 `******`，不支持逆向查看。
- **密保问题（`question`）**：统一由 `k_admin/internal/kadmin/platform/secrets` 采用 **AES-256-GCM** 可逆认证加密，密文格式为：
  `enc:v1:<keyId>:<base64url(nonce[12] + ciphertext + gcmTag[16])>`
  其中 `<keyId>` 为密钥 SHA-256 前 4 字节十六进制摘要，并作为 AEAD Additional Data（AAD）参与完整性认证；错误密钥或篡改密文在解密时均立即返回认证失败错误。

## 2. 密钥注入、启动校验与平滑轮换

由于 `data/system_config.json` 为落盘明文且对后台配置接口可读，加密密钥严格通过环境变量注入（绝不写入代码库或日志）：

| 环境变量 | 作用 |
| --- | --- |
| `KADMIN_SECURITY_ENC_KEY` | 当前主密钥，支持 64 位 Hex、Base64/Base64URL 解码后 32 字节或 32 字节原始串 |
| `KADMIN_SECURITY_ENC_OLD_KEYS` | 可选，逗号分隔的历史退役密钥列表，仅用于解密历史密文 |
| `KADMIN_SECURITY_ENC_REQUIRED` | `docker-compose.yml` 默认设为 `true`，启动若未注入主密钥直接 fail-fast 拒绝启动；本机直跑或存量迁移期如需显式降级为明文兼容模式，可将其设为 `false`（一旦提供了格式非法的非空密钥一律拒绝启动） |

**平滑轮换步骤**：
1. 生成新 32 字节密钥填入 `KADMIN_SECURITY_ENC_KEY`，将原主密钥移入 `KADMIN_SECURITY_ENC_OLD_KEYS`；
2. 重启服务后，新注册与修改密保一律使用新主密钥加密，存量旧密文按 `<keyId>` 自动匹配旧密钥无感解密；
3. 如需一次性把存量记录全部重签为新密钥或迁移旧明文，可执行独立工具 `cd k_admin && go run ./cmd/migrate-security-questions --dry-run` 预检后正式运行。

## 3. 旧数据兼容策略（读时识别 + 写时加密）

- **读时识别**：`secrets.DecryptFromEnv` 对带 `enc:v1:` 前缀的记录执行 AES-GCM 解密，对不带前缀的历史迁移明文记录原样返回，桌面端找回密码与个人中心零中断。
- **写时加密**：用户在桌面端修改密保、管理员重置密保或在后台编辑保存时，统一用当前主密钥加密落库。
- **离线迁移脚本**：提供独立命令 `k_admin/cmd/migrate-security-questions/main.go`（与业务加密代码分提交管理，便于独立回滚）。

## 4. 后台默认脱敏与权限门禁

- **列表默认脱敏**：`GET /api/user-security` 默认调用 `secrets.MaskQuestions` 将每道问题脱敏为首尾保留、中间掩码形态（如 `第一所学校是？` -> `第一****是？`），并禁用对 `question`/`answer` 列的模糊搜索。
- **按需授权解密**：仅当请求 `GET /api/user-security/{id}?reveal=true` 且当前账号具备 `system:user_security:reveal`、`system:user_security:update` 或超级管理员权限时才返回解密问题；仅具备列表查看权限（`system:user_security:list`）的只读账号请求 `?reveal=true` 返回 `403 Forbidden`。
- **审计日志脱敏**：全局请求日志中间件（`request_log_listener.go`）已将 `question` 与 `answer` 系列字段纳入脱敏清单，写入 `goadmin_operation_log.input` 时统一替换为 `[REDACTED]`，避免密保问题原文通过操作日志侧漏。
- **表结构扩容边界**：`ptmj_security.question` 扩容至 `varchar(2048)` 仅通过 `k_admin/sql/ptmj_schema.sql` 与独立迁移工具 `k_admin/cmd/migrate-security-questions` 显式执行并遇错即停，路由注册阶段不执行隐式 `ALTER TABLE`。
