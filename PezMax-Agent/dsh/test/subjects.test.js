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
  async function fetchImpl(url, init = {}) {
    const parsed = new URL(url);
    const path = parsed.pathname;
    const method = init.method ?? 'GET';
    calls.push({ url, path, method, headers: init.headers, body: init.body ? JSON.parse(init.body) : undefined });
    const success = data => new Response(JSON.stringify({ code: 0, data }), { status: 200, headers: { 'content-type': 'application/json' } });
    if (path === '/api/datum/assistant/profile' && method === 'GET') return success({ ...profile, subjects: [...profile.subjects] });
    if (path === '/api/datum/assistant/profile' && method === 'PUT') {
      profile = { ...JSON.parse(init.body), revision: profile.revision + 1 };
      return success({ ...profile, subjects: [...profile.subjects] });
    }
    if (path === '/api/datum/assistant/conversations' && method === 'GET') return success({ rows: conversations.map(row => ({ ...row })) });
    if (path.startsWith('/api/datum/assistant/conversations/') && method === 'PATCH') {
      const id = decodeURIComponent(path.split('/').at(-1));
      const found = conversations.find(row => row.id === id);
      if (!found) return new Response('{"message":"secret upstream detail"}', { status: 404 });
      Object.assign(found, JSON.parse(init.body));
      return success({ ...found, version: 2 });
    }
    return new Response('{"message":"secret upstream detail"}', { status: 404 });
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
  for (const forbidden of ['userId', 'url', 'method', 'headers', 'token', 'apiKey']) {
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
  assert.deepEqual(fixture.getProfile().preferences, { language: 'zh' });
  assert.equal(fixture.getProfile().major, '计算机科学');
  assert.equal(fixture.getProfile().revision, 5);
  const putCreate = fixture.calls.find(call => call.method === 'PUT');
  assert.deepEqual(putCreate.body, {
    major: '计算机科学', grade: '本科', goal: '期末复习', subjects: ['高等数学', '程序设计', '大学英语'],
    preferences: { language: 'zh' },
  });
  assert.equal(Object.hasOwn(putCreate.body, 'userId'), false);

  const renamed = await manageSubjects({ action: 'rename', name: '程序设计', newName: '编程' }, options);
  assert.deepEqual(renamed.subjects, ['高等数学', '编程', '大学英语']);
  assert.equal(renamed.movedConversations, 1);
  assert.equal(fixture.conversations.find(row => row.id === 'conv_code').workspace, '编程');
  assert.equal(fixture.conversations.find(row => row.id === 'conv_math').workspace, '高等数学');

  const deleted = await manageSubjects({ action: 'delete', name: '编程' }, options);
  assert.deepEqual(deleted.subjects, ['高等数学', '大学英语']);
  assert.equal(deleted.movedConversations, 1);
  assert.equal(fixture.conversations.find(row => row.id === 'conv_code').workspace, 'global');
  assert.equal(fixture.conversations.length, 3, 'delete subject must not delete conversations');
  assert.deepEqual(deleted.groups, { '高等数学': 1, '线性代数': 1, 'global': 1 });
  assert.equal(JSON.stringify(deleted).includes('fixture-only-secret-token'), false);

  for (const call of fixture.calls) {
    assert.equal(new URL(call.url).origin, 'http://127.0.0.1:9');
    assert.equal(new URL(call.url).pathname.startsWith('/api/datum/assistant/'), true);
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
  await assert.rejects(manageSubjects({ action: 'create', name: '大学英语' }, {
    config, env: {}, fetchImpl: fixture.fetchImpl,
  }), /令牌不可用/);
  assert.equal(fixture.calls.length, 2, 'missing token fails before listing');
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
