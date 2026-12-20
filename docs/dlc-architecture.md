# PezMax Librarian DLC 目标架构设计

> **历史/实验设计（2026-12-20）**：嵌入式 Librarian 已退出默认主线，默认桌面不显示入口、不初始化 DLC/Agent。当前架构是 PezMax 资料工具 + DSH 目录式 `exam-review` skill，见 [轻量复习架构](exam-review-architecture.md)。本页只保留为旧 lab 路径的设计与验收背景。

- 日期：2026-12-19
- 状态：**设计稿；当前暂停实现，等确认后再按本文改造。**
- 适用分支：`feat/dlc-center`（同步后端代码仍在 `feat/assistant-dlc`，两者的后端基线一致）。
- 本文覆盖此前 `docs/dlc-packages.md` 中“DLC 打开为独立 BrowserWindow”的部分；那部分只算原型，**以本文的嵌入式架构为准**。

---

## 1. 先澄清 What is What

| 名称 | 实际归属 | 现在的问题 | 目标 |
|---|---|---|---|
| 老“找资料助手 / 找试卷助手” | **raw PezMax 自带**，不是本轮 DLC | 一直出现在主页，容易让人以为它是新助手；有“我的知识库”、单对话流 | 从 raw 的可见入口和可达路由中移除；保留其源码仅作历史/样式参考，不参与 Librarian |
| 老的“我的知识库” | raw 自带助手的一部分 | 直接裸露在助手页右上角 | 不属于 Librarian，不在 Librarian 中显示；raw 也不应从主页暴露 |
| Librarian | **本次要做的 DLC 内容包** | 原型包暂时还叫“学习助手”，且原型用独立窗口打开 | 展示名统一为 **Librarian**；安装启用后在旧的助手位置以内嵌 workspace 进入 |
| DLC 中心 | raw 的通用管理界面 | 应在未安装时承担“发现/下载/安装/更新/卸载” | 保留为底部的应用商店图标，与 Librarian 入口分开 |
| Librarian 会话列表 | 同步服务 `sessions` | raw 老助手只有单线程/新对话，没有真正的会话列表 | 作为 Librarian 左侧第一级导航，来自 `/v1/study/sessions`，跨设备续接 |
| 本地 Agent / 模型槽 | raw 本机能力 | 原黑盒错误暴露用户；且 raw 自带助手在误导 | 继续复用同一本机模型槽、Python 无状态 worker 和 OS 加密槽；只作为 Librarian 的本机执行后端 |
| 云端同步服务 | `studysync` 最小 Go 服务 | — | 保持文件型，无 DB、无 DSH worker、无模型 key |

### 1.1 一句话产品语义

**raw 里默认没有 Librarian。用户在 DLC 中心下载并启用 Librarian 之后，原“找试卷助手”的同一位置出现 Librarian 入口；点它进入的是嵌在主页里的 Librarian workspace，而不是再弹出一个窗口。raw 的旧助手不再是可点击的默认助手，知识库也不再裸露。**

### 1.2 默认采用的三条硬决定

1. **未安装或未启用 DLC 时，助手位置不出现可点击的 Librarian 图标。** DLC 中心是唯一安装入口。禁用/卸载后图标消失、已打开的嵌入视图退出。这样不会出现“我还没安装就点进一个自称助手的东西”。
2. **Librarian 是展示名；DLC 内部 `id` 暂保留 `study-assistant`。** 好处：已安装的 `study-assistant` 状态可原地升级到 0.2.0，不必做旧包 id 迁移。DLC 目录、窗口标题、界面标题都显示 Librarian。
3. **复用旧助手的构图，不复用它的业务和知识库。** 复用其工作区充满主栏、顶栏浅色、消息卡片/输入区/主题变量等视觉语言；不加载旧 `KnowledgeWorkspace`，不读取旧单对话历史。会话列表改用同步会话。

---

## 2. 目标用户体验与生命周期

### 2.1 第一次打开 raw

