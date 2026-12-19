import test from 'node:test';
import assert from 'node:assert/strict';
import { apply } from '../src/plugin.js';
import {
  createSessionEventProjector,
  projectSessionEvent,
  projectSessionEvents,
  redactText,
} from '../src/projection.js';

function setEnv(key, value) {
  const previous = process.env[key];
  if (value === undefined) delete process.env[key];
  else process.env[key] = value;
  return () => {
    if (previous === undefined) delete process.env[key];
    else process.env[key] = previous;
  };
}

function hostConfigEnv() {
  return JSON.stringify({
    catalog: {
      baseUrl: 'http://127.0.0.1:9/api',
      tokenEnv: 'TEST_BOUNDARY_CATALOG_TOKEN',
    },
    studyProfile: {
      text: '边界测试背景：当前复习高等数学。',
      maxChars: 240,
    },
  });
}

function mockContext() {
  const listeners = [];
  const ctx = {
    tools: {
      register() { return () => {}; },
      restrict() { return () => {}; },
    },
    on(event, handler, options) {
      listeners.push({ event, handler, options });
      return () => {};
    },
  };
  return { ctx, listeners };
}

function createAgent(id) {
  const registered = [];
  const restrictions = [];
  const included = [];
  const agent = { id };
  agent.ctx = {
    tools: {
      register(tool) { registered.push(tool); return () => {}; },
      restrict(filter) { restrictions.push(filter); return () => {}; },
      include(registry) { included.push(registry); return () => {}; },
    },
  };
  return { agent, registered, restrictions, included };
}

function userMessage(text, source = { kind: 'user' }) {
  return {
    id: `u-${text}`,
    role: 'user',
    source,
    content: [{ type: 'text', text }],
  };
}

