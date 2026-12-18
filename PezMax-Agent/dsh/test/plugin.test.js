import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import {
  PROFILE_MAX_CHARS,
  PROFILE_MIN_CHARS,
  loadHostConfig,
  parseHostConfig,
  renderStudyProfileReminder,
  resolveCatalogToken,
} from '../src/config.js';
import { apply, inject, name } from '../src/plugin.js';

const packageRoot = fileURLToPath(new URL('..', import.meta.url));

function setEnv(key, value) {
  const previous = process.env[key];
  if (value === undefined) delete process.env[key];
  else process.env[key] = value;
  return () => {
    if (previous === undefined) delete process.env[key];
    else process.env[key] = previous;
  };
}

function validHostConfig(overrides = {}) {
  return {
    catalog: {
      baseUrl: 'http://127.0.0.1:9/api',
      tokenEnv: 'TEST_CATALOG_TOKEN',
    },
    studyProfile: {
      text: 'PezMax 学习档案：当前重点复习高等数学与线性代数，优先查看期末考试资料目录。',
      maxChars: 360,
    },
    ...overrides,
  };
}

function mockContext() {
  const registered = [];
  const restrictions = [];
  const listeners = [];
  const ctx = {
    tools: {
      register(tool) {
        registered.push(tool);
        return () => {};
      },
      restrict(filter) {
        restrictions.push(filter);
        return () => {};
      },
    },
    on(event, handler, options) {
      listeners.push({ event, handler, options });
      return () => {};
    },
  };
  return { ctx, registered, restrictions, listeners };
}

test('package manifest declares the compatible DSH range and no third-party runtime dependency', () => {
  const pkg = JSON.parse(readFileSync(`${packageRoot}/package.json`, 'utf8'));
  assert.equal(pkg.name, '@pezmax/dsh-study');
  assert.equal(pkg.type, 'module');
  assert.deepEqual(pkg.engines, { dsh: '^0.3.0-rc.4' });
  assert.deepEqual(pkg.dependencies, {});
  assert.equal(pkg.devDependencies, undefined);
  assert.equal(pkg.dsh?.bundle?.patch, './cordis.patch.yml');
  assert.equal(pkg.exports['.'], './src/plugin.js');
  assert.equal(pkg.exports['./projection'], './src/projection.js');
});

