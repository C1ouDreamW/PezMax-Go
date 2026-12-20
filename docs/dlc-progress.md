# 学习助手 DLC 收口进度（2026-12-19）

> **2026-12-20 状态变更：本页是昨日内嵌 Librarian 方案的归档记录，不再是默认主线。** 默认桌面已收起 DLC/Librarian 入口与 Agent 初始化；轻量架构改由 [`PezMax-CLI`](../PezMax-CLI/README.md) + DSH [`exam-review`](../skills/exam-review/SKILL.md) skill 负责，说明见 [轻量复习架构](exam-review-architecture.md)。旧实现只有在显式 `VITE_LEGACY_LIBRARIAN=1` 时才可回看；不要继续在这条路径上叠功能。下列包/验证数字保留为历史证据，不代表新路线的默认依赖。

本文件是交付打包入口：代码、文档、发布包与已知边界的当前状态。详细设计/历史验证分别见 [架构设计](dlc-architecture.md)、[DLC 包约定](dlc-packages.md)、[验收记录](dlc-verification.md)、[固定 skill 清单](study-assistant-skills.md)。本文不包含任何真实凭据、密码或密钥。

## 1. 最终交付范围

### 学习助手 Librarian（嵌入 DLC，当前发布版本 **0.2.9**）

- 在 raw 桌面 DLC 中心按需下载/安装/更新；启用 `slot: "assistant.workspace"` 后，原助手入口位置以内嵌 iframe 打开 Librarian，不新增独立窗口。
- iframe 无 preload/Electron API、无直接网络；经父页面随机 channel RPC + 固定 sync/assistant 白名单访问宿主；自带 CSP、本地 KaTeX（含 data 字体）。
- 欢迎区/汉堡收起展开侧栏/精简 composer；底部固定提示“内容由AI生成，可能会出错。”；无头像、无“记忆”管理入口、无回答附件自动生成/保存按钮。
- 平铺会话：自动标题、重命名、删除确认、拖动排序持久化；保存会话导出 Markdown。
- 消息操作按参考图：气泡外下方纯 SVG 图标（复制/重新生成；用户复制/铅笔修改）；用户消息原地蓝气泡编辑，取消/发送，Enter 发送/Shift+Enter 换行/Esc 取消；最新终态回合可重写/修改重发，更早消息开启新分支。
- 回答流式 SSE；Markdown/表格/代码/LaTeX 本地安全渲染；本机资料 RAG 优先并核验引用，平台目录 `search_resources` 后备；隐性 Markdown 记忆只读注入。
- 固定 `academic-documents` skill：真实模型调用 `create_document` 本机生成原生可编辑 **DOCX / PPTX / XLSX / Markdown**，默认 `academic-clear` 学术主题（海军蓝/青灰、衬线正文、无衬线标题、原生表格、页眉页脚/页码、提示框/备注、克制封面）。每回合 ≤3 份、每份 ≤4 MiB。主进程校验格式/MIME/文件名/大小/SHA-256/ZIP 魔数后暂存学习 artifacts；消息下“文档已生成”卡片 + “保存到本机”。

### 运行时与后端

- `PezMax-Agent` Python LangGraph 本地执行器：新增文档 skill/工具、受限规格校验、四格式生成器；冻结 PyInstaller 运行时已含 `python-docx 1.1.2`、`python-pptx 1.0.2`、`openpyxl 3.1.5`。
- study sync 后端：Markdown canonical 记忆、会话自动标题/重命名/删除/排序、回合重写/编辑重发及持久幂等/活动回合保护；DLC 目录/签名包/资产端点。
- raw 桌面：签名 DLC 中心安装/更新流程、DLC iframe 宿主桥、生成文档主进程暂存/原生保存；桌面桥只暴露固定方法。
- 旧 DSH preset 收口：`subject-manager/SKILL.md`、`manage_subjects`、`subjects.js`、Skill loader 行、真实进程 smoke 与 Go 私有 Skill 安装/校验全部移除；现在只保留只读 `search_resources`、时间/学习背景与压缩。文件变更见本分支最后收口提交。

## 2. 当前验证证据

