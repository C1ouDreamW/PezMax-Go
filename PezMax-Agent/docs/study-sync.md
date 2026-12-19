# 学习助手同步后端（最小方案）

本服务只负责跨设备的**人格记忆、会话、产物和 Sources** 保存与执行协调。它不执行 Agent、不调用模型、不开放 Web Search/RAG/目录抓取，也不接受模型 API key 或 provider 配置。设备本地 Agent（现有 PezMax-Agent/Python 或客户端内置实现）使用自己的模型凭据执行回合。旧的服务端 `assistantd` 执行路线不是本方案的生产部署。

## 存储与身份

- 认证使用平台登录 bearer。服务只向部署时固定的 `/datum/user/getInfo` 校验身份，不接受客户端提供的 userId。内部目录键是 `issuer + subject` 的 SHA-256，不保存 token。
- 每个用户的数据在其独立目录：`memory.json`、`memory.md`、`session-order.json`、`sessions/<id>.json`，以及 `artifacts/<id>.bin` 和 `<id>.json`。无需关系数据库或助手业务表。
- 目录/文件为私有权限（0700/0600）；JSON 写入采用同目录临时文件、同步落盘、原子替换。每个用户一把进程内互斥锁，所有改动递增修订号。部署是单副本、本地盘或单写者卷；不做多副本共享文件系统锁，也没有离线 CRDT 合并。
- 模型玩家、模型地址、API key、Embedding/RAG 索引不进入此服务。请求 JSON 严格拒绝未知字段，所以带凭据字段的请求不会被悄悄存储。

配置：`STUDY_SYNC_ENABLED=true` 才提供认证 API（默认关闭），`STUDY_SYNC_LISTEN_ADDR` 默认 `127.0.0.1:9045`，`STUDY_SYNC_DATA_DIR` 必须是绝对路径，`STUDY_SYNC_PLATFORM_URL` 是固定平台根地址，`STUDY_SYNC_ALLOW_INSECURE_HTTP=true` 仅用于显式实验 HTTP。生产平台和传输默认要求 HTTPS。`GET /healthz` 总是返回 200；`GET /readyz` 仅在启用且数据目录可写时返回 200，关闭时 503；两者不暴露路径或密钥。

## 分配置的人格记忆

**新的自由记忆以 `memory.md` 为唯一事实来源**：`PUT /v1/study/memory/markdown` 的任意 Markdown 原文只写入 `memory.md`；`memory.json` 此时只保存 `enabled/revision/updatedAt/format:"markdown"` 元数据，**不复制 Markdown 正文**。这样未来的新偏好（作息、讲解风格、学习目标、工具偏好等）直接用 Markdown 扩展，不需要修改 Go 表结构或迁移 JSON。开启时 `GET /memory/context` 与 `GET /memory.md` 返回原文；关闭时 context 不返回内容、普通读取仍保留原文，重新开启恢复。直接更正 `memory.md` 是权威的（不会由 JSON 覆盖投影）。

Librarian 0.2.4 起界面**不再显式显示记忆入口/记忆管理页面**；记忆只在启用时作为隐性上下文注入本机回合。以下旧的**结构化兼容接口**继续保留给历史客户端和签到/课程等固定字段：其 `memory.json` 是唯一事实来源，服务端每次写入生成 `memory.md` 投影；调用旧 `PUT /memory` 或 `/remember` 会切回 legacy 结构化格式并清空 Markdown 自由格式。初始文档 `enabled=true, revision=0`，其余为空；关闭并**不删除**内容。

```json
{
  "enabled": true,
  "revision": 3,
  "updatedAt": "2026-12-19T12:00:00Z",
  "major": "计算机科学与技术",
  "grade": {"value": "大二", "asOfTerm": "2026秋"},
  "courses": [{
    "id": "course_gaoshu_2026",
    "name": "高等数学",
    "term": "2026秋",
    "status": "active",
    "examAt": "2027-01-10T09:00:00+08:00",
    "attempts": [{
      "id": "attempt_regular_1", "kind": "regular", "status": "planned",
      "examAt": "2027-01-10T09:00:00+08:00", "note": "期末考试"
    }]
  }],
  "preferences": [{
    "id": "pref_ppt_style", "topic": "ppt.style", "value": "红旗飘飘、花里胡哨",
    "scope": "PPT", "source": "用户明确要求"
  }]
}
```

