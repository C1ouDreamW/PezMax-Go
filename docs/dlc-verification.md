# DLC 内容包与 raw 桌面验收记录（2026-12-19）

状态：**raw 桌面 + 通用 DLC 中心 + 可下载 `study-assistant` 内容包已编译，并在本机 Electron 验证下载/验签/安装/启停/打开/卸载链路**。真实登录、模型 Key、模型回答与人工 UI 验收由用户本人进行；本轮未自动化真实 LLM 调用。

## 代码与验证

- `PezMax-Agent/studysync/dlc.go`：认证只读 `GET /v1/dlc/catalog`、`GET /v1/dlc/packages/{id}/{version}`；`STUDY_SYNC_DLC_DIR` 为空/文件缺失返回 503/404，严格校验后再定位固定发布目录，响应 no-store。Go 测试、vet 与 identity 回归通过。
- `PezMax-Desktop/src/main/main-utils/dlc-service.mjs`：固定服务/可信公钥、Ed25519 验签、payload严格校验、大小/SHA/HTML校验、原子安装、状态持久化、更新保留 enabled/失败不覆盖、启停/卸载。`tests/dlc-service.test.mjs` 5 项通过。
- `dlc-ipc.mjs`/`src/preload/dlc.js`：独立 `pezmax-dlc://` 协议窗口、sandbox、无 Node/`electronAPI` 暴露、固定 /v1/study 白名单与宿主桥；模型配置与同名本机 Agent 槽、回答 Markdown 附件 multipart 桥与保存对话框；不打印 token/key。
- `DlcCenter.vue` + ActivityBar/home 接入：raw 桌面新增底部 DLC 中心按钮，列出来源包及安装/更新/启用/停用/卸载/打开管理。`PezMax-Desktop/dlc/study-assistant` 为自包含 Vue 界面包：102,293 字节单 HTML，经 Vite 编译与内联；7 项 helper/静态测试通过，并用 jsdom 模拟 `dlcHost` 实测挂载与“新建会话”渲染。它只通过 `window.dlcHost` 交互，没有直接 fetch、token 存储或 API Key 持久化。
- raw 既有 assistant-service/boundary 回归（共 15 项含新 DLC 测试）通过；raw 桌面 `electron-vite build --mode dlc-lab` 通过。

## ARCH 实测

- 镜像 `pezmax-studysync:lab-dlc-40641d4` 从 `40641d4` 构建部署；DLC 发布目录以只读挂载到容器的 `STUDY_SYNC_DLC_DIR=/var/lib/studysync/dlc`。签名私钥只在 `/home/rain/pezmax-lab/dlc-private`（目录700、未挂载、未打印），客户端只有公钥 `lab-2026`。
- 发布签名目录 + `study-assistant` 0.1.0 HTML，包 SHA-256 `48ab8bb85dbe2fde2967d12231faabdb085f72cee4bc4fd8d11bd2d74bfedda2`、102,293 bytes。真实实验账号 bearer 请求目录 200、Ed25519 通过；包 200 且大小/SHA 与目录一致；无 token 401、缺版本 404、traversal 400。
- 真实签名目录又由桌面客户端同一 Node 验签函数验证通过（不是只在测试密钥下通过）。
- 本机 Electron 临时版以独立 `--user-data-dir` 启动，渲染器登录页加载无未捕获异常。通过 Electron 真实 IPC 实测：列表签名目录 → 下载安装（enabled=true）→ 停用 → 启用 → 打开 `pezmax-dlc://study-assistant/index.html`：DLC 窗口只有 `window.dlcHost`、无 `window.electronAPI`，宿主 context/同步 GET/模型 config 均成功且响应不含 bearer；`uploadAnswerArtifact` multipart 桥创建了 73 字节的 `art_` 附件。最后卸载并确认恢复未安装状态，DLC 窗口随卸载关闭。
- 本地验收用 SSH 隧道把 ARCH 的 9033/39045 映射到 `127.0.0.1:19033/19045`；构建时固定该目标与公钥，用户无需手配地址。隧道不写 token/密码到应用。

