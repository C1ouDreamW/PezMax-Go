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

## Librarian 0.2.4：精简文案、隐性 Markdown 记忆、会话操作（2026-12-19 后续）

- 发布签名包 `study-assistant 0.2.4`：1,939,181 bytes，SHA-256 `63d50c62c257187e437684ed5ed40e20f5d9af627e50d8027eb30f3b9ee3568a`。实验室 Go 同步容器升级为 `pezmax-studysync:lab-dlc-prefs-20261219`（实验目录替换重建，不动生产）。
- 文案：`composer` 下只保留“内容由AI生成，可能会出错。”，长说明/欢迎长副标题已删；无头像。界面无“记忆”按钮与记忆管理模态，仅保留隐性 `memory/context` 注入。
- 记忆存储：新增 Go `PUT /v1/study/memory/markdown`，Markdown 原文为权威，仅存 `memory.md`，`memory.json` 只保存元数据且不复制正文；任意自由 Markdown（≤128 KiB）可保存，修订冲突、超限、未知字段拒绝，休眠拒绝自动 remember，重启不重投影覆盖。旧的固定结构 API 保留为兼容；Librarian 0.2.4 已无显式管理入口。自动 remember 仍未接通，因此未来“自动记偏好”不在本次实测范围。
- 会话操作 API：`PATCH /sessions/{sid}` 重命名、`DELETE /sessions/{sid}` 删除（活动回合须先停止）、`PUT /sessions/order` 保存拖动顺序；新会话头插，顺序重启后保留；不按科目分组。
- 自动标题补强：Go 首条用户消息也会为默认标题/空标题会话派生≤28字符标题；`rewrite` 替换首轮时随修改文本更新标题。新会话请求由前端传入标题，后端兜底。
- 消息操作：助手消息“复制 / 重写”；用户消息“复制 / 修改重发”。重写在最新已终态回合上替换为新 ready 回合（同 prompt），修改重发替换最新回合的用户文本与回答，旧消息不残留；更早消息修改重发由客户端创建新会话分支。客户端 `turnActionPath` 允许 `rewrite`。
- Electron 实测：新建提问后自动标题、助手“重写”走完忙碌→新回答（同文本）、用户“修改重发”提示词改为“请只回复：修改重发成功…”后同一会话仅 1 条用户/1 条助手且回答正确、标题同步更新；助手与用户“复制”按钮显示“已复制”，系统剪贴板实际为“只回复：修改重发成功。不要调用工具。”。
- 会话列表实测：右键出现“重命名/删除会话”；重命名为“复习计划·重命名验收”后顶部和侧栏同步，刷新 iframe 与重启 Electron 后保留；拖动第一项到第三位后顺序为 `[原第二项, 第三项, 重命名会话, 原第四项]`，重启后服务端顺序仍一致；右键删除二次确认后条目消失、标题回退到下一会话、提示“会话已删除”，无运行时异常。新包 8 项测试含新同步白名单/rewrite 路径/无记忆 UI/无附件按钮断言；Go `studysync` 全部测试通过（新增 Markdown 记忆、重写/编辑重发/标题、重命名/删除/排序与重启持久化）。
- “保存会话”：回答下自动上传/保存附件按钮已删除；右上角改为“保存会话”，调用主进程 `dialog.showSaveDialog` 选位置后写整段 Markdown 会话。实测点击后系统出现原生 `保存会话` 窗口（PID 29756）；CUA 访问 Electron 的批准请求超时，未人工确认保存路径与落盘，该限制不回退为其他系统输入绕过。成功写盘分支代码已接 `fs.writeFileSync(result.filePath, content,'utf8')`，取消返回 `{saved:false}`。
- 仍待真实自动验收：原生保存对话框选择路径并落盘后的文件内容、记忆自动写入；Saiku 最近任务仍为 503/凭据过期失败，未成功派工。

## Librarian 0.2.7：参考 DeepSeek 的消息图标栏与原地编辑态（2026-12-19 后续）