- `status` 的课程值为 `active|done|retake|archived`；尝试的 `kind` 为 `regular|retake`，`status` 为 `planned|pending|done|unknown`。补考是同一课程下的新尝试，原尝试不覆盖。时间用带时区的 RFC3339；日期过去不等于自动通过，服务端不替用户猜状态，也不自动改状态。Agent 负责结合时间提问/确认。年级附 `asOfTerm`，避免旧年级被当成当前值。
- 偏好是 `topic/value/scope/source` 的可扩展记录；默认 PPT 学术清晰风格是产品默认提示，不自动写成用户记忆；用户明确偏好（例如花哨风格）才记录覆盖。文本与条目数量有界；不规定风格枚举。
- `GET /v1/study/memory`（管理视图）：返回完整文档，开关关闭时也返回记录。
- `GET /v1/study/memory/context`：开关关闭时只返回 `{enabled:false, revision}`，**不返回任何记忆内容**；开启时返回 `{enabled:true, revision, memory, markdown}`。客户端只有在此接口为 enabled 时才能把记忆用作 Agent 上下文。
- `GET /v1/study/memory.md`：带鉴权的 Markdown 视图。
- `PUT /v1/study/memory/markdown`：body `{baseRevision, markdown}`，任意 UTF-8 Markdown 字符串（最大 128 KiB；允许空串清空）；保留 enabled，递增 revision，仅原文存 `memory.md`。未知字段/非法类型 400，版本过期 409 `REVISION_CONFLICT`。未来 Agent 自动偏好写回应使用该接口，不自动覆盖用户明确更改。
- `PUT /v1/study/memory`：用户手动整份更新，body 为 `baseRevision + major/grade/courses/preferences`（不得传 enabled/revision/updatedAt）。关闭时仍允许用户纠正、清空记录。客户端为当下真实用户直接操作。
- `POST /v1/study/memory/remember`：Agent 的自动记忆写入，body 同上。服务端检查当前 enabled：关闭时返回 409 `MEMORY_HIBERNATED` 且不改文件。Agent 应先读取 context，再做合并并带 `baseRevision` 提交。关闭状态下客户端不注入、不发送自动更新。
- `PUT /v1/study/memory/enabled`：body `{enabled, baseRevision}`，仅切换开关并递增 revision。反应开关的打开/关闭各端设置一致。
- 所有内容更新需要 `baseRevision` 等于当前 revision；否则 409 `REVISION_CONFLICT`，带 `currentRevision`，不覆盖别人的修改。写入后 revision+1、updatedAt 更新。

## Sources 契约

助手消息的 `sources` 是同一份会话 JSON 的数据，跨端同步；不是服务端生成的来源。只有本地 Agent 实际检索并使用的证据才能进入列表；没有检索/证据时 `sources: []`，前端不显示 Sources 区块。

```json
{
  "id": "s1",
  "kind": "catalog_file",
  "title": "2024 年高等数学期末试卷结构",
  "href": "https://example.invalid/persistent-link",
  "resourceId": "1007",
  "revision": "64位小写sha256",
  "documentId": "32位小写hex",
  "location": 2
}
```

- `kind`: `web|catalog_file|catalog_ebook|knowledge`。每项必须有 `id` 和 `title`；`sources` 最多 20 条，消息内 `id` 唯一，建议按实际使用顺序 `s1...`。
- `web` 必须带真实 `href`，其他 kind 的 `href` 可选；只接受 http/https，拒绝 userinfo、`javascript`/`data`/`file` 等协议。链接必须来自真实工具结果，不能由模型编造。不要保存带 bearer、API key、长期 token 的地址。
- `catalog_file/catalog_ebook` 必须带数字 `resourceId`；平台文档通过登录态按资源 ID 在另一端解析/打开，`href` 若将来会过期则不应作为唯一链接，客户端优先用资源 ID。`knowledge` 必须带本地知识文档 `documentId`，可带 `location`；它只对拥有该本机索引的设备可打开。`revision` 可选（64 hex），用于显示/防旧文档。
- 服务端只做形状、长度、协议与隔离校验，不抓 URL、不检测模型编造的标题，也不访问外部。来源记录不含正文、原文引用、推理、工具参数。

