/**
 * Explicit, user-invoked subject-management Skill support for the PezMax DSH
 * study preset. The model never sees this Skill in its automatic catalog and
 * never receives the manage_subjects tool during ordinary turns. Only when the
 * DSH skill loader injects `subject-manager` for a real user `/subject-manager`
 * gesture does the plugin register this tool under that Agent's scoped tools.
 *
 * The operations compose the same owner-authenticated assistant endpoints as
 * the desktop UI. They never accept userId, arbitrary URLs, or credentials
 * from model arguments. `catalog.baseUrl` is the already validated deployment
 * endpoint and `catalog.tokenEnv` is an environment-variable reference.
 */

import { resolveCatalogToken } from './config.js';

export const SUBJECT_MANAGER_SKILL = 'subject-manager';
export const MANAGE_SUBJECTS_TOOL_NAME = 'manage_subjects';
export const MAX_SUBJECTS = 12;
export const MAX_SUBJECT_RUNES = 64;
export const MAX_RESPONSE_BYTES = 256 * 1024;

const RESERVED_NAMES = new Set(['global', '默认工作区', 'default workspace']);
const ALLOWED_ARGS = new Set(['action', 'name', 'newName']);
const ACTIONS = new Set(['list', 'create', 'rename', 'delete']);

export class SubjectManagementError extends Error {
  constructor(message, code = 'subject_invalid') {
    super(message);
    this.name = 'SubjectManagementError';
    this.code = code;
  }
}

export const MANAGE_SUBJECTS_PARAMETERS = Object.freeze({
  type: 'object',
  additionalProperties: false,
  required: ['action'],
  properties: {
    action: {
      type: 'string',
      enum: ['list', 'create', 'rename', 'delete'],
      description: 'list 查看；create 新建；rename 重命名；delete 删除并把会话移入默认工作区。',
    },
    name: {
      type: 'string',
      description: 'create 时是新科目名；rename/delete 时是现有科目名。不能是默认工作区。',
    },
    newName: {
      type: 'string',
      description: '仅 rename 使用：新的科目名。',
    },
  },
});

export const MANAGE_SUBJECTS_OUTPUT_SCHEMA = Object.freeze({
  type: 'object',
  additionalProperties: false,
  required: ['action', 'ok'],
  properties: {
    action: { type: 'string' },
    ok: { type: 'boolean' },
    subjects: { type: 'array', items: { type: 'string' } },
    groups: { type: 'object' },
    changed: { type: 'string' },
    movedConversations: { type: 'integer' },
    note: { type: 'string' },
  },
});

function isPlainObject(value) {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false;
  const proto = Object.getPrototypeOf(value);
  return proto === null || proto === Object.prototype;
}

function codepointLength(value) {
  return Array.from(value).length;
}

function subjectError(message, code = 'subject_invalid') {
  return new SubjectManagementError(message, code);
}

export function validateSubjectName(raw, field = '科目名') {
  if (typeof raw !== 'string') throw subjectError(`${field}必须是字符串。`);
  const name = raw.trim();
  if (!name) throw subjectError(`${field}不能为空。`);
  if (codepointLength(name) > MAX_SUBJECT_RUNES || /[\u0000-\u001f\u007f-\u009f]/.test(name)
      || (typeof name.isWellFormed === 'function' && !name.isWellFormed())) {
    throw subjectError(`${field}不能超过 ${MAX_SUBJECT_RUNES} 个字符，且不能包含控制字符。`);
  }
  if (RESERVED_NAMES.has(name.toLowerCase())) {
    throw subjectError('“默认工作区”是保留工作区，不能作为科目名。', 'subject_reserved');
  }
  return name;
}

function validateArgs(args) {
  if (!isPlainObject(args)) throw subjectError('参数必须是对象。');
  for (const key of Object.keys(args)) {
    if (!ALLOWED_ARGS.has(key)) throw subjectError(`不支持的参数：${key}`);
  }
  if (!ACTIONS.has(args.action)) throw subjectError('action 必须是 list、create、rename 或 delete。');
  if ((args.action === 'create' || args.action === 'rename' || args.action === 'delete') && typeof args.name !== 'string') {
    throw subjectError('该 action 需要 name 参数。');
  }
  if (args.action === 'rename' && typeof args.newName !== 'string') {
    throw subjectError('rename 需要 newName 参数。');
  }
  if (args.action !== 'rename' && args.newName !== undefined) {
    throw subjectError('newName 只能用于 rename。');
  }
  return args;
}