- 左侧活动栏只显示 raw 的资源、电子书、书签、排行、上传等正常入口，以及底部通用的 **DLC 中心**（应用商店图标）和设置。
- 旧的机器人/找资料助手按钮不再出现；`?view=assistant` 也不再进入旧助手，最多当作普通默认视图处理。
- DLC 中心显示“Librarian（内部 id: study-assistant）”为未安装，说明、版本、大小、校验摘要和下载按钮。
- 用户登录后才通过平台 bearer 请求签名目录；未登录显示需要登录，不显示旧助手。

### 2.2 下载、启用、进入

1. 用户点 DLC 中心 → “下载并安装”。
2. 客户端在主进程完成：固定服务地址、签名目录校验、包大小/SHA-256/HTML 校验、原子写入本地、记录 `enabled=true`。
3. 安装完成并启用后，**原来助手所在的位置出现 Librarian 图标**（显示名和 tooltip 都是 Librarian，Book 图标）。
4. 点击 Librarian 图标，HomeWorkspace 将当前视图设为 `librarian`，在原来的 `assistant-workspace-host` 区域渲染内嵌 `LibrarianSlot`（iframe）。
5. 不再调用 `BrowserWindow` 打开 DLC，不出现“PezMax DLC · study-assistant”独立窗口。DLC 的 iframe 铺满原 workspace 区域，保留顶部窗口边框与主题。
6. 进入后立即可见左侧会话列表（同步会话）、当前会话消息、底部输入框；标题为 Librarian。

### 2.3 管理操作对当前视图的影响

| 操作 | 图标 | 已打开的嵌入视图 | 状态 |
|---|---|---|---|
| 安装并默认启用 | 出现在旧助手位置 | 不自动打开；用户点击 | `state.json` enabled=true |
| 停用 | 隐藏 | 立即关闭/卸载 iframe，并回退到 explorer 或保留的空 DLC 提示 | enabled=false，不影响数据 |
| 重新启用 | 重新出现 | 用户点击重新加载当前版本 | 恢复 |
| 更新（目录有更高版本） | 保持/重新出现 | 若正在打开，退出并在下次点击时加载新版本（或显式关闭重载） | enabled 保留，旧版本文件清理 |
| 卸载 | 隐藏 | 关闭 iframe 并清理视图 | 删除安装文件与状态 |
| 退出登录/切换账号 | 隐藏到下一账号状态 | 关闭嵌入视图，停止本机 Agent；不泄漏旧账号内容 | 同步/模型 scope 切换 |
| 更新失败 | 保持旧版本图标和旧版本 | 旧版本不被覆盖 | 旧 `installed` 记录不变 |

### 2.4 为什么不再是独立窗口

- 独立 `BrowserWindow` 是上一版为了验证“下载可执行内容”临时选的技术路径，不是产品形态。它割裂了工作区、主题、窗口边框和导航位置，也让用户误以为助手是独立应用。
- 在旧助手位置内嵌，既符合 raw 已有构图，也让“未安装不可见”和“停用即关闭”成为同一视图的自然行为。
- DLC 仍只提供前端内容；模型与 Agent 仍在本机，没有把后端塞进 DLC。

---

## 3. 总体架构