## 人工测试与边界

- 用户入口：`lab-e2e/PezMax-DLC-Test/start-dlc-lab.cmd` 和同目录 README。应保持隧道任务存活；先登录，再打开左侧底部 DLC 中心下载安装学习助手并打开。
- 自动记忆 remember 未接到本版 DLC 本机 Agent；后台接口已存在，界面只提供手动编辑/启停记忆。DLC run 复用 raw 的本机 `search` Agent（目录检索+模型）；raw 的独立本地知识库/RAG 界面未并入这个 DLC。
- 回答附件是由回答文本自动生成的 `.md`，不是 Agent 生成 PDF/DOCX。真实高数考卷不在实验室目录，Sources 仅在该轮直接返回实际来源时显示；Web 搜索工具是否存在取决于本机 Agent，本版不新增 Web 搜索。
- 更新路径由 Node 测试用合成新版本验证；线上只发布 0.1.0，人工 UI 可测安装/启停/卸载/打开。真实模型回答、模型连接测试、保存对话框与用户界面需用户亲自验收；本轮不宣称它们已真实手工通过。

## 内嵌 Librarian 更新（2026-12-19 后续）

- 独立 BrowserWindow 原型已被内嵌方案取代：删除 `src/preload/dlc.js`，DLC 不再创建窗口；`LibrarianSlot.vue` 在旧 `assistant-workspace-host` 位置挂载 sandbox iframe，父页用随机 channel + `event.source` 校验，经 `dlc:bridge` 主窗口 IPC 调用同步、本机 Agent、附件、外部链接/资源打开。iframe 无 `window.electronAPI`/旧 `window.dlcHost`。
- `dlc-service` 校验并持久化可选的 `slot:"assistant.workspace"`；`/v1/dlc/catalog` 发布 Librarian 0.2.0（103,765 bytes，SHA-256 `44b610171b32d7161abd193e65f1e7720f6292a4010a6bc01e84e80ff58adc6c`）。raw 左侧 Librarian 图标仅由本地 installed+enabled+slot 状态决定；raw 旧“找资料助手”入口、`view=assistant` 路由及“我的知识库”不再可达。
- Electron 实测：新构建重启后，在已安装 0.1.0 且 enabled 的旧状态上由渲染器 main->catalog 识别 updateAvailable；更新到 0.2.0 后记录带 `slot`。重载后左侧 `/Librarian` 按钮出现，点击后同一主 page 变为 `view=librarian`，出现**唯一** `iframe` target `pezmax-dlc://study-assistant/index.html`（没有独立 DLC page target），`.ide-main-content-wrapper` 隐藏；iframe 标题为 `Librarian · PezMax DLC`，实际渲染同步会话列表；iframe 内无 `window.electronAPI`、无 legacy host、`window.parent !== window`。
- 首次 iframe 在 `sandbox="allow-scripts"` 下访问 localStorage 抛 SecurityError（deviceId 持久化），已改为 `allow-scripts allow-same-origin`；独立 custom 源仍与父页 file:// 不同源。重载后页面实际渲染，父页 RPC 能读到会话列表。
- 模块化验证：停止启用 `study-assistant` 并强制重载后，主页 Librarian 图标与 iframe 都消失，路由回到 explorer；重新启用后图标恢复，点击再次在 iframe 内打开。原 no_proxy 连接测试修复也已在真实应用中返回“连接成功”。
- 仍由用户人工验收：真实模型在 Librarian 内发送并完成一个回合、Sources 点击和保存附件；自动 remember/真实 PDF 等边界与上节相同。

## Librarian 0.2.2：流式、Markdown/LaTeX、本机 RAG 优先（2026-12-19 后续）