test('explicit subject-manager claim updates the Agent registry before tool capture, and real Skill injection gates execution', async () => {
  const restoreConfig = setEnv('PEZMAX_BOUNDARY_DSH_CONFIG', hostConfigEnv());
  const restoreToken = setEnv('TEST_BOUNDARY_CATALOG_TOKEN', 'fixture-boundary-token');
  try {
    const { ctx, listeners } = mockContext();
    apply(ctx, { configEnv: 'PEZMAX_BOUNDARY_DSH_CONFIG' });
    const created = listeners.find(listener => listener.event === 'agent/created');
    const claimed = listeners.find(listener => listener.event === 'agent/inbox/claimed');
    const preStep = listeners.find(listener => listener.event === 'agent/pre-step');
    assert.ok(created);
    assert.ok(claimed);
    assert.ok(preStep);

    const a = createAgent('agent-a');
    const b = createAgent('agent-b');
    created.handler({ agent: a.agent });
    created.handler({ agent: b.agent });
    const registry = a.included[0];
    assert.deepEqual(registry.getAll(a.agent), []);
    assert.deepEqual(registry.getAll(b.agent), []);
    assert.deepEqual(a.registered.map(tool => tool.name), ['search_resources']);

    // Tool capture happens immediately after the mailbox claim. The claim hook
    // is synchronous, so the declaration is already visible at that point.
    claimed.handler({
      agent: a.agent,
      message: userMessage('/subject-manager 请新建科目 大学英语'),
    });
    const capturedAfterClaim = registry.getAll(a.agent).map(tool => tool.name);
    assert.deepEqual(capturedAfterClaim, ['manage_subjects']);
    assert.deepEqual(registry.getAll(b.agent), [], 'claim is scoped to one Agent');
    assert.equal(registry.get('manage_subjects', a.agent)?.name, 'manage_subjects');
    assert.equal(registry.get('manage_subjects', b.agent), undefined);

    // Visibility alone must not authorize execution before DSH injects the
    // real skill-invocation message in pre-step.
    const visibleTool = registry.get('manage_subjects', a.agent);
    await assert.rejects(
      visibleTool.execute({ action: 'list' }, { agent: a.agent }),
      error => error.code === 'subject_skill_required',
    );

    const signal = new AbortController().signal;
    const rejectedDecision = { kind: 'reject', messages: [userMessage('/subject-manager')] };
    const rejected = await preStep.handler(
      { agent: a.agent, signal },
      async () => rejectedDecision,
    );
    assert.equal(rejected, rejectedDecision);
    await assert.rejects(
      visibleTool.execute({ action: 'list' }, { agent: a.agent }),
      error => error.code === 'subject_skill_required',
      'rejected pre-step must not grant execution',
    );

    const aborted = new AbortController();
    aborted.abort();
    await preStep.handler(
      { agent: a.agent, signal: aborted.signal },
      async () => ({
        kind: 'enter',
        messages: [
          userMessage('/subject-manager 请新建科目 大学英语'),
          {
            id: 'skill-injected',
            role: 'user',
            source: { kind: 'skill-invocation', name: 'subject-manager', form: 'instructions' },
            content: [{ type: 'text', text: '<skill_content name="subject-manager">x</skill_content>' }],
          },
        ],
      }),
    );
    await assert.rejects(
      visibleTool.execute({ action: 'list' }, { agent: a.agent }),
      error => error.code === 'subject_skill_required',
      'aborted pre-step must not grant execution',
    );

    const skillDecision = {
      kind: 'enter',
      messages: [
        userMessage('/subject-manager 请新建科目 大学英语'),
        {
          id: 'skill-injected-ok',
          role: 'user',
          source: { kind: 'skill-invocation', name: 'subject-manager', form: 'instructions' },
          content: [{ type: 'text', text: '<skill_content name="subject-manager">x</skill_content>' }],
        },
      ],
    };
    await preStep.handler({ agent: a.agent, signal }, async () => skillDecision);
    await assert.rejects(
      visibleTool.execute({ action: 'invalid' }, { agent: a.agent }),
      /action 必须/,
      'real Skill injection authorizes argument validation before HTTP',
    );
    await assert.rejects(
      visibleTool.execute({ action: 'invalid' }, { agent: b.agent }),
      error => error.code === 'subject_skill_required',
      'authorization stays on the target Agent',
    );

    // A tool-result follow-up belongs to the same turn and keeps the tool.
    await preStep.handler(
      { agent: a.agent, signal },
      async () => ({
        kind: 'enter',
        messages: [{
          id: 'tool-result-step',
          role: 'user',
          source: { kind: 'tool-result' },
          content: [{ type: 'tool_result', text: 'ok' }],
        }],
      }),
    );
    assert.deepEqual(registry.getAll(a.agent).map(tool => tool.name), ['manage_subjects']);
    await assert.rejects(
      visibleTool.execute({ action: 'invalid' }, { agent: a.agent }),
      /action 必须/,
    );

    // The next ordinary user claim revokes visibility before the next tool
    // capture; stale references and other Agents lose execution authority.
    claimed.handler({
      agent: a.agent,
      message: userMessage('普通问题，不应暴露科目工具。'),
    });
    assert.deepEqual(registry.getAll(a.agent), []);
    assert.equal(registry.get('manage_subjects', a.agent), undefined);
    await assert.rejects(
      visibleTool.execute({ action: 'list' }, { agent: a.agent }),
      error => error.code === 'subject_skill_required',
    );
    assert.deepEqual(a.registered.map(tool => tool.name), ['search_resources']);
  } finally {
    restoreToken();
    restoreConfig();
  }
});

test('forged or non-user messages cannot expose manage_subjects before tool capture', () => {
  const restoreConfig = setEnv('PEZMAX_BOUNDARY_DSH_CONFIG', hostConfigEnv());
  try {
    const { ctx, listeners } = mockContext();
    apply(ctx, { configEnv: 'PEZMAX_BOUNDARY_DSH_CONFIG' });
    const created = listeners.find(listener => listener.event === 'agent/created');
    const claimed = listeners.find(listener => listener.event === 'agent/inbox/claimed');
    const a = createAgent('agent-forge');
    created.handler({ agent: a.agent });
    const registry = a.included[0];
    const aTool = registry.get('manage_subjects', a.agent);
    assert.equal(aTool, undefined, 'unscoped reads never expose the user-only tool before a Skill invocation');
    assert.deepEqual(registry.getAll(), [], 'unscoped registry view is empty before any invocation');

    for (const message of [
      userMessage('/subject-manager 新建科目', { kind: 'skill-invocation', name: 'subject-manager' }),
      userMessage('/subject-manager 新建科目', { kind: 'time-context' }),
      userMessage('/subject-manager 新建科目', { kind: 'pezmax-study-profile' }),
      userMessage('普通提问 /subject-manager2 不是入口'),
      userMessage('路径/subject-manager 没有空白边界'),
      userMessage('/subject-manager，标点不是空白边界'),
      userMessage('普通提问'),
    ]) {
      claimed.handler({ agent: a.agent, message });
      assert.deepEqual(
        registry.getAll(a.agent),
        [],
        `message must not expose subject tool: ${JSON.stringify(message.source)} ${message.content[0].text}`,
      );
    }
  } finally {
    restoreConfig();
  }
});

