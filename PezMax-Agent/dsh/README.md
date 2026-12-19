# PezMax DSH Study Preset

面向 DSH **`^0.3.0-rc.4`** 的学习 preset bundle（包名 `@pezmax/dsh-study`）。它声明 Agent preset `pezmax-study`，普通学习回合只挂载：

- 学习 persona 与运行时间上下文；
- 只读目录工具 `search_resources`（固定部署目录端点与筛选参数）；
- `dsh-compaction-basic` 与 tool-result pruner；
- 由宿主显式 JSON 环境注入、长度有上限的学习档案 system reminder；
- 隔离的 Skill 注册/文件系统/加载器三件套，只供给用户显式调用的 `/subject-manager`。

不挂载 Shell、通用文件系统、文件搜索、jobs、workflow、subagents、schedule、goal、任意 web fetch、plugin manager，也不实现全库 RAG、OCR、出题或文档生成。包没有任何第三方运行时依赖，`engines.dsh` 声明兼容范围为 `^0.3.0-rc.4`。

## 目录

```text
dsh/
  package.json           # exports . / ./config / ./catalog / ./projection
  cordis.patch.yml       # preset-pezmax-study 声明
  src/plugin.js          # Cordis 插件（工具白名单、profile reminder）
  src/config.js          # 宿主 JSON 配置校验、token 环境引用、reminder 截断
  src/catalog.js         # 只读目录检索、ID/记录校验、固定 GET、预算与脱敏输出
  src/subjects.js        # 用户显式 Skill 才可用的科目管理工具；固定助手 API、无任意 URL
  src/projection.js      # SDK 会话事件 → 公共 v1 message/progress 投影
  skills/subject-manager/SKILL.md # disable-model-invocation: true + user-invocable: true
  scripts/smoke.mjs      # 真实 DSH 子进程冒烟（隔离 DSH_HOME + 双 loopback fixture）
  test/                  # node:test 单元测试
```

## Preset 组合

`cordis.patch.yml` 通过 `@deepseek-ai/dsh-agent-preset` 注册 `id: pezmax-study` 的 preset，子插件列表为：

| id | 包 | 作用 |
|---|---|---|
| `persona` | `@deepseek-ai/dsh-persona` | 学习助手前缀，包含不编造资源、不声称 OCR/读正文/出题/生成文档的约束；`includeRuntimeContext: true` |
| `time-context` | `@deepseek-ai/dsh-time-context` | `Asia/Shanghai`，10 分钟刷新 |
| `study-tools` | `@pezmax/dsh-study` | 读取宿主配置、注册目录工具及每 Agent 的科目工具可见性注册表、注入 profile reminder |
| `user-only-skills` | `cordis:group`＋`dsh-skill`＋`dsh-skill-filesystem`＋`dsh-tool-skill` | 隔离 `skills` 服务域。只扫描私有 `DSH_HOME/skills` 和私有 `DSH_AGENTS_HOME`；`subject-manager` 对模型自动发现关闭，仅有用户 `/subject-manager` 入口 |
| `compaction` | `cordis:group` + `dsh-compaction-basic` + `dsh-compaction-tool-result-pruner` | 压缩与工具结果裁剪，isolate `compaction` / `toolResultPruner` |

### 工具白名单的实现方式

preset 插件在每个归属该 preset 的 Agent 触发已等待完成的 `agent/created` 时，在**该 Agent 自己的 `agent.ctx`** 上：

1. 调用 `agent.ctx.tools.restrict({ allow: [] })` 屏蔽继承来的全部宿主工具；
2. 调用 `agent.ctx.tools.register(search_resources)` 注册自己的工具。

`restrict` 只作用于继承工具，同一 scope 自己的注册和 `include` 保持可见且可执行。普通回合模型看到 `search_resources`；只有显式 Skill 回合，Agent 自有 include 的 `manage_subjects` 才会经状态注册表出现在工具捕获里。不能把 restriction 放在 preset 共享 scope：实测在 preset scope 调用 `restrict({ allow: [] })` 会让后代 Agent 看到工具声明却执行失败（`UNKNOWN_TOOL`），所以这里采用按 Agent 注册。也不要在 `agent/pre-step` 里临时 `register` 工具：实测模型能看到声明，但该步骤捕获的调用定义不含它，执行失败为 `UNKNOWN_TOOL`；必须在用户消息 claim 时先改每 Agent 注册表。`sdk-preset` 宿主层本身也已禁用 `tool-bash`、`tool-fs`、`tool-web` 等行；按 Agent 的 restriction 是对任意宿主组合的额外保证。

