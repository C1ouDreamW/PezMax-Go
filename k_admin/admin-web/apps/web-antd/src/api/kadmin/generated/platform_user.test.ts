import { createApp, defineComponent, h, nextTick } from 'vue';

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import PlatformUserListView from '../../../views/kadmin/generated/platform_user/PlatformUserListView.vue';
import { request } from '../client';

const { messageMock } = vi.hoisted(() => ({
  messageMock: {
    error: vi.fn(),
    success: vi.fn(),
    warning: vi.fn(),
  },
}));

vi.mock('../client', () => ({ request: vi.fn() }));
vi.mock('@vben/access', () => ({
  useAccess: () => ({ hasAccessByCodes: () => true }),
}));
vi.mock('ant-design-vue', () => ({
  Modal: { confirm: vi.fn() },
  message: messageMock,
}));

const requestMock = vi.mocked(request);
const dispose: Array<() => void> = [];

// 挂载平台用户列表组件并注入轻量表单校验桩，用于验证密码脱敏与头像按需预览交互。
function mountPlatformUserPage() {
  const app = createApp(PlatformUserListView);
  app.config.warnHandler = () => {};
  const formStub = defineComponent({
    props: {
      model: { type: Object, default: () => ({}) },
      rules: { type: Object, default: () => ({}) },
    },
    setup(props, { slots, expose }) {
      expose({
        validate: async () => {
          const problems: string[] = [];
          for (const [field, fieldRules] of Object.entries(props.rules)) {
            const value = (props.model as Record<string, unknown>)[field];
            for (const rule of fieldRules as Array<{
              message?: string;
              required?: boolean;
              validator?: (_r: unknown, v: unknown) => Promise<void>;
            }>) {
              if (rule.required && (value === undefined || value === null || value === '')) {
                problems.push(rule.message || field);
                break;
              }
              if (rule.validator) {
                await rule.validator(rule, value);
              }
            }
          }
          if (problems.length > 0) {
            throw new Error(problems.join('; '));
          }
        },
      });
      return () => h('div', {}, slots.default?.());
    },
  });
  app.component('AForm', formStub);
  for (const name of [
    'AAlert',
    'AButton',
    'ADatePicker',
    'AFormItem',
    'AInput',
    'AInputNumber',
    'AInputPassword',
    'AModal',
    'APopconfirm',
    'ARadio',
    'ARadioGroup',
    'ASelect',
    'ASpace',
    'ATable',
    'ATag',
    'ATextarea',
    'ATooltip',
    'ATypographyText',
  ]) {
    app.component(name, defineComponent({ setup(_, { slots }) { return () => h('div', {}, slots.default?.()); } }));
  }
  const root = document.createElement('div');
  document.body.append(root);
  const vm = app.mount(root);
  dispose.push(() => {
    app.unmount();
    root.remove();
  });
  return { root, state: (vm.$ as unknown as { setupState: Record<string, any> }).setupState };
}

describe('PlatformUserListView privacy & lazy avatar preview', () => {
  beforeEach(() => {
    requestMock.mockReset();
    messageMock.success.mockReset();
    messageMock.warning.mockReset();
    messageMock.error.mockReset();
    requestMock.mockResolvedValue({
      items: [
        {
          userId: 12,
          userName: 'alice',
          password: '',
          avatar: 'http://127.0.0.1:29000/ptmj/avatars/datum/default/u12.png',
          count: 3,
          status: '1',
          creatBy: '',
          createTime: '2026-12-01 10:00:00',
          updateBy: '',
          updateTime: '2026-12-01 10:00:00',
          remark: '',
        },
      ],
      total: 1,
      page: 1,
      pageSize: 20,
    });
  });

  afterEach(() => {
    for (const cleanup of dispose.splice(0)) cleanup();
  });

  it('does not prefill old password on edit and allows blank password to preserve hash', async () => {
    const { state } = mountPlatformUserPage();
    await nextTick();

    await state.openEdit({
      userId: 12,
      userName: 'alice',
      password: '$2a$10$shouldNeverBeCopiedIntoFormState0000000000000000000',
      avatar: 'http://127.0.0.1:29000/ptmj/avatars/datum/default/u12.png',
      count: 3,
      status: '1',
      creatBy: '',
      createTime: '2026-12-01 10:00:00',
      updateBy: '',
      updateTime: '2026-12-01 10:00:00',
      remark: 'ok',
    });
    expect(state.formState.password).toBe('');

    requestMock.mockResolvedValueOnce({ userId: 12 });
    await state.submit();
    expect(requestMock).toHaveBeenCalledWith('/api/platform-users/12', {
      method: 'PUT',
      body: expect.stringContaining('"password":""'),
    });
  });

  it('surfaces degradation warning when MinIO is unavailable during user creation', async () => {
    const { state } = mountPlatformUserPage();
    await nextTick();

    state.openCreate();
    state.formState.userName = 'bob';
    state.formState.password = 'secret123';
    requestMock.mockResolvedValueOnce({
      userId: 15,
      userName: 'bob',
      avatar: '',
      avatarWarning: '默认头像上传 MinIO 失败，头像已留空',
    });
    await state.submit();
    expect(messageMock.warning).toHaveBeenCalledWith(
      expect.stringContaining('默认头像上传 MinIO 失败'),
    );
  });

  it('lazy-loads single avatar only on preview action and falls back on load error', async () => {
    const { state } = mountPlatformUserPage();
    await nextTick();

    expect(state.previewOpen).toBe(false);
    expect(state.previewUrl).toBe('');

    state.openAvatarPreview(state.items[0]);
    expect(state.previewOpen).toBe(true);
    expect(state.previewUrl).toBe('http://127.0.0.1:29000/ptmj/avatars/datum/default/u12.png');
    expect(state.previewFailed).toBe(false);

    state.onPreviewError();
    expect(state.previewFailed).toBe(true);
    expect(state.previewInitial).toBe('A');
  });
});
