# 学习同步后端验收记录（2026-12-19）

状态：**最小同步后端已实现并在 ARCH 实验室实际部署验证**。模型执行、RAG 索引和 API key 不在云端；前端接入尚未在本轮完成。当前已验证的是后端、文件持久化和本地 Agent 的 Sources 输出契约，不是真实模型生成质量或 Electron UI。

## 代码与测试

- 最小服务位于 `studysync`（HTTP、用户隔离、记忆/会话/状态机、文件/附件存储与验证），入口 `cmd/studysyncd`；接口与边界见 [study-sync.md](study-sync.md)。不导入 DSH/Node/模型密钥/PostgreSQL 运行时；身份复用现有固定 `/datum/user/getInfo` 解析。
- 部署模板：`deploy/docker-compose.studysync.yml`（独立卷，profile `sync`，默认 OFF，无宿主端口）、`deploy/Dockerfile.studysyncd`（仅 Go 二进制）。
- 工人提交 `f1496e8` 经合并前审阅、合并到 `feat/assistant-dlc` 的 `dc000f1`。Lead 在合并树复跑：`go test ./studysync/... ./cmd/studysyncd -count=1`、`go vet ./studysync/... ./cmd/studysyncd`、`go test ./assistant/identity -count=1` 均成功。
- Python Agent（设备侧）新增 `sources.py`：目录助手结果从本轮实际资源构造 source（保留业务 ID，不复制私有 URL/预览字段）；RAG 从已核验 citations 构造 source；平台 enrich 重验后把来源更新为平台文档资源引用；`AskResult` 保留 `sources` 数组。核心 54 项（含新增 Sources 测试）、服务 34 项全通过。不宣称本轮真实模型运行了 Sources。
- `node --test PezMax-Agent/deploy/studysync-deploy.test.mjs` 通过；原有部署契约测试仍保留。

## ARCH 实验室真实部署

- 从 `dc000f1` 构建镜像 `pezmax-studysync:lab-study-dc000f1`，运行用户 `10001:10001`、只读根文件系统、无宿主公网/默认发布；唯一本机探测关系为 lab 的 `127.0.0.1:39045 -> 9045`。
- 存储卷 `pezmax-studysync-data` 挂载到 `/var/lib/studysync`。实测 `/healthz` 200，`/readyz` 200，容器健康 `healthy`。
- 两账号 token 经固定平台 `getInfo` 解析。无需任何模型 key/DSH；未接入生产。
- Linux 文件权限实测：数据根和用户子目录 `700`、JSON/MD/附件 `600`，所有者均为服务用户；无业务库表、无模型密文。

## 实测流程

使用实验 A/B 真实账号 token 和同一 A 账号的两个 deviceId（Desktop/Android 模拟）：

1. 无 token → 401 `AUTH_REQUIRED`；无效 token → 401 `AUTH_INVALID`，响应不含 token。B 的初始记忆看不到 A 的专业/偏好。
2. A 写入结构化记忆：专业、年级（带截至学期）、3 门课程（active/done/retake，补考是同一课程的新 attempt）、红旗飘飘花哨 PPT 偏好；JSON 与 Markdown 同次生成。未知字段 `apiKey` 的更新被 400 拒绝且 revision 不变。
3. 关闭记忆：revision 递增；`GET /memory/context` 不返回任何内容字段；`POST /memory/remember` 409 `MEMORY_HIBERNATED` 且不写入；手动 PUT 纠正仍可；重新打开后 remember 生效。最终 revision 10，2 条偏好。
4. 会话：A 的 Desktop 回合 `ready→running`（generation 1）；A 的 Android 设备新请求以 `queued` 接受（202），不并发执行。重复 requestId 返回 `replayed=true` 且消息不重复；不同文本重用 requestId 409。
5. Desktop 上传 ARCH 实验室已有真实 PDF `基础会计2026.pdf`（resourceId 1052；实际从实验 MinIO 复制的文件 221159 字节），完成时附带 catalog sources 和附件。会话变为下一条 Android 回合 `ready`（generation 2）。A 的 Desktop 代 Android finish 得 403 `TURN_OWNER`；Android 设备自己 start+finish 成功。会话最终 4 条消息，两个助手消息分别带 2 条与 1 条 `catalog_file` Sources，附件元数据 sha256 随消息同步。
6. 同一用户另一 device 可下载该附件：字节数/SHA-256 与实验副本一致，`Content-Disposition: attachment`、PDF 类型、`nosniff`；其他账号按 artifactId 得 404 `ARTIFACT_NOT_FOUND`，按会话 ID 得 404 `NOT_FOUND`。
7. 接管：旧 running 回合被标 `superseded`；新设备用新请求立即得更大的 generation 2 `ready`。旧设备迟到 finish 得 409 `TURN_STALE`，无助手消息写入。任意同用户设备对当前 generation 显式 stop 成功，后续 finish 也 409 `TURN_STALE`。
8. 重启 `studysync` 容器后再次用真实 token 读取：revision 10、3 课程/2 偏好、会话四条消息、旧接管/停止状态、附件 221159 字节与 SHA-256 全保留；隔离仍成立。

## 实验室数据、旧路线与未验证项

- ARCH 约 27 GB 可用；MinIO 对象桶约 452 KB，46 份 file、7 本 ebook 以测试夹具为主。实际复制到实验私有目录的两份有效 PDF 为 `笔迹联调示例.pdf`（1051，1240 B）与 `基础会计2026.pdf`（1052，221159 B）。**实验室没有高数真实试卷/文档**；Sources 高数结构仅用测试夹具验证字段，不能写成真实高数考卷联调。
- 已关闭 ARCH kadmin 旧 `/datum/assistant` 路线（`enabled=false`，旧 profile 返回 503 `ASSISTANT_UNAVAILABLE`）；旧 assistantd 与旧 assistant-postgres 容器停止，卷保留。原平台 getInfo 和目标目录读取仍 200，新同步服务仍正常。
- 未验证/未包含：真实 LLM 回合的 Sources 生成与 Electron/Android 展示（前端未接）、高数文档的真实检索/链接跳转、16 MiB 大附件实测、离线冲突合并、多副本服务、删除/保留策略。单机同步服务只支持一个写实例；跨设备在线同步与本地执行归属已实测。