## 会话与本地执行归属

```json
{
  "id": "ses_...", "title": "...", "version": 5,
  "createdAt": "...", "updatedAt": "...", "activeTurnId": "turn_...",
  "messages": [{
    "id": "msg_...", "seq": 1, "role": "user", "text": "...",
    "turnId": "turn_...", "createdAt": "...",
    "sources": [], "attachments": []
  }],
  "turns": [{
    "id": "turn_...", "requestId": "<客户端幂等键>",
    "originDeviceId": "<本机安装ID>", "state": "ready|running|queued|completed|failed|stopped|superseded",
    "generation": 1, "userMessageId": "msg_...",
    "assistantMessageId": "msg_...", "createdAt": "...",
    "startedAt": null, "finishedAt": null
  }]
}
```

`deviceId` 是每台安装随机生成的稳定安装标识，不是密钥；同一用户的设备通过它证明执行归属，服务端用用户 bearer 隔离所有数据。只有 `activeTurnId` 指向的回合可执行，状态只能为 `ready` 或 `running`；其他待执行回合是 `queued`（`generation=0`，就绪时服务端分配单调递增的 generation）。单会话同一时间只允许一个活动回合，避免两台设备同时调用模型或重复计费。

- `POST /v1/study/sessions` body `{title?}`，201 创建完整会话（`version=1`，默认标题）。
- `GET /v1/study/sessions`：当前用户会话摘要列表（id/title/version/updatedAt/activeTurn 等），无需全量消息。顺序优先使用用户手动拖动后的 `session-order.json`，新会话头插；没有保存顺序时按更新时间倒序。**不按科目分组**。
- `PATCH /v1/study/sessions/{sid}` body `{title}`：重命名会话，`title` 去首尾空白后非空且≤200 字节，version+1；其他用户 404。
- `DELETE /v1/study/sessions/{sid}`：删除已终态（`activeTurnId` 为空）的会话并从手动顺序中移除；有活动/排队回合时 409 `TURN_STALE`，其他用户 404。
- `PUT /v1/study/sessions/order` body `{ids:[sid...]}`：保存当前用户的手动顺序。必须恰好包含所有现存会话各一次；缺失/陈旧集合 409 `REVISION_CONFLICT`，重复/非法 400。顺序跨重启保留，不改变 messages/turns。
- `GET /v1/study/sessions/{sid}`：完整会话，其他用户得到 404。
- `POST /v1/study/sessions/{sid}/turns` body `{requestId, deviceId, text}`，始终先追加 user 消息。同会话没有活动回合时新回合立即 `ready` 并获得 generation；已有活动回合就 `queued`。**即使排队也是成功接受**，返回 202 `{turn, replayed, version}`。同一 requestId 重试必须幂等：同设备同文本返回原回合 `replayed=true`，不重复消息；不同 payload 重用 requestId 返回 409 `REQUEST_REUSED`。请求 ID/设备 ID 为 8–128 个安全字符，文本非空且有界。
- `POST /v1/study/sessions/{sid}/turns/{tid}/start` body `{deviceId, generation}`：仅 originDeviceId 匹配且当前活动 `ready` 时改为 `running`，幂等；否则 409 `TURN_STALE` 或 403 `TURN_OWNER`。
- `POST /v1/study/sessions/{sid}/turns/{tid}/finish` body `{deviceId, generation, state, text?, sources?, attachments?}`：仅原设备可完成当前活动回合。`state=completed` 必须给非空 `text`，追加 assistant 消息（含 Sources 和附件元数据）并标 completed；`failed`/`stopped` 标终态、不追加助手消息。变了 generation/已被接管/已结束的迟到提交返回 409 `TURN_STALE`，**不能覆盖新回合或写助手消息**。终态后激活最早排队的回合为 `ready` 并分配 generation。返回 200 `{turn, version}`。
- `POST /v1/study/sessions/{sid}/turns/{tid}/stop` body `{deviceId, generation}`：同一用户的任意设备可显式请求停止当前活动回合；标 stopped、不写助手消息并激活下一个排队回合；对旧 generation 返回 409。原设备真正停止本地执行前，界面显示已请求停止；迟到提交被 stale 拒绝。若没有排队回合，activeTurnId 为空。
- `POST /v1/study/sessions/{sid}/turns/{tid}/rewrite` body `{requestId, deviceId, text?}`：仅可替换**最后一个且已终态**的回合（无活动回合）。`tid` 必须仍存在且是最新终态回合；`text` 省略表示重写助手回答（用户原文保留），提供则修改用户请求后重发（去首尾空白、非空有界）。服务端删除旧回合及其 user/assistant 消息，以新 turn ID/当前 `requestId`/调用设备生成新的 ready 回合并激活；只允许在最新用户消息修改并重发，编辑更早消息由客户端开启新会话分支。若替换的是首轮（或该会话只有一轮），标题随新用户请求更新。幂等：同 requestId 同设备/文本 replay；requestId 复用不同内容 409 `REQUEST_REUSED`。其他用户 404。非最新/仍有活动回合 409 `TURN_STALE`。
- `POST /v1/study/sessions/{sid}/takeover` body `{requestId, deviceId, text}`：有活动回合时显式“停止并接管”。旧活动回合标 `superseded`，新请求追加 user 消息并以**更大的 generation** 立即成为调用者设备的 `ready` 回合，不先于它执行队列中的回合；排队项保留顺序。没有活动回合返回 409 `NO_ACTIVE_TURN`（走普通 turns）。重复 requestId 仍遵守幂等规则。返回 202 `{turn, replayed, version}`。
- 除 `rewrite` 明确替换最后一个终态回合外，所有改变 version+1，历史 messages/turns 保留。`start/finish/stop` 不带 baseVersion，服务端在锁内检查活动 id、设备与 generation；消息序号只在服务端分配。设备用 GET 会话轮询状态/游标。原设备离线或静默不表示完成，界面显示最后同步时间/终态。会话默认标题（`新会话`/`新的学习会话`/空）在首条用户消息创建时由原文生成（折叠空白、去 Markdown 前缀、最多 28 字符含省略号）；显式标题不被覆盖。
- 排队的新要求属于发起它的设备；该设备在前一回合终态后看到自己的 queued 回合变为 ready，再使用**自己本机模型/key**执行并 finish。其他设备不借用、不读取其模型配置。