function clearInputProfile(profile) {
  if (!isPlainObject(profile) || !Array.isArray(profile.subjects)
      || !profile.subjects.every((name) => typeof name === 'string')) {
    throw subjectError('读取到的学习画像格式不正确，请稍后重试。', 'subject_bad_response');
  }
  return {
    major: typeof profile.major === 'string' ? profile.major : '',
    grade: typeof profile.grade === 'string' ? profile.grade : '',
    subjects: [...profile.subjects],
    goal: typeof profile.goal === 'string' ? profile.goal : '',
    preferences: isPlainObject(profile.preferences) ? profile.preferences : {},
  };
}

function clearConversationRows(page) {
  if (!isPlainObject(page) || !Array.isArray(page.rows)) {
    throw subjectError('读取到的会话列表格式不正确，请稍后重试。', 'subject_bad_response');
  }
  return page.rows.filter((row) => isPlainObject(row) && typeof row.id === 'string'
      && typeof row.title === 'string' && typeof row.workspace === 'string');
}

function describeState(profile, conversations) {
  const groups = {};
  for (const conversation of conversations) {
    const workspace = conversation.workspace || 'global';
    groups[workspace] = (groups[workspace] ?? 0) + 1;
  }
  return {
    subjects: [...profile.subjects],
    groups,
    note: `默认工作区 global 始终保留，不属于 subjects；当前共 ${profile.subjects.length} 个科目，最多 ${MAX_SUBJECTS} 个。`,
  };
}


async function resolveContext(options) {
  const catalog = options.config?.catalog ?? options.config;
  if (!isPlainObject(catalog) || typeof catalog.baseUrl !== 'string') {
    throw subjectError('科目服务配置不可用，请检查宿主配置。', 'subject_unavailable');
  }
  const env = options.env ?? process.env;
  const fetchImpl = options.fetchImpl ?? globalThis.fetch;
  if (typeof fetchImpl !== 'function') throw subjectError('当前运行环境不支持科目服务请求。', 'subject_unavailable');
  const token = resolveCatalogToken(catalog, env);
  return { catalog, fetchImpl, token, signal: options.signal };
}

async function request(context, method, path, body) {
  const url = `${context.catalog.baseUrl.replace(/\/+$/, '')}${path}`;
  const headers = { Authorization: `Bearer ${context.token}`, Accept: 'application/json' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  let response;
  try {
    response = await context.fetchImpl(url, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: context.signal,
    });
  } catch {
    throw subjectError('科目服务暂不可用，请稍后重试。', 'subject_unavailable');
  }
  if (response.status === 401) {
    try { await response.body?.cancel?.(); } catch { /* upstream body ignored */ }
    throw subjectError('平台登录已失效，请重新登录后重试。', 'subject_auth_expired');
  }
  if (response.status === 409) {
    try { await response.body?.cancel?.(); } catch { /* upstream body ignored */ }
    throw subjectError('科目或会话已被其他操作更新，请先重新查看当前科目再重试。', 'subject_conflict');
  }
  if (!response.ok) {
    try { await response.body?.cancel?.(); } catch { /* upstream body ignored */ }
    if (response.status === 400) throw subjectError('科目操作参数不正确。', 'subject_invalid');
    if (response.status === 404) throw subjectError('科目或会话不存在，可能已经被其他操作修改。', 'subject_not_found');
    throw subjectError('科目服务暂不可用，请稍后重试。', 'subject_unavailable');
  }
  let raw;
  try { raw = await response.text(); } catch { throw subjectError('科目服务暂不可用，请稍后重试。', 'subject_unavailable'); }
  if (raw.length > MAX_RESPONSE_BYTES) throw subjectError('科目服务返回的数据过大。', 'subject_bad_response');
  let parsed;
  try { parsed = JSON.parse(raw); } catch { throw subjectError('科目服务返回的数据格式不正确。', 'subject_bad_response'); }
  if (!isPlainObject(parsed) || (parsed.code !== 0 && parsed.code !== 200)) {
    throw subjectError('科目服务返回的数据格式不正确。', 'subject_bad_response');
  }
  return parsed.data;
}

async function readProfile(context) {
  const data = await request(context, 'GET', '/datum/assistant/profile');
  return clearInputProfile(data);
}

async function readConversations(context) {
  const data = await request(context, 'GET', '/datum/assistant/conversations');
  return clearConversationRows(data);
}

async function saveProfile(context, profile) {
  const saved = await request(context, 'PUT', '/datum/assistant/profile', profile);
  return clearInputProfile(saved);
}

function sameProfile(profile) {
  return {
    major: profile.major,
    grade: profile.grade,
    subjects: profile.subjects,
    goal: profile.goal,
    preferences: profile.preferences,
  };
}

