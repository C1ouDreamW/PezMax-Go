# 轻量复习架构：PezMax 工具 + DSH 目录式 Skill

- 日期：2026-12-20
- 状态：**已落地到 `feat/dlc-center`（PR #25）；默认收起内嵌 Librarian，启用 `PezMax-CLI` 与 `skills/exam-review`。**
- 关联：[学习助手交付进度](dlc-progress.md)（保留为昨日内嵌方案的历史与实现记录）、[PezMax CLI](../PezMax-CLI/README.md)、[exam-review skill](../skills/exam-review/SKILL.md)。

## 1. 结论

PezMax 只负责它独有的资源：资料目录、鉴权、搜索、浏览和下载。DSH 负责 Agent 本身：模型、工具、文件、会话、子 Agent 和权限。两者通过一个小的只读 `pezmax` CLI 相接；复习方法、证据规则和输出模板放在 DSH 的 `exam-review` skill 里，持久上下文放在用户自己的复习目录里。

以前把 PezMax-Agent 和桌面合为一个“带学习助手的应用”，确实能演示，但代价是 PezMax 又要维护一套通用 Agent 运行时：会话、记忆、模型槽、工具调度、产物同步、RAG、文档 skill、DLC 宿主桥。轻用户只找卷子用不到它们；重用户要混合老师文件、同学笔记、截图和平台试题时，又更需要 DSH 的文件系统与通用工具。新的边界不是“把旧助手原样搬进 skill”，而是**把 Agent 从 PezMax 移出去**。

```text
PezMax 平台 API
  ├─ PezMax 桌面：资料浏览 / 搜索 / 预览 / 下载
  └─ pezmax CLI（很小的只读工具面）
        │  search / show / download / auth + 本地 workspace 清单
        ▼
DSH 会话（shell、文件读写、模型、子 Agent、会话）
  └─ exam-review skill（怎么查、怎么读、怎么计数、怎么写）
        ▼
用户复习目录
  materials/  ← 老师发的、别人发的、PezMax 下载的
  derived/    ← 可重建的提取文本
  output/     ← 分析报告、预测与模拟卷
  .exam-review/manifest.json ← 来源、哈希、重复组
```

## 2. 所有权切分

| 层 | 拥有 | 不拥有 |
|---|---|---|
| PezMax 后端/桌面 | 资料、权限、目录搜索、下载记录、普通资源 UI | 通用会话、长期记忆、Embedding、模型 Key、工具调度 |
| `pezmax` CLI | 固定目录接口的只读工具；带哈希与去重的本地工作区清单；平台会话的最小登录命令 | 提示词、分析判断、模型调用、上传/管理接口、任意 URL |
| `exam-review` skill | 查询策略、证据口径、输出模板和与用户交互的工作流 | 新权限或新网络能力；它只是一个指令/资源包 |
| DSH | Agent 循环、模型、文件/命令工具、会话、子 Agent | PezMax 的平台数据与资源索引 |
| 用户目录 | 原材料、提取缓存、报告、来源清单；跨工具、离线可读 | 不变成平台数据库，不隐式上传 |

一句话：**一个能力只有一个所有者。** PezMax 不再拥有 Agent，DSH 不重新实现题库，skill 不偷偷成为工具，目录不成为第二套同步服务。

## 3. 工具契约：`PezMax-CLI`

`PezMax-CLI/` 是独立 Go module，默认没有模型或 SDK 依赖（只用标准库与 `x/term` 隐藏终端密码输入）。同一模块同时提供网络检索和本地工作区命令，目的是让 DSH 侧只需要一个 `pezmax` 可执行文件，不必为 skill 再装一个 Python 运行时；本地命令从不联网。

