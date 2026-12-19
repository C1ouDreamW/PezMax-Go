# Assistant 三条并行线边界审查与验收记录

> 历史归档：以下记录的是旧 `subject-manager`/`manage_subjects` 存在时的审查与验收，**该业务与 Skill 现已在全部代码/测试中移除**；本页仅保留为历史证据，不代表当前功能或配置。现行记录见 [DLC 记录](dlc-verification.md) 与 [学习助手固定 skill](study-assistant-skills.md)。

本文件只记录本轮实际执行过的命令、结果与明确未覆盖面，不是最终用户文案。
工作目录：`C:\Users\RAIN\Documents\Projects\.saiku\wt\assistant-boundary`，分支 `saiku/dlc-boundary`。
未读取、未打印任何 auth secret、模型 key 或 `.env` 真实值；未 push、未做生产部署、未修改 Docker 部署。

## 本轮改动范围

仅改动 TOUCH 允许路径：

- `k_admin/internal/kadmin/assistant/errors.go`
- `k_admin/internal/kadmin/assistant/model_crypto.go`
- `k_admin/internal/kadmin/assistant/errors_test.go`（新增）
- `k_admin/internal/kadmin/assistant/model_crypto_test.go`（新增）
- `k_admin/internal/kadmin/assistant/model_test.go`（仅补 legacy env 隔离，既有断言未删弱）
- `k_admin/internal/kadmin/assistant/sql_error_test.go`（仅补 legacy env 隔离）
- `k_admin/internal/kadmin/assistant/core_test.go`（仅补 legacy env 隔离）
- `PezMax-Desktop/tests/assistant-boundary.test.mjs`（新增）
- `PezMax-Agent/dsh/test/boundary.test.js`（新增）
- `docs/assistant-swarm-verification.md`（新增）

未改动前端 `StudyAssistant.vue`、`assistant-dlc-session.mjs`、DSH `plugin.js`/`projection.js`/`subjects.js`、`subjects-api` 相关文件；这些只读审查结论见下。

## 结论摘要

1. 公开模型 key 配置错误码不一致已修复：Go `CodeMasterKey` 由 `ASSISTANT_MODEL_KEY` 统一为前端 `StudyAssistant.vue` 期待的 `ASSISTANT_MASTER_KEY`。未发现仓库内其他调用方依赖 `ASSISTANT_MODEL_KEY`。
2. 主 key 环境变量拼写提供兼容：新规范名 `PEZMAX_ASSISTANT_MASTER_KEY`，兼容旧拼写 `PESMAX_ASSISTANT_MASTER_KEY`；两者同时存在且值不同时 fail-closed 报 `ErrMasterKeyInvalid`（公开码 `ASSISTANT_MASTER_KEY`），错误文本不包含任一环境变量值。未改 Docker 部署配置（由另一任务负责）。
3. DSH 显式 `/subject-manager` claim 时序与 tool capture 边界通过离线单元测试核对；未修改插件实现。
4. 前端复制只使用公开 `payload.text`，合成 DOM 测试确认不会复制 reasoning/raw arguments/额外隐藏字段；但 `assistant-dlc-session.mjs` 存在登出/切号后迟到 `saveProfile`/`saveModel` 回填旧 owner 状态的缺陷（已复现，未修复，因该文件不在 TOUCH 范围）。
5. 前端科目并发删除/重命名存在丢更新窗口（已离线复现）；预期修复由 subjects-api/worker 负责，本文件范围只留离线复现与分离的串行化预期模型，不改 worker 文件行为。
6. `projection.js` 对 reasoning/raw arguments/result body 的真正“不读取”规则通过 getter 抛错测试验证；但脱敏正则不匹配 JSON 引号键值（如 `{"api_key":"..."}`）的残余风险已实测记录，因 `projection.js` 不在 TOUCH 范围未修复。

## 复现与修复证据

### 1) 公开码与主 key env 修复前复现

修复前命令与退出码：

```text
go -C k_admin test ./internal/kadmin/assistant -run 'TestAssistantModelKeyPublicErrorCode|TestModelMasterKeyEnv|TestModelLegacyMasterKeyEnv' -count=1
[exit code: 1]
```

关键失败输出：

