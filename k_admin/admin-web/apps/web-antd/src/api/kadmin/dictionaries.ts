import { request } from './client';

export interface DictionaryType {
  id: number;
  name: string;
  code: string;
  description?: string;
  sort: number;
  status: number;
  createdAt?: string;
  updatedAt?: string;
}

export interface DictionaryData {
  id: number;
  dictType: string;
  label: string;
  value: string;
  color?: string;
  cssClass?: string;
  isDefault: boolean;
  sort: number;
  status: number;
  remark?: string;
  createdAt?: string;
  updatedAt?: string;
}

export interface DictionaryListResponse<T> {
  items: T[];
  total: number;
}

export interface DictionaryOverview {
  types: DictionaryType[];
  data: DictionaryData[];
}

export interface DictionaryTypePayload {
  name: string;
  code: string;
  description?: string;
  sort?: number;
  status?: number;
}

export interface DictionaryDataPayload {
  dictType: string;
  label: string;
  value: string;
  color?: string;
  cssClass?: string;
  isDefault?: boolean;
  sort?: number;
  status?: number;
  remark?: string;
}

export interface DictionaryFilters {
  keyword?: string;
  status?: number | string;
}

export interface DictionaryDataFilters extends DictionaryFilters {
  dictType?: string;
}

export function getDictionaryOverview() {
  return request<DictionaryOverview>('/api/dictionaries/overview');
}

export function getDictionaryTypes(filters: DictionaryFilters = {}) {
  const params = new URLSearchParams();
  if (filters.keyword) params.set('keyword', filters.keyword);
  if (filters.status !== undefined && filters.status !== '') params.set('status', String(filters.status));
  const query = params.toString();
  return request<DictionaryListResponse<DictionaryType>>(
    `/api/dictionaries/types${query ? `?${query}` : ''}`,
  );
}

