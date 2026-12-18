# 平台用户状态字典与封号真源设计说明（R3）

## 1. 背景与现状问题

1. **命名与值域冲突**：`goadmin_dict_type` 中原有的 `sys_status`（取值 `enable` / `disable`）被后台管理员表 `goadmin_users`（`UserManagementView.vue`）直接消费；而桌面端/平台用户表 `ptmj_user.status` 使用 `char(1)`，且语义与 RuoYi 相反（`'1'` 表示正常、`'0'` 表示封禁）。若直接将平台用户绑定到 `sys_status` 或篡改 `sys_status` 值域，会破坏后台管理员账号管理。
2. **页面未绑定字典**：`PlatformUserListView.vue` 原先将 `status` 渲染成裸文本框，管理员需手动记忆 `'0'` / `'1'` 含义。
3. **字典管理页语义噪音**：`DictionaryManagementView.vue` 原先直接将内部编码（如 `sys_status`）作为副标题主线索，抽屉暴露无消费方的 `CSS 类`（`cssClass`）输入框，且默认种子文案为英文（`Status` / `Enable` / `Male`）。

## 2. 三方案对比与选型结论

| 维度 | 方案 A：继续使用字典驱动展示与选项（本次采用） | 方案 B：简化为前后端代码常量枚举 | 方案 C：字典页纯只读说明 |
| --- | --- | --- | --- |
| 平台用户页体验 | 搜索下拉、列表彩色标签、新建默认值、编辑单选与快捷封禁/解封均由 `ptmj_user_status` 字典驱动 | 页面改写为硬编码枚举，与现有字典模块割裂 | 仍需另行维护前端硬编码状态文案 |
| 字典管理页价值 | 真正承担平台用户状态文案、颜色、默认值与排序配置职责 | 字典模块沦为空壳，存在维护冗余 | 写接口需裁剪或禁用，容易影响后台管理员 `sys_status` |
| 运行时安全边界 | **封号唯一真源仍为 `ptmj_user.status`**；后端登录与鉴权不查询字典表，字典误删/停用绝不放行封禁账号 | 无字典查询依赖 | 无字典查询依赖 |
| 实施与维护代价 | 幂等补充 `ptmj_user_status` 种子 + 前端停用/缺失兜底，改动收敛且零迁移破坏 | 改动最小，但放弃后台字典配置能力 | 需改动权限与路由契约，易与 RBAC 种子冲突 |

**结论**：采用 **方案 A（专用字典 `ptmj_user_status` + `ptmj_user.status` 唯一运行时真源 + 停用/缺失双层兜底）**。

## 3. 核心契约与防误操作设计

### 3.1 唯一封号真源（Single Source of Truth）

- **数据库真源**：`public.ptmj_user.status`（`'1'` 正常，`'0'` 封禁）是平台用户封禁与解封的**唯一真源**，不存在第二张状态表或双写字段。
- **鉴权零字典耦合**：桌面端登录（`POST /datum/user/login`）与会话校验（`datumRequireAuth` -> `/datum/user/getInfo` 等所有鉴权接口）直接判断 `user.Status == "0"`：
  - 已登录用户一旦被置为 `'0'`，下一次请求立即返回 `401`（`账号已被停用`）；
  - 重新登录立即返回 `403`（`账号已被停用`）；
  - 回归单测 `TestBanEnforcementUnaffectedByDictionaryMisconfiguration` 验证：即使 `ptmj_user_status` 字典项被停用、篡改取值乃至整组删除，被封禁账号依然被严格拦截，绝不会因字典误操作被意外放行。

### 3.2 专用字典种子与中文化

`ensurePlatformStatusDictionary` 在路由注册阶段幂等执行：
1. 新增字典类型 `ptmj_user_status`（名称：`平台用户状态`），初始化两项：
   - `正常`：取值 `'1'`，颜色 `green`，默认项 `is_default = 1`，排序 `1`；
   - `封禁`：取值 `'0'`，颜色 `red`，默认项 `is_default = 0`，排序 `2`。
2. 对未被管理员改动过的内置英文种子（`Status` / `Enable` / `Disable` / `Gender` / `Male` / `Female`）原地补齐中文名称与用途说明，明确标注 `sys_status` 仅用于后台管理员账号（`goadmin_users`），避免混用。
3. `GET /api/dictionaries/data` 对具备 `system:platform_user:list`、`datum:user:manage` 或 `system:user:manage` 权限的管理员开放只读查询，使平台用户页无需额外字典管理写权限即可拉取状态选项。

### 3.3 字典项停用与误删兜底（前端韧性）

`k_admin/admin-web/apps/web-antd/src/api/kadmin/dictionaries.ts` 提供统一合并函数 `mergePlatformUserStatusOptions`：
- **字典项停用（`status = 2`）**：历史用户列表仍按该字典项显示原有中文名称与颜色，并附加 `字典项已停用` 提示标签；筛选下拉保留该项以便检索存量用户；编辑存量处于该状态的用户时保留回显不丢失。
- **字典项误删或接口异常**：自动回退至内置兜底（`'1'`=`正常`/`green`、`'0'`=`封禁`/`red`），保证快捷封禁/解封与表单提交始终可用。

### 3.4 字典管理页最小语义精简

在不改动整体布局结构（避免越界至 R2 视觉样板范围）的前提下，对 `DictionaryManagementView.vue` 做最小语义收敛：
- 列表清晰展示 `字典项名称`、`取值`、`启停状态`、`默认值`、`排序`、`中文说明`、`更新时间`；
- 右侧标题优先展示字典中文名称与中文用途说明，将内部编码降级为括号补充信息；
- 移除字典项抽屉中无实际消费方的 `CSS 类`（`cssClass`）输入框（编辑保存时透传原记录的 `cssClass` 以保持兼容）。