```text
┌──────────────────────────── raw PezMax 桌面（Electron）──────────────────────────┐
│  Renderer（Vue，隔离上下文）                                                      │
│  ┌───────────── HomeWorkspace ────────────────────────────────────────────────┐  │
│  │ ActivityBar                                                               │  │
│  │  - 资源/电子书/...                                                        │  │
│  │  - 若 Librarian DLC installed+enabled：Librarian 图标（旧助手位置）        │  │
│  │  - 底部 DLC 中心（应用商店图标）                                          │  │
│  │  ├─ 普通 views（explorer/ebook/bookmark/rank/upload）                     │  │
│  │  └─ LibrarianSlot（旧 assistant-workspace-host 的位置）                   │  │
│  │       └─ <iframe sandbox src="pezmax-dlc://study-assistant/index.html">  │  │
│  │            └─ Librarian UI（签名单文件，自包含 Vue/CSS/JS）               │  │
│  │                 ├─ 左侧同步会话列表                                       │  │
│  │                 ├─ 消息/Sources/附件                                      │  │
│  │                 ├─ 模型设置 / 记忆（通过受控宿主桥）                      │  │
│  │                 └─ postMessage RPC → LibrarianSlot 宿主                   │  │
│  └───────────────────────────────────────────────────────────────────────────┘  │
│  DlcCenter modal（仅管理，无助手业务）                                           │
└──────────────────────────────────────────────────────────────────────────────────┘
          │ contextBridge：window.electronAPI.dlc / assistant / 普通应用 API
          ▼
┌──────────────────────────── Electron 主进程 ─────────────────────────────────────┐
│  DLC Manager：签名验签、下载/校验/原子安装、state、enable/disable、uninstall、update │
│  DLC Protocol：pezmax-dlc:// 只读已安装 enabled 内容，限制 MIME/CSP               │
│  DLC Host Broker：把 iframe 的 allowlist RPC 转成现有主进程能力（仅主窗口经手）    │
│  Local Assistant Service：raw 既有本机模型槽、OS safeStorage、Python worker 生命周期│
│  登录态由平台 bearer 校验；固定服务/固定可信公钥；不把 bearer 交给 DLC              │
└──────────────────────────────────────────────────────────────────────────────────┘
          │ 固定平台域名 + 固定同步/DLC 域名
          ▼
┌────────────────────────── 云端最小后端（studysync Go）───────────────────────────┐
│  用户文件存储：memory.json/md、sessions JSON、artifacts bytes、Sources 元数据      │
│  会话回合协调：ready/running/queued/completed/start/finish/stop/takeover/会话版本  │
│  DLC 发布：GET /v1/dlc/catalog（签名信封）、GET /v1/dlc/packages/{id}/{version}    │
│  不运行模型、不运行 Agent/RAG/DSH、不存 key；无业务 PG 表                         │
└──────────────────────────────────────────────────────────────────────────────────┘
          ▲
          │ 本机 Python + LangGraph PezMax-Agent（worker stdio）
          │ OpenAI-compatible 模型直接连接；凭据只在主进程内存/OS 加密槽
┌────────────────────────── 设备本机 ─────────────────────────────────────────────┐
│  PezMax-Agent：catalog search、RAG、Sources 构造；模型 API Key 本机              │
│  模型设置/API Key：raw 现有 ptmj-assistant.json 加密槽 + 本次会话内存             │
└──────────────────────────────────────────────────────────────────────────────────┘
```

### 3.1 分层职责

1. **raw 应用壳（Renderer）**：导航、主题、DLC 中心、LibrarianSlot 容器、会话视图所在的内嵌区域。
2. **iframe 里的 Librarian UI**：真正的助手界面。它可以访问 `window.parent` 发 RPC，但没有 Node、Electron API、平台 token、模型 Key。
3. **主进程**：唯一可信边界；执行文件读写、签名校验、联网、模型 Key 解密、本地 worker。
4. **本地 Python Agent**：搜索目录/本地知识片段、调用模型、验证引用、返回 Sources；不接收平台 bearer 以外的云凭据。
5. **云端同步服务**：仅做文件/索引/协调和 DLC 发布；不随 DLC 请求执行任何模型推理。

---

## 4. DLC 是怎么实现的

### 4.1 包形态与发布

**当前阶段仍采用单个自包含 HTML 内容包。** 用 Vue 3 SFC 开发，Vite 编译 JS/CSS 后内联进一个 HTML；页面只通过宿主 RPC 工作，不包含外部 `<script src>`、`<link stylesheet>` 或直接 `fetch`。这个形态已经能覆盖当前 Librarian、便于签名和原子安装。

代码位置：`PezMax-Desktop/dlc/study-assistant/`
产物：`dist/study-assistant.html`（构建脚本自动生成，源文件和产物都提交）
构建脚本：`build.mjs`，可执行为单 HTML，保留自包含检查
测试：`test.mjs`（核心 helper、协议白名单、静态自包含），另有 jsdom 挂载冒烟

后续如需多文件/图标/字体，可升级为签名 zip 目录和 custom protocol 分发；不是当前必需项，不在本轮扩大。

### 4.2 签名目录与安装

```
GET /v1/dlc/catalog          → 原字节 catalog.json（Ed25519 签名信封）
GET /v1/dlc/packages/{id}/{version} → HTML 原字节
```

