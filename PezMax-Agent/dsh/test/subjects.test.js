import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
  MANAGE_SUBJECTS_PARAMETERS,
  MANAGE_SUBJECTS_OUTPUT_SCHEMA,
  createManageSubjectsTool,
  manageSubjects,
  validateSubjectName,
} from '../src/subjects.js';

const config = {
  catalog: { baseUrl: 'http://127.0.0.1:9/api', tokenEnv: 'TEST_SUBJECT_TOKEN' },
};
const baseOptions = (fetchImpl, extra = {}) => ({
  config, env: { TEST_SUBJECT_TOKEN: 'fixture-only-secret-token' }, fetchImpl, ...extra,
});

function apiFixture() {
  let profile = {
    major: '计算机科学', grade: '本科', subjects: ['高等数学', '程序设计'],
    goal: '期末复习', preferences: { language: 'zh' }, revision: 4,
  };
  const conversations = [
    { id: 'conv_math', title: '高数问题', workspace: '高等数学' },
    { id: 'conv_code', title: '编程问题', workspace: '程序设计' },
    { id: 'conv_algebra', title: '线代问题', workspace: '线性代数' },
  ];
  const calls = [];
  const cloneProfile = () => ({
    ...profile, subjects: [...profile.subjects], preferences: { ...profile.preferences },
  });
  const cloneConversations = () => conversations.map(row => ({ ...row }));
  async function fetchImpl(url, init = {}) {
    const parsed = new URL(url);
    const path = parsed.pathname;
    const method = init.method ?? 'GET';
    const body = init.body ? JSON.parse(init.body) : undefined;
    calls.push({ url, path, method, headers: init.headers, body });
    const success = data => new Response(JSON.stringify({ code: 0, data }), {
      status: 200, headers: { 'content-type': 'application/json' },
    });
    const failure = (status, error) => new Response(JSON.stringify({
      code: status, data: null, error, message: 'secret upstream detail',
    }), { status, headers: { 'content-type': 'application/json' } });
    if (path === '/api/datum/assistant/subjects/manage' && method === 'POST') {
      if (!body || typeof body !== 'object' || Array.isArray(body)) return failure(400, 'ASSISTANT_INVALID_INPUT');
      const action = body.action;
      let workspace = '';
      let changed = '';
      let movedConversations = 0;
      const name = typeof body.name === 'string' ? body.name.trim() : '';
      if (action === 'list') {
        return success({
          profile: cloneProfile(), workspace, conversations: cloneConversations(),
          changed, movedConversations,
        });
      }
      if (action === 'create') {
        if (!name) return failure(400, 'ASSISTANT_SUBJECT_REQUIRED');
        if (profile.subjects.includes(name)) return failure(400, 'ASSISTANT_SUBJECT_DUPLICATE');
        if (profile.subjects.length >= 12) return failure(400, 'ASSISTANT_SUBJECT_LIMIT');
        profile = { ...profile, subjects: [...profile.subjects, name], revision: profile.revision + 1 };
        workspace = name;
        changed = name;
      } else if (action === 'rename') {
        const nextName = typeof body.newName === 'string' ? body.newName.trim() : '';
        if (!profile.subjects.includes(name)) return failure(404, 'ASSISTANT_NOT_FOUND');
        if (!nextName) return failure(400, 'ASSISTANT_SUBJECT_REQUIRED');
        if (profile.subjects.some(subject => subject !== name && subject === nextName)) {
          return failure(400, 'ASSISTANT_SUBJECT_DUPLICATE');
        }
        for (const row of conversations) {
          if ((row.workspace || 'global') === name) { row.workspace = nextName; movedConversations += 1; }
        }
        profile = {
          ...profile,
          subjects: profile.subjects.map(subject => subject === name ? nextName : subject),
          revision: profile.revision + 1,
        };
        workspace = nextName;
        changed = nextName;
      } else if (action === 'delete') {
        if (!profile.subjects.includes(name)) return failure(404, 'ASSISTANT_NOT_FOUND');
        for (const row of conversations) {
          if ((row.workspace || 'global') === name) { row.workspace = 'global'; movedConversations += 1; }
        }
        profile = {
          ...profile,
          subjects: profile.subjects.filter(subject => subject !== name),
          revision: profile.revision + 1,
        };
        workspace = 'global';
        changed = name;
      } else {
        return failure(400, 'ASSISTANT_INVALID_INPUT');
      }
      return success({
        profile: cloneProfile(), workspace, conversations: cloneConversations(),
        changed, movedConversations,
      });
    }
    return failure(404, 'ASSISTANT_NOT_FOUND');
  }
  return { fetchImpl, calls, conversations, getProfile: () => profile };
}