## 产物（附件）

- `POST /v1/study/artifacts`：认证后的 multipart/form-data，必有一份 `file`，可有 `title`；上限默认 16 MiB/份，每用户默认 64 MiB。返回 201 `{id, title, filename, mediaType, size, sha256, createdAt}`。文件名只作为显示元数据清理，真实落盘名是服务端 ID。超限 413 `ARTIFACT_TOO_LARGE`，配额 409 `STORAGE_LIMIT`。
- 文件落盘前写临时文件并原子替换，元数据 sidecar JSON；只有所属用户可按 ID 下载。`GET /v1/study/artifacts/{id}` 认证下载原字节，带 `Content-Disposition: attachment`、安全 MIME、`nosniff`、`Content-Length`，不执行上传内容，不暴露本地路径。另一用户按 ID 得到 404。
- finish(completed) 的 `attachments` 是已上传 artifact ID 列表；服务端解析元数据随 assistant 消息保存，另一设备读会话后即可下载。附件文件不塞进 JSON，JSON 只保存会话、人格、Sources 和索引。

## 错误和范围

公开错误用固定 code（如 `INVALID_INPUT`, `REVISION_CONFLICT`, `MEMORY_HIBERNATED`, `REQUEST_REUSED`, `TURN_STALE`, `TURN_OWNER`, `NO_ACTIVE_TURN`, `ARTIFACT_NOT_FOUND`, `ARTIFACT_TOO_LARGE`, `STORAGE_LIMIT`, `NOT_FOUND`）和固定中文说明；不返回上游身份响应体、bearer、token、原始 SQL/文件系统错误、模型输出或 provider 诊断。401 无效身份，404 隔离资源，400 输入，409 状态/修订冲突，413 容量。所有响应 `Cache-Control: no-store`。

不包含：模型调用/代理、DSH worker、RAG 索引同步、Web Search 服务、平台题库读写、端到端加密、跨用户共享、离线合并、多副本分布式锁、版本历史回滚。管理员清理/保留策略由独立运维流程处理，本服务没有生产业务库权限。