- 目录信封 `{keyId, signature, payload}`，`signature = Ed25519(payload UTF-8 bytes)`；raw 编译时固定可信公钥，目录中的 `keyId` 必须命中，否则整个目录不可信、全部拒绝。
- payload 里的包记录：`id,name,version,description,format:"html",size,sha256,minHostVersion,publishedAt`。**目标增加 `slot:"assistant.workspace"`**，告诉宿主该 DLC 内容属于老助手位置的内嵌 surface；未声明 slot 的 DLC 不会出现在助手入口。
- 下载后客户端验证：大小、SHA-256、HTML doctype/起始标签、主机版本；校验失败不写安装目录、不覆盖旧版本。
- 本地状态：`userData/dlc/state.json` 与 `installed/<id>/<version>.html`（原子临时文件+rename，用户权限）；每 id 一个当前版本。安装默认 `enabled=true`；更新保留 enabled 并删旧版本；卸载清理。
- 服务端只读：`STUDY_SYNC_DLC_DIR` 固定目录由发布工具写入；没有用户上传接口，没有私钥。发布签名在实验室离线完成，客户端只有公钥。

**本设计新增/变更的后端契约只有：** payload 增加 `slot`（可选字段）和 Librarian 的 0.2.0 包记录/HTML；`/v1/study/*` 同步 API 不变。Go 服务的文件读取、路径校验、认证和签名目录返回方式不变。发布动作是 `build → 计算 size/SHA → 生成 payload → 离线签名 → 写入 lab 发布目录`。

### 4.3 内嵌宿主不是独立窗口

当前成熟的 DLC Manager/签名安装逻辑继续保留，但**删除/停用** DLC 打开独立 BrowserWindow 的路径：

```text
旧原型（作废）：
  dlc:open → new BrowserWindow → preload/dlc.js → pezmax-dlc://... → window.dlcHost 直连主进程

目标（内嵌）：
  HomeWorkspace.activeView='librarian'
    → LibrarianSlot.vue（原 assistant-workspace-host 槽位）
    → <iframe sandbox="allow-scripts allow-same-origin" src="pezmax-dlc://study-assistant/index.html">
    → 子页面 postMessage({id, method, args})
    → 父页面校验 event.source === iframe.contentWindow + 随机 channel 握手 +方法白名单
    → 调 electronAPI.dlc.host*（主窗口 IPC）或既有 assistant IPC
    → 主进程继续持有 bearer / 模型 key / 文件访问
    → 结果回传子页面；失败返回固定错误码，不回传 token/密钥/上游原文
```

- 子 iframe：`sandbox="allow-scripts allow-same-origin"`。`allow-same-origin` **只赋予它自己的 custom 源**（如 `pezmax-dlc://study-assistant`），与父页 `file://` 不同源；它仍不能读父页 DOM/cookie/localStorage/Node/Electron。需要此项是因为 deviceId 的 localStorage 在没有 same-origin 的 sandbox 中会抛 SecurityError。不提供 `allow-top-navigation`、弹窗或下载导航。所有资源只从 `pezmax-dlc://<id>/` 固定内容来；CSP `default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; ... connect-src 'none'`。
- 父页面不直接把 token 传给 iframe。父页面持有登录上下文，使用现有 `electronAPI.dlc.host*` 主进程 IPC 加 token；模型 key 仍只在主进程 safeStorage/服务内存。
- 宿主 API 与 DLC 内容之间是一层薄的 RPC：`sync(method,path,body)` 仅 `/v1/study` 白名单，`assistant(action,payload)` 仅 `config|save|clear|run|cancel` 映射现有 `assistant-service`，`uploadAnswerArtifact`、`saveArtifact`、`openExternal(url)`、`openResource(node)`。DLC 页面没有网络直连。
- 关闭/禁用/卸载时：清空 iframe src、拆除 RPC、取消本机 Agent 的所有权，视图回退。刷新页面/重启重新从 state 读 enabled 状态；已安装且 enabled 的 Librarian 只在点击后加载，不自动恢复模态窗口。

### 4.4 复用旧构图的方式

