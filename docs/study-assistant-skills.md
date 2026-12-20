# 学习助手固定 skill（Librarian）

> **历史记录（2026-12-20）**：内嵌 Librarian 默认已收起。默认的 DSH skill 是 [`skills/exam-review`](../skills/exam-review/SKILL.md)，承载目录式复习流程；本页的 `academic-documents` 等固定 skill 只属于旧实验路径。新默认架构见 [轻量复习架构](exam-review-architecture.md)。

本文件记录学习助手内实际可用的固定 skill 与纳入边界。这里说的是 **Librarian 学习助手的 skill**，不是 DSH 的 `computer-use` / `docx` 等宿主工效 skills。

## 当前固定能力

| 能力 | 实现位置 | 暴露给模型的方式 | 说明 |
|---|---|---|---|
| 学术文档 `academic-documents` | `PezMax-Agent/src/pezmax_agent/document_skill.py`（`ACADEMIC_DOCUMENT_SKILL`、`DOCUMENT_TOOL`、`create_document`） | 固定 tool `create_document`；与原有 `search_resources` 一起由学习助手 `graph.py` 显式传入 | 本机生成 PPTX、DOCX、XLSX、Markdown；默认 `academic-clear` 学术主题 |
| 平台目录找资料 | `PezMax-Agent/src/pezmax_agent/tools.py`、`catalog.py` | 固定 tool `search_resources` | 只读目录元数据，不读正文 |
| 本机 / 平台资料 RAG | `PezMax-Agent/src/pezmax_agent/knowledge.py`、`knowledge_store.py`、`platform_knowledge.py` | 桌面 `knowledge list/search/ask/...` 固定 RPC；不是自由 skill | 回答须有可核验引用 |
| 旧 DSH `subject-manager` | — | — | **已退役并移除**：`SKILL.md`、`manage_subjects` 工具、Skill loader/安装资产与测试均已删除；DSH preset 只保留只读目录工具，任何斜杠文本都不会额外授权工具 |

复制、重新生成、修改重发、保存会话、会话排序、Markdown/LaTeX 渲染等是宿主/UI 行为，不伪装成模型 skills。隐性 Markdown 记忆也不是模型可自由调用的 skill，仍由运行时注入。

## `academic-documents` 固定 skill

### 调用与内容契约

- 名称 `academic-documents`，版本 `1.0.0`，主题 `academic-clear`，本机生成（不把内容或密钥发往第三方文档服务）。
- 模型工具名：`create_document`。工具说明要求仅当用户明确要制作/导出/保存文档时调用；普通聊天不调用。
- 模型只提交结构化内容：`format`（`pptx` / `docx` / `xlsx` / `md`）、`title`、可选 `subtitle` / `author` / `date` / `language` / `filename`，1–30 个 `sections`（`heading`、`body`、`bullets`、`callout`、`table`、`notes`），可选 `references`、`callout`。
- 校验（Pydantic 严格模型 + 显式边界）：格式枚举、未知字段拒绝、标题/副标题等单行长度、标题与表格单元格禁止控制字符、总文本上限、章节 1–30、每节 bullets ≤12、表格列 ≤8 / 行 ≤40、参考资料 ≤50；PPTX 超过舒适容量时按段落/要点/表格行拆为续页。
- 模型不能传路径、URL、图片、模板、宏、字体二进制或任意代码；文件名由固定 skill 清理（NFC、非法字符、路径穿越、Windows 保留设备名 `CON/PRN/AUX/NUL/COM1..9/LPT1..9`），再由主进程再次验证后加扩展名。

### 支持格式与默认学术风格

统一色板：海军蓝 `#1F365C`、青灰 `#2B6F73`、深墨 `#233247`、浅灰蓝 `#EEF3F8` / 纸白 `#FBFCFE`；克制的细线、充足留白，无装饰图片/水印。标题无衬线 + 正文衬线/易读无衬线，适合打印与投影。