```text
CodeMasterKey = "ASSISTANT_MODEL_KEY", want "ASSISTANT_MASTER_KEY"
MasterKeyEnv = "PESMAX_ASSISTANT_MASTER_KEY", want canonical PEZMAX spelling
loadMasterKeyFromEnv error = assistant: model master key is not configured, want assistant: model master key is invalid
loadMasterKeyFromEnv error = <nil>, want assistant: model master key is invalid
```

修复后同一验收范围命令：

```text
go -C k_admin test ./internal/kadmin/assistant ./internal/kadmin -run 'TestAssistant|Test.*Model' -count=1
ok  	github.com/GoAdminGroup/go-admin/internal/kadmin/assistant	1.307s
ok  	github.com/GoAdminGroup/go-admin/internal/kadmin	2.274s
[exit code: 0]
```

新增测试覆盖：

- `TestAssistantModelKeyPublicErrorCodeMatchesDesktopMappingWithoutLeak`：`CodeMasterKey == "ASSISTANT_MASTER_KEY"`，三种主 key 错误均映射到该公开码且不泄漏 mark。
- `TestModelMasterKeyEnvCanonicalAndLegacyCompatibility`：仅新名、仅旧名、两者同值均可读；断言新/旧 env 名常量为 `PEZMAX_ASSISTANT_MASTER_KEY` / `PESMAX_ASSISTANT_MASTER_KEY`。
- `TestModelMasterKeyEnvConflictsAndInvalidValuesFailClosedWithoutLeak`：双 env 冲突、新名非法、旧名非法、一新一旧不一致均 fail-closed；错误不含任何 key 值。
- `TestModelLegacyMasterKeyEnvStillEncryptsAndDecryptsStoredKeys`：旧 env 名仍可加密保存并解密既有模型 key，公开模型设置不含 key。
- 既有模型/SQL 测试仅额外把 legacy env 置空以隔离宿主环境，原断言未删弱。

### 2) 前端公开码映射测试

`PezMax-Desktop/tests/assistant-boundary.test.mjs` 读取 `errors.go` 的 `CodeMasterKey`，断言等于 `ASSISTANT_MASTER_KEY`，并合成挂载 `StudyAssistant.vue`：

- 后端错误码为 `ASSISTANT_MASTER_KEY` 时 `modelError` 等于 `masterKeyHelp` 翻译；
- 漂移码 `ASSISTANT_MODEL_KEY` 时映射为 `requestFailed`，不会误显 master-key 帮助。

### 3) DSH 显式 claim / tool capture / projection 边界

`PezMax-Agent/dsh/test/boundary.test.js` 新增 4 个离线测试：

- user `/subject-manager` claim 后立即读取 Agent registry 已可见 `manage_subjects`，但真实 `skill-invocation` 注入前执行仍报 `subject_skill_required`；
- `pre-step` 被 reject 或 signal abort 时不授权；真实注入后授权且 tool-result 同回合保留；下一普通 user claim 在 tool capture 前撤销可见性，持有旧工具引用也失去执行权；
- 非 user 来源（伪造 `skill-invocation`、`time-context`、`pezmax-study-profile`）和不合空白边界的 `/subject-manager2` 等文本不会暴露工具；
- projection 使用会抛错的 getter 构造 reasoning 块、tool-call raw arguments、assistant stream、tool-result content/error，确认投影过程从不读取这些字段；未知工具、未配对/重复结果不产出进度，配置 secret 在 callId/文本路径被替换。

### 4) 前端复制与 owner/epoch 后续状态

合成 DOM（非真实浏览器/Electron）测试：

- 复制单条消息与复制会话只输出公开 `message.payload.text`，额外注入的 `reasoning`、`arguments`、`apiKey`、`toolArgs` 字段均不进入复制文本；
- 编辑重发只回填 `payload.text`，原消息保留。

离线复现（生产文件未改）：

- `createDlcSession` 在 `dispose()` 后，迟到的 `saveProfile`/`saveModel` promise resolve 时仍写入 `state.profile`/`state.model`；实测得到 `state.ready === false` 但 `state.profile.major === "旧账号迟到专业"`、`state.model.model === "旧账号迟到模型"`。测试文件同时给出本地纯函数预期（epoch 不匹配时不 apply），并注明修复归属前端 owner worker。
- 静态阅读另见 `update`/`archive`/`refreshConversations` 的 await 后路径缺少显式 `disposed`/epoch 检查；本轮未逐一动态复现，仅列为待查风险，不当作已验证结论。