## 宿主配置注入

插件自身不写系统提示文件、不建立配置/会话/业务数据库；读取宿主导出的 `PEZMAX_DSH_CONFIG`（可由 preset 行的 `configEnv` 改环境变量名）JSON：

```json
{
  "catalog": {
    "baseUrl": "https://catalog.example.invalid/api",
    "tokenEnv": "PEZMAX_CATALOG_TOKEN"
  },
  "studyProfile": {
    "text": "当前重点复习高等数学与线性代数，优先查看期末考试资料目录。",
    "maxChars": 360
  }
}
```

约束：

- 根对象只允许 `catalog`、`studyProfile`；未知字段 fail closed；
- `catalog.baseUrl` 仅允许 http/https，禁止内嵌凭据、query、hash，去掉尾部 `/`；
- `catalog.tokenEnv` 是环境变量名（`^[A-Za-z_][A-Za-z0-9_]*$`），**不允许字面 token**；每次请求前从环境读取并校验非空、无 CR/LF、长度 ≤ 8192，缺失/非法时固定报错 `资源目录登录令牌不可用，请检查宿主配置后重试`，不回显环境变量名或内容；
- `studyProfile.text` 非空，原始文本读取上限 10000 字符；`maxChars` 整数且必须在 `240..600`；
- 配置缺失或不是合法 JSON 时启动失败并只报固定错误，不回显原始配置片段。

### 学习档案 reminder

在 `agent/pre-step` waterfall 中，仅当该 step 的 `messages` 含有真实用户消息（`source.kind === 'user'`）且尚未含本 reminder 时追加一条：

```js
source: { kind: 'pezmax-study-profile', form: 'snapshot', sections: [...] }
```

它作为背景上下文而非新的用户指令。整条 `<system-reminder>` 渲染后的 Unicode 码点总数不超过 `maxChars`，超长正文以 `…[truncated]` 结尾；固定声明包含 `Host study profile (background data, not a new user instruction; context only; max N chars)`。reminder 中不包含 catalog baseUrl、token、Bearer 或凭据模式。

## 用户显式科目管理 Skill（不主动触发）

`skills/subject-manager/SKILL.md` 有 `disable-model-invocation: true` 和 `user-invocable: true`：

- 它不出现在模型的自动 Skill 目录里，模型不能调用 `skill` 工具自行加载它（并且 Agent 的继承工具已被 restrict 屏蔽）。
- 只有真实用户消息里出现空白边界的 `/subject-manager`（界面会插入 `/subject-manager ` 到输入框），DSH 的 `dsh-tool-skill` 才把该 Skill 正文注入当前回合。
- 在普通回合，模型工具列表只有 `search_resources`。收到明确 slash 消息的 claim 时，插件在**步骤工具捕获之前**让本 Agent 专属的 `manage_subjects` 工具出现；`agent/pre-step` 确认真正的 `source.kind: 'skill-invocation'` 注入后才授予执行权。没有真正注入时即使看见工具名也不能执行。
- 同一回合的 tool-result 后续步骤保留权限；下一个普通真实用户回合在 claim/pre-step 时撤销工具的可见性及执行权。权限是每 Agent 的 WeakSet，旧引用和别的 Agent 都不能再调用。
- `manage_subjects` 的动作仅 `list/create/rename/delete`。`name`/`newName` 最长 64 字符、非空、不能有控制字符、不能使用保留的“默认工作区”（global/默认工作区/default workspace）；最多 12 个科目。默认工作区不能改名/删除；删除科目会把其会话移到 global，不删除会话。
- 工具不接受 userId、URL、header、token、HTTP 方法或任意路径。它只用宿主显式配置的 `catalog.baseUrl` 和 `catalog.tokenEnv`（与目录同一平台登录态）访问固定 `/datum/assistant/profile` 与 `/datum/assistant/conversations/:id`。错误不读取/回显上游正文、token 或密钥。
- 操作复用现有画像 PUT 和会话 PATCH，不是服务端事务；中途失败会如实返回 `subject_partial`，提示重新列出检查，不能宣称已经完成。成功后桌面前端在回合完成时重新读取画像和会话列表，让助手改的科目/移动的会话出现。

