# PezMax CLI

一个面向 DSH 等本地 Agent 的小型 `pezmax` 工具，外加同名的本地复习工作区命令。它负责资源检索、下载和工作区清单；**不包含模型、对话、记忆、Embedding、同步服务、管理接口或任意 URL 抓取**。

设计说明见 [docs/exam-review-architecture.md](../docs/exam-review-architecture.md)，配套 Agent 工作流见 [skills/exam-review/SKILL.md](../skills/exam-review/SKILL.md)。

## 安装

需要 Go 1.22 或更高版本。

```powershell
cd PezMax-CLI
go build -o pezmax.exe ./cmd/pezmax
# 把当前目录加入 PATH，或把 pezmax.exe 复制到 PATH 中
pezmax --help
```

Linux / macOS：

```sh
cd PezMax-CLI
go build -o pezmax ./cmd/pezmax
install -m 0755 pezmax ~/.local/bin/pezmax
```

也可以在本目录运行 `go install ./cmd/pezmax`。筛选命令和查看命令是公开只读接口，不需要登录；下载需要 PezMax 平台的登录会话。

## 服务地址与登录

服务地址来自（优先级从高到低）：

1. `--base-url URL`（`auth login` 成功后保存到配置）；
2. 环境变量 `PEZMAX_BASE_URL`；
3. 登录配置文件。

首次登录由**用户在终端**运行，不要把密码或令牌贴进对话：

```powershell
pezmax auth login --base-url https://your-pezmax.example --username your-name
```

命令会取一张验证码图片并保存到临时目录，打印路径，随后交互询问密码、验证码。登录成功只输出用户名、服务地址和过期时间，**不输出令牌**。配置默认位于系统用户配置目录下的 `pezmax/config.json`（Windows 通常为 `%APPDATA%\pezmax\config.json`），权限只允许当前用户读写；`PEZMAX_CONFIG` 可改路径。`PEZMAX_TOKEN` 可直接覆盖配置文件中的令牌，适合临时会话。

```powershell
pezmax auth status
pezmax auth logout
```

`auth login` 是给用户操作的交互命令；Agent 在任务中只调用 `auth status`，缺登录时请用户自己完成登录后重试。

## 查找、查看与下载

所有数据命令输出 JSON；失败时写入 stderr，形状为 `{"ok":false,"error":{"code":"...","message":"..."}}`。

```powershell
# 关键词可带筛选；至少提供一个条件
pezmax search "高数" --subject "高等数学" --school "示例大学" --type 期末 --year-from 2022 --year-to 2026 --limit 20
pezmax search --school "示例大学" --subject "线性代数" --page 2 --limit 20
pezmax show file-1001
pezmax download file-1001 --out .\复习\materials\pezmax
```

`search` 返回 `resourceId`、标题、科目、学校、年份、资料类型、格式和大小，**不返回存储 URL、上传者或审核信息**。`--limit` 为 1–50，`--page` 从 1 开始；结果中的 `total`、`hasMore`、`omitted` 用于判断是否还有下一页或当前页有无效行。命令行内置的 `--type` 可传数字或名称：

| 数字 | 名称 |
|---|---|
| 1 | 期末 |
| 2 | 期中 |
| 3 | 补考 |
| 4 | 资料 |
| 5 | 其他学校 |
| 6 | 神秘文件 |
| 7 | 电子书（旧数据中的分类） |

`show` 只接受 `file-<数字>`（也接受纯数字）并验证返回的资源 id 一致。`download` 先读取公开元数据，再以登录用户身份请求固定的 `/datum/download/file?fileId=`；平台因此仍能记录下载。`--out` 是目录，文件名固定为 `file-<id>-<清理后的标题>.<扩展名>`，既防路径穿越也便于从清单识别 PezMax 来源。相同内容重复下载返回 `alreadyPresent: true`；内容不同则默认拒绝覆盖（需要 `--force`）。下载上限 2 GiB，文件写入同目录临时文件后再原子重命名。

## 复习工作区

工作区是一个由用户拥有的普通目录，不是数据库：原始材料留在磁盘上，清单与缓存不进入对话记忆，也不上传到 PezMax。

```powershell
pezmax workspace init D:\ExamReview
# 把老师/同学/网上的材料放进 D:\ExamReview\materials
# 把上一步下载的卷子放进 D:\ExamReview\materials\pezmax
pezmax workspace inventory D:\ExamReview
```

- `init` 只创建 `materials/`、`materials/pezmax/`、`derived/`、`output/`、`.exam-review/` 和空的 `.exam-review/manifest.json`；**不会移动、改写或删除已有文件**。
- `inventory` 扫描工作区（排除 `.exam-review/`、`derived/`、`output/`、常见版本库/依赖目录），计算 SHA-256，生成完整清单 `.exam-review/manifest.json`。终端输出有界：默认最多列 100 条（`--limit 0..500`），`omitted` 表示没有展开的数量，完整信息始终在清单里。
- 文件名形如 `file-<数字>-...` 的文件会标记为 `origin: "pezmax"` 与对应 `resourceId`；其余为本地材料。
- 相同内容出现在多个路径时归入 `duplicateGroups`，清单保留所有原始路径，不主动删除重复文件。
- 清单结构：`schemaVersion`、`generatedAt`、`summary {files, bytes, byKind, duplicateGroups}`、`sources [{path, bytes, sha256, kind, origin?, resourceId?}]`、`duplicateGroups [[path...]]`。

`materials/` 是推荐投放区，但 `inventory` 会接受工作区根目录下任意非保留路径的文件，所以把杂资料直接丢进工作区也能工作。重复运行会重建清单；重命名的文件会表现为旧路径消失、新路径出现，哈希相同的文件仍会被识别为重复组。

## 边界与验证

- 只调用固定目录接口：`GET /datum/file/list`、`GET /datum/file/{id}`、`GET /datum/download/file?fileId=`、登录用的固定 `/datum/user/*` 接口；不暴露任意 HTTP 方法、路径或上传接口。不跟随重定向。
- 搜索不发送令牌；`show` 使用公开接口；`download` 与 `auth status` 才发送 bearer。令牌不会出现在 stdout、stderr 或清单里。
- 不读取正文、不做 OCR、不生成题目、不管理账号、不写入平台；分析由 DSH 里的 skill 完成。
- `PezMax-CLI` 只依赖 Go 标准库和 `golang.org/x/term`（仅在终端中隐藏密码输入）。

```powershell
go test ./... -count=1
```

测试使用本地 HTTP 假服务，覆盖筛选与分页字段、隐私字段剔除、路径安全、登录令牌不输出、下载幂等/覆盖保护、工作区清单与重复组。