test('subject-manager Skill is user-only and the tool schema exposes only bounded actions', () => {
  const skill = readFileSync(new URL('../skills/subject-manager/SKILL.md', import.meta.url), 'utf8');
  assert.match(skill, /^disable-model-invocation: true$/m);
  assert.match(skill, /^user-invocable: true$/m);
  assert.match(skill, /^description: .*仅.*显式.*\/subject-manager/m);
  assert.match(skill, /普通学习提问.*不能触发/);
  assert.match(skill, /manage_subjects/);
  assert.match(skill, /默认工作区.*不能删除/);
  assert.deepEqual(MANAGE_SUBJECTS_PARAMETERS.required, ['action']);
  assert.equal(MANAGE_SUBJECTS_PARAMETERS.additionalProperties, false);
  assert.deepEqual(MANAGE_SUBJECTS_PARAMETERS.properties.action.enum, ['list', 'create', 'rename', 'delete']);
  assert.deepEqual(Object.keys(MANAGE_SUBJECTS_PARAMETERS.properties).sort(), ['action', 'name', 'newName']);
  for (const forbidden of [
    'userId', 'url', 'method', 'headers', 'token', 'apiKey',
    'conversationId', 'target', 'position',
  ]) {
    assert.equal(Object.hasOwn(MANAGE_SUBJECTS_PARAMETERS.properties, forbidden), false);
  }
  assert.equal(MANAGE_SUBJECTS_OUTPUT_SCHEMA.additionalProperties, false);
  assert.equal(validateSubjectName('  大学英语  '), '大学英语');
  assert.throws(() => validateSubjectName(''), /不能为空/);
  assert.throws(() => validateSubjectName('global'), /保留/);
  assert.throws(() => validateSubjectName('默认工作区'), /保留/);
  assert.throws(() => validateSubjectName('default workspace'), /保留/);
  assert.throws(() => validateSubjectName('课'.repeat(65)), /64/);
  assert.throws(() => validateSubjectName('a\u0000b'), /控制字符/);
});

test('list/create/rename/delete operate only through fixed owner-authenticated endpoints', async () => {
  const fixture = apiFixture();
  const options = baseOptions(fixture.fetchImpl);
  const listed = await manageSubjects({ action: 'list' }, options);
  assert.equal(listed.ok, true);
  assert.deepEqual(listed.subjects, ['高等数学', '程序设计']);
  assert.deepEqual(listed.groups, { '高等数学': 1, '程序设计': 1, '线性代数': 1 });
  assert.equal(listed.note.includes('global'), true);

  const created = await manageSubjects({ action: 'create', name: '  大学英语 ' }, options);
  assert.deepEqual(created.subjects, ['高等数学', '程序设计', '大学英语']);
  assert.equal(created.changed, '大学英语');
  assert.equal(created.movedConversations, 0);
  assert.deepEqual(fixture.getProfile().preferences, { language: 'zh' });
  assert.equal(fixture.getProfile().major, '计算机科学');
  assert.equal(fixture.getProfile().revision, 5);
  const createCall = fixture.calls.find(call => call.body?.action === 'create');
  assert.deepEqual(createCall.body, { action: 'create', name: '大学英语' });
  assert.equal(createCall.method, 'POST');
  assert.equal(createCall.path, '/api/datum/assistant/subjects/manage');
  assert.equal(Object.hasOwn(createCall.body, 'userId'), false);

  const renamed = await manageSubjects({ action: 'rename', name: '程序设计', newName: '编程' }, options);
  assert.deepEqual(renamed.subjects, ['高等数学', '编程', '大学英语']);
  assert.equal(renamed.movedConversations, 1);
  assert.equal(fixture.conversations.find(row => row.id === 'conv_code').workspace, '编程');
  assert.equal(fixture.conversations.find(row => row.id === 'conv_math').workspace, '高等数学');
  const renameCall = fixture.calls.find(call => call.body?.action === 'rename');
  assert.deepEqual(renameCall.body, { action: 'rename', name: '程序设计', newName: '编程' });

  const deleted = await manageSubjects({ action: 'delete', name: '编程' }, options);
  assert.deepEqual(deleted.subjects, ['高等数学', '大学英语']);
  assert.equal(deleted.movedConversations, 1);
  assert.equal(fixture.conversations.find(row => row.id === 'conv_code').workspace, 'global');
  assert.equal(fixture.conversations.length, 3, 'delete subject must not delete conversations');
  assert.deepEqual(deleted.groups, { '高等数学': 1, '线性代数': 1, 'global': 1 });
  assert.equal(JSON.stringify(deleted).includes('fixture-only-secret-token'), false);
  const deleteCall = fixture.calls.find(call => call.body?.action === 'delete');
  assert.deepEqual(deleteCall.body, { action: 'delete', name: '编程' });

  assert.deepEqual(fixture.calls.map(call => `${call.method} ${call.path}`), [
    'POST /api/datum/assistant/subjects/manage',
    'POST /api/datum/assistant/subjects/manage',
    'POST /api/datum/assistant/subjects/manage',
    'POST /api/datum/assistant/subjects/manage',
  ]);
  assert.deepEqual(fixture.calls[0].body, { action: 'list' });
  for (const call of fixture.calls) {
    assert.equal(new URL(call.url).origin, 'http://127.0.0.1:9');
    assert.equal(call.headers.Authorization, 'Bearer fixture-only-secret-token');
    assert.equal(Object.hasOwn(call.headers, 'X-User-Id'), false);
  }
});

