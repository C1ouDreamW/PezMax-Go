import test from 'node:test';
import assert from 'node:assert/strict';
import {
  PROJECTION_VERSION,
  createSessionEventProjector,
  projectSessionEvent,
  projectSessionEvents,
  redactText,
} from '../src/projection.js';

const catalogToken = 'platform-secret-token-UNIQUE-4d9e';

function userEvent(seq, text, source = { kind: 'user' }) {
  return {
    type: 'user/message',
    seq,
    time: 1,
    data: {
      id: `u-${seq}`,
      role: 'user',
      content: [{ type: 'text', text }],
      source,
    },
  };
}

function assistantEvent(seq, content, stream = []) {
  return {
    type: 'assistant/message',
    seq,
    time: 1,
    data: {
      turn: 1,
      step: 1,
      message: {
        id: `a-${seq}`,
        role: 'assistant',
        source: { kind: 'model', provider: 'fake', model: 'fake-model' },
        content,
      },
      stream,
    },
  };
}

test('redactText removes bearer/basic headers, known credential shapes, and configured values', () => {
  const input = [
    'Authorization: Bearer fake-bearer-credential-123',
    'header bearer abcdef123456',
    'apiKey: "sk-live-secret-123456"',
    'token=platform-secret-token-UNIQUE-4d9e',
    'github ghp_abcdefghijklmnop1234567890',
    'jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c',
    'secret: raw-secret-value',
  ].join(' | ');
  const redacted = redactText(input, [catalogToken]);
  for (const fragment of [
    'fake-bearer-credential-123',
    'abcdef123456',
    'sk-live-secret-123456',
    catalogToken,
    'ghp_abcdefghijklmnop1234567890',
    'eyJhbGciOiJIUzI1NiJ9',
    'raw-secret-value',
  ]) {
    assert.equal(redacted.includes(fragment), false, `kept ${fragment}`);
  }
  assert.ok(redacted.includes('[redacted]'));
});

