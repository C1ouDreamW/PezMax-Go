# `exam-review` — 目录式期末复习 skill（DSH）

把“PezMax 上找卷子”和“在本地目录里做证据分析”连成一套工作流：PezMax 只提供可检索的资料；DSH 读取老师、同学和 PezMax 的混合材料，产出有来源的覆盖表、高频考点、预测和（按需）标注为生成的模拟卷。

## 安装

1. 在 [PezMax-Go](https://github.com/PezMax/PezMax-Go) 的 `PezMax-CLI/` 构建 `pezmax` 并加入 PATH：

   ```powershell
   cd PezMax-CLI
   go build -o pezmax.exe ./cmd/pezmax
   pezmax --help
   ```

2. 把整个 `skills/exam-review/` 目录放到 DSH 的本地 skill 扫描根下，保持目录结构不变：

   - 用户级：`~/.dsh/skills/exam-review/`（Windows 为 `%USERPROFILE%\.dsh\skills\exam-review\`）；
   - 或某个项目级：`<项目根>/.dsh/skills/exam-review/`。

   DSH 的 `skill-filesystem` provider 会发现 `SKILL.md`；本包不需要改宿主代码或安装 DSH preset。需要在会话里有 shell 与文件读写工具，skill 本身不授予权限，也不包含任何模型/网络凭据。

3. 首次使用前由用户在终端登录 PezMax（公开 `search`/`show` 无需登录，`download` 与 `auth status` 需要）：

   ```powershell
   $env:PEZMAX_BASE_URL = "https://your-pezmax.example"  # 或用 --base-url
   pezmax auth login --username your-name
   pezmax auth status
   ```

   登录是交互式的：验证码图片保存到临时路径，密码在终端隐藏输入；不要把密码或 session token 发到对话里。公共搜索不需要登录。

## 怎么触发

在 DSH 里直接说需求即可，例如：

- “用 PezMax 找一下示例大学高等数学近几年的期末卷和补考卷，先别下载，给我候选。”
- “把 D:\ExamReview 里老师发的、同学整理的资料和这些卷子一起分析：哪些是高频考点？哪些只是猜测？”
- “基于这个复习目录出一份模拟卷，标注它只是生成题，不是真题。”

没有指定目录时 skill 会先问你；不要让它把随意的代码仓库当成复习目录。第一次深度分析会先运行 `pezmax workspace init <目录>`，然后在 `materials/` 放材料。`materials/pezmax/` 留给从 PezMax 下载的卷子。

## 包内容

| 文件 | 内容 |
|---|---|
| [`SKILL.md`](SKILL.md) | 轻量找卷与目录深析两条路径、工具使用规则、必须遵守的证据与安全边界 |
| [`references/search-playbook.md`](references/search-playbook.md) | 多查询策略、分页/停止、候选筛选、下载与再盘点 |
| [`references/evidence-rubric.md`](references/evidence-rubric.md) | 来源分层、按份去重、样本量与强度标签、措辞边界、模拟卷约束 |
| [`references/output-templates.md`](references/output-templates.md) | 覆盖清单、高频表、预测、模拟卷模板与完成自检 |

工作区约定（由 `PezMax-CLI` 的 `workspace` 命令维护）：

```text
<workspace>/
  materials/          # 原始资料；PezMax 下载在 materials/pezmax/
  derived/            # 可重建的文本/OCR 缓存，不进入来源统计
  output/             # 分析产物
  .exam-review/manifest.json   # 相对路径、SHA-256、大小、类型、来源、重复组
```

## 验证

PezMax-Go 的 `PezMax-CLI` Go 测试会检查 `SKILL.md` 的 frontmatter、必需护栏与 references 是否齐全；`go test ./... -count=1` 通过。skill 的语义质量（证据判断是否恰当）才是主要验收项，应使用一份真实的多来源复习目录做端到端试跑，并人工抽查引用是否能回到文件/页/题号。未在真实 DSH 用户 profile 中声称安装或端到端验收；那是交付后的集成验证步骤。

设计取舍见 [轻量复习架构](https://github.com/PezMax/PezMax-Go/blob/feat/dlc-center/docs/exam-review-architecture.md)（PR 合入后以主干路径为准）。
