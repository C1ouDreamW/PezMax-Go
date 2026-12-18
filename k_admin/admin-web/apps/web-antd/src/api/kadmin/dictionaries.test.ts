import type { DictionaryData } from './dictionaries';

import { beforeEach, describe, expect, it, vi } from 'vitest';

import { request } from './client';
import {
  defaultPlatformUserStatusValue,
  editablePlatformUserStatusOptions,
  filterPlatformUserStatusOptions,
  getDictionaryData,
  mergePlatformUserStatusOptions,
  PLATFORM_USER_STATUS_BANNED,
  PLATFORM_USER_STATUS_DICT_TYPE,
  PLATFORM_USER_STATUS_NORMAL,
  resolvePlatformUserBanToggle,
  resolvePlatformUserStatusMeta,
} from './dictionaries';

vi.mock('./client', () => ({
  request: vi.fn(),
}));

const requestMock = vi.mocked(request);

describe('platform user dictionary status helpers (Plan A)', () => {
  beforeEach(() => {
    requestMock.mockReset();
  });

  it('queries /api/dictionaries/data with dictType=ptmj_user_status', async () => {
    requestMock.mockResolvedValueOnce({ items: [], total: 0 });

    await getDictionaryData({ dictType: PLATFORM_USER_STATUS_DICT_TYPE });

    expect(requestMock).toHaveBeenCalledWith(
      '/api/dictionaries/data?dictType=ptmj_user_status',
    );
  });

  it('preserves historical row labels when a dictionary item is disabled (status=2)', () => {
    const remote: DictionaryData[] = [
      {
        color: 'green',
        dictType: PLATFORM_USER_STATUS_DICT_TYPE,
        id: 1,
        isDefault: true,
        label: '正常使用',
        remark: '正常状态',
        sort: 1,
        status: 1,
        value: '1',
      },
      {
        color: 'red',
        dictType: PLATFORM_USER_STATUS_DICT_TYPE,
        id: 2,
        isDefault: false,
        label: '违规封禁',
        remark: '封禁状态',
        sort: 2,
        status: 2, // 管理员停用了该字典项
        value: '0',
      },
    ];

    const merged = mergePlatformUserStatusOptions(remote);
    const bannedMeta = resolvePlatformUserStatusMeta('0', merged);

    expect(bannedMeta.label).toBe('违规封禁');
    expect(bannedMeta.color).toBe('red');
    expect(bannedMeta.disabled).toBe(true);

    // 筛选下拉仍保留停用项并标注，避免历史封禁记录无法筛选
    expect(filterPlatformUserStatusOptions(merged)).toEqual([
      { label: '正常使用（1）', value: '1' },
      { label: '违规封禁（0 · 字典项已停用）', value: '0' },
    ]);

    // 新建时排除停用项，编辑历史停用状态记录时保留当前值避免回显丢失
    expect(editablePlatformUserStatusOptions(merged)).toEqual([
      { disabled: false, label: '正常使用', value: '1' },
    ]);
    expect(editablePlatformUserStatusOptions(merged, '0')).toEqual([
      { disabled: false, label: '正常使用', value: '1' },
      { disabled: false, label: '违规封禁（字典项已停用）', value: '0' },
    ]);
  });

  it('falls back to built-in 1/0 options when dictionary items are deleted or empty', () => {
    const merged = mergePlatformUserStatusOptions([]);

    expect(merged.map((item) => item.value)).toEqual([
      PLATFORM_USER_STATUS_NORMAL,
      PLATFORM_USER_STATUS_BANNED,
    ]);
    expect(defaultPlatformUserStatusValue(merged)).toBe('1');
    expect(resolvePlatformUserStatusMeta('0', merged)).toMatchObject({
      color: 'red',
      disabled: false,
      label: '封禁',
      value: '0',
    });

    // 即使所有远端字典项都被停用，表单选项也会回退到内置 1/0 兜底，防止无法封号/解封
    const allDisabled = mergePlatformUserStatusOptions([
      {
        color: 'green',
        dictType: PLATFORM_USER_STATUS_DICT_TYPE,
        id: 10,
        isDefault: true,
        label: '正常',
        sort: 1,
        status: 2,
        value: '1',
      },
      {
        color: 'red',
        dictType: PLATFORM_USER_STATUS_DICT_TYPE,
        id: 11,
        isDefault: false,
        label: '封禁',
        sort: 2,
        status: 2,
        value: '0',
      },
    ]);
    expect(
      editablePlatformUserStatusOptions(allDisabled).map((item) => item.value),
    ).toEqual(['1', '0']);
  });

  it('filters out-of-domain writable status values and keeps create default aligned with enabled options', () => {
    const merged = mergePlatformUserStatusOptions([
      {
        color: 'orange',
        dictType: PLATFORM_USER_STATUS_DICT_TYPE,
        id: 1,
        isDefault: true,
        label: '异常自定义态',
        sort: 0,
        status: 1,
        value: '9',
      },
      {
        color: 'green',
        dictType: PLATFORM_USER_STATUS_DICT_TYPE,
        id: 2,
        isDefault: false,
        label: '正常',
        sort: 1,
        status: 2, // 正常项被停用
        value: '1',
      },
      {
        color: 'red',
        dictType: PLATFORM_USER_STATUS_DICT_TYPE,
        id: 3,
        isDefault: false,
        label: '封禁',
        sort: 2,
        status: 1,
        value: '0',
      },
    ]);

    expect(editablePlatformUserStatusOptions(merged, null)).toEqual([
      { disabled: false, label: '封禁', value: '0' },
    ]);
    expect(defaultPlatformUserStatusValue(merged)).toBe('0');
  });

  it('drives ban/unban toggle between 1 and 0 using dictionary labels', () => {
    const merged = mergePlatformUserStatusOptions([
      {
        color: 'green',
        dictType: PLATFORM_USER_STATUS_DICT_TYPE,
        id: 1,
        isDefault: true,
        label: '正常',
        sort: 1,
        status: 1,
        value: '1',
      },
      {
        color: 'red',
        dictType: PLATFORM_USER_STATUS_DICT_TYPE,
        id: 2,
        isDefault: false,
        label: '封禁',
        sort: 2,
        status: 1,
        value: '0',
      },
    ]);

    const toBan = resolvePlatformUserBanToggle('1', merged);
    expect(toBan.actionLabel).toBe('封禁');
    expect(toBan.targetStatus).toBe('0');
    expect(toBan.danger).toBe(true);

    const toUnban = resolvePlatformUserBanToggle('0', merged);
    expect(toUnban.actionLabel).toBe('解封');
    expect(toUnban.targetStatus).toBe('1');
    expect(toUnban.danger).toBe(false);
  });
});
