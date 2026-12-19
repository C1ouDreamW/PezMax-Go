# 学习助手 DLC（Assistant v1）本地开发与容器配置说明

本说明只覆盖**学习助手 DLC** 的本地开发启动、显式启用边界和离线验收。它是可选能力包：**默认关闭**，关闭时不改变资料、书签、下载和旧找资料助手的行为；不会启动 DSH 子进程，也不会写任何真实用户的 DSH profile。

本地配置脚本和测试只做离线契约校验，**不会**启动服务、Electron/GUI、容器或真实模型供应商，也**不会**读取私密 `.env`、`~/.dsh` 或 `auth.json`。真实登录、验证码、真实模型服务与浏览器/桌面点击验收仍由用户自行操作。

## 1. 环境变量契约

下表与当前分支的 `k_admin/internal/kadmin/app.go`、`assistant_deployment.go`、`assistant_runtime.go`、`assistant_worker.go`、`assistant_provision.go`、`assistant/model_crypto.go` 实际读取一致。

| 变量 | 必需 / 可选 | 默认值 | 用途与边界 |
| --- | --- | --- | --- |
| `VITE_ASSISTANT_DLC` | 桌面端显式开关；可选 | 未设置即关闭 | 只有字符串 `'true'` 才显示学习助手 DLC 入口（`PezMax-Desktop/.env.development` 显式设为 `true`）。它只是前端入口开关，**不代表**后端执行服务已开启；不影响原后端地址。 |
| `KADMIN_ASSISTANT_ENABLED` | 可选 | `false`（默认关闭） | 只有大小写不敏感的精确 `true` 才开启助手建表、运行时与 DSH worker。关闭时运行时不可用，历史/只读能力不额外启动执行服务。 |
| `KADMIN_DSH_NODE` | 显式开启时必需，但可留空回退 PATH 的绝对 `node` | 未设置时 `exec.LookPath("node")` | 必须是绝对路径。主程序**不自带 Node**。可指向 Node 或 Electron 可执行文件：worker 始终设置 `ELECTRON_RUN_AS_NODE=1`，因此兼容 Electron run-as-node；但 CLI 若位于 `app.asar`，宿主需自行确认入口可见且版本匹配，当前 Go worker 不追加 `--expose-internals`。 |
| `KADMIN_DSH_CLI` | 显式开启时**必需** | 无 | 必须是绝对路径，指向 `@deepseek-ai/dsh` 或 `@deepseek-ai/dsh-desktop-host` 的 CLI 入口；其上级 `package.json` 的 `version` 必须精确为 **`0.3.0-rc.4`**。主程序**不自带** CLI，不得用 `npm install @deepseek-ai/dsh` 或含糊的 `npm install` 当作可用且版本匹配的运行时；也不要伪造私有可分发 CLI 文件。使用 Electron 安装目录 `app.asar/.../lib/bin.js` 时，`KADMIN_DSH_NODE` 必须是该 Electron 可执行文件；普通 Node 不能读取 ASAR。校验器不会虚假 stat ASAR 内文件，后端仍需通过 Electron Node 模式核验版本。 |
| `KADMIN_DATUM_BASE_URL` | 可选 | `http://127.0.0.1:9033` | 助手目录/科目工具访问的 PezMax 目录基址。仅接受绝对 http(s) URL，禁止内嵌凭据、query、fragment。本机回环可用 http；远程必须 HTTPS。它不受 `KADMIN_ASSISTANT_ALLOW_LOOPBACK` 影响（该变量只约束模型地址）。 |
| `KADMIN_ASSISTANT_BUNDLE_DIR` | 可选 | 相对后端工作目录的 `../PezMax-Agent/dsh`（从 `k_admin` 启动即仓库内 `PezMax-Agent/dsh`） | 必须是目录且含 `@pezmax/dsh-study` 的 `package.json`、`cordis.patch.yml`、`src/` 与 `skills/subject-manager/SKILL.md`。安装时只复制评审过的文件到会话隔离存储，不复制测试/临时文件，不写入现有用户 profile。 |
| `KADMIN_ASSISTANT_STORAGE` | 可选 | 相对后端工作目录的 `data/assistant`（从 `k_admin` 启动即 `k_admin/data/assistant`） | 必须是**工作区内独立目录**（额外本地目录受限，不占用工作区以外路径），不能是仓库/项目/data 根目录。worker 会在其下按 `ownerHash` 与 `conversationID` 建私有目录并设置 `DSH_HOME`。**不能指向现有 `DSH_HOME`、`DSH_PROFILE_DIR`、`~/.dsh` 或 `auth.json`**；不能与它们重叠。 |
| `KADMIN_ASSISTANT_ALLOW_LOOPBACK` | 可选 | `false` | 只有精确 `true` 才允许模型地址指向 loopback（`localhost`、`127.x`、`[::1]`）的 http/https，仅用于本机 mock/假模型 fixture。默认 `false` 与生产环境拒绝 loopback/私网/link-local 模型地址；远程模型地址必须 HTTPS，并依赖系统/Node 的正常证书校验。不要在生产打开。 |
| `PEZMAX_ASSISTANT_MASTER_KEY` / `PESMAX_ASSISTANT_MASTER_KEY` | 可选；`remember=true` 加密保存模型 Key 时需要 | 空 | 必须恰好为 **64 位十六进制**（32 字节）。新部署优先用规范名 `PEZMAX_`；旧拼写 `PESMAX_` 保留兼容，可解密既有设置。同时设置且值不同会 fail-closed，绝不猜测应使用哪把 key。只放在后端进程环境或 `k_admin` 侧 `.env`，绝不能写进 `VITE_*`、渲染进程、Electron 前端存储或 `.env.development`；错误信息也不回显其值。未设置时仍可使用 `remember=false` 的进程内模型 Key，但“在后端保存凭据”不可用。 |