- **DOCX（python-docx 1.1.2）**：A4、上下 2.4cm / 左右 2.5cm；正文 Cambria + SimSun（中文字体槽）、10.5pt、1.5 倍行距、段首缩进；标题 Calibri + Microsoft YaHei、深海军蓝加下细线；标题块、分节编号、`###` 子标题、`**粗体**`/`` `code` ``、`- ` 列表、提示框、原生表格（深蓝表头、白字、浅灰蓝隔行、重复表头、禁止跨页拆行）、参考文献、页眉文档标题、页脚 `PAGE` 页码域、文档核心属性。
- **PPTX（python-pptx 1.0.2）**：16:9（13.333×7.5in），封面 + 每节内容页；左侧海军蓝书脊与青灰短标、浅纸白封面、深蓝大标题、细页脚（标题 + 页码）；每页要点用 `•` 悬挂感排列，≥5 条自动缩小；原生表格（深蓝表头、白字、隔行浅色、自动列宽/字号）；提示框浅青底深青字；可写讲者备注（`notes`）；`###`/列表 Markdown 转成干净正文；核心属性。
- **XLSX（openpyxl 3.1.5）**：首表“目录”（标题、副标题/作者/日期、章节索引、网格线关闭），每节独立工作表；标题/元信息行、深蓝白字表头、隔行浅底、自动换行与估算行高、有界列宽、冻结表头、自动筛选、打印横向一页宽；`table` 写原生表格，无表格时用 bullets/正文生成要点表；补充要点/提示框。所有模型/用户单元格按文本写入并强制 `data_type='s'`，以 `= + - @` 开头的内容不会变公式（防 CSV/Excel 公式注入）；工作表名清理并去重 ≤31 字符。
- **Markdown（原生 UTF-8）**：YAML front matter（`title`、`lang`、`format: academic-document`、`subtitle`、`author`、`date`），`#` 标题、目录、`## 编号节`、保留 `**粗体**`/`$...$`/`$$...$$`、列表、GFM 表格（单元格竖线转义、换行 `<br>`）、引用提示框、讲者备注为 HTML 注释、参考文献。文档就是纯文本，不把模型文本当 HTML 执行。

### 边界与交接

- 每回合最多 3 份，每份原始字节上限 **4 MiB**（保证 base64 后的单条 NDJSON 结果行低于桌面进程 8 MiB 行上限；三份也在 32 MiB 总上限内）。
- Python 工具结果只把元数据交给模型；生成的二进制以 base64 随 stdio 结果回主进程，桌面 `dlc-ipc.mjs` 再次校验固定格式、扩展名/MIME 对齐、`id`、大小、SHA-256、ZIP 魔数或 Markdown 无 NUL，然后上传至现有学习同步 artifacts；模型与 iframe 均拿不到 base64、本机路径或模型/平台凭据。
- 渲染进程 `normalizeGeneratedDocuments` 仅接受白名单格式与元数据；回合 `finish` 的 `attachments` 保存 artifact id，消息刷新后显示“文档已生成”卡片（格式徽标、标题、文件名、大小、“保存到本机”）；用户点击后通过现有宿主 `saveArtifact` 原生保存对话框落盘。**不自动上传、不自动生成旧回答 `.md` 附件**。
- 安全修补：`redact()` 以及桌面 redact 不再对生成文档的 `base64` 字段做任意子串密钥替换，避免二进制编码被误改；元数据和其他文本字段仍照常脱敏。
- 本机不生成 PDF / 可执行文件 / 带宏文档；没有网络字体、图片、图表库或外部转换器依赖。生成失败或参数无效向模型返回固定中文错误，不把库异常/输入细节/路径泄漏回模型。

## 参考的成熟项目与设计取舍

实现没有复制第三方模板或代码；依赖均从固定版本包安装并由 PyInstaller 打包：

- **python-docx**：用其段落样式、表格、页眉页脚、OOXML field 构造原生可编辑 Word；不把 HTML 改后缀。
- **python-pptx**：用原生 slide/placeholder-less textbox/table/notes 构造；借鉴流行的 **PptxGenJS** 的“固定 layout/母版+内容规格”思路：封面、内容页、表格、续页由主题函数统一生成，模型只给结构化内容。
- **openpyxl**：使用真实 workbook、单元格样式、冻结窗格、页面设置；不使用 CSV 伪装 XLSX；公式注入边界显式处理。
- **Quarto / Pandoc 的学术文档约定**：Markdown front matter 保存标题/作者/语言并保留公式与参考文献；采用经典学术排版原则（衬线正文、无衬线标题、低饱和蓝灰、重复表头、页码、克制装饰），内置为我们自己的 `academic-clear` 主题。没有使用 Quarto/Pandoc 进程，也不依赖用户本机安装 Office/CLI。

## 验证摘要（2026-12-19）

- Python `test_document_skill.py` 10 项通过；现有 Python Agent 全套 60 项在改动后通过（共 70）。
- 冻结运行时 `scripts/build.py` 重建并 `--check` ready；PyInstaller 检出 `pptx/templates/default.pptx` 等数据。
- DLC 包 9 项通过（含生成文档元数据拒绝路径/越界/不配 MIME、无 base64 传到渲染层）。
- 临时 lab Electron：模型真实收到 `search_resources` + `create_document` 并调用后返回 3 节内容 + 封面共 4 页 `离散数学期末复习.pptx`（42,689 字节）；持久附件大小/SHA-256 与生成结果一致，独立用 python-pptx 重新打开验证标题、表格、页眉行色、要点、备注、页码；UI 显示“PPTX 文档已生成 41.7 KB / 保存到本机”。**未在本轮人工完成原生保存对话框选路径/落盘**；点击保存复用既有 `saveArtifact` 流程。