export function createDictionaryType(payload: DictionaryTypePayload) {
  return request<DictionaryType>('/api/dictionaries/types', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function updateDictionaryType(id: number, payload: DictionaryTypePayload) {
  return request<DictionaryType>(`/api/dictionaries/types/${id}`, {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export function deleteDictionaryType(id: number) {
  return request<boolean>(`/api/dictionaries/types/${id}`, {
    method: 'DELETE',
  });
}

export function getDictionaryData(filters: DictionaryDataFilters = {}) {
  const params = new URLSearchParams();
  if (filters.dictType) params.set('dictType', filters.dictType);
  if (filters.keyword) params.set('keyword', filters.keyword);
  if (filters.status !== undefined && filters.status !== '') params.set('status', String(filters.status));
  const query = params.toString();
  return request<DictionaryListResponse<DictionaryData>>(
    `/api/dictionaries/data${query ? `?${query}` : ''}`,
  );
}

export function createDictionaryData(payload: DictionaryDataPayload) {
  return request<DictionaryData>('/api/dictionaries/data', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function updateDictionaryData(id: number, payload: DictionaryDataPayload) {
  return request<DictionaryData>(`/api/dictionaries/data/${id}`, {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export function deleteDictionaryData(id: number) {
  return request<boolean>(`/api/dictionaries/data/${id}`, {
    method: 'DELETE',
  });
}

export const PLATFORM_USER_STATUS_DICT_TYPE = 'ptmj_user_status';
export const PLATFORM_USER_STATUS_NORMAL = '1';
export const PLATFORM_USER_STATUS_BANNED = '0';

export interface PlatformUserStatusOption {
  color: string;
  disabled: boolean;
  isDefault: boolean;
  label: string;
  remark?: string;
  sort: number;
  value: string;
}

export const FALLBACK_PLATFORM_USER_STATUS_ITEMS: readonly DictionaryData[] = [
  {
    color: 'green',
    dictType: PLATFORM_USER_STATUS_DICT_TYPE,
    id: -1,
    isDefault: true,
    label: '正常',
    remark: '账号正常可用（内置兜底）',
    sort: 1,
    status: 1,
    value: PLATFORM_USER_STATUS_NORMAL,
  },
  {
    color: 'red',
    dictType: PLATFORM_USER_STATUS_DICT_TYPE,
    id: -2,
    isDefault: false,
    label: '封禁',
    remark: '账号已封禁（内置兜底）',
    sort: 2,
    status: 1,
    value: PLATFORM_USER_STATUS_BANNED,
  },
];

function fallbackStatusColor(value: string) {
  if (value === PLATFORM_USER_STATUS_NORMAL) return 'green';
  if (value === PLATFORM_USER_STATUS_BANNED) return 'red';
  return 'default';
}

/**
 * 将远端 `ptmj_user_status` 字典项与内置 `'1'`/`'0'` 兜底配置合并，
 * 确保字典项停用（`status !== 1`）或被误删时，既不破坏历史用户状态展示，也不阻断封禁与解封操作。
 */
export function mergePlatformUserStatusOptions(
  remoteItems: readonly DictionaryData[] = [],
): PlatformUserStatusOption[] {
  const byValue = new Map<string, PlatformUserStatusOption>();
  const sortedRemote = [...remoteItems]
    .filter(
      (item) =>
        !item.dictType || item.dictType === PLATFORM_USER_STATUS_DICT_TYPE,
    )
    .sort((left, right) => (left.sort ?? 0) - (right.sort ?? 0));

  for (const item of sortedRemote) {
    const value = String(item.value ?? '').trim();
    if (!value || byValue.has(value)) {
      continue;
    }
    byValue.set(value, {
      color: item.color?.trim() || fallbackStatusColor(value),
      disabled: Number(item.status ?? 1) !== 1,
      isDefault: Boolean(item.isDefault),
      label: item.label?.trim() || value,
      remark: item.remark?.trim() || undefined,
      sort: Number(item.sort ?? 0),
      value,
    });
  }

  for (const fallback of FALLBACK_PLATFORM_USER_STATUS_ITEMS) {
    if (!byValue.has(fallback.value)) {
      byValue.set(fallback.value, {
        color: fallback.color || fallbackStatusColor(fallback.value),
        disabled: false,
        isDefault: fallback.isDefault,
        label: fallback.label,
        remark: fallback.remark,
        sort: fallback.sort,
        value: fallback.value,
      });
    }
  }

  return [...byValue.values()].sort((left, right) => left.sort - right.sort);
}

/**
 * 解析列表行中 `ptmj_user.status` 对应的展示名称与标签配色。
 * 若对应字典项已被停用，仍保留原有中文名称与颜色，并通过 `disabled: true` 提示操作人。
 */
export function resolvePlatformUserStatusMeta(
  rawStatus: null | number | string | undefined,
  options: readonly PlatformUserStatusOption[] = mergePlatformUserStatusOptions(),
): PlatformUserStatusOption {
  const normalized = String(rawStatus ?? '').trim();
  if (!normalized) {
    return {
      color: 'default',
      disabled: false,
      isDefault: false,
      label: '未设置',
      sort: 999,
      value: '',
    };
  }
  const matched = options.find((item) => item.value === normalized);
  if (matched) {
    return matched;
  }
  return {
    color: fallbackStatusColor(normalized),
    disabled: false,
    isDefault: false,
    label: `未知状态（${normalized}）`,
    sort: 999,
    value: normalized,
  };
}

/**
 * 构建搜索栏状态筛选下拉项；已停用的字典项附带后缀保留在筛选项中，确保历史记录仍可检索。
 */
export function filterPlatformUserStatusOptions(
  options: readonly PlatformUserStatusOption[] = mergePlatformUserStatusOptions(),
) {
  return options.map((item) => ({
    label: item.disabled
      ? `${item.label}（${item.value} · 字典项已停用）`
      : `${item.label}（${item.value}）`,
    value: item.value,
  }));
}

function isValidWritablePlatformStatus(value: string) {
  return (
    value === PLATFORM_USER_STATUS_NORMAL ||
    value === PLATFORM_USER_STATUS_BANNED
  );
}

/**
 * 构建新建与编辑弹窗的状态单选项：
 * 1. 可写取值严格约束在 `ptmj_user.status` 业务域（`'1'` / `'0'`），过滤字典中被误填的超域值；
 * 2. 新建态（`historicalCurrentValue` 为空）仅开放启用态合法项；
 * 3. 编辑处于停用字典项状态的历史用户时保留其原状态回显，若远端合法项全部停用则回退内置 `'1'`/`'0'`。
 */
export function editablePlatformUserStatusOptions(
  options: readonly PlatformUserStatusOption[] = mergePlatformUserStatusOptions(),
  historicalCurrentValue?: null | string,
) {
  const normalizedHistorical = String(historicalCurrentValue ?? '').trim();
  const validDomain = options.filter((item) =>
    isValidWritablePlatformStatus(item.value),
  );
  const active = validDomain.filter(
    (item) =>
      !item.disabled ||
      (normalizedHistorical !== '' && item.value === normalizedHistorical),
  );
  const effective =
    active.some((item) => !item.disabled) && active.length > 0
      ? active
      : mergePlatformUserStatusOptions([]);

  return effective.map((item) => ({
    disabled: item.disabled && item.value !== normalizedHistorical,
    label: item.disabled ? `${item.label}（字典项已停用）` : item.label,
    value: item.value,
  }));
}

/**
 * 获取新建平台用户时的默认状态值：仅从启用态且属于 `'1'`/`'0'` 合法域的选项中选取默认项，保证与新建单选项一致。
 */
export function defaultPlatformUserStatusValue(
  options: readonly PlatformUserStatusOption[] = mergePlatformUserStatusOptions(),
): string {
  const validEnabled = options.filter(
    (item) => !item.disabled && isValidWritablePlatformStatus(item.value),
  );
  const explicitDefault = validEnabled.find((item) => item.isDefault);
  if (explicitDefault) {
    return explicitDefault.value;
  }
  const normalOption = validEnabled.find(
    (item) => item.value === PLATFORM_USER_STATUS_NORMAL,
  );
  if (normalOption) {
    return normalOption.value;
  }
  return validEnabled[0]?.value || PLATFORM_USER_STATUS_NORMAL;
}

/**
 * 根据当前 `ptmj_user.status` 计算快捷封禁/解封按钮文案、目标状态及二次确认提示语。
 */
export function resolvePlatformUserBanToggle(
  currentStatus: null | string | undefined,
  options: readonly PlatformUserStatusOption[] = mergePlatformUserStatusOptions(),
) {
  const isBanned =
    String(currentStatus ?? '').trim() === PLATFORM_USER_STATUS_BANNED;
  const targetStatus = isBanned
    ? PLATFORM_USER_STATUS_NORMAL
    : PLATFORM_USER_STATUS_BANNED;
  const targetMeta = resolvePlatformUserStatusMeta(targetStatus, options);
  return {
    actionLabel: isBanned ? '解封' : '封禁',
    confirmTitle: isBanned
      ? `确认解封该账号并恢复为「${targetMeta.label}」状态？`
      : `确认封禁该账号并切换为「${targetMeta.label}」状态？封禁后其下一次桌面端请求将立即失效。`,
    danger: !isBanned,
    targetLabel: targetMeta.label,
    targetStatus,
  };
}