### 5) 科目删除/重命名并发

离线复现（不改 `assistant-dlc-session.mjs` 与任何 subjects-api 文件）：

- 同时发起 `renameSubject('A','A2')` 与 `deleteSubject('B')`，两者基于同一旧画像快照提交，最终 `subjects` 为 `["A2","B"]`，删除 `B` 被旧 rename 快照覆盖（丢更新）；会话已移到 `A2`。
- 测试内用独立的串行化辅助函数顺序执行同一对操作，预期结果为 `["A2"]`、会话仍在 `A2`。该辅助函数只存在于测试文件，不改变 worker 文件运行结果。

## 未修复/未验证边界风险（明确记录）

- `projection.js` 脱敏实测缺口：`redactText('{"api_key":"value-without-known-provider-shape-123"}', [])` 输出原值，JSON 引号把 key 名与 `:` 隔开，当前正则未命中。若文本含非已知形态且未加入 configured secrets 的 JSON 键值，可能穿透；`projection.js` 不在 TOUCH 范围，本轮未改。
- DSH 原始持久日志仍保存 reasoning/tool-call 原始参数（README 已说明为宿主行为）；只能依赖公共投影过滤，不能宣称 DSH 内核不落盘这些字段。
- `plugin.js` 的 Agent 工具 registry 在 `scope === undefined` 时也返回 `manage_subjects`（静态阅读）；本轮真实 DSH 路径未复跑，无法确认宿主是否会出现无 scope 查询。若存在，可能扩大声明可见面，列为待验证风险，未修改 `plugin.js`。
- 前端 `assistant-dlc-session.mjs` 的迟到写回缺陷与科目并发丢更新缺陷均未在本轮修复（TOUCH 排除且另有 owner/subjects worker）。
- Docker 部署配置未改；新/旧主 key env 迁移需部署任务在配置层统一，且不得打印真实值。若生产同时设置两个不同值的 env，当前实现会 fail-closed 返回 `ErrMasterKeyInvalid`/公开码 `ASSISTANT_MASTER_KEY`，不会猜测哪把 key 解密既有密文。

## 验证分层与不可虚构边界

| 层级 | 实际尝试 | 命令 | 退出码 | 能证明 | 不能证明 |
|---|---|---|---|---|---|
| Go 单元（内存 fake conn，非 Postgres） | 公开码、env 兼容、既有 assistant/model 测试 | `go -C k_admin test ./internal/kadmin/assistant ./internal/kadmin -run 'TestAssistant|Test.*Model' -count=1` | 0 | 函数/Store 逻辑与 fake SQL 记录行为 | 真实 PostgreSQL、真实并发 worker、部署环境 |
| Node 单元（DSH projection/plugin/subjects） | 全套 DSH test 含新增 boundary | `node --test PezMax-Agent/dsh/test` | 0（28 tests pass） | 离线事件投影、claim 顺序、工具授权与参数/URL 边界 | 真实 DSH SDK 进程、真实 provider、真实目录服务 |
| 合成 DOM（SFC 在 vm 中编译，假 API/假剪贴板） | 公开码映射、复制边界、owner 迟到响应复现、科目并发复现 | `node --experimental-vm-modules --test PezMax-Desktop/tests/assistant-boundary.test.mjs` | 0（4 tests pass） | 组件/会话纯逻辑在合成 API 下的行为与缺陷复现 | 真实浏览器/Electron 渲染、真实登录态、真实网络 |
| 真实 DSH_sdk-loopback | 尝试 `node PezMax-Agent/dsh/scripts/smoke.mjs`；因本环境未提供 `PEZMAX_DSH_NODE`/`PEZMAX_DSH_CLI` 且无 Electron 可执行文件，启动前断言失败 | `node PezMax-Agent/dsh/scripts/smoke.mjs` | 1（`PEZMAX_DSH_NODE is required`） | 本轮实际未跑通真实 DSH loopback | 任何真实进程/真实 loopback 结论；README 中 rc.4 通过记录属于前序交付声明，本轮未复跑，不当作本报告验证 |
| 真实 Postgres | 未尝试 | — | — | — | 不得将 fake conn 测试说成真实数据库验证 |
| 真实浏览器登录 | 未尝试 | — | — | — | 不得将合成 DOM 说成真实浏览器登录 |
| 真实 provider | 未尝试 | — | — | — | 测试只用假 api/拒绝 stub，未调真实模型供应商 |
| 云目录/生产目录 | 未尝试 | — | — | — | 测试只用合成/仓库内 fake fixture，未访问云目录或生产接口 |

