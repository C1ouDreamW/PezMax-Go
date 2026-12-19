# 排行榜：账号创建时间与缓存

## 接口

| 接口 | 鉴权 | 是否返回 `createTime` |
|---|---|---|
| `GET /datum/user/rank` | 公开（桌面端匿名可读） | **不返回** |
| `GET /datum/rank` | 管理端 JWT + `datum:rank:createTime` | 返回 |

公开榜保持原有字段 `userId/userName/avatar/count/uploads`，避免未授权账号探测注册时间。
管理端接口在权限不足时返回 `403 permission denied`。

## 权限

新增权限码：

```
datum:rank:createTime
```

已加入 `bootstrap.DefaultPermissions()`，启动时自动同步到 `goadmin_permissions`，
按钮标识 `datum.rank.create-time`。超级管理员和 `admin` 账号默认直通。

## 缓存

- 公开榜缓存 key：`<prefix>:rank-state:v2`（原先无版本号）；
- 升级后旧 key 不再命中，随 TTL 自然过期，不需要手工清 Redis；
- 管理端接口**不走缓存**，直接查库，避免把带 `createTime` 的载荷写进公开缓存；
- TTL 由 `KADMIN_DATUM_STATE_TTL` 控制，默认 24h。

失效点（`invalidateDatumRank`）：

| 触发 | 位置 |
|---|---|
| 用户创建 | `datumUserCreate`（本次新增） |
| 用户资料/头像/昵称变更 | `datum_user_profile.go` |
| 封禁/解封、上传数调整 | `datumUserUpdate` |
| 用户删除 | `datumUserDelete` |
| 文件上传/删除/审核 | `invalidateDatumFiles` |
| 电子书上传/删除 | `datum_ebook.go` |
| 手动刷新 | `DELETE /datum/file-tree/cache` |

## Redis 不可用时

公开榜的行为是**明确 503**：

```json
{"code":7,"message":"排行榜暂不可用，请稍后重试"}
```

不返回空数组、不静默降级——避免用户把“故障”误认为“没有人上传”。
管理端接口同样返回 503。运维需要监控该状态码。

## 验证

```bash
# 无权限：403
curl -s -o /dev/null -w '%{http_code}\n' \
  -H "Authorization: Bearer $ADMIN_TOKEN" http://127.0.0.1:9033/datum/rank

# 有权限：带 createTime
curl -s -H "Authorization: Bearer $ADMIN_TOKEN" http://127.0.0.1:9033/datum/rank | jq '.data[0]'

# 公开榜：不应出现 createTime
curl -s http://127.0.0.1:9033/datum/user/rank | grep -c createTime   # 期望 0
```

单测：

```bash
go test ./internal/kadmin/ -run 'TestDatumRankRows' -count=1 -v
```

## 故障演练

```bash
docker compose stop redis
curl -s -o /dev/null -w '%{http_code} %{time_total}s\n' http://127.0.0.1:9033/datum/user/rank
# 期望 503，且日志有缓存错误
docker compose start redis
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:9033/datum/user/rank
# 期望 200，缓存自动回填
```