补充边界：

- `PEZMAX_ASSISTANT_MASTER_KEY`（及兼容旧名 `PESMAX_ASSISTANT_MASTER_KEY`）只用于后端对模型 API Key 做 AES-256-GCM 加密；模型 API Key 本身由用户在后端设置中提交，不进入前端持久化文件、不进入公开会话事件。两个配置名不能持有不同的 key 值。
- 真实证书/HTTPS 与真实模型供应商连通性**未在本地离线验收中运行**；需要用户填写自己的真实账号和 Key 后在客户端验证。
- 所有示例只使用占位值或留空，不写真实 Key/Token/密码；`.env`、`.env.development` 中也不要提交真实密钥。

## 2. 本地开发启动顺序（默认 OFF → 可选显式 ON）

前提：已按仓库根目录 `README.md` / `docs/local-integration.md` 启动本地 PostgreSQL、Redis、MinIO（本文不要求新拉镜像；已有开发依赖即可）。Go 1.22.10+、Node 24、npm、Python（旧找资料助手需要时）按仓库要求准备。

1. **确认默认 OFF 未被误开**

   根目录 `.env.example` 与 `k_admin/.env.example` 中 `KADMIN_ASSISTANT_ENABLED=false`、`KADMIN_ASSISTANT_ALLOW_LOOPBACK=false`。不要为了本次开发去改用户真实的 `~/.dsh`、读取 `auth.json` 或启动真实用户 DSH GUI。`PezMax-Desktop/.env.development` 只新增 `VITE_ASSISTANT_DLC = true`，保持原 `VITE_APP_TARGET_URL`（原后端地址不变）。

2. **离线检查配置契约**

   在仓库根目录执行（只读检查，不启动任何服务或端口）：

   ```powershell
   node PezMax-Desktop/scripts/assistant-dev.mjs check
   ```

   默认输出 `assistant-runtime: OFF`；它会报告后端不自带 Node/CLI（若已显式开启而未提供路径则失败），并校验 `.env.development` 只有前端公开开关、不含后端/密钥变量。

3. **启动桌面端开发环境**

   在仓库根目录执行：

   ```powershell
   npm --prefix PezMax-Desktop run assistant:dev
   ```

   该 npm 脚本会先校验 `.env.development`，再委托现有 `npm run dev`（electron-vite dev，客户端入口）启动当前桌面开发环境。它**不新增端口**，只使用现有渲染开发服务器端口与已有代理目标；不从外部工作区写文件；同时过滤掉后端/DSH/密钥环境变量，避免模型主密钥进入 Electron。若只想检查启动命令而不真的打开 Electron/端口：

   ```powershell
   node PezMax-Desktop/scripts/assistant-dev.mjs dev --dry-run
   ```

   本仓库验收**不会**真的运行上面的启动命令，也不会打开 Electron/GUI 或占用真实端口。