- 按用户提供的参考图重做消息操作视觉：消息正文不再显示“你 / Librarian”抬头，也不在气泡里放文字按钮；操作栏移到气泡外下方，助手为复制 / 重新生成（SVG 图标），用户为复制 / 铅笔修改（SVG 图标），用户侧右对齐。气泡为圆角浅蓝（`#eff6ff`，圆角 20px/右下 7px）。复制成功切换为对勾图标短时状态。
- 点击用户铅笔后原地进入编辑态：浅蓝气泡内为无边框透明 textarea（自动聚焦、光标到末尾），气泡外下方显示圆角“取消 / 发送”；Enter 发送、Shift+Enter 换行、Esc 取消。实测 `assistantActionInsideBubble=false`、`userActionInsideBubble=false`、按钮无文字、SVG 各 1；编辑时 `textarea border=none`、`actionsOutside=true`、按钮“取消/发送”，旧“修改并重发”文字不再出现。
- 实测通过 Enter 从编辑态发送新请求，同一会话只剩 1 条 user + 1 条 assistant，用户文本/回答/标题同步更新，无异常。
- 顺带修复 Vue `<Transition>/<TransitionGroup>` 在 iframe/减少动态效果环境下未触发 `transitionend` 导致隐藏幽灵节点残留的问题：消息、提示、状态与模态全部改为纯 CSS 进入动画，不再依赖 JS 过渡清理；修复后 idle 状态、消息计数与操作按钮均准确，无残留 `.status`/`.message-leave-active` 节点。
- 发布签名包 `study-assistant 0.2.7`：1,932,901 bytes，SHA-256 `dbf9c4dfb36ffb4edf97b70f5a1cf1b556d7f3a915b3cc538b576fc7a21121f3`。DLC 包 8 项测试全部通过。之前已实现的后端 Markdown 记忆、重写/编辑重发、隐藏记忆入口、保存会话、会话右键管理/拖动顺序保持有效。

## Librarian 0.2.9：固定 `academic-documents` 文档生成 skill（2026-12-19 后续）

详细契约、学术样式、参考项目和边界见 [学习助手固定 skill](study-assistant-skills.md)。

- 新增固定能力 `ACADEMIC_DOCUMENT_SKILL` / `create_document`：模型只提交受 Pydantic 严格校验的结构化文档规格，本机生成可编辑的原生 **DOCX / PPTX / XLSX** 及 **Markdown**；默认主题 `academic-clear`（A4/16:9、海军蓝+青灰、衬线正文/无衬线标题、浅色表格、细线页脚、克制的封面与提示框）。工具说明限定用户明确要制作/导出文档时才调用；普通回合/真实模型实测按工具调用走，没有硬编码关键词路由。
- 依赖固定：`python-docx==1.1.2`、`python-pptx==1.0.2`、`openpyxl==3.1.5` 及锁文件传递依赖；冻结运行时用 `scripts/build.py` 重建，PyInstaller 收录 `pptx/templates/default.pptx` 等数据，`--check` ready。
- 安全边界：无任意 URL/路径/模板/宏/外部图片/网络字体/凭证进入生成器；标题/表格/文件名校验与清理（控制字符、NUL、路径分隔符、Windows 保留名）；XLSX 字符串强制 `data_type='s'` 防公式注入；每回合 ≤3 份、每份 ≤4 MiB（覆盖 base64 后低于桌面 8 MiB NDJSON 行上限）；主进程验证格式/MIME/扩展名/ID/大小/SHA-256/ZIP 魔数/MD 无 NUL，再暂存到现有同步 artifacts。工具结果只向模型返回安全元数据；renderer 只接正常元数据/附件 id；`redact()` 保留可信生成器产出的 base64，防止编码被误改。
- 测试：新增 `PezMax-Agent/tests/test_document_skill.py` 10 项（原生 ZIP/OOXML 重新打开、A4/16:9、字体/主题色/表格、PPTX 拆分/备注、MD front matter/公式/转义、XLSX 冻结/筛选/公式注入、无效规格、文件名、脱敏、fake model 工具调用/安全错误）；Python Agent 全部 **70** 项通过；桌面 `assistant-service/assistant-process/dlc-service` **20** 项通过；Librarian 包 **9** 项通过。
- 真实 lab Electron 验收（临时 raw Desktop + 已登录临时模型配置）：新会话请求生成学术 PPTX，模型实际调用 `create_document`，界面生成“PPTX / 离散数学期末复习 / 离散数学期末复习.pptx · 41.7 KB / 保存到本机”卡片，回合终态 idle、无异常。持久附件 `art_5f749dbd09b918390ed7d041568863f2` 为 **42,689 字节**，SHA-256 `47bd4ff911e44e14997fd6522dc19e4306f268d4cd340f706a865095f389a832`，独立下载后与生成结果一致，python-pptx 重新打开：4 页（封面+三节）、13.333×7.5in、标题/副题/作者日期、欧拉图页原生表格（`1F365C` 表头/白字）、要点、提示框、讲者备注、页眉页脚/页码均存在。重启 Electron 后卡片和附件仍显示。
- 发布签名包 `study-assistant 0.2.9`：1,936,994 bytes，SHA-256 `eda6b7d71d433639b716cd3f7cd1aaca3f3d41350bf0d594df00f9c31fc5e614`；实测 profile 已安装/启用该版本，嵌入 iframe，工作树 dlc-center（raw lab build 已重建）。
- **未完成人工路径**：本轮未通过原生保存对话框选择路径并确认文档落盘；卡片“保存到本机”使用既有 `saveArtifact` 宿主能力（对话框标题改为“保存生成文档”）。DOCX/XLSX/MD 做了生成器/结构安全测试，未逐一发真实模型调用；打包版单独人工验收仍未做。