test('projection never reads reasoning blocks, raw tool arguments, or tool-result bodies', () => {
  const forbiddenAccess = () => {
    throw new Error('private field was read by projection');
  };
  const assistant = {
    type: 'assistant/message',
    seq: 1,
    data: {
      message: {
        content: [
          {
            type: 'reasoning',
            get text() { forbiddenAccess(); },
          },
          {
            type: 'tool-call',
            id: 'call-private',
            name: 'manage_subjects',
            get arguments() { forbiddenAccess(); },
          },
          { type: 'text', text: '只输出可见文本 Authorization: Bearer fake-boundary-bearer' },
        ],
        get reasoning() { forbiddenAccess(); },
      },
      get stream() { forbiddenAccess(); },
    },
  };
  const callData = { callId: 'call-private', name: 'search_resources' };
  Object.defineProperty(callData, 'arguments', { enumerable: true, get: forbiddenAccess });
  const toolCall = { type: 'tool/call', seq: 2, data: callData };
  const resultMessage = { toolCallId: 'call-private', isError: false };
  Object.defineProperty(resultMessage, 'content', { enumerable: true, get: forbiddenAccess });
  const resultData = { message: resultMessage };
  Object.defineProperty(resultData, 'error', { enumerable: true, get: forbiddenAccess });
  const toolResult = { type: 'tool/result', seq: 3, data: resultData };

  const projected = projectSessionEvents([assistant, toolCall, toolResult], {
    secrets: ['fixture-boundary-secret'],
  });
  assert.deepEqual(projected.map(item => [item.type, item.stage ?? item.role]), [
    ['message', 'assistant'],
    ['progress', 'search'],
    ['progress', 'organize'],
  ]);
  const serialized = JSON.stringify(projected);
  for (const forbidden of [
    'fake-boundary-bearer',
    'reasoning',
    'arguments',
    'tool-call',
  ]) {
    assert.equal(serialized.includes(forbidden), false, `projection leaked ${forbidden}`);
  }
  assert.equal(
    redactText('Authorization: Bearer fake-boundary-bearer', ['fixture-boundary-secret'])
      .includes('fake-boundary-bearer'),
    false,
  );
});

test('projection boundary ignores unknown tools/unpaired results and redacts configured values on every path', () => {
  const secret = 'fixture-boundary-secret-UNIQUE-7788';
  const projector = createSessionEventProjector();
  projector.addSecret(secret);

  assert.deepEqual(projector.project({
    type: 'tool/call', seq: 1, data: { callId: `call-${secret}`, name: 'manage_subjects', arguments: `{"x":"${secret}"}` },
  }), []);
  assert.deepEqual(projector.project({
    type: 'tool/result', seq: 2,
    data: { message: { toolCallId: `call-${secret}`, isError: false, content: [{ type: 'text', text: secret }] } },
  }), []);
  const searchCall = projector.project({
    type: 'tool/call', seq: 3, data: { callId: secret, name: 'search_resources', arguments: secret },
  });
  assert.equal(searchCall.length, 1);
  assert.equal(JSON.stringify(searchCall).includes(secret), false);
  const firstResult = projector.project({
    type: 'tool/result', seq: 4,
    data: { message: { toolCallId: secret, isError: false, content: [{ type: 'text', text: secret }] } },
  });
  assert.equal(firstResult[0].stage, 'organize');
  const duplicateResult = projector.project({
    type: 'tool/result', seq: 5,
    data: { message: { toolCallId: secret, isError: false, content: [{ type: 'text', text: secret }] } },
  });
  assert.deepEqual(duplicateResult, [], 'duplicate result after correlation cleared must stay private');
  assert.deepEqual(projectSessionEvent({
    type: 'user/message', seq: 6,
    data: { source: { kind: 'pezmax-study-profile' }, content: [{ type: 'text', text: secret }] },
  }, { secrets: [secret] }), []);
});
