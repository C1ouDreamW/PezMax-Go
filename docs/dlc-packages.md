# PezMax DLC 内容包与桌面管理器（最小方案）

DLC 是可下载、可管理的前端内容包，不是新的后端执行服务。raw PezMax 桌面端只增加通用 DLC 中心，不预编学习助手。助手界面由 DLC 包提供，在用户的设备上运行；模型调用、模型凭据、本地 Agent 和检索仍在桌面本机。DLC 内容包可以是 HTML/CSS/JS，不获得 Node、文件系统或平台 bearer。

> **实现更新（2026-12-19）**：本文件最初把 DLC 打开为独立 BrowserWindow，`window.dlcHost` 也来自窗口 preload。**该部分已由内嵌方案取代**：安装并启用带 `slot: "assistant.workspace"` 的 DLC 后，raw 在旧助手位置显示动态 Librarian 入口，并在同一主页的 iframe 中挂载；iframe 通过父页面 channel 校验的 postMessage RPC 调用主进程。独立 DLC 窗口和 `preload/dlc.js` 已移除。完整目标架构见 [dlc-architecture.md](dlc-architecture.md)；本文件其余目录、签名、安装与存储规则仍然适用。

## 服务端发布接口

DLC 与学习同步共用最小 Go 服务；没有新的数据库、模型或 worker。服务启动配置 `STUDY_SYNC_DLC_DIR` 指向只读发布目录（为空则 DLC 关闭，接口返回 503 `DLC_UNAVAILABLE`）。目录由部署/发布工具写入，不由用户请求修改，不访问生产：

```text
<DLC_DIR>/catalog.json                          签名目录信封（原字节）
<DLC_DIR>/packages/<package-id>/<version>.html   单个自包含 HTML 内容包
```

两个接口都要求与该服务其余接口相同的平台登录 bearer，响应 `Cache-Control: no-store`。

- `GET /v1/dlc/catalog` → 200，原样返回 `catalog.json` 信封，`Content-Type: application/json`。
- `GET /v1/dlc/packages/{id}/{version}` → 200，原样返回对应 HTML 文件，`Content-Type: text/html; charset=utf-8`、`X-Dlc-Sha256: <catalog sha>`。`id` 仅 `[a-z0-9][a-z0-9-]{1,48}`，`version` 仅 semver 基础形状；路径在固定发布目录中解析且不得离开它。不存在 404 `DLC_NOT_FOUND`；非法 400 `INVALID_INPUT`。本接口只读，不提供上传/删除/用户发布。
- 目录签名由发布工具离线完成。服务本身不持有私钥，也不验签；客户端才是信任根。

### 目录信封与签名

`catalog.json` 是原字节信封，客户端先验签再相信 payload，不能相信 HTTP 返回的未签名 JSON：

```json
{
  "keyId": "lab-2026",
  "signature": "base64(Ed25519(payload UTF-8 bytes))",
  "payload": "{\"schema\":1,\"packages\":[{\"id\":\"study-assistant\",\"name\":\"学习助手\",\"version\":\"0.1.0\",\"description\":\"...\",\"format\":\"html\",\"size\":12345,\"sha256\":\"64hex\",\"minHostVersion\":\"2.0.0\",\"publishedAt\":\"RFC3339\"}]}"
}
```

- `payload` 是字符串，签名针对该字符串的 UTF-8 原字节（不是 base64）。`signature` 为 base64；`keyId` 必须命中 raw 客户端编译时固定的一组 Ed25519 公钥。无命中/验签失败则整个目录不可用，不展示任何包。
- payload JSON：`schema=1`，`packages` 是可展示的当前版本条目；`id`/`version` 与服务端路径规则相同；`format` 只允许 `html`；`size` 为正整数且不超过 8 MiB；`sha256` 为 64 位小写 hex；`minHostVersion` 是 semver，raw 客户端版本低于它则不安装/更新；`publishedAt` 为 RFC3339；名称/说明有界且只当纯文本展示。目录中重复 id 或缺少字段全部拒绝。
- 下载包后必须校验 `byteLength == size`、SHA-256 == 条目值、正文以 HTML doctype/`<html` 开始（不区分大小写）；不满足不写安装目录。安装目录来自客户端状态，不来自服务端路径。

## raw 客户端 DLC 中心与本地状态

raw 桌面端在 `ActivityBar` 增加通用“DLC 中心”入口（不显示助手 UI，除非安装了对应 DLC）。管理界面从当前登录用户取得 `token/userId`，通过主进程调用固定服务地址，key 不进入 DLC 页面：