验收文件存在性检查（写入本文件后执行）：

```text
powershell -NoProfile -Command "if (-not (Test-Path docs/assistant-swarm-verification.md)) { throw 'missing evidence' }"
[exit code: 0]
```

## 需要其他 worker/主控跟进

1. 前端 owner：为 `assistant-dlc-session.mjs` 的 `saveProfile`/`saveModel`/`update`/`archive`/`refreshConversations` 在 await 后补 owner epoch/`disposed` 检查，并处理迟到响应。
2. subjects-api/worker：按已有任务修科目并发删除/重命名（串行化或服务端原子操作），本 worktree 的离线测试只描述预期。
3. DSH/projection owner：评估 `projection.js` 对 JSON 引号键值脱敏规则与 `scope === undefined` 声明可见面，并复跑真实 DSH_sdk-loopback smoke。
4. 部署任务：统一 Docker `.env` 主 key env 拼写迁移，禁止打印真实 key；当前兼容逻辑遇到双 env 冲突会 fail-closed。

## 主控整合后的补充复核（saiku/lead）

以下为合并四方产物并实际补修后的现状；承接前面“独立工人”结果，不能修改历史分工或把未过验收的范围称为通过。

### 已纳入 feat/assistant-dlc 的独立提交

- 后端原子科目 API：`saiku/dlc-subjects-api` → `fdcac1b`（整合后 `d1f9551`）。
- 客户端与显式 Skill：`saiku/dlc-subjects-client` → `fd6966f`（整合后 `38781de`）。
- 边界与安全：`saiku/dlc-boundary` → `2ad8e61`（整合后 `efbcb84`）。
- 默认关闭配置：`saiku/dlc-deployment` → `cdd9af3`（整合后 `70f6a9d`）。
- 基线已先合入最新 main；当前分支与工作树均保留本地，没有 push。

### 主控补修项

- `POST /datum/assistant/subjects/manage` 以真实 `database/sql` 事务、`FOR UPDATE` 和 revision 约束把画像/会话写操作合为一处；runStoreTransaction 真实事务与仓库现有连接抽象一并复用。SQLite 事务/失败夹具覆盖回滚，未连接生产 PostgreSQL，不能据此宣称生产并发证明。
- Agent 专属 subject tool registry 对未定义 scope 一律不暴露 `manage_subjects`；claim 用于预先调整步骤工具集合，真正 DSH `skill-invocation` 注入才授予执行；下一普通 prompt 撤销。离线与真实 DSH 进程均覆盖。
- `projection.redactText` 可处理 JSON/引号包围 key 的 credential 赋值，不再只覆盖 `key:value`，同时忽略 reasoning、原始 tool arguments/result bodies。已补该形状的显式测试。
- `saveProfile` / `saveModel` / `update` / `archive` / `refreshConversations` 在 await 后同时校验 `disposed`、owner epoch 与当前 view epoch，解决旧账号迟到响应回填。
- 主密钥新规范名 `PEZMAX_ASSISTANT_MASTER_KEY` 与旧名 `PESMAX_ASSISTANT_MASTER_KEY` 同时支持；两者不同值拒绝，否则可以只配置任一；配置/compose/脚本/文档均同步，真实值始终不出现在日志、前端状态或本文件。
- 部署检查允许真实 Electron 安装里的 `app.asar` CLI 路径，但只在配置了 Electron 可执行文件时接受，并交给后端 runtime 版本校验；普通 Node 遇到 ASAR 路径必拒绝，不以 existsSync 的假阴性代替校验，也不读系统 DSH profile。