async function moveConversations(context, conversations, from, to) {
  let moved = 0;
  for (const conversation of conversations) {
    if ((conversation.workspace || 'global') !== from) continue;
    try {
      await request(context, 'PATCH', `/datum/assistant/conversations/${encodeURIComponent(conversation.id)}`, {
        title: conversation.title,
        workspace: to,
      });
      moved += 1;
    } catch (error) {
      throw subjectError(`会话移动未完成：已移动 ${moved} 个会话，其余会话可能仍在“${from}”。请重新列出科目后检查并重试。`, 'subject_partial');
    }
  }
  return moved;
}

/**
 * Execute one explicit subject-management action against owner-authenticated
 * Go endpoints. The model cannot choose a URL, user identity, or credentials.
 */
export async function manageSubjects(rawArgs, options = {}) {
  const context = await resolveContext(options);
  const args = validateArgs(rawArgs);
  if (args.action === 'list') {
    const [profile, conversations] = await Promise.all([readProfile(context), readConversations(context)]);
    return { action: 'list', ok: true, ...describeState(profile, conversations) };
  }

  const name = validateSubjectName(args.name);
  const profile = await readProfile(context);
  if (args.action === 'create') {
    if (profile.subjects.includes(name)) throw subjectError('这个科目已经存在。', 'subject_duplicate');
    if (profile.subjects.length >= MAX_SUBJECTS) throw subjectError(`最多可以创建 ${MAX_SUBJECTS} 个科目。`, 'subject_limit');
    const next = { ...sameProfile(profile), subjects: [...profile.subjects, name] };
    const saved = await saveProfile(context, next);
    return { action: 'create', ok: true, changed: name, movedConversations: 0, ...describeState(saved, []) };
  }

  if (!profile.subjects.includes(name)) {
    throw subjectError(`科目“${name}”不存在，请先用 list 查看当前科目。`, 'subject_not_found');
  }
  if (args.action === 'rename') {
    const nextName = validateSubjectName(args.newName, '新科目名');
    if (nextName === name) {
      return { action: 'rename', ok: true, changed: name, movedConversations: 0, ...describeState(profile, []) };
    }
    if (profile.subjects.includes(nextName)) throw subjectError('这个科目已经存在。', 'subject_duplicate');
    const conversations = await readConversations(context);
    const moved = await moveConversations(context, conversations, name, nextName);
    const next = { ...sameProfile(profile), subjects: profile.subjects.map((subject) => subject === name ? nextName : subject) };
    let saved;
    try { saved = await saveProfile(context, next); }
    catch {
      throw subjectError(`已移动 ${moved} 个会话，但科目名保存未完成；请重新列出科目后检查并重试。`, 'subject_partial');
    }
    return { action: 'rename', ok: true, changed: nextName, movedConversations: moved, ...describeState(saved, conversations.map((item) => ({ ...item, workspace: item.workspace === name ? nextName : item.workspace }))) };
  }

  if (args.action === 'delete') {
    const conversations = await readConversations(context);
    const moved = await moveConversations(context, conversations, name, 'global');
    const next = { ...sameProfile(profile), subjects: profile.subjects.filter((subject) => subject !== name) };
    let saved;
    try { saved = await saveProfile(context, next); }
    catch {
      throw subjectError(`已移动 ${moved} 个会话到默认工作区，但科目删除未完成；请重新列出科目后检查并重试。`, 'subject_partial');
    }
    return { action: 'delete', ok: true, changed: name, movedConversations: moved, ...describeState(saved, conversations.map((item) => ({ ...item, workspace: item.workspace === name ? 'global' : item.workspace }))) };
  }
  throw subjectError('未知的科目操作。');
}

/** Build the plain DSH tool definition. Authorization is supplied by plugin.js. */
export function createManageSubjectsTool(hostConfig, options = {}) {
  const env = options.env ?? process.env;
  const fetchImpl = options.fetchImpl ?? globalThis.fetch;
  return {
    name: MANAGE_SUBJECTS_TOOL_NAME,
    host: 'independent',
    description: '仅在用户显式调用 /subject-manager 技能后，管理当前用户的学习科目工作区。普通问答中不要调用；默认工作区不可改名或删除，删除科目只会把会话移入默认工作区，不会删除会话。',
    parameters: MANAGE_SUBJECTS_PARAMETERS,
    timeoutMs: 30000,
    output: {
      schema: MANAGE_SUBJECTS_OUTPUT_SCHEMA,
      render(_args, value) { return [{ type: 'text', text: JSON.stringify(value) }]; },
    },
    async execute(args, exec) {
      if (typeof options.isAuthorized === 'function' && !options.isAuthorized(exec?.agent)) {
        throw subjectError('科目管理技能没有由用户显式调用；此工具不能在普通对话中主动执行。', 'subject_skill_required');
      }
      return manageSubjects(args, { config: hostConfig, env, fetchImpl, signal: exec?.signal });
    },
  };
}
