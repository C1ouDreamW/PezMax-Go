# `@pezmax/dsh-study` — PezMax 目录-only 学习预设

兼容 DSH `^0.3.0-rc.4` 的私有 preset bundle：只读平台资料目录、时间/学习背景上下文与压缩。**不挂载任何 Skill、不写文件、不管理科目或会话**；遗留的 `subject-manager` / `manage_subjects` / subjects 工具与安装逻辑已移除。

当前 Librarian（内嵌 DLC）使用 Python `PezMax-Agent` 固定工具 `search_resources` 与 `create_document`；本目录是旧的 DSH preset 组合，不包含文档生成工具，也不承载新的文档 skill。新固定 skill 说明见 [`docs/study-assistant-skills.md`](../../docs/study-assistant-skills.md)。

## 组成

| 组件 | 作用 |
|---|---|
| `cordis.patch.yml` | 注册默认 preset `pezmax-study`；组合 persona、time-context、`@pezmax/dsh-study`、compaction 与 tool-result-pruner。无 `dsh-skill` / `dsh-tool-skill` 行。 |
| `src/plugin.js` | 在 `agent/created` 时对每个 Agent 自己的 `ctx` 执行 `restrict({ allow: [] })` 并注册 `search_resources`；在真实用户消息的 `agent/pre-step` 注入一条有界学习背景（来源 `pezmax-study-profile`，非新用户指令）。 |
| `src/catalog.js` | 唯一可执行工具。固定宿主目录基址和查询接口，只返回已审核目录元数据；不返回路径/正文/凭据，不访问任意 URL，不调用管理/写入接口。 |
| `src/config.js` | 显式解析宿主环境 JSON；目录 URL/tokenEnv 与学习背景必须显式提供，凭据只在请求时从命名环境变量解析。 |
| `src/projection.js` | SDK 会话事件投影为公共 `message` / `progress`，不输出 thinking、原始工具参数、工具正文或凭据。 |
| `test/` | `node --test test/*.test.js`：manifest/preset、host config、plugin、目录查询边界、projection 脱敏。 |

无第三方 npm 运行时依赖。包不含 `skills/`、`src/subjects.js`、科目工具或真实进程 smoke 脚本。

## 宿主配置

```powershell
$env:PEZMAX_DSH_CONFIG = '{"catalog":{"baseUrl":"https://example.test/api","tokenEnv":"PEZMAX_CATALOG_TOKEN"},"studyProfile":{"text":"当前学习背景","maxChars":480}}'
$env:PEZMAX_CATALOG_TOKEN = '<由宿主环境提供，不写入仓库>'
```

`configEnv` 默认 `PEZMAX_DSH_CONFIG`，可改环境变量名。未知字段、内嵌凭据/query/fragment、非法 tokenEnv、超界或空背景 fail-closed；凭据只通过环境变量引用，不落配置/历史/输出。

## 工具边界

- 普通回合模型只见 `search_resources`；没有 Skill 入口、没有隐藏工具、没有 `manage_subjects`，任何斜杠文本都不会额外授权工具。
- 仅 GET 固定目录文件/电子书/书签列表，每类有页数/条数/响应体/超时上限，只会返回通过状态与字段校验并清洗链接的元数据；不扫描文件正文、不做 OCR、不出题、不生成文档、不管理科目/会话。
- preset 不挂载 Shell、文件系统、文件搜索、Web fetch、jobs、workflow、subagent、schedule、goal、plugin manager；每 Agent 的 allow-empty restriction 屏蔽宿主组合带入的工具，同 scope 自己的只读注册保持可用。

## 验证与边界

```powershell
node --test test/*.test.js
```

本目录历史真实进程 smoke 曾验证 DSH 加载/恢复与旧的科目 Skill 生命周期；随着产品取消科目管理与固定 `subject-manager` 被移除，相关脚本/测试/安装资产已删除。当前测试为离线单元/边界测试；未声称已用 DSH 真实进程复跑新的无 Skill 组合，也未安装到任何真实用户 profile。实际 PezMax 学习助手功能由嵌入 DLC + Python Agent 的测试与验收记录覆盖（见 [`docs/dlc-verification.md`](../../docs/dlc-verification.md)）。