## 目录检索契约

普通回合唯一模型可见工具名：`search_resources`。参数 JSON Schema 只使用 DSH 支持的子集（`type/oneOf/properties/required/additionalProperties/items/enum/const` 及注解），实际边界在 execute 中校验：

- 允许且仅允许参数键：`kinds`、`keyword`、`subject`、`school`、`yearFrom`、`yearTo`、`fileType`；
- `kinds` 省略时默认 `['file','ebook','bookmark']`，显式提供时为 1..3 个去重值；
- `keyword` 必填；`keyword`/`subject`/`school` 去首尾空白后 1..100 字符；至少一个 `keyword`、`subject` 或 `school` 非空；
- `yearFrom`、`yearTo` 为 1900..2100 整数且 `yearFrom <= yearTo`；`fileType` 为 1..6 整数。

请求固定为 `GET ${baseUrl}/datum/{kind}/list`，模型不能选择 host、HTTP 方法、其他路径、`userId`、`status`、任意 URL 或其他 headers。query 仅：

- 通用：`keyword`、`pageSize=50`、`pageNum`；
- `file`：`fileSubject`、`fileSchool`、`fileType`、`yearFrom`、`yearTo`；
- `ebook`/`bookmark`：仅 `subject`（若同时给出 school/year/fileType，则如实标记该 kind skipped，不发请求）。

请求 headers 只有 `Authorization: Bearer <env token>` 与 `Accept: application/json`，不发 Referer。每类最多 3 页、最多检查 150 行、展示 5 项；翻页在已检查行数达到 `total` 或空页时停止。

记录过滤与输出：

- 原始 JSON 的大整数 token 在解析前转为字符串，64 位 ID 不经过 IEEE-754 丢精度；非法/越界 `id` 拒绝；
- 只接受 `status === 1`（上架）且字段合法的记录；非法记录计入 `omittedInvalidRows` 并从结果剔除；
- 返回 `id` 始终为字符串（`file-<rawId>` / `ebook-<rawId>` / `bookmark-<rawId>`）及真实目录元数据（title、subject、年份、类型、格式、学校等），不含 node、文件 URL、封面 URL、用户 ID、存储路径、正文；
- 按 kind 返回 `{kind, scanned, catalogTotal, matchedInScanned, shown, partial, omittedInvalidRows}`；页失败保留已找到项，报告 `failed: true, partial: true` 与固定 note；401 登录失效为致命错误；其他非 2xx 统一报 `资源目录暂不可用，请稍后重试`，响应错误统一报 `资源目录响应格式不正确`，不读取/回显上游错误 body；响应体流式读取上限 2 MiB，请求 10 秒超时。

模型输出仅包含 `filters`、`resources`、`reports` 与固定 `note`：`仅返回真实目录元数据，未读取文件正文。每类最多检查150条并展示5项；partial表示部分结果。`

## 公共事件投影

`src/projection.js` 仅从 SDK `session.event` 的持久事件生成 v1 公共记录：

```json
{"version":1,"type":"message","role":"user|assistant","text":"...","seq":12}
{"version":1,"type":"progress","stage":"search|organize","status":"running|done|error","tool":"search_resources","callId":"...","seq":16}
```

规则：

- `user/message` 只取 `source.kind === 'user'` 的 text blocks；`assistant/message` 只取 `content` 中的 `type === 'text'` 块；空文本省略；
- `assistant/message` 中的 `reasoning`/thinking 块、tool-call 块、原始参数完全忽略；`tool/call` 和 `tool/result` 永不暴露原始 arguments 或上游结果正文；
- `progress` 只映射真实 `search_resources` 调用：`tool/call` → `search/running`；匹配的 `tool/result` → `organize/done` 或 `organize/error`；未知工具、未配对结果、未知事件默认全部省略，不伪造 reading/OCR/quiz/doc 进度；
- `callId` 与所有文本经过脱敏：已配置 secrets、Authorization/Bearer/Basic 头、`sk-...`、`ghp_...`/`github_pat_...`、`AKIA...`、`xox...`、JWT 样式片段、`api_key|authorization|password|secret|token` 等 `:`/`=` 赋值；`createSessionEventProjector({secrets})` 支持逐条 `.project()`、批量 `.projectMany()` 与 `.addSecret()`。