test('preset declares only the read-only tool, learning profile/time context, and compaction', () => {
  const patch = readFileSync(`${packageRoot}/cordis.patch.yml`, 'utf8');
  assert.ok(patch.includes('id: preset-pezmax-study'));
  assert.ok(patch.includes('name: \'@deepseek-ai/dsh-agent-preset\''));
  assert.ok(patch.includes('id: pezmax-study'));
  assert.ok(patch.includes('configEnv: PEZMAX_DSH_CONFIG'));
  assert.ok(patch.includes('headroomTokens: 1024'));
  assert.ok(patch.includes('includeRuntimeContext: true'));

  const names = [...patch.matchAll(/^\s*(?:-\s+)?name:\s+['"]?(@[^'"\s]+|cordis:[^'"\s]+)['"]?\s*$/gm)]
    .map((match) => match[1]);
  assert.deepEqual([...new Set(names)].sort(), [
    '@deepseek-ai/dsh-agent-preset',
    '@deepseek-ai/dsh-agent-preset-registry',
    '@deepseek-ai/dsh-compaction-basic',
    '@deepseek-ai/dsh-compaction-tool-result-pruner',
    '@deepseek-ai/dsh-persona',
    '@deepseek-ai/dsh-time-context',
    '@pezmax/dsh-study',
    'cordis:group',
  ].sort());

  const forbidden = [
    'tool-bash', 'tool-pwsh', 'tool-fs', 'tool-fs-search', 'tool-jobs',
    'tool-workflow', 'tool-subagent', 'tool-subagent-fork', 'tool-schedule',
    'command-goal', 'tool-goal', 'tool-web', 'tool-plugin-manager',
    'tool-plugin-market', 'tool-document', 'tool-cordis', 'tool-skill',
    'workflow-ptc', 'subagent', 'plugin-manager',
  ];
  for (const tool of forbidden) {
    assert.equal(names.some((candidate) => candidate.includes(tool)), false, `forbidden tool row ${tool}`);
  }
});

test('host config requires explicit env config, env credential references, and bounded profile', () => {
  const parsed = parseHostConfig(validHostConfig());
  assert.deepEqual(parsed.catalog, { baseUrl: 'http://127.0.0.1:9/api', tokenEnv: 'TEST_CATALOG_TOKEN' });
  assert.equal(parsed.studyProfile.maxChars, 360);

  assert.throws(() => parseHostConfig(null), /root value/);
  assert.throws(() => parseHostConfig(validHostConfig({ extra: true })), /unknown field/);
  assert.throws(() => parseHostConfig({
    ...validHostConfig(),
    catalog: { baseUrl: 'http://127.0.0.1:9/api', tokenEnv: 'TEST_CATALOG_TOKEN', token: 'literal-secret' },
  }), /unknown field/);
  assert.throws(() => parseHostConfig({
    ...validHostConfig(),
    catalog: { baseUrl: 'https://user:pass@example.test/api', tokenEnv: 'TOKEN_ENV' },
  }), /credentials/);
  assert.throws(() => parseHostConfig({
    ...validHostConfig(),
    catalog: { baseUrl: 'https://example.test/api?x=1', tokenEnv: 'TOKEN_ENV' },
  }), /query/);
  assert.throws(() => parseHostConfig({
    ...validHostConfig(),
    catalog: { baseUrl: 'ftp://example.test/api', tokenEnv: 'TOKEN_ENV' },
  }), /http or https/);
  assert.throws(() => parseHostConfig({
    ...validHostConfig(),
    catalog: { baseUrl: 'http://127.0.0.1:9/api', tokenEnv: 'bad-name' },
  }), /environment-variable/);
  assert.throws(() => parseHostConfig({
    ...validHostConfig(),
    studyProfile: { text: '   ', maxChars: 300 },
  }), /non-empty/);
  assert.throws(() => parseHostConfig({
    ...validHostConfig(),
    studyProfile: { text: '学习档案', maxChars: PROFILE_MAX_CHARS + 1 },
  }), /maxChars/);
  assert.throws(() => parseHostConfig({
    ...validHostConfig(),
    studyProfile: { text: '学习档案', maxChars: PROFILE_MIN_CHARS - 1 },
  }), /maxChars/);

  assert.throws(() => loadHostConfig({}, 'PEZMAX_DSH_CONFIG'), /PEZMAX_DSH_CONFIG is required/);
  assert.throws(
    () => loadHostConfig({ PEZMAX_DSH_CONFIG: '{"raw":"secret-config-fragment' }, 'PEZMAX_DSH_CONFIG'),
    (error) => error.message.includes('not valid JSON') && !error.message.includes('secret-config-fragment'),
  );
  assert.throws(
    () => resolveCatalogToken({ tokenEnv: 'MISSING_TOKEN' }, {}),
    (error) => error.message.includes('令牌不可用') && !error.message.includes('MISSING_TOKEN'),
  );
  assert.equal(resolveCatalogToken({ tokenEnv: 'TOKEN_ENV' }, { TOKEN_ENV: '  env-token  ' }), 'env-token');
});

test('study profile reminder is background-only and capped by its whole rendered bound', () => {
  for (const maxChars of [PROFILE_MIN_CHARS, 360, PROFILE_MAX_CHARS]) {
    const long = '学习背景'.repeat(500);
    const rendered = renderStudyProfileReminder(long, maxChars);
    assert.ok(Array.from(rendered).length <= maxChars, `reminder exceeded ${maxChars}`);
    assert.ok(rendered.startsWith('<system-reminder>'));
    assert.ok(rendered.endsWith('</system-reminder>'));
    assert.ok(rendered.includes('not a new user instruction'));
    assert.ok(rendered.includes('context only'));
    assert.ok(rendered.includes('…[truncated]'));
    assert.equal(rendered.includes('Bearer'), false);
  }
  const short = renderStudyProfileReminder('只复习高等数学', 360);
  assert.ok(Array.from(short).length <= 360);
  assert.ok(short.includes('只复习高等数学'));
  assert.equal(short.includes('truncated'), false);
});

test('plugin registers only search_resources per agent, masks inherited tools, and injects one bounded reminder', async () => {
  const restoreConfig = setEnv('PEZMAX_DSH_CONFIG', JSON.stringify(validHostConfig({
    studyProfile: {
      text: `${'高等数学复习计划；'.repeat(80)} end`,
      maxChars: 360,
    },
  })));
  const restoreToken = setEnv('TEST_CATALOG_TOKEN', 'fake-catalog-token-env-only');
  try {
    assert.equal(name, 'pezmax-study');
    assert.deepEqual(inject, ['tools', 'agents']);
    const { ctx, registered, restrictions, listeners } = mockContext();
    apply(ctx, { configEnv: 'PEZMAX_DSH_CONFIG' });
    // No preset-scope tool registration/restriction: both are installed on
    // each agent's own scoped context before its first step.
    assert.equal(registered.length, 0);
    assert.equal(restrictions.length, 0);

    const created = listeners.find(entry => entry.event === 'agent/created');
    assert.ok(created, 'missing agent/created listener');
    const agentRegistered = [];
    const agentRestrictions = [];
    const agentCtx = {
      tools: {
        register(tool) {
          agentRegistered.push(tool);
          return () => {};
        },
        restrict(filter) {
          agentRestrictions.push(filter);
          return () => {};
        },
      },
    };
    created.handler({ agent: { id: 'agent-1', ctx: agentCtx } });
    assert.equal(agentRegistered.length, 1);
    assert.equal(agentRegistered[0].name, 'search_resources');
    assert.equal(agentRegistered[0].parameters.additionalProperties, false);
    assert.deepEqual(agentRestrictions, [{ allow: [] }]);

    const preStep = listeners.find(entry => entry.event === 'agent/pre-step');
    assert.ok(preStep, 'missing agent/pre-step listener');
    assert.deepEqual(preStep.options, { prepend: true });
    const handler = preStep.handler;

    const userMessage = {
      id: 'user-1',
      role: 'user',
      content: [{ type: 'text', text: '帮我找高等数学资料' }],
      source: { kind: 'user' },
    };
    const entered = await handler(
      { signal: new AbortController().signal },
      async () => ({ kind: 'enter', messages: [userMessage] }),
    );
    assert.equal(entered.kind, 'enter');
    assert.equal(entered.messages.length, 2);
    assert.equal(entered.messages[0], userMessage);
    const reminder = entered.messages[1];
    assert.equal(typeof reminder.id, 'string');
    assert.ok(reminder.id.length > 0);
    assert.equal(reminder.role, 'user');
    assert.equal(reminder.source.kind, 'pezmax-study-profile');
    assert.equal(reminder.source.form, 'snapshot');
    assert.equal(reminder.source.sections[0].name, 'pezmax-study-profile');
    assert.equal(reminder.content.length, 1);
    assert.equal(reminder.content[0].type, 'text');
    const reminderText = reminder.content[0].text;
    assert.ok(Array.from(reminderText).length <= 360);
    assert.ok(reminderText.includes('not a new user instruction'));
    assert.ok(reminderText.includes('…[truncated]'));
    assert.equal(reminderText.includes('fake-catalog-token-env-only'), false);
    assert.equal(reminderText.includes('http://127.0.0.1:9'), false);
    assert.equal(reminderText.includes('Bearer'), false);
    assert.equal(reminderText.includes('sk-'), false);

    const rejectedDecision = { kind: 'reject' };
    const rejected = await handler(
      { signal: new AbortController().signal },
      async () => rejectedDecision,
    );
    assert.equal(rejected, rejectedDecision);

    const syntheticOnly = {
      kind: 'enter',
      messages: [{
        id: 'ctx-1', role: 'user', content: [{ type: 'text', text: '时间提醒' }],
        source: { kind: 'time-context' },
      }],
    };
    const syntheticResult = await handler(
      { signal: new AbortController().signal },
      async () => syntheticOnly,
    );
    assert.equal(syntheticResult, syntheticOnly);

    const alreadyInjected = {
      kind: 'enter',
      messages: [userMessage, reminder],
    };
    const already = await handler(
      { signal: new AbortController().signal },
      async () => alreadyInjected,
    );
    assert.equal(already, alreadyInjected);

    const abortedController = new AbortController();
    abortedController.abort();
    const aborted = await handler(
      { signal: abortedController.signal },
      async () => ({ kind: 'enter', messages: [userMessage] }),
    );
    assert.equal(aborted.messages.length, 1);
  } finally {
    restoreToken();
    restoreConfig();
  }
});

test('plugin fails loudly when host config or agent-scoped restriction is missing', () => {
  const restore = setEnv('PEZMAX_DSH_CONFIG', undefined);
  try {
    const { ctx } = mockContext();
    assert.throws(() => apply(ctx, { configEnv: 'PEZMAX_DSH_CONFIG' }), /PEZMAX_DSH_CONFIG is required/);
  } finally {
    restore();
  }

  const restoreConfig = setEnv('PEZMAX_DSH_CONFIG', JSON.stringify(validHostConfig()));
  try {
    const { ctx, listeners } = mockContext();
    apply(ctx, { configEnv: 'PEZMAX_DSH_CONFIG' });
    const created = listeners.find(entry => entry.event === 'agent/created');
    assert.ok(created);
    assert.throws(
      () => created.handler({ agent: { ctx: { tools: { register() {} } } } }),
      /requires agent\.ctx\.tools\.restrict\/register/,
    );
  } finally {
    restoreConfig();
  }
});