- **复用**：原 `AssistantWorkspace` 在工作区占满主栏、顶栏与浅色主题、留白节奏、卡片/按钮风格，以及对源码高亮安全的渲染方式；DLC 的 CSS 参考这些布局，但作为 Librarian 自己的页面样式实现，不 import raw 的旧组件/业务/store。
- **新增**：左侧会话列表（当前原型已有），顶部当前会话名/同步时间，右侧模型设置与记忆；消息/推理状态/输入区沿用旧构图的美感。
- **不继承**：旧 `KnowledgeWorkspace` 和“我的知识库”按钮；旧单会话内存历史；旧 raw 助手路由 `view=assistant`；旧文案“找资料助手/找试卷助手”。

### 4.5 会话列表与知识库

**会话列表**：

- 左侧列表来自 `/v1/study/sessions` 的 `SessionSummary[]`：title、updatedAt、activeTurn.state。
- 选择后 GET 完整会话 `messages/turns/sources/attachments`；当前运行回合状态、最后同步时间、错误以服务端为准。
- “新建会话”创建 `POST /v1/study/sessions` 空会话；列表始终可见，而不是只有一个“新对话”按钮。旧 raw 助手没有这个数据模型，所以它没有会话列表，这不是正常的目标行为。

**知识库**：

- Librarian 的默认页面**不显示**“我的知识库/本地知识库”管理入口，也不显示 raw 的旧知识库按钮。
- raw 旧助手被从导航和路由中移除（或仅保留代码、不打包可达入口），因此旧知识库不再裸露。
- 若将来要恢复本机 RAG/知识库，应作为一个明确的高级设置/独立 DLC 或显式按钮来启用，不能默认抢占 Librarian 的主界面；当前架构不把它作为默认功能。
- 同步服务只存 Sources 元数据与附件，不存知识库文档/索引；知识库仍然是本机模块的概念，不在云端。

---

## 5. 会话、执行与 Sources 的内部流程

1. **发送**：Librarian iframe 发 `sync POST /v1/study/sessions/{sid}/turns`，body `{requestId,deviceId,text}`。requestId 客户端生成、同步与本机 Agent 共用；deviceId 为安装/窗口级稳定 ID（页面 localStorage 存）。
2. **回合协调**：云端按单会话单活动回合：无 active 则本设备 `ready`；已有 active 则 `queued`。返回 202。不是云端模型执行。
3. **本机执行**：父页面监测当前会话；若 activeTurn 的 originDeviceId === 本窗口 deviceId 且 ready，`POST .../start` → `assistant run` → 本机 Python worker。其他设备 active 时显示等待，不必占用本机模型。
4. **记忆**：run 前读 `/v1/study/memory/context`。enabled=true 才把 markdown 摘要拼入本机 prompt（有截断上限），不写回 user message；enabled=false 时只得到 `{enabled:false,revision}`，不注入、不发送自动 remember。手动记忆编辑走 `PUT /memory`。
5. **模型与工具**：provider 来自 raw 模型槽（OS 加密/内存）；本地 Agent 的目录检索将本轮真实资源返回为 `resources/sources`。模型不能编链接；Sources 只由真实检索/已验证引用产生，客户端校验 URL 形态；web 通过主进程 `shell.openExternal`，平台资源通过 raw 现有资源打开流程。
6. **完成**：成功则上传可选回答 `.md` 附件（主进程 multipart），`POST finish` completed：text、sources、attachments id。失败/停止不写助手消息。接管/停止由旧 generation 校验拒绝迟到 finish，写入新回合。
7. **展示**：界面以 GET 会话为准重绘；显示最后同步时间，不把“没更新”当完成。Sources 在消息后部确定性展示；无来源不硬加。
8. **状态边界**：当前前端原型不会自动 remember（只做手动记忆编辑），回答附件是自动 `.md`，不是 Agent 生成 PDF/DOCX；这些是已知实现边界，不冒充已完成。

---

## 6. 后端要改什么（精确清单）

### 6.1 已有且继续沿用

- `PezMax-Agent/studysync` 文件存储：
  - `GET/PUT /v1/study/memory`，`GET /memory/context`、`/memory.md`、`PUT /memory/enabled`、`POST /memory/remember`
  - `GET/POST /v1/study/sessions`，`GET /sessions/{sid}`，turns/start/finish/stop/takeover/versions
  - `POST /v1/study/artifacts`、`GET /artifacts/{id}`
  - 用户按 issuer+subject 哈希隔离，JSON/Markdown/附件分目录，无数据库