| 范围 | 命令/证据 | 结果 |
|---|---|---|
| Python Agent 全量 | `python -m unittest discover -s PezMax-Agent/tests -p 'test*.py'` | **70 passed**（改动引入时；收口改动不触及 Python 运行逻辑） |
| 文档 skill | `test_document_skill.py`：DOCX/PPTX/XLSX/MD 结构、字体/颜色/表格/备注、拆分、文件名/控制字符/未知字段、XLSX 公式注入、脱敏、工具调用错误边界 | **10 passed** |
| 桌面 utility | `node --test tests/assistant-service.test.mjs tests/assistant-process.test.mjs tests/dlc-service.test.mjs` | **20 passed** |
| DLC 包 | `node --test PezMax-Desktop/dlc/study-assistant/test.mjs` | **9 passed** |
| DSH preset（无 Skill） | `node --test test/*.test.js`（`PezMax-Agent/dsh`） | **22 passed** |
| Go runtime/cmd | `go test ./assistant/runtime ./cmd/assistantd -count=1`（`PezMax-Agent`） | **passed** |
| 冻结运行时 | `scripts/build.py` + `pezmax-agent --check` | build 成功，`ready:true`，含 pptx 模板 |
| UI 图标/原地编辑 | lab Electron CDP 实测 | 操作栏在气泡外、SVG 无文字、编辑/Enter 重发成功、无幽灵节点/错误 |
| 学术文档真实链路 | lab Electron 真实模型请求 → `create_document` → 卡片 → 持久附件独立下载用 python-pptx 重新打开 | PPTX 42,689 bytes、SHA-256 `47bd4ff9…89a832`、4 页（封面+3 节）、原生表格/备注/页码正确，结果 idle 无异常 |
| 发布包 | 签名发布 `study-assistant 0.2.9`，lab profile 已安装并启用 | 1,936,994 bytes，SHA-256 `eda6b7d71d433639b716cd3f7cd1aaca3f3d41350bf0d594df00f9c31fc5e614` |

其他格式 DOCX/XLSX/MD 做了单元/文件结构验证，未逐一发真实模型调用；上述 PPTX 证据为真实模型端到端。

## 3. 文档索引

- [DLC 验收记录](dlc-verification.md)：按版本记录 UI、桥接、同步、学术文档实测。
- [学习助手固定 skill](study-assistant-skills.md)：当前固定 skill、文档生成契约、安全边界、已验证格式。
- [架构设计](dlc-architecture.md) / [DLC 包约定](dlc-packages.md)：模块、签名、目录接口与嵌入协议。
- [学习助手 DLC 本地开发与容器配置说明](assistant-local.md)：历史 Go/DSH 部署配置参考，顶部有现行收口说明。
- [Assistant v1 契约](../spec/assistant/v1.md)：现行桌面交互补充在文末；科目管理段落明确标为历史。
- [三条并行线边界审查历史](assistant-swarm-verification.md)：保留历史证据并标明 `subject-manager` 已移除。
- [本地开发/快速验收说明（lab）](C:/Users/RAIN/Documents/Projects/.saiku/lab-e2e/PezMax-DLC-Test/README.md)。

## 4. 发布与已知边界

- Lab 环境：raw 桌面从当前 `PezMax-Desktop` 以 `--mode dlc-lab` 构建；签名 DLC 发布到 ARCH 实验目录 `pezmax-lab/dlc-dist`（私有签名钥只在 ARCH）；临时 Electron 使用独立 `dlc-lab-userdata`、CDP 9223。**生产环境未改动**。
- 仍未人工完成：原生保存对话框选择任意路径并验证文档落盘（读取/重写/会话保存对话框曾打开；最终文档保存复用 `saveArtifact`）；独立打包安装包的 UI 冒烟；所有四个文档格式逐一真实模型验收。
- 生成的文档卡片历史持久化依赖现有同步 artifact；内存中只有元数据/附件 id，不把二进制传给模型或 iframe。
- 旧 DSH `subject-manager` 已无可用入口；任何历史文档/迁移测试里出现相关名称仅作归档或负向断言。

## 5. 推送与 PR（2026-12-19）

- PR **#24** `feat/assistant-dlc` → `main`：学习助手底层、同步后端与移除旧科目 Skill：<https://github.com/PezMax/PezMax-Go/pull/24>
- PR **#25** `feat/dlc-center` → `feat/assistant-dlc`（stacked）：最终 Librarian DLC、流式/RAG/会话、固定学术文档 skill 与本交付文档：<https://github.com/PezMax/PezMax-Go/pull/25>
- 仓库核实：GitHub 上 `PezMax/PezMax-Desktop` 与 `PezMax/PezMax-Agent` 为只读旧独立仓（Desktop README 明示已停止维护），只有 `PezMax/PezMax-Go` 为可写活动仓；因此两条交付线以同一仓的两个 stacked PR 提交，未直接改 main、未合 PR、未触碰生产环境。