test('projection emits v1 messages/progress only and drops thinking, raw args, result bodies, and unknown events', () => {
  const secrets = [catalogToken, 'fake-bearer-credential-123', 'sk-live-secret-123456'];
  const events = [
    userEvent(0, '请找资料 Authorization: Bearer fake-bearer-credential-123 token=platform-secret-token-UNIQUE-4d9e'),
    userEvent(1, 'Host study profile reminder：不是新用户指令', { kind: 'pezmax-study-profile', form: 'snapshot', sections: [] }),
    userEvent(2, '时间背景', { kind: 'time-context', form: 'snapshot', sections: [] }),
    assistantEvent(3, [
      { type: 'reasoning', text: 'PRIVATE_CHAIN_OF_THOUGHT_MUST_NOT_ESCAPE' },
      { type: 'tool-call', id: 'call-1', name: 'search_resources', arguments: '{"keyword":"数学","token":"platform-secret-token-UNIQUE-4d9e"}' },
      { type: 'text', text: '我先检索目录 Authorization: Bearer fake-bearer-credential-123' },
    ], [
      { type: 'reasoning-delta', delta: 'PRIVATE_CHAIN_OF_THOUGHT_MUST_NOT_ESCAPE' },
      { type: 'text-delta', delta: '我先检索目录' },
    ]),
    assistantEvent(4, [
      { type: 'reasoning', text: 'ANOTHER_PRIVATE_REASONING' },
      { type: 'tool-call', id: 'call-1', name: 'search_resources', arguments: '{"keyword":"数学"}' },
    ]),
    {
      type: 'tool/call', seq: 5, time: 1,
      data: {
        turn: 1, step: 1, callId: 'call-1', name: 'search_resources',
        arguments: '{"keyword":"数学","Authorization":"Bearer fake-bearer-credential-123","token":"platform-secret-token-UNIQUE-4d9e"}',
      },
    },
    {
      type: 'tool/result', seq: 6, time: 1,
      data: {
        turn: 1, step: 1,
        message: {
          id: 'tr-1', role: 'tool', toolCallId: 'call-1',
          source: { kind: 'tool', callId: 'call-1' },
          content: [{ type: 'text', text: 'RAW_RESULT_BODY_WITH platform-secret-token-UNIQUE-4d9e' }],
        },
      },
    },
    {
      type: 'tool/call', seq: 7, time: 1,
      data: { turn: 1, step: 1, callId: 'call-2', name: 'bash', arguments: '{"command":"cat /secret"}' },
    },
    {
      type: 'tool/result', seq: 8, time: 1,
      data: {
        turn: 1, step: 1,
        message: {
          id: 'tr-2', role: 'tool', toolCallId: 'call-2',
          source: { kind: 'tool', callId: 'call-2' },
          content: [{ type: 'text', text: 'BASH_OUTPUT' }],
        },
      },
    },
    {
      type: 'tool/call', seq: 9, time: 1,
      data: { turn: 1, step: 1, callId: 'call-3', name: 'ocr_read', arguments: '{}' },
    },
    {
      type: 'tool/call', seq: 10, time: 1,
      data: { turn: 1, step: 1, callId: 'call-4', name: 'quiz_generate', arguments: '{}' },
    },
    {
      type: 'tool/result', seq: 11, time: 1,
      data: {
        turn: 1, step: 1,
        message: {
          id: 'tr-3', role: 'tool', toolCallId: 'call-3',
          source: { kind: 'tool', callId: 'call-3' },
          content: [{ type: 'text', text: 'OCR_TEXT_SHOULD_NOT_APPEAR' }],
        },
      },
    },
    assistantEvent(12, [{ type: 'text', text: '已找到目录信息，未读取正文。' }]),
    {
      type: 'tool/result', seq: 13, time: 1,
      data: {
        turn: 1, step: 1,
        message: {
          id: 'tr-4', role: 'tool', toolCallId: 'call-1',
          source: { kind: 'tool', callId: 'call-1' },
          content: [{ type: 'text', text: 'duplicate result after call cleared' }],
        },
      },
    },
    { type: 'assistant/attempt', seq: 14, time: 1, data: { turn: 1, step: 1, stream: [{ type: 'reasoning-delta', delta: 'ATTEMPT_THINKING' }] } },
    { type: 'turn/start', seq: 15, time: 1, data: { turn: 1 } },
    { type: 'plugin:unknown', seq: 16, time: 1, data: { internal: 'UNKNOWN_PLUGIN_EVENT' } },
    userEvent(17, '   ', { kind: 'user' }),
  ];

  const projector = createSessionEventProjector({ secrets });
  const projected = projector.projectMany(events);

  assert.equal(projected.length, 5);
  const roles = projected.filter((item) => item.type === 'message').map((item) => item.role);
  assert.deepEqual(roles, ['user', 'assistant', 'assistant']);
  assert.deepEqual(
    projected.filter((item) => item.type === 'progress').map((item) => [item.stage, item.status]),
    [['search', 'running'], ['organize', 'done']],
  );

  for (const item of projected) {
    assert.equal(item.version, PROJECTION_VERSION);
    assert.ok(item.type === 'message' || item.type === 'progress');
    assert.ok(Number.isSafeInteger(item.seq));
  }

  const serialized = JSON.stringify(projected);
  for (const forbidden of [
    'PRIVATE_CHAIN_OF_THOUGHT_MUST_NOT_ESCAPE',
    'ANOTHER_PRIVATE_REASONING',
    'ATTEMPT_THINKING',
    'RAW_RESULT_BODY',
    'OCR_TEXT_SHOULD_NOT_APPEAR',
    'BASH_OUTPUT',
    'UNKNOWN_PLUGIN_EVENT',
    'cat /secret',
    'arguments',
    catalogToken,
    'fake-bearer-credential-123',
    'sk-live-secret-123456',
    '再看时间背景',
  ]) {
    assert.equal(serialized.includes(forbidden), false, `projection leaked ${forbidden}`);
  }

  const firstUser = projected[0];
  assert.equal(firstUser.role, 'user');
  assert.ok(firstUser.text.includes('请找资料'));
  assert.ok(firstUser.text.includes('[redacted]'));
  assert.equal(firstUser.text.includes('Host study profile'), false);

  const searchProgress = projected.find((item) => item.stage === 'search');
  assert.deepEqual(searchProgress, {
    version: 1,
    type: 'progress',
    stage: 'search',
    status: 'running',
    tool: 'search_resources',
    callId: 'call-1',
    seq: 5,
  });
  const organizeProgress = projected.find((item) => item.stage === 'organize');
  assert.deepEqual(organizeProgress, {
    version: 1,
    type: 'progress',
    stage: 'organize',
    status: 'done',
    tool: 'search_resources',
    callId: 'call-1',
    seq: 6,
  });
  assert.equal(JSON.stringify(projected).includes('read'), false);
  assert.equal(JSON.stringify(projected).includes('ocr'), false);
  assert.equal(JSON.stringify(projected).includes('quiz'), false);
  assert.equal(JSON.stringify(projected).includes('document'), false);
});

