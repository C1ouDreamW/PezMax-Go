import { createApp, defineComponent, h, nextTick } from 'vue';

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import UserSecurityListView from '../../../views/kadmin/generated/user_security/UserSecurityListView.vue';
import { request } from '../client';

const { messageMock } = vi.hoisted(() => ({
  messageMock: {
    error: vi.fn(),
    success: vi.fn(),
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

// 挂载用户密保列表页并注入轻量组件桩，验证默认脱敏展示与按需解密交互。
function mountSecurityPage() {
  const app = createApp(UserSecurityListView);
  app.config.warnHandler = () => {};
  const stub = defineComponent({
    props: {
      model: { type: Object, default: () => ({}) },
      rules: { type: Object, default: () => ({}) },
    },
    setup(_, { slots, expose }) {
      expose({ validate: async () => {} });
      return () => h('div', {}, slots.default?.());
    },
  });
  for (const name of [
    'AAlert',
    'AButton',
    'AForm',
    'AFormItem',
    'AInput',
    'AInputNumber',
    'AModal',
    'APopconfirm',
    'ASpace',
    'ATable',
    'ATag',
    'ATextarea',
    'ATooltip',
    'ATypographyText',
  ]) {
    app.component(name, stub);
  }
  const root = document.createElement('div');
  document.body.append(root);
  const vm = app.mount(root);
  dispose.push(() => {
    app.unmount();
    root.remove();
  });
  return (vm.$ as unknown as { setupState: Record<string, any> }).setupState;
}

describe('UserSecurityListView default masking & authorized reveal', () => {
  beforeEach(() => {
    requestMock.mockReset();
    messageMock.error.mockReset();
    requestMock.mockResolvedValue({
      items: [
        {
          id: 51,
          userId: 101,
          question: '第一****是？ | 母亲****是？ | 最喜****是？',
          answer: '',
          encrypted: true,
          createBy: '',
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

  it('shows masked questions by default and calls ?reveal=true only when clicking reveal', async () => {
    const state = mountSecurityPage();
    await nextTick();

    expect(state.items[0].question).toContain('****');
    expect(state.revealModalOpen).toBe(false);

    requestMock.mockResolvedValueOnce({
      id: 51,
      userId: 101,
      question: '第一所学校是？|母亲的名字是？|最喜欢的书是？',
      answer: '',
      encrypted: true,
    });
    await state.openReveal(state.items[0]);

    expect(requestMock).toHaveBeenCalledWith('/api/user-security/51?reveal=true');
    expect(state.revealModalOpen).toBe(true);
    expect(state.revealedQuestions).toEqual([
      '第一所学校是？',
      '母亲的名字是？',
      '最喜欢的书是？',
    ]);
  });

  it('loads decrypted question on edit while keeping answer input empty to preserve BCrypt hash', async () => {
    const state = mountSecurityPage();
    await nextTick();

    requestMock.mockResolvedValueOnce({
      id: 51,
      userId: 101,
      question: '第一所学校是？|母亲的名字是？|最喜欢的书是？',
      answer: '',
      encrypted: true,
      remark: 'r3',
    });
    await state.openEdit(state.items[0]);
    expect(state.formState.question).toBe('第一所学校是？|母亲的名字是？|最喜欢的书是？');
    expect(state.formState.answer).toBe('');
  });
});