| 命令 | 作用 | 是否联网 |
|---|---|---|
| `auth login` / `auth status` / `auth logout` | 用户终端登录，保存/检查 PezMax 会话；不打印令牌 | 是（`login` 是交互命令） |
| `search [关键词...]` | 固定 `/datum/file/list` 查询，筛选科目、学校、年份、类型、分页 | 是，公开只读，不带令牌 |
| `show file-<id>` | 固定 `/datum/file/<id>` 元数据，校验返回 id 一致 | 是，公开只读 |
| `download file-<id> --out <目录>` | 固定 `/datum/download/file?fileId=`，带会话流式下载 | 是，需要登录 |
| `workspace init <目录>` | 创建工作区骨架与空清单，不移动已有文件 | 否 |
| `workspace inventory <目录>` | 遍历材料、SHA-256、类型统计、重复组、限制输出 | 否 |

约束与实现要点：

- 所有数据命令输出 JSON。错误写 stderr 且带稳定 `code`（`AUTH_REQUIRED`、`AUTH_EXPIRED`、`DEST_EXISTS`、`INVALID_ARGUMENT` 等）；不输出原始异常/响应体。
- 只允许固定 HTTP 方法和固定路径，拒绝任意 URL、重定向、带凭据/查询/片段的 base URL。搜索不发送会话；`download` 和 `auth status` 才发送 `Authorization: Bearer`；令牌不进入 stdout/stderr/manifest。
- `search` 只投影安全字段（`resourceId`、标题、科目、学校、年份、类型、格式、大小），不返回 `fileUrl`、上传者、审核字段。`show` 同理。下载前用公开元数据确定标题和扩展名，文件名固定为 `file-<id>-<清理后标题>.<格式>`，因此可从清单还原来源，也防路径穿越。
- 下载先写同目录临时文件，核对 `Content-Length` 与 2 GiB 上限，记录 SHA-256，再重命名；内容相同的重复下载返回 `alreadyPresent: true`，同名不同内容拒绝覆盖，需要显式 `--force`。下载仍走平台的受认证下载接口，平台记录下载行为。
- 认证配置只保存 base URL、opaque session token、过期时间；默认在系统用户配置目录的 `pezmax/config.json`（0600 权限，`PEZMAX_CONFIG` 可覆盖）。环境变量可覆盖地址/令牌。没有 provider API key、没有嵌入模型设置。
- 登录是交互式的：取验证码图片保存到临时目录并提示路径，用终端隐藏密码；`auth login` 不应由 Agent 自动调用。缺登录时 skill 只提示用户自己运行。

**为什么先做 CLI 而不是 MCP/DSH 专用插件？** DSH 的 skill 是与宿主无关的指令资源；让模型通过已有 shell 工具调用一个可读、可测试的正式 CLI，安装面最小。核心客户端以后可以包成 MCP server 或 DSH 工具插件，但当前没有第二个消费者，提前写协议服务器只会增加维护面。`PezMax-Agent/dsh` 的 catalog-only 专用 preset 也不作为这条路线的底座：它禁 shell/文件工具，与“分析本地目录”的产品目标相反。新路线直接使用普通 DSH 会话 + skill。

## 4. Skill 与目录

`skills/exam-review/` 是标准的 DSH 目录 skill（`SKILL.md` + `references/`）。安装时把整个目录放到项目根的 `.dsh/skills/` 或用户级 `~/.dsh/skills/` 的扫描根下；无需改宿主代码、无需 DSH preset、无需插件。前置只是会话允许 shell 和文件读写——skill 本身不授予权限。