- DLC 发布接口：`GET /v1/dlc/catalog`、`GET /v1/dlc/packages/{id}/{version}`。已实现并接受认证，固定只读 `STUDY_SYNC_DLC_DIR`，无上传；8 MiB 包上限，no-store，sha header。当前镜像 `pezmax-studysync:lab-dlc-...` 已部署。
- 云端不接收模型 key，不执行 Agent/RAG/Web Search/DSH；不创建业务 PG 表和账号映射表。不要回到旧 `assistantd`。

### 6.2 目标新增/变更（小）

1. **DLC 目录 payload schema 增 field**：`slot`（例如 `assistant.workspace`），用来把已安装启用的包绑定到旧助手位置的内嵌 surface。payload `schema` 可保持 1（客户端校验未知字段或可选 `slot`），也可升 2；建议**向后兼容、可选字段**：`slot?: "assistant.workspace"`，旧 0.1.0 条目仍能解析但不挂助手入口。
2. **发布 Librarian 0.2.0 新包**：`id=study-assistant`，`name=Librarian`，新 HTML（单文件），更新 version、size、sha、publishedAt、slot。签名目录重新签发，新版本仅增加 content，不改同步 API。
3. **Go 端不新增模型/内存/路由**。如要严格校验 slot 仅服务端可以透传；服务端目前不验签，客户端是信任根，payload 签名已由客户端验证。
4. **raw 侧**修改 DLC manager 的 open 行为为嵌入式挂载；删除 standalone BrowserWindow code；DLC Center 的管理接口继续使用本地安装状态。
5. 其他后端可后续演进：DLC 权限/灰度、多包 surface 互斥、发布脚本；不影响当前文件接口。单副本本地盘仍为当前同步后端限制。

### 6.3 本地 Agent 要改的部分

- **不再让 raw 内置旧助手/旧知识库成为默认可见功能。** 复用本机 `assistant-service`、模型槽、OS 加密和 worker 作为 Librarian 的执行后端即可。
- 已修复的实际故障：Windows 的 `NO_PROXY` 含 `::1,[::1]` 时 httpx 初始化失败。`PezMax-Agent` 已加 IPv6 NO_PROXY 清洗（保留有效代理），回归测试通过。它是环境适配，不是模型 key 的问题。
- 本机执行能力沿用：`test` 连接测试、search（平台目录）、upload/reading（如将来暴露）。Librarian 当前只暴露 `run/ config/ save/ clear/ cancel`；不暴露 raw 的 `knowledge` 管理（知识库不裸露）。
- 将来本地 RAG 若要进入 Librarian，需要新增明确、可绑定的本机知识库能力与设置界面，不能直接拿旧 `KnowledgeWorkspace` 当默认页面。

---

## 7. 安全与边界

- 签名只信任 raw 编译时固定的 Ed25519 公钥；服务端无签名私钥、不提供上传写入。下载内容验证 `sha256/size/format/minHostVersion` 后才安装。
- DLC 页面在 iframe，**没有** `window.electronAPI`、Node、cookie、父页 DOM；只能 RPC。
- bearer 留在父页面/主进程上下文；模型 API Key 留在 raw OS 加密槽/内存/主进程 worker payload；不进入 DLC 存储、同步 JSON、URL、日志或 `/v1/dlc` 内容。
- 父页面 RPC 只放行文档列出的 `/v1/study` 方法与助手动作；拒绝绝对 URL、任意 host、任意 IPC。平台资源 URL/Web 链接都过校验，外部打开只走 `shell.openExternal`，附件保存只走原生对话框。
- 旧 assistant 不再可达，不会因为“找资料/知识库”误把用户数据或广泛工具暴露。
- 关闭 DLC/退出登录要主动关闭 iframe 和取消本机 Agent 权限；卸载删除本地文件；更新断点失败不覆盖旧版本。
- DLC 是前端内容（受签名信任），不获得 shell/文件系统写入能力；云端不执行它。

---

## 8. 与当前代码/原型的关系（诚实边界）

**当前已做（可以保留复用的部分）**