4. **可选：在宿主机显式开启后端助手执行服务**

   只有当你已经拥有**版本匹配**的 DSH 0.3.0-rc.4 CLI/包时才执行。`k_admin` 主程序不自带 Node/CLI；把占位替换成你机器的真实绝对路径，且不要指向现有 `DSH_HOME`、`~/.dsh`、`auth.json`：

   ```powershell
   # 示例均为占位，不是可直接使用的真实路径/密钥
   $env:KADMIN_ASSISTANT_ENABLED = 'true'
   $env:KADMIN_DSH_NODE = '<绝对路径占位：Node 或 Electron 可执行文件；也可留空回退 PATH node>'
   $env:KADMIN_DSH_CLI = '<绝对路径占位：@deepseek-ai/dsh 0.3.0-rc.4 CLI 入口>'
   $env:KADMIN_DATUM_BASE_URL = 'http://127.0.0.1:9033'
   $env:KADMIN_ASSISTANT_BUNDLE_DIR = '<仓库绝对路径占位>/PezMax-Agent/dsh'
   $env:KADMIN_ASSISTANT_STORAGE = '<仓库绝对路径占位>/k_admin/data/assistant'
   $env:KADMIN_ASSISTANT_ALLOW_LOOPBACK = 'false'
   # 只有需要“在后端保存凭据”时才在本地生成并设置；不要把值写进文档/仓库
    # $env:PEZMAX_ASSISTANT_MASTER_KEY = '<本地生成的本机 64 位十六进制占位>'
    # 已有旧部署也可继续仅设置 $env:PESMAX_ASSISTANT_MASTER_KEY，不能同时设置成不同的两把 key
   ```

   本地生成主密钥占位的方法（输出只在你的本机终端使用，不提交）：

   ```powershell
   # 任选其一；不要把输出写入仓库
   openssl rand -hex 32
   node -e "console.log(require('crypto').randomBytes(32).toString('hex'))"
   ```

   然后在 `k_admin` 目录运行 `go run .`（宿主机直跑模式）。可用同一个离线脚本再次确认显式配置：

   ```powershell
   node PezMax-Desktop/scripts/assistant-dev.mjs check
   ```

   它会校验 `KADMIN_DSH_CLI` 上级 `package.json` 的包名和 `0.3.0-rc.4` pin、bundle 清单、工作区内存储隔离，以及不输出任何密钥值。若使用本机 mock 模型服务，才临时设 `KADMIN_ASSISTANT_ALLOW_LOOPBACK=true`；生产/真实远程模型保持 `false`。

5. **真实登录与真实模型服务（门槛）**

   桌面端必须由用户用真实平台账号完成**真实登录**（含验证码等既有认证流程）；本地配置测试和启动脚本不会自动登录、不会读取已有 token/`auth.json`、不会绕过受保护的认证。登录后在桌面端“模型设置”填写自己的模型接口地址、模型 ID 与 API Key；**真实模型服务未运行也不会由本工具自动伪装成功**。远程地址必须 HTTPS；使用当前配置的真实服务商连通性、计费与回答质量需要用户自行测试。若只想本地验证界面/契约，请使用隔离测试脚本和假 fixture，不要调用真实供应商。

## 3. 桌面端界面行为与“默认工作区 / 高等数学 / 程序设计”的来源

- `默认工作区`：保留工作区 `global` 的界面标签，出现在左侧工作区列表/会话标题与提示中（`assistant-dlc-i18n.mjs` 的 `global: '默认工作区'`，以及 `assistant-dlc-session.mjs` 的保留名检查）。它固定存在，不能改名、删除或拖动；未选择科目时新会话落在默认工作区，删除科目只会把会话移回默认工作区。
- `高等数学` / `程序设计`：只作为科目输入框的**占位示例文本**出现（`subjectPlaceholder: '例如：高等数学、程序设计'`）；不是预置真实科目，也不会自动写入用户画像。测试 fixture 中的合成科目同样不是真实用户数据。用户需在“完善学习画像”里自行填写真实专业、年级和课程科目。
- **`/subject-manager` 激活**：该 Skill 是用户显式调用、模型不可自动发现的。界面入口“让助手管理科目”或菜单项只把 `/subject-manager ` 前缀插入输入框；只有用户真实发送以 `/subject-manager` 开头的消息，DSH 才注入 Skill 并在该回合额外开放 `manage_subjects` 工具（普通回合只有 `search_resources`）；下一个普通用户回合撤销。需要后端助手运行时为启用且就绪（`capabilities.enabled`）；关闭时入口不显示、执行不可用，但历史会话仍可只读查看。支持的动作仅 `list/create/rename/delete`，科目最多 12 个、最长 64 字符，保留“默认工作区”，删除不删会话。
- **消息/会话复制**：每条公开 `message` 可用“复制消息”复制纯文本；标题栏“复制对话”按 `用户 / 学习助手` 顺序拼接当前公开 `message` 事件，不包含 thinking、工具原始参数、`progress` 或 `turn` 事件。
- **重发不改原**：公开消息是 append-only。用户消息点“编辑后重发”会把原文带回输入框并显示“原消息会保留；修改后的内容会作为新一轮发送”；改完发送只新增一轮，对手写历史/原消息不原地改写，运行中禁用该操作；助手消息只能复制后继续追问。底部固定提示“内容由AI生成，可能会出错”。
- **不是所有操作都已有后台事务/API**：科目管理复用现有 `PUT /datum/assistant/profile`（画像 `subjects`）与 `PATCH /datum/assistant/conversations/:id`（会话 `workspace`），**不是服务端事务**，中途失败可能出现部分完成；独立科目表、拖拽排序持久化/服务端事务等 API 不在本分支落地（由后续 API 工作项负责），本地验收不能把它当作完整后台 API 已上线。文档生成/OCR/图片 RAG/预测卷/全库语义索引也不在 v1 范围。