### 整合验收事实

| 层级 | 实际命令/步骤 | 结果 | 边界 |
|---|---|---|---|
| Go | `go -C k_admin test ./internal/kadmin/assistant ./internal/kadmin/assistantdsh ./internal/kadmin/modules/datum ./internal/kadmin` | 全部 exit 0 | 存储事务使用可用 fake/sqlite 夹具；无生产 Postgres |
| DSH 单元 | `node --test PezMax-Agent/dsh/test` | **29 pass / 0 fail** | 离线纯函数、state registry、projection、subject schema、权限撤销 |
| Desktop 状态机/UI/边界 | `node --experimental-vm-modules --test PezMax-Desktop/tests/assistant-dlc-session.test.mjs PezMax-Desktop/tests/study-assistant-ui.test.mjs PezMax-Desktop/tests/assistant-boundary.test.mjs` | **31 pass / 0 fail** | 真实组件/纯状态机 + 合成 renderer；不等同登录应用/Electron E2E |
| 开发配置 | `node --test PezMax-Desktop/tests/assistant-dev-config.test.mjs` | **10 pass / 0 fail** | 无副作用检查、默认 OFF、ASAR CLI、主 key 新/旧名兼容、前端 secret 隔离 |
| Desktop 构建 | `npm --prefix PezMax-Desktop run build` | **exit 0**，产出 main/preload/renderer bundle | 构建报告里现有 duplicate `build:*` scripts 仅 warning，不属于本次接口错误 |
| 真实 DSH 进程 | `PEZMAX_DSH_NODE/PEZMAX_DSH_CLI` 指向实际安装内容与 `0.3.0-rc.4` CLI，`node PezMax-Agent/dsh/scripts/smoke.mjs` | **exit 0**：6 个 fake provider 请求，2 个子进程正常 shutdown | loopback 假 provider/catalog/assistant API；不是云端或生产 provider |
| Skill 权限生命周期 | 上述真实 SDK 请求 | 普通回合仅 `search_resources`；显式 Skill 回合 `manage_subjects` + `search_resources`；下一普通回合以及 resume 仅 `search_resources`；创建“大学英语”通过新 manage 路由成功 | 用户必须由真实消息显式调用 `/subject-manager`，不允许自动管理 |
| 浏览器 DOM（隔离预览的真实组件） | `node interaction.mjs` | exit 0，create \"大学英语\"、rename \"英语\"、delete 后返回默认工作区、拖拽排序、将会话移到另一科目、复制文本与编辑后重发 | 使用合成 DragEvent 与假 API；不是实际用户指针/真实账密/真实后端 |
| 配置静态解析 | 用本地已有 `js-yaml` 解析 root/k_admin compose | root 7 services，k_admin 5 services；助手 flag 和双 master env 映射存在 | **未安装 Docker CLI，未执行原生 `docker compose config --quiet`，更未构建/启动容器** |
| 开发启动检查 | `node PezMax-Desktop/scripts/assistant-dev.mjs check`（当前进程 KADMIN 默认 OFF）及 `npm --prefix PezMax-Desktop run assistant:dev -- --dry-run` | 两个命令均 exit 0，不启服务、不开端口、不读取现有 profile | Desktop 的 `VITE_ASSISTANT_DLC=true` 仅开发打开；真实 Go/模型/目录配置仍需用户提供后才能联调 |

### 仍必须保留的边界

- 尚未进行真实登录 Desktop + Go + 数据库 + 远程 provider + 云目录的端到端；不以 loopback 和假 API 冒充这些。
- 后端 SQL 锁/事务路径有单测与 SQLite 证明，但没有验证生产 PostgreSQL 的并发和锁语义。
- 组件真实渲染可通过预览工程访问，尚未在真实应用 Launcher 中验收前端 Vite DLC 开关和登录/网络联调。
- 用户拖拽时仍按后端 updated_at 持久化同科目内会话的排列；未做 DSH 的 pin/unpin、历史滑出、搜索、fork、全部 archive/unarchive 高级交互。
- 捕获 `runStoreTransaction` 的事务边界，不等于每步旧 profile/conversation 接口升级成事务：保留默认旧 API 兼容；所有新 subject action 应走 manage endpoint。