- 最小同步后端与 DLC `/v1/dlc/*` 接口、签名目录部署、DLC 版本校验/原子安装/更新/启停/卸载的纯逻辑与测试。
- 本机 Agent 模型槽/OS safeStorage、Python worker、`NO_PROXY` 修复、Sources 数据构造。
- Librarian 单 HTML 原型界面：会话列表、消息、Sources、附件、模型设置、手动记忆、DLC host RPC adapter。其测试和下载打开链已在之前的 Electron 试验中跑通。

**当前原型的错误方向（要改）**

- 把 DLC 打开为独立 `BrowserWindow` 的路径、`src/preload/dlc.js` 的独立窗口宿主；目标必须改为 iframe 内嵌 + 父页面 RPC。
- raw 原来的 `AssistantWorkspace` 在主页一直可点，展示“找资料助手”和“我的知识库”；这属于 raw 自带，不是 DLC。要让它在 raw 中不可见/不可达，或严格降级为历史代码。
- 当前原型 DLC 0.1.0 仍叫学习助手；目标改名为 Librarian；需要 0.2.0 重新构建、签名、发布。
- 目前用户目录可能已安装 0.1.0。目标验证应先保留旧版本测试“更新到 Librarian”，或为全新 raw 用户目录重新测试“未安装→安装→内嵌”。

**工作树当前状态**

- 本轮已修复 NO_PROXY（`feat/assistant-dlc 2e13bf3`、`feat/dlc-center cb45396`）。
- 之前针对问题的临时改动（隐藏旧助手入口、动态 Librarian 入口、改名为 Librarian、DLC 常量/版本雏形）仍在 `feat/dlc-center` 工作区未提交；它们**不是最终实现**，以本文的 iframe 内嵌与生命周期为准，别当作已交付。
- 当前仍在运行的临时版还是旧原型包/旧独立窗口逻辑，未重新编译；用户看到的仍是待改造状态。
- 没有 push、没有合并 main；没有生产部署或生产凭据。

---

## 9. 下一阶段实现顺序与验收

1. **raw 壳**：移除旧 assistant 的 ActivityBar 按钮、home view 路由、知识库入口；DLC Center 保留。
2. **DLC Manager 动态入口**：读取本地 enabled+installed+slot 状态；只在旧助手位置显示 Librarian（Book 图标/文字一致）；禁用/卸载立即隐藏并退出视图；重启持久化。
3. **内嵌宿主**：新增 `LibrarianSlot`（原 assistant-workspace-host 位置，不新建窗口）；`pezmax-dlc://` iframe；postMessage 握手校验 + allowlist 宿主桥；CSP/sandbox；确保原 `window.dlcHost` 页面适配到父页面 RPC。
4. **Librarian 0.2.0**：显示名/标题/README/目录 name 全部 Librarian；左侧会话列表默认可见；去掉任何“我的知识库”入口；复用旧工作区构图；构建单 HTML 并跑静态/jsdom 测试。
5. **后端发布**：目录增加 slot 字段（可选兼容）；签并发布 0.2.0；已有 `/v1/study/*` 不改。
6. **验证**：全新 raw 用户数据无旧助手入口；DLC 未安装不可进入；DLC 中心可下载；安装启用后 Librarian 出现在原位置；点击是同一页内嵌、非新窗口；会话列表、Sources、附件、模型设置、NO_PROXY 连接测试通过；停用/卸载图标消失/视图关闭；更新保留 enabled；不暴露“知识库”；真实模型为人工验收，自动化不替代。

### 需要你确认的产品选择

- **入口时机**：我建议未安装/未启用时完全隐藏 Librarian 图标；DLC 中心是唯一入口。若你想保留一个带“需安装 DLC”状态的入口，也可，但需要再设计样式。
- **名称**：展示名 Librarian，内部包 id 暂保留 `study-assistant`；若你想内部 id 也改 `librarian`，需迁移旧安装状态并重签目录，我会按你的选择改。
- **知识库**：我建议 Librarian 完全不显示，也不在 raw 暴露旧知识库；未来若保留本地 RAG，单独作为显式高级功能/DLC 设计。
- **旧助手**：从 raw 可见路径撤下，保留源码仅作历史与布局参考（不运行）。