test('unknown tools and unpaired tool results emit no progress labels', () => {
  const projector = createSessionEventProjector();
  assert.deepEqual(projector.project({
    type: 'tool/call', seq: 1, time: 1,
    data: { callId: 'x', name: 'fetch_url', arguments: '{"url":"https://evil"}' },
  }), []);
  assert.deepEqual(projector.project({
    type: 'tool/result', seq: 2, time: 1,
    data: {
      message: {
        toolCallId: 'x', isError: false,
        source: { kind: 'tool', callId: 'x' },
        content: [{ type: 'text', text: 'ok' }],
      },
    },
  }), []);
  const unpaired = projectSessionEvent({
    type: 'tool/result', seq: 3, time: 1,
    data: {
      message: {
        toolCallId: 'missing', source: { kind: 'tool', callId: 'missing' },
        content: [{ type: 'text', text: 'result' }],
      },
    },
  });
  assert.deepEqual(unpaired, []);
  assert.deepEqual(projectSessionEvents([{ type: 'unknown' }]), []);
});

test('search result failure maps to organize error, and batch helper correlates call/result', () => {
  const events = [
    {
      type: 'tool/call', seq: 1, time: 1,
      data: { callId: 'call-error', name: 'search_resources', arguments: '{"keyword":"数学"}' },
    },
    {
      type: 'tool/result', seq: 2, time: 1,
      data: {
        message: {
          toolCallId: 'call-error', isError: true,
          source: { kind: 'tool', callId: 'call-error' },
          content: [{ type: 'text', text: '资源目录暂不可用' }],
        },
        error: { name: 'CatalogError', code: 'catalog_unavailable', reason: 'Bearer hidden' },
      },
    },
  ];
  const projected = projectSessionEvents(events, { secrets: ['hidden'] });
  assert.equal(projected.length, 2);
  assert.equal(projected[1].stage, 'organize');
  assert.equal(projected[1].status, 'error');
  const serialized = JSON.stringify(projected);
  assert.equal(serialized.includes('hidden'), false);
  assert.equal(serialized.includes('资源目录暂不可用'), false);
});

test('redactText masks credential assignments in JSON, quoted keys and plain text', () => {
  const fixtures = [
    '{"api_key":"literal-json-key-7314"}',
    '{"password":"literal-json-password-8270"}',
    "{'token':'literal-single-quoted-token-5291'}",
    '{"nested":{"secret":"literal-nested-secret-2203"}}',
    'apiKey = literal-unquoted-key-5416',
    '{"authorization":"literal-authorization-value-6048"}',
  ];
  const scrubbed = redactText(fixtures.join('\n'));
  for (const secret of [
    'literal-json-key-7314', 'literal-json-password-8270', 'literal-single-quoted-token-5291',
    'literal-nested-secret-2203', 'literal-unquoted-key-5416', 'literal-authorization-value-6048',
  ]) {
    assert.equal(scrubbed.includes(secret), false, `projection leaked credential: ${secret}`);
  }
  assert.ok(scrubbed.includes('[redacted]'));
  // Preserve ordinary text and key names: this is sanitization, not loss of
  // every legitimate mention of credentials in prose or a JSON document.
  assert.ok(scrubbed.includes('api_key'));
  assert.ok(redactText('普通文本 /subject-manager').includes('/subject-manager'));
});