- 发布签名包 `study-assistant 0.2.2`：1,937,352 bytes，SHA-256 `31a8a870a64b5f14471b1679c6b0b37d0cd3b83dfdb769be99e515861c1a25ea`，包含 KaTeX 0.16.22 与内联字体。iframe CSP 新增 `font-src data:`（原 `default-src 'none'` 会拦截 KaTeX 字体）；仍无网络源、`connect-src 'none'`。
- 实测主窗口更新 0.2.1 -> 0.2.2，唯一主 page + 唯一 `pezmax-dlc://study-assistant/index.html` iframe，无独立 DLC 窗口。iframe 内 `window.electronAPI` / `window.dlcHost` 不存在。UI 去掉了“你/助”头像、旧“本版仅手动管理记忆”和常驻侧栏；汉堡按钮收起时侧栏宽 1px、展开 264px。新会话欢迎区显示“晚上好，lab_a_f26b09ee / 今天想学点什么？”与 3 个建议；composer 改为大圆角卡片（实测高约 112px）。
- 自动标题：点“新会话”只在本地进入新草稿，不创建空会话；首条请求通过 `titleFromRequest` 生成标题并随 `POST /v1/study/sessions` 保存。真实 UI 发送后标题与侧栏第一项为新问题的简洁标题。注意：Go 端尚不会对旧版本已经存在的“新的学习会话”空会话补写标题。
- 本机 RAG 优先已真实验收：在实验 profile 的本机 SQLite 只写入合成《离散数学期末预测卷复习笔记（本机合成）》。提问“欧拉回路存在的充要条件是什么？请根据我的本机复习笔记回答。”时，状态依次为优先检索本机资料(1份) -> 检索文档片段 -> 基于本机资料生成并核对引用；**没有进入平台目录助手**。最终答案引用本机资料，Sources 显示 `本机资料 · 第 1 段`，点击读取缓存的已核验片段；自动生成 `.md` 附件（243 B）。本机资料弹窗显示 1 份文档。若本机无匹配片段或已核验引用为空，则回退原有目录助手；无本机文档时不发本机 RAG 模型请求。
- Markdown/LaTeX 已真实验收：模型最终回答 DOM 渲染出 3 行 Markdown 表格、2 个 KaTeX 节点（其中 1 个独立公式）和 1 个代码块；`marked` 后 DOMPurify 清洗、代码先隔离不解析数学、KaTeX `trust:false`、Markdown 链接经主进程 `openExternal` 打开。
- SSE 已真实验收：`ChatCompletionsModel` 在 `on_text` 存在时对所有模型轮发 `stream:true`；解析真实上游 `data:` 增量并立即发 `{delta}`，工具调用按分片组装 `tool_calls`，缺 `[DONE]`/截断/非法分片拒绝；跨 chunk 的 API Key 替换后不泄漏。修改 `provider.py`/`graph.py` 后 Python 流测试 4 项、graph 5 项、CLI CLI round-trip 3 项通过并重建冻结 Agent。Electron 仍走 raw bridge (`dlc:assistant-progress` → iframe `progress` → `subscribeProgress`)，真实目录回答 DOM 在生成阶段观察到流式长度 104→118→140，结束后呈现最终 Markdown/LaTeX，无重复/伪造块。
- 说明：本机 RAG 的模型输出是带精确引用的 JSON，必须完整生成并通过 `inspect_knowledge` 后才返回；当前只对最终文本核验后渲染并同步，不把未核验的原始 JSON 流到界面。平台目录路径和普通文本回答已真实 SSE 流式。
- 测试：DLC 包 8 项通过（含标题与 self-contained/no-network/KaTeX 标记）；主进程 knowledge/assistant/dlc 22 项通过；Python 上述 12 项通过。仍未宣称：真实自动 remember、PDF/DOCX 自动生成、旧“新的学习会话”历史回填标题，以及 Saiku worker 成功（本机模型网关 503/过期导致工人 0 改动，最终由 lead 直接实现）。