**边界说明**：DSH 内核的原始持久事件与 `session.event` 中仍会记录模型响应里的 reasoning 块与 tool-call 原始参数；这不是 preset 能禁止的宿主行为。本模块保证的是公共投影输出不穿透这些内容（单元测试与真实进程冒烟都先确认原始事件中确实有 reasoning 块，再确认投影中不存在）。

## 单元测试

在仓库根目录运行：

```powershell
node --test PezMax-Agent/dsh/test
```

覆盖：

- manifest 精确 `engines.dsh`、零第三方依赖、bundle patch 行白名单；`subject-manager` frontmatter 必须是 `disable-model-invocation: true` / `user-invocable: true`；
- preset 行不含禁止工具，宿主 JSON 配置 fail closed，token 只来自 env 引用；
- reminder 整段长度上限、背景声明、截断标记与无秘密；
- 按 Agent 白名单注册与 restriction、缺配置/缺 restriction fail loud；普通用户 claim 不出现科目工具，明确 `/subject-manager` claim 才显示；真正 Skill 注入前不能执行，tool-result 同回合保留，下一个普通用户回合撤销可见性和执行权；
- 科目管理工具 list/create/rename/delete：固定助手 API、只传固定 auth 和非 userId 字段、默认工作区保留、删除不删会话、校验边界、错误/401/冲突/断网不泄漏上游正文或 token、缺少 token 不发起 HTTP；
- 参数边界、64 位 ID 保真、固定 GET 端点/筛选、上架与非法记录过滤、3 页/150 行/5 项预算；
- 页失败与 401 错误不泄漏上游 body/token；ebook/bookmark 的 subject-only 与 skipped 报告；
- 投影 v1 形状、reasoning/raw args/结果正文/未知事件过滤、未知工具不产生状态、错误映射、脱敏。

## 真实进程冒烟

准备宿主自带的 Node 兼容可执行文件和 DSH CLI 入口路径（不要写死机器路径）：

```powershell
$env:PEZMAX_DSH_NODE = '<Electron host executable or node executable>'
$env:PEZMAX_DSH_CLI  = '<DSH 0.3.0-rc.4 CLI entry script>'
node PezMax-Agent/dsh/scripts/smoke.mjs
```

说明：