- 编译配置：`VITE_DLC_SERVICE_URL`（固定内容服务根地址）、`VITE_DLC_TRUST_KEYS`（JSON 公钥表）、`VITE_DLC_ALLOW_INSECURE_HTTP=true`（仅显式 lab 构建允许非回环 HTTP；默认只允许 HTTPS/回环）。主进程把固定值注入为 `__PEZMAX_DLC_SERVICE_URL__` / `__PEZMAX_DLC_TRUST_KEYS__` / `__PEZMAX_DLC_ALLOW_INSECURE_HTTP__`；DLC 页面/运行时不能改目的地。
- 主进程把 bearer 仅发往固定 DLC 服务，不把 token、模型 key 或原始 provider 错误暴露给 DLC。下载、验签、哈希、校验、解包都不是 DLC HTML 自己做。
- 状态保存在 `userData/dlc/state.json`，安装正文在 `userData/dlc/installed/<id>/<version>.html`，写文件原子替换（临时文件同目录 rename）。状态记录已安装 `id,version,sha256,enabled,installedAt`，初始没有安装包。最多支持每个 id 一个当前版本；安装新版本成功后保留 `enabled` 并移除旧版本。卸载删除安装文件并清状态。
- 管理操作：`list`（合并签名目录+本地状态，标出 installed/updateAvailable/enabled）、`install`（下载并安装当前目录版本，默认 `enabled=true`）、`enable/disable`、`uninstall`、`open`。`open` 仅允许已安装且 enabled 的 HTML 包；同一 id 只保留一个打开窗口并聚焦。禁用/卸载/换账号/主窗口关闭时关闭相关 DLC 窗口。安装/更新/卸载中断不得留下可用半成品。
- 内嵌挂载（取代原独立窗口）：安装并启用带 `slot:"assistant.workspace"` 的包后，HomeWorkspace 在旧助手位置显示动态 Librarian 入口，并在同一主页的 `iframe` 中从 `pezmax-dlc://<id>/index.html` 加载。iframe `sandbox="allow-scripts allow-same-origin"`（独立 custom 源，不能访问父页 file:// 数据）；页面通过随机 channel 的 `postMessage` RPC 调父页，父页校验 `event.source` 后经主窗口 IPC 调用已授权能力。CSP 只允许内联脚本/样式，`connect-src 'none'`；没有 Electron preload/Node/平台 bearer。禁用或卸载隐藏入口/卸载 iframe；不创建 `BrowserWindow`。

### DLC 页面宿主桥（preload 暴露、主进程验证）

只有由 DLC 管理器打开的窗口能得到以下最小 API；主进程用 `event.sender` 匹配该窗口、页面 URL 为 `pezmax-dlc://`，并且从 `open` 时的登录上下文取 bearer 存放在主进程内存。页面拿不到 token 本身。所有方法返回数据或抛固定中文安全错误；IPCs 不把 bearer/API key/provider 原文写进错误或日志。

```js
window.dlcHost = {
  context(): Promise<{userId, nickName, packageId, packageVersion}>,
  sync(method, path, body?): Promise<any>,   // 只允许 /v1/study 的具体方法/路径；主进程加 bearer
  assistant(action, payload): Promise<any>,  // action: config|save|clear|run|cancel
  onAssistantProgress(callback): () => void,  // {requestId,status?...}
  uploadAnswerArtifact({title, filename, content}): Promise<ArtifactMetadata>,
  saveArtifact(artifactId, filename): Promise<{saved:boolean}>,
  openExternal(url): Promise<void>,          // 仅真实网页 http/https
  openResource(resource): Promise<void>      // raw 本地 agent 本轮返回的资源节点；由主窗口现有打开逻辑处理
}
```

- `sync` 仅允许：`GET /v1/study/memory`、`GET /v1/study/memory/context`、`PUT /v1/study/memory`、`PUT /v1/study/memory/enabled`、`POST /v1/study/memory/remember`、`GET|POST /v1/study/sessions`、`GET /v1/study/sessions/{sid}`、`POST /v1/study/sessions/{sid}/turns`、`POST .../turns/{tid}/{start|finish|stop}`、`POST .../takeover`；不传相对 URL、host 或任意路径；结果保持服务端 JSON/状态码语义（可抛带 code 的错误）。附件使用下面两个专用方法，不走 `sync`。
- `assistant` 映射到 raw 桌面现有本机 `assistant-service`（同一 OS 加密模型槽和 Python stdio worker）：`config/save/clear` 给 DLC 自己的模型设置界面；`run` 的 payload 复用现有 `{requestId,question,history}`，主进程注入 `platformToken` 和当前账号 scope；progress 转发到该 DLC 窗口；`cancel` 调用现有取消。`run` 仍由用户在本机提供的模型配置执行，不使用云端 key。DLC 不能调用 upload/reading/knowledge 等未暴露动作。
- `uploadAnswerArtifact` 是主进程将页面生成的非空文本保存为 `.md` 附件（multipart 到同步服务）并返回服务端元数据；仅用于把回答变成可跨端下载产物，不冒充 PDF/DOCX。`saveArtifact` 用主进程 bearer 下载到用户选择路径，路径由原生保存对话框决定，不把服务端路径暴露给页面。
- `openExternal` 仅经主进程 `shell.openExternal` 打开真实 http/https URL；平台资源节点 `openResource` 发回主窗口由现有 `openAssistantResource` 显示。DLC 页面不得自行开系统文件/窗口。
- 页面轮询同步会话；只有 `activeTurn.originDeviceId === 本窗口持久设备ID` 且状态 ready 时可 `start`，在本地 Agent 运行完成后 `finish`。监听进度仅显示状态，不写模型正文到同步服务；失败/停止按契约提交，迟到的 finish 409 `TURN_STALE` 直接丢弃。队列、接管与记忆开关语义遵守 [study-sync.md](../PezMax-Agent/docs/study-sync.md)。

## 分工与边界

服务端发布接口、桌面管理器和助手内容包互不预编。发布签名私钥只在实验室，不在仓库、客户端、日志或 URL。raw 桌面原有找资料助手保持原样；新 DLC 仅使用现有本机模型/Agent 桥，不把模型 key 写入 DLC、同步服务或云盘。