## 4. Docker / 容器边界（默认关闭，不冒充可用）

- 仓库根 `docker-compose.yml` 的 `kadmin` 服务只映射学习助手环境变量，且 `KADMIN_ASSISTANT_ENABLED` 默认 `${KADMIN_ASSISTANT_ENABLED:-false}`，`KADMIN_ASSISTANT_ALLOW_LOOPBACK` 默认 `false`；`k_admin/Dockerfile` 也显式 `ENV KADMIN_ASSISTANT_ENABLED=false`。
- 当前应用镜像不预装 Node/DSH CLI/学习 bundle；没有把 `npm install @deepseek-ai/dsh`、`npm install`、`apt-get install node` 等写成“可用运行时”，也没有伪造私有可分发 CLI 文件。**容器内独立就绪尚未验证**，不得声称容器已经通过。
- 只有当部署源明确提供并挂载了被证明版本匹配的 Node/Electron、`@deepseek-ai/dsh`/`@deepseek-ai/dsh-desktop-host` `0.3.0-rc.4` CLI、`@pezmax/dsh-study` bundle，以及工作区外不涉及真实 profile 的隔离存储时，才可在 Compose override 中显式设置 `KADMIN_ASSISTANT_ENABLED=true` 并预检上述变量。否则容器保持 OFF；本地验收使用**宿主机直跑**模式（第 2 节）。
- 本次改动没有构建/拉取/启动容器或镜像，也不要求网络重建镜像；只用静态配置校验（见下），需要 Docker CLI 的 `docker compose config --quiet` 仅在 Docker 可用的环境执行。

## 5. 离线验收与验证边界

在仓库根目录运行；这些命令都是离线/静态校验，不启动真实登录、provider、容器或 Electron：

```powershell
node --test PezMax-Desktop/tests/assistant-dev-config.test.mjs
docker compose config --quiet
npm --prefix PezMax-Desktop run build
node --experimental-vm-modules --test PezMax-Desktop/tests/assistant-ui.test.mjs
```

- 第一条：离线配置契约测试，覆盖默认 OFF、显式 ON 所需路径、DSH 包名与 `0.3.0-rc.4` pin、Electron run-as-node 安装名兼容、bundle 清单、工作区存储隔离、拒绝现有 `DSH_HOME`/`~/.dsh`/`auth.json`、loopback/HTTPS 边界，以及 child_process 断言不回显密钥、不写前端 storage。
- 第二条：Compose 配置可解析（要求本机有 Docker Compose v2；仓库现有 Compose 仍要求 `.env`/进程环境提供数据库、Redis、MinIO 等必填凭据）。本分支没有新拉镜像或启动服务。
- 第三条：桌面端生产构建通过（只证明模板/依赖能编译，不等于真实桌面人工点击验收）。
- 第四条：现有助手 UI 测试（SFC 事件/生命周期与构建内验证，不调用真实模型服务）。

**已验证 / 未验证说明**：本地配置脚本与测试只验证配置契约、路径隔离、静态构建和既有离线 UI 测试；真实平台登录、验证码、真实模型供应商、真实 DSH 子进程与容器内运行**未在本次离线验收中运行**，需要用户在自己的环境显式配置并验证。不要把配置或构建通过等同于生产登录/模型链路已成功。