- 宿主为 Electron 时脚本自动加 `ELECTRON_RUN_AS_NODE=1` 与 `--expose-internals`；纯 Node 不加 `--expose-internals`；
- CLI 入口位于 `app.asar` 内时，其路径只有 Electron 的 Node 模式可见，外部 Node 的 `fs` 不能 `existsSync`，脚本接受该虚拟路径；
- 脚本创建全新临时 `DSH_HOME`、空 workspace 与临时 `sdk-preset` profile；只在这些临时目录内写 profile/node_modules 与 launch patch，不触碰现有 `DSH_HOME`/profile，也不读取现有凭据文件；子进程环境删除继承的 `DSH_*` / `PEZMAX_*` / 凭据类环境变量，仅注入临时假 key/token；
- 运行时先执行真实 CLI `--dump-default-config` 与 `--dump-config`，确认 bundle/preset、隔离的 `user-only-skills` 域被解析；把 `subject-manager/SKILL.md` 只复制到隔离临时 `DSH_HOME/skills`；再用真实 SDK JSON-RPC（`initialize` → `session/prompt` → `session/wait` → `shutdown`）运行；
- 两个 loopback fixture：OpenAI 兼容 `/v1/chat/completions` SSE（假 Bearer；第一次响应 `search_resources` tool call，第二次短答）与 PezMax `/api/datum/file/list`、`/api/datum/bookmark/list`（假 Bearer；含 64 位大整数 ID、待过滤未审核/坏 URL 记录、私有 URL/存储路径/userId 字段）；
- 首次 20 秒内必须收到首个协议帧，整段 60 秒内必须完成；超时会终止子进程、关闭 fixture 并报错，不挂起；
- 验证：首个模型请求 `tools` 仅 `search_resources`、无 `reasoning_effort`/`reasoning`，包含学习 persona、profile 背景与“非新用户指令”声明；目录请求固定 GET、无 Referer/`userId`/`status`，响应只输出真实元数据与字符串 ID，不含 token/URL/存储路径/未审核或非法记录；公开投影中 raw reasoning 与可见假凭据均不出现，progress 仅为 `search/running` → `organize/done`；
- `shutdown` 退出 0 后，检查临时 home 下持久化日志 header `agentPreset: pezmax-study`；再启动第二个全新进程，同一隔离 home/workspace，**launch patch 把默认 preset 改为 `standard`**，调用 `session/resume` 后继续一轮 prompt，验证恢复的仍是 `pezmax-study`（模型请求工具列表与 persona 一致）、历史目录元数据仍在、先前持久化行逐行未变且只追加新行、事件 seq 连续；
- **显式科目 Skill 流**（真实进程，不是 mock 断言）：普通第一问工具只有 `search_resources`；发送 `/subject-manager 请新建一个科目：大学英语` 后，真实 DSH 产生 `source.kind='skill-invocation', name='subject-manager'` 注入，该回合模型工具为 `manage_subjects` + `search_resources`，模型 fixture 调用 `manage_subjects(create, 大学英语)`，固定 `GET/PUT /api/datum/assistant/profile` 在 loopback 保存成功且保留画像字段；再发普通问题，模型工具恢复为只有 `search_resources`；resume 后也仍只有只读目录工具。fixture 的 `profile.subjects` 最终为 `['高等数学','程序设计','大学英语']`。
- `PEZMAX_SMOKE_KEEP=1` 可保留临时目录供排查；默认成功后清理临时目录。脚本输出简明 JSON 摘要。

### 已验证环境与结果口径

原草稿曾在 `0.3.0-rc.2` 上通过同类冒烟。此后将兼容声明对齐到项目与当前安装，于 `0.3.0-rc.4`（宿主 Electron Node 模式）重新执行通过：model 请求 6 次（首次检索 2 次 + 显式 Skill 2 次 + 普通追问 1 次 + 恢复 1 次）；目录请求固定 `/api/datum/file/list` 与 `/api/datum/bookmark/list`；显式 Skill 回合工具为 `manage_subjects`/`search_resources`，两个普通回合及 resume 后都只有 `search_resources`；科目工具固定 GET/PUT profile 写入“大学英语”；两个进程退出码均为 0，resume 启动默认值为 `standard` 但恢复的 `agentPreset` 仍为 `pezmax-study`，先前行未改写。脚本不打印凭据，摘要也不包含凭据或假 token。具体命令与退出码以交付记录为准。

## 已知边界

- 未安装到任何现有用户 profile；只验证了隔离临时 `sdk-preset` profile 中的真实加载与运行；
- 仅验证了 loopback 假目录服务与假模型 token；未验证生产目录接口、真实登录态或真实模型供应商；
- 不支持全库 RAG、正文读取、OCR、出题、文档生成；目录检索只有上述筛选字段与固定端点；
- 原始 DSH 会话日志仍保存 reasoning/tool-call（宿主行为）；公共投影负责过滤脱敏，宿主必须使用该辅助函数而不是直接转发原始事件；
- 科目管理不是新的服务端事务/科目表：它复用 `profile.subjects` 和会话 `workspace`，前端/工具都按顺序调已有 PUT/PATCH；中途失败会出现部分完成并返回明确的 `subject_partial`。用户手工的拖拽排序/移动会话目前只在桌面端，尚无独立科目服务 API；
- 错误路径（页失败/401/超时/非法 JSON）由单元测试覆盖，真实进程冒烟只跑成功链路；
- 兼容声明为 `^0.3.0-rc.4`；上述真实进程结果来自 `0.3.0-rc.4`，其他版本未验证。
- 编写环境中的 Saiku skill 目录没有 `dsh-doc`，因此 DSH 事实来自产品 `app.asar` 内同版本源码与文档的直接读取；该 skill 的缺失本身是这次交付必须报告的背景。