- `SKILL.md` 保持短流程：先区分“快速找卷（不建目录）”和“目录深析”，再按 工作区 → 盘点 → 必要时下载 → 阅读 → 证据分析 → 校验交付 推进；详细策略、口径和模板放 `references/` 按需加载。
- `references/search-playbook.md`：查询怎么拆、什么时候放宽条件、`total`/`hasMore` 怎么叙述、怎么从候选到下载；明确不能把搜索元数据当已读证据。
- `references/evidence-rubric.md`：来源分层、按份去重、样本量/可读性/缺口、强中弱启发式标签、观察/推断/生成分开；“必考”“内部押题”措辞不允许。
- `references/output-templates.md`：`01-coverage.md`、`02-high-frequency.md`、`03-forecast.md`、`04-mock-exam.md` 的骨架与自检。模拟卷标题、首段和文件必须标明“生成内容，不是真题”；用户只要高频时不强行生成模拟卷。
- 目录约定已写进 SKILL：`materials/` 放用户原文件（PezMax 下载在 `materials/pezmax/`），`derived/` 放可重建的提取文本，`output/` 放结果，`.exam-review/manifest.json` 放来源清单。`workspace init` 不会搬动已有文件；`inventory` 只写清单，不删除重复文件。
- 目录是持久上下文的来源：每份材料有相对路径、大小、类型、SHA-256；`file-<id>-` 前缀识别出 PezMax 来源和 `resourceId`。聊天可以丢弃，重跑可以从目录和清单恢复。**本地材料不被上传到 PezMax，PezMax 也不替它建索引。**

## 5. 已做的默认路径收口

为了把主线切到轻路线，同时保留昨天的可回看实现：

- 桌面 renderer 新增构建开关 `VITE_LEGACY_LIBRARIAN`，**默认未设置即关闭**。关闭时：不显示 Librarian 图标、不显示“DLC 中心（实验）”、不请求/初始化 DLC 或 Agent；即使 URL 带 `view=librarian` 也不会挂载内嵌工作区。`ActivityBar` 只在显式开关为 `1` 时渲染这两个入口。
- 旧的 DLC/Librarian 组件、DLC center、主进程 DLC/assistant IPC、Python Agent 和 study-sync 代码**没有一次性删除**：它们不在默认入口和默认调用链里，保留为实验/归档代码。这样避免在一个 PR 中强行回滚大量已验证组件；后续确认无复用价值时再按模块移除。**不要继续在旧 DLC/助手路径上叠新功能。**
- 可复用的 catalog 搜索/鉴权、资源元数据、桌面打开与下载流程仍在原处；CLI 是它们的独立、面向 Agent 的最小工具面，不复用模型编排、会话或记忆层。
- 同步测试：`home-cache.test.mjs` 从“助手卡片/旧导航”用例改为“默认退役、旧 librarian 路由不挂载、资料标签仍可用”；这些用例曾因 `@/api/dlc` 静态导入未 mock 而在 CI 失败，现在由默认开关路径避免（懒加载/不调用），同时测试有明确断言。

重新构建旧 lab 路径时可在构建环境设置 `VITE_LEGACY_LIBRARIAN=1`；它不是默认产品路径。旧 `docs/dlc-*` 与 `study-assistant-skills.md` 仍记录昨日实现，见其顶部说明。

## 6. 验证与边界

- `PezMax-CLI`：`go test ./... -count=1` 覆盖筛选/分页、字段隐私、参数边界、固定路径与重定向拒绝、令牌不外泄、登录配置、下载幂等/覆盖保护、文件名清理、工作区清单/重复组/skill 包装；测试使用本地 `httptest` 假服务，不访问真实平台。
- Desktop：`node --experimental-vm-modules --test tests/home-cache.test.mjs` 覆盖默认退役与目录浏览回归；完整 `npm run test:system` 见 PR 检查。
- 未验证：真实 PezMax 服务上的验证码登录、下载与公开搜索（需要可访问的服务和测试账号）；在真实 DSH profile 中安装后的模型端到端表现；真实终端中的验证码图片查看/密码隐藏输入，以及 Windows 以外平台的终端体验（代码路径是跨平台的，但未逐平台实测）。
- 旧内嵌路径仍保留为实验代码与老文档；本 PR 不清理服务端 `studysync`、旧 DLC 发布/资产与 Python Agent 历史模块，也不声称生产环境已改动。它们是下一步按“确认无复用再删除”处理的清理项，不属于默认轻路线的依赖。