test('subject actions fail closed for invalid input and never echo upstream errors or token', async () => {
  const fixture = apiFixture();
  const options = baseOptions(fixture.fetchImpl);
  await assert.rejects(manageSubjects({ action: 'list', url: 'https://evil.example' }, options), /不支持的参数/);
  await assert.rejects(manageSubjects({ action: 'list', userId: 7 }, options), /不支持的参数/);
  await assert.rejects(manageSubjects({ action: 'create', name: '高等数学' }, options), /已经存在/);
  await assert.rejects(manageSubjects({ action: 'rename', name: '程序设计' }, options), /newName/);
  await assert.rejects(manageSubjects({ action: 'create', name: 'x', newName: 'y' }, options), /只能用于 rename/);
  await assert.rejects(manageSubjects({ action: 'delete', name: '不存在' }, options), /不存在/);
  await assert.rejects(manageSubjects({ action: 'move' }, options), /action 必须/);
  const callsBeforeMissingToken = fixture.calls.length;
  await assert.rejects(manageSubjects({ action: 'create', name: '大学英语' }, {
    config, env: {}, fetchImpl: fixture.fetchImpl,
  }), /令牌不可用/);
  assert.equal(fixture.calls.length, callsBeforeMissingToken, 'missing token fails before listing');
  const before = fixture.calls.length;
  await assert.rejects(manageSubjects({ action: 'create', name: '新科目' }, baseOptions(async () => new Response('{"message":"secret upstream detail"}', { status: 500 }))), error => {
    assert.equal(error.code, 'subject_unavailable');
    return !error.message.includes('secret') && !error.message.includes('fixture-only-secret-token');
  });
  assert.equal(fixture.calls.length, before);
  await assert.rejects(manageSubjects({ action: 'list' }, baseOptions(async () => new Response('secret upstream detail', { status: 401 }))), error => {
    assert.equal(error.code, 'subject_auth_expired');
    return !error.message.includes('secret') && !error.message.includes('fixture-only-secret-token');
  });
  await assert.rejects(manageSubjects({ action: 'list' }, baseOptions(async () => new Response('not json', { status: 200 }))), /格式不正确/);
  await assert.rejects(manageSubjects({ action: 'create', name: '冲突科目' }, baseOptions(async () => new Response(JSON.stringify({
    code: 400, data: null, error: 'ASSISTANT_SUBJECT_DUPLICATE', message: 'secret upstream detail',
  }), { status: 400 }))), error => {
    assert.equal(error.code, 'subject_duplicate');
    return !error.message.includes('secret') && !error.message.includes('fixture-only-secret-token');
  });
  await assert.rejects(manageSubjects({ action: 'list' }, baseOptions(async () => new Response(JSON.stringify({
    code: 200, data: { profile: { major: 'x' }, conversations: [], changed: '', movedConversations: 0 },
  }), { status: 200 }))), /格式不正确/, 'malformed profile fields fail closed');
  await assert.rejects(manageSubjects({ action: 'list' }, baseOptions(async () => new Response(JSON.stringify({
    code: 200, data: { profile: { subjects: ['x'], preferences: {} }, changed: '', movedConversations: 0 },
  }), { status: 200 }))), /格式不正确/, 'missing conversations list fails closed');
  await assert.rejects(manageSubjects({ action: 'list' }, baseOptions(async () => new Response('missing manage route body', { status: 404 }))), error => {
    assert.equal(error.code, 'subject_not_found');
    return !error.message.includes('missing manage route') && !error.message.includes('fixture-only-secret-token');
  });
});

test('tool requires explicit Skill authorization before resolving credentials or touching HTTP', async () => {
  let called = false;
  const tool = createManageSubjectsTool(config, {
    env: { TEST_SUBJECT_TOKEN: 'fixture-only-secret-token' },
    fetchImpl: async () => { called = true; return new Response('{}'); },
    isAuthorized: agent => agent === 'allowed-agent',
  });
  assert.equal(tool.name, 'manage_subjects');
  assert.match(tool.description, /仅在用户显式调用 \/subject-manager/);
  await assert.rejects(tool.execute({ action: 'list' }, { agent: 'ordinary-agent' }), error => error.code === 'subject_skill_required');
  assert.equal(called, false);
  await assert.rejects(tool.execute({ action: 'invalid' }, { agent: 'allowed-agent' }), /action 必须/);
  assert.equal(called, false);
});
