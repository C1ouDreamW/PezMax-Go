#!/usr/bin/env node
/**
 * Real-process PezMax DSH smoke.
 *
 * Requires caller-supplied runtime paths (never hardcoded):
 *   PEZMAX_DSH_NODE  Node-compatible host executable (Electron host with
 *                    ELECTRON_RUN_AS_NODE=1, or plain node)
 *   PEZMAX_DSH_CLI   DSH 0.3.0-rc.2 CLI entry script
 *
 * Creates a fresh isolated DSH_HOME + workspace, installs this package into
 * that isolated sdk-preset profile, starts two loopback fixtures (OpenAI
 * chat/completions SSE + PezMax catalog), runs a prompt -> search_resources ->
 * final answer session, shuts down, then starts a second process to resume the
 * same session with a different launch default preset and verifies the stored
 * preset, append-only prior records, and single-writer sequencing.
 *
 * First protocol frame timeout: 20s. Phase completion timeout: 60s. Every
 * timeout terminates the subprocess and closes fixtures before failing.
 */

import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { createServer } from 'node:http';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import zlib from 'node:zlib';
import { randomUUID } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { createSessionEventProjector } from '../src/projection.js';

const FIRST_FRAME_TIMEOUT_MS = 20_000;
const COMPLETION_TIMEOUT_MS = 60_000;
const EXIT_TIMEOUT_MS = 10_000;
const DSH_DUMP_TIMEOUT_MS = 30_000;
const PROFILE = process.env.PEZMAX_DSH_PROFILE?.trim() || 'sdk-minimal';

const PACKAGE_ROOT = path.resolve(fileURLToPath(new URL('..', import.meta.url)));
const FAKE_MODEL_KEY = 'pezmax-smoke-model-key-only-7f1c';
const FAKE_CATALOG_TOKEN = 'pezmax-smoke-catalog-token-only-9b2e';
const THINKING_1 = 'SECRET_CHAIN_OF_THOUGHT_1 Bearer hidden-thinking-credential-abc';
const THINKING_2 = 'SECRET_CHAIN_OF_THOUGHT_2';
const THINKING_3 = 'SECRET_CHAIN_OF_THOUGHT_3';
const VISIBLE_FAKE_CREDENTIAL = 'smoke-visible-fake-credential-123';
const FINAL_ANSWER = `已找到高等数学资料，仅含目录信息，未读取正文。 Authorization: Bearer ${VISIBLE_FAKE_CREDENTIAL}`;
const SKILL_FINAL_ANSWER = '已创建科目“大学英语”，当前共 3 个科目。';
const ORDINARY_ANSWER = '导数是函数在某一点处的瞬时变化率。';
const RESUME_ANSWER = '继续：先前检索记录仍可用，仅含目录元数据。';
const STUDY_PROFILE_TEXT = 'PezMax smoke study profile：本轮背景为高等数学复习，先查目录再学习。';
const SEARCH_ARGS = {
  kinds: ['file', 'bookmark'],
  keyword: '高等数学',
  subject: '高等数学',
};

function sleep(ms) {
  return new Promise(resolve => setTimeout(resolve, ms));
}

function resolveRuntime() {
  const nodePath = process.env.PEZMAX_DSH_NODE;
  const cliPath = process.env.PEZMAX_DSH_CLI;
  assert.ok(nodePath && nodePath.trim(), 'PEZMAX_DSH_NODE is required');
  assert.ok(cliPath && cliPath.trim(), 'PEZMAX_DSH_CLI is required');
  assert.ok(fs.existsSync(nodePath), `PEZMAX_DSH_NODE does not exist: ${nodePath}`);
  // An ASAR entry is only visible to Electron's Node mode, not to this host Node's fs.
  if (!/[\\/]app\.asar[\\/]/i.test(cliPath)) {
    assert.ok(fs.existsSync(cliPath), `PEZMAX_DSH_CLI does not exist: ${cliPath}`);
  }
  const electron = /(?:electron|deepseek harness)/i.test(path.basename(nodePath));
  return { nodePath, cliPath, electron };
}

function runtimeArgs(runtime, cliArgs) {
  return runtime.electron
    ? ['--expose-internals', runtime.cliPath, ...cliArgs]
    : [runtime.cliPath, ...cliArgs];
}

function isolatedEnv(home, workspace) {
  const env = { ...process.env };
  for (const key of Object.keys(env)) {
    if (key.startsWith('DSH_') || key.startsWith('PEZMAX_')
        || /(?:API_KEY|TOKEN|SECRET|PASSWORD|CREDENTIAL)$/i.test(key)) {
      delete env[key];
    }
  }
  env.DSH_HOME = home;
  env.DSH_TELEMETRY_MODE = 'DISABLED';
  env.ELECTRON_RUN_AS_NODE = '1';
  // Keep the isolated workspace explicit for any relative resolution.
  if (!env.TEMP) env.TEMP = os.tmpdir();
  if (!env.TMP) env.TMP = os.tmpdir();
  void workspace;
  return env;
}

async function terminateChild(child) {
  if (child.exitCode === null && child.signalCode === null) {
    try { child.kill('SIGKILL'); } catch { /* already gone */ }
  }
  try {
    const exited = await Promise.race([
      waitForExit(child, 1500).then(() => true),
      sleep(1600).then(() => false),
    ]);
    if (exited) return;
  } catch { /* fall through to OS tree kill */ }
  if (child.exitCode === null && child.signalCode === null && child.pid) {
    if (process.platform === 'win32') {
      try {
        spawnSync('taskkill', ['/PID', String(child.pid), '/T', '/F'], {
          stdio: 'ignore',
          timeout: 5000,
        });
      } catch { /* best effort */ }
    } else {
      try { process.kill(child.pid, 'SIGKILL'); } catch { /* best effort */ }
    }
    try { await waitForExit(child, 2000); } catch { /* reported by caller */ }
  }
}

function waitForExit(child, timeoutMs = EXIT_TIMEOUT_MS) {
  if (child.exitCode !== null || child.signalCode !== null) {
    return Promise.resolve({ code: child.exitCode, signal: child.signalCode });
  }
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      cleanup();
      reject(new Error(`DSH process ${child.pid} did not exit within ${timeoutMs}ms`));
    }, timeoutMs);
    const onExit = (code, signal) => {
      cleanup();
      resolve({ code, signal });
    };
    const cleanup = () => {
      clearTimeout(timer);
      child.off('exit', onExit);
    };
    child.once('exit', onExit);
  });
}

async function runCliCollect(runtime, cliArgs, env, workspace, timeoutMs = DSH_DUMP_TIMEOUT_MS) {
  const child = spawn(runtime.nodePath, runtimeArgs(runtime, cliArgs), {
    cwd: workspace,
    env,
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true,
  });
  let stdout = '';
  let stderr = '';
  child.stdout.setEncoding('utf8');
  child.stderr.setEncoding('utf8');
  child.stdout.on('data', chunk => { stdout += chunk; });
  child.stderr.on('data', chunk => { stderr += chunk; });
  const spawnError = new Promise((_, reject) => {
    child.once('error', reject);
  });
  const completion = new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(new Error(`DSH CLI ${cliArgs.join(' ')} timed out after ${timeoutMs}ms`));
    }, timeoutMs);
    child.once('exit', (code, signal) => {
      clearTimeout(timer);
      resolve({ code, signal });
    });
  });
  try {
    const result = await Promise.race([completion, spawnError]);
    return { ...result, stdout, stderr };
  } catch (error) {
    await terminateChild(child);
    throw error;
  }
}

async function startModelFixture() {
  const requests = [];
  const server = createServer(async (request, response) => {
    let bodyText = '';
    try {
      for await (const chunk of request) bodyText += chunk;
    } catch {
      response.writeHead(400);
      response.end();
      return;
    }
    let body;
    try {
      body = JSON.parse(bodyText);
    } catch {
      response.writeHead(400, { 'content-type': 'text/plain' });
      response.end('bad json');
      return;
    }
    const index = requests.length;
    requests.push({
      method: request.method,
      url: request.url,
      headers: { ...request.headers },
      body,
    });
    if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
      response.writeHead(404, { 'content-type': 'text/plain' });
      response.end('unexpected model route');
      return;
    }
    const responseId = `chatcmpl-smoke-${index + 1}`;
    const base = {
      id: responseId,
      object: 'chat.completion.chunk',
      created: Math.floor(Date.now() / 1000),
      model: body.model ?? 'pezmax-smoke-model',
    };
    const chunks = [];
    if (index === 0) {
      chunks.push({
        choices: [{
          index: 0,
          delta: { role: 'assistant', reasoning_content: THINKING_1 },
          finish_reason: null,
        }],
      });
      chunks.push({
        choices: [{
          index: 0,
          delta: {
            tool_calls: [{
              index: 0,
              id: 'call_smoke_1',
              type: 'function',
              function: { name: 'search_resources', arguments: JSON.stringify(SEARCH_ARGS) },
            }],
          },
          finish_reason: null,
        }],
      });
      chunks.push({ choices: [{ index: 0, delta: {}, finish_reason: 'tool_calls' }] });
      chunks.push({
        choices: [],
        usage: { prompt_tokens: 120, completion_tokens: 30, total_tokens: 150 },
      });
    } else if (index === 2) {
      chunks.push({
        choices: [{
          index: 0,
          delta: {
            tool_calls: [{
              index: 0,
              id: 'call_subject_1',
              type: 'function',
              function: { name: 'manage_subjects', arguments: JSON.stringify({ action: 'create', name: '大学英语' }) },
            }],
          },
          finish_reason: null,
        }],
      });
      chunks.push({ choices: [{ index: 0, delta: {}, finish_reason: 'tool_calls' }] });
    } else {
      const thinking = index === 1 ? THINKING_2 : THINKING_3;
      const text = index === 1 ? FINAL_ANSWER
        : index === 3 ? SKILL_FINAL_ANSWER
        : index === 4 ? ORDINARY_ANSWER : RESUME_ANSWER;
      chunks.push({
        choices: [{
          index: 0,
          delta: { role: 'assistant', reasoning_content: thinking },
          finish_reason: null,
        }],
      });
      chunks.push({
        choices: [{ index: 0, delta: { content: text }, finish_reason: null }],
      });
      chunks.push({ choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] });
      chunks.push({
        choices: [],
        usage: { prompt_tokens: 180, completion_tokens: 24, total_tokens: 204 },
      });
    }
    response.writeHead(200, {
      'content-type': 'text/event-stream; charset=utf-8',
      'cache-control': 'no-cache',
      connection: 'keep-alive',
    });
    for (const chunk of chunks) {
      response.write(`data: ${JSON.stringify({ ...base, ...chunk })}\n\n`);
    }
    response.write('data: [DONE]\n\n');
    response.end();
  });
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  const port = server.address().port;
  return {
    port,
    requests,
    async close() {
      server.closeAllConnections?.();
      await new Promise(resolve => server.close(resolve));
    },
  };
}

const RAW_FILE_ROWS = `[
  {"fileId":9223372036854775807,"fileStatus":1,"fileName":"真实高等数学资料","fileUrl":"/files/private-smoke-storage/math.pdf","fileSubject":"高等数学","fileSchool":"示例大学","fileYear":2023,"fileType":1,"fileFormat":"pdf","userId":42,"fileInfo":{"path":"C:/local-smoke-secret/math.pdf"}},
  {"fileId":101,"fileStatus":0,"fileName":"未审核资料","fileUrl":"/files/private-smoke-storage/unapproved.pdf","fileSubject":"高等数学","fileSchool":"示例大学","fileYear":2023,"fileType":1},
  {"fileId":102,"fileStatus":1,"fileName":"坏链接资料","fileUrl":"javascript:alert(1)","fileSubject":"高等数学","fileSchool":"示例大学","fileYear":2023,"fileType":1}
]`;
const RAW_BOOKMARK_JSON = JSON.stringify({
  code: 200,
  data: {
    total: 2,
    rows: [
      {
        id: '200', status: 1, title: '真实数学书签', subject: '高等数学',
        url: 'https://bookmark.example/private-smoke', description: '书签目录说明',
        coverImage: 'https://cdn.example/private-smoke.png', collection: '收藏夹', userId: 7,
      },
      {
        id: '201', status: 1, title: '无效书签', subject: '高等数学',
        url: 'javascript:alert(1)', description: '不应出现在结果中',
      },
    ],
  },
});

async function startCatalogFixture() {
  const requests = [];
  let profileState = {
    major: '计算机科学与技术', grade: '本科二年级', subjects: ['高等数学', '程序设计'],
    goal: '期末复习', preferences: { language: 'zh' }, revision: 3,
  };
  const conversations = [
    { id: 'conv_math', title: '高数复习', workspace: '高等数学', state: 'idle' },
    { id: 'conv_code', title: '程序设计复习', workspace: '程序设计', state: 'idle' },
  ];
  const cloneProfile = () => ({ ...profileState, subjects: [...profileState.subjects], preferences: { ...profileState.preferences } });
  const cloneConversations = () => conversations.map(row => ({ ...row }));
  const server = createServer(async (request, response) => {
    let bodyText = '';
    try { for await (const chunk of request) bodyText += chunk; } catch { response.writeHead(400); response.end(); return; }
    let body;
    try { body = bodyText ? JSON.parse(bodyText) : undefined; } catch { response.writeHead(400); response.end(); return; }
    requests.push({
      method: request.method,
      url: request.url,
      headers: { ...request.headers },
      body,
    });
    const url = new URL(request.url, 'http://127.0.0.1');
    if (url.pathname === '/api/datum/assistant/subjects/manage' && request.method === 'POST') {
      const fail = (status, error) => {
        response.writeHead(status, { 'content-type': 'application/json; charset=utf-8' });
        response.end(JSON.stringify({ code: status, data: null, error, message: 'fixture-controlled-error' }));
      };
      if (!body || typeof body !== 'object' || Array.isArray(body)) { fail(400, 'ASSISTANT_INVALID_INPUT'); return; }
      const action = body.action;
      const name = typeof body.name === 'string' ? body.name.trim() : '';
      let workspace = '';
      let changed = '';
      let movedConversations = 0;
      if (action === 'list') {
        response.writeHead(200, { 'content-type': 'application/json; charset=utf-8' });
        response.end(JSON.stringify({
          code: 0,
          data: { profile: cloneProfile(), workspace: '', conversations: cloneConversations(), changed: '', movedConversations: 0 },
        }));
        return;
      }
      if (action === 'create') {
        if (!name) { fail(400, 'ASSISTANT_SUBJECT_REQUIRED'); return; }
        if (name === 'global' || name === '默认工作区' || name === 'default workspace') { fail(400, 'ASSISTANT_SUBJECT_RESERVED'); return; }
        if ([...name].length > 64 || /[\u0000-\u001f\u007f-\u009f]/.test(name)) { fail(400, 'ASSISTANT_SUBJECT_INVALID'); return; }
        if (profileState.subjects.includes(name)) { fail(400, 'ASSISTANT_SUBJECT_DUPLICATE'); return; }
        if (profileState.subjects.length >= 12) { fail(400, 'ASSISTANT_SUBJECT_LIMIT'); return; }
        profileState = { ...profileState, subjects: [...profileState.subjects, name], revision: profileState.revision + 1 };
        workspace = name;
        changed = name;
      } else if (action === 'rename') {
        const nextName = typeof body.newName === 'string' ? body.newName.trim() : '';
        if (!nextName) { fail(400, 'ASSISTANT_SUBJECT_REQUIRED'); return; }
        if (nextName === 'global' || nextName === '默认工作区' || nextName === 'default workspace') { fail(400, 'ASSISTANT_SUBJECT_RESERVED'); return; }
        if (!profileState.subjects.includes(name)) { fail(404, 'ASSISTANT_NOT_FOUND'); return; }
        if (profileState.subjects.some(subject => subject !== name && subject === nextName)) { fail(400, 'ASSISTANT_SUBJECT_DUPLICATE'); return; }
        for (const row of conversations) {
          if ((row.workspace || 'global') === name) { row.workspace = nextName; movedConversations += 1; }
        }
        profileState = {
          ...profileState,
          subjects: profileState.subjects.map(subject => subject === name ? nextName : subject),
          revision: profileState.revision + 1,
        };
        workspace = nextName;
        changed = nextName;
      } else if (action === 'delete') {
        if (!profileState.subjects.includes(name)) { fail(404, 'ASSISTANT_NOT_FOUND'); return; }
        for (const row of conversations) {
          if ((row.workspace || 'global') === name) { row.workspace = 'global'; movedConversations += 1; }
        }
        profileState = {
          ...profileState,
          subjects: profileState.subjects.filter(subject => subject !== name),
          revision: profileState.revision + 1,
        };
        workspace = 'global';
        changed = name;
      } else if (action === 'reorder') {
        const target = typeof body.target === 'string' ? body.target.trim() : '';
        if (!profileState.subjects.includes(name) || !profileState.subjects.includes(target)) { fail(400, 'ASSISTANT_SUBJECT_INVALID'); return; }
        const order = profileState.subjects.filter(subject => subject !== name);
        let index = order.indexOf(target);
        if (body.position === 'after') index += 1;
        order.splice(index, 0, name);
        profileState = { ...profileState, subjects: order, revision: profileState.revision + 1 };
        changed = name;
      } else if (action === 'move') {
        const target = typeof body.target === 'string' ? body.target.trim() || 'global' : 'global';
        const row = conversations.find(item => item.id === body.conversationId);
        if (!row) { fail(404, 'ASSISTANT_NOT_FOUND'); return; }
        if (row.state === 'running') { fail(409, 'ASSISTANT_BUSY'); return; }
        if (target !== 'global' && !profileState.subjects.includes(target) && !conversations.some(item => item.workspace === target)) {
          fail(400, 'ASSISTANT_SUBJECT_INVALID'); return;
        }
        row.workspace = target;
        workspace = target;
        changed = row.id;
        movedConversations = 1;
      } else {
        fail(400, 'ASSISTANT_INVALID_INPUT');
        return;
      }
      response.writeHead(200, { 'content-type': 'application/json; charset=utf-8' });
      response.end(JSON.stringify({
        code: 0,
        data: {
          profile: cloneProfile(),
          workspace,
          conversations: cloneConversations(),
          changed,
          movedConversations,
        },
      }));
      return;
    }
    if (url.pathname === '/api/datum/file/list') {
      // Raw literal integer deliberately bypasses JS JSON.stringify precision loss.
      const payload = `{"code":200,"data":{"total":3,"rows":${RAW_FILE_ROWS}}}`;
      response.writeHead(200, {
        'content-type': 'application/json; charset=utf-8',
        'content-length': Buffer.byteLength(payload),
      });
      response.end(payload);
      return;
    }
    if (url.pathname === '/api/datum/bookmark/list') {
      response.writeHead(200, {
        'content-type': 'application/json; charset=utf-8',
        'content-length': Buffer.byteLength(RAW_BOOKMARK_JSON),
      });
      response.end(RAW_BOOKMARK_JSON);
      return;
    }
    response.writeHead(404, { 'content-type': 'text/plain; charset=utf-8' });
    response.end('CATALOG_BODY_SECRET_SHOULD_NOT_LEAK');
  });
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  const port = server.address().port;
  return {
    port,
    requests,
    get profile() { return cloneProfile(); },
    get conversations() { return cloneConversations(); },
    async close() {
      server.closeAllConnections?.();
      await new Promise(resolve => server.close(resolve));
    },
  };
}

function writeLaunchPatch(filePath, defaultPreset, modelBaseUrl, credentialsPath) {
  const modelRoute = [
    '  config:',
    '    providers:',
    '      pezmax-smoke:',
    '        displayName: PezMax Smoke Fake',
    '        apiKeyEnv: PEZMAX_DSH_MODEL_KEY',
    '        api: openai-completions',
    `        baseURL: ${JSON.stringify(modelBaseUrl)}`,
    '        models:',
    '          - id: pezmax-smoke-model',
    '            name: PezMax Smoke Model',
    '            contextWindow: 8192',
    '            maxTokens: 1024',
    '            reasoningEfforts: false',
  ];
  const defaultModel = [
    '    provider: pezmax-smoke',
    '    model: pezmax-smoke-model',
  ];
  const yaml = [
    '- id: agent-preset-registry',
    '  config:',
    `    default: ${defaultPreset}`,
    ...(PROFILE === 'sdk-minimal'
      ? ['- insert:',
          '    - id: agent-default-model',
          '      name: \'@deepseek-ai/dsh-agent-default-model\'',
          '      config:',
          ...defaultModel.map(line => `    ${line}`),
          '    - id: llm-pi-ai',
          '      name: \'@deepseek-ai/dsh-llm-pi-ai\'',
          ...modelRoute.map(line => `    ${line}`),
        ]
      : ['- id: agent-default-model',
          ...defaultModel,
          '- id: credentials',
          '  config:',
          `    path: ${JSON.stringify(credentialsPath)}`,
          '    watch: false',
          '- id: llm-pi-ai',
          ...modelRoute,
        ]),
    '',
  ].join('\n');
  fs.writeFileSync(filePath, yaml, 'utf8');
}

function createSdkClient(child) {
  const pending = new Map();
  const notifications = [];
  const serverRequests = [];
  let nextId = 1;
  let buffer = '';
  let firstSeen = false;
  let firstResolve;
  let firstReject;
  let failureReject;
  let protocolError = null;
  let stderrText = '';

  const firstFrame = new Promise((resolve, reject) => {
    firstResolve = resolve;
    firstReject = reject;
  });
  const failure = new Promise((_, reject) => { failureReject = reject; });

  child.stderr.setEncoding('utf8');
  child.stderr.on('data', chunk => {
    if (stderrText.length < 16_000) stderrText += chunk;
  });

  const failProtocol = (error) => {
    if (protocolError !== null) return;
    protocolError = error;
    if (!firstSeen) firstReject(error);
    failureReject(error);
  };

  const writeMessage = (message) => {
    if (child.exitCode === null && child.signalCode === null) {
      child.stdin.write(`${JSON.stringify(message)}\n`);
    }
  };

  const handleLine = (rawLine) => {
    const line = rawLine.trim();
    if (line.length === 0) return;
    let message;
    try {
      message = JSON.parse(line);
    } catch {
      failProtocol(new Error(`DSH stdout emitted a non-JSON frame: ${line.slice(0, 160)}`));
      return;
    }
    if (!firstSeen) {
      firstSeen = true;
      firstResolve(message);
    }
    if (message.jsonrpc !== undefined && message.jsonrpc !== '2.0') {
      failProtocol(new Error(`unexpected JSON-RPC version ${String(message.jsonrpc)}`));
      return;
    }
    if (message.method && message.id !== undefined) {
      serverRequests.push({ method: message.method, params: message.params });
      if (message.method === 'approval/request') {
        writeMessage({ jsonrpc: '2.0', id: message.id, result: { outcome: 'rejected' } });
      } else if (message.method === 'user-question/ask') {
        writeMessage({ jsonrpc: '2.0', id: message.id, result: { cancelled: true } });
      } else {
        writeMessage({
          jsonrpc: '2.0',
          id: message.id,
          error: { code: -32601, message: 'smoke client does not handle this request' },
        });
      }
      return;
    }
    if (message.id !== undefined && !message.method) {
      const slot = pending.get(message.id);
      if (slot === undefined) return;
      pending.delete(message.id);
      if (message.error) {
        slot.reject(new Error(`JSON-RPC ${message.error.code}: ${message.error.message}`));
      } else {
        slot.resolve(message.result);
      }
      return;
    }
    if (message.method) {
      notifications.push({ method: message.method, params: message.params });
      return;
    }
    failProtocol(new Error('DSH stdout emitted an unclassifiable JSON-RPC frame'));
  };

  child.stdout.setEncoding('utf8');
  child.stdout.on('data', chunk => {
    buffer += chunk;
    while (true) {
      const index = buffer.indexOf('\n');
      if (index < 0) break;
      const line = buffer.slice(0, index);
      buffer = buffer.slice(index + 1);
      handleLine(line);
    }
  });
  child.on('error', error => failProtocol(error));
  child.on('exit', (code, signal) => {
    for (const slot of pending.values()) {
      slot.reject(new Error(`DSH process exited (${code ?? signal}) before responding`));
    }
    pending.clear();
  });

  const request = (method, params) => {
    if (protocolError !== null) return Promise.reject(protocolError);
    if (child.exitCode !== null || child.signalCode !== null) {
      return Promise.reject(new Error(`DSH process already exited (${child.exitCode ?? child.signalCode})`));
    }
    const id = nextId++;
    return new Promise((resolve, reject) => {
      pending.set(id, { resolve, reject });
      writeMessage({
        jsonrpc: '2.0',
        id,
        method,
        ...(params === undefined ? {} : { params }),
      });
    });
  };

  return {
    firstFrame,
    failure,
    request,
    notifications,
    serverRequests,
    get stderr() { return stderrText; },
    get protocolError() { return protocolError; },
  };
}

async function withSdkProcess({ runtime, home, workspace, patchPath, env, label }, phase) {
  const child = spawn(
    runtime.nodePath,
    runtimeArgs(runtime, ['--profile', PROFILE, '--patch', patchPath]),
    {
      cwd: workspace,
      env,
      stdio: ['pipe', 'pipe', 'pipe'],
      windowsHide: true,
    },
  );
  const client = createSdkClient(child);
  let firstTimer;
  let completionTimer;
  let rejectTimeout;
  const timeoutPromise = new Promise((_, reject) => { rejectTimeout = reject; });
  firstTimer = setTimeout(() => {
    const error = new Error(`${label}: no first protocol frame within ${FIRST_FRAME_TIMEOUT_MS}ms`);
    rejectTimeout(error);
  }, FIRST_FRAME_TIMEOUT_MS);
  client.firstFrame.then(
    () => clearTimeout(firstTimer),
    () => clearTimeout(firstTimer),
  );
  completionTimer = setTimeout(() => {
    const error = new Error(`${label}: session did not complete within ${COMPLETION_TIMEOUT_MS}ms`);
    rejectTimeout(error);
  }, COMPLETION_TIMEOUT_MS);

  try {
    const result = await Promise.race([
      phase(client, child),
      client.failure,
      timeoutPromise,
    ]);
    return { result, client, exit: await waitForExit(child, EXIT_TIMEOUT_MS) };
  } catch (error) {
    await terminateChild(child);
    if (error instanceof Error && client.stderr) {
      error.message += `\nDSH stderr head: ${client.stderr.slice(0, 3000)}`;
      error.message += `\nDSH stderr tail: ${client.stderr.slice(-1200)}`;
    }
    throw error;
  } finally {
    clearTimeout(firstTimer);
    clearTimeout(completionTimer);
    if (child.exitCode === null && child.signalCode === null) {
      await terminateChild(child);
    }
  }
}

function prepareIsolatedProfile(runtime, root, home, workspace) {
  const env = isolatedEnv(home, workspace);
  return (async () => {
    const initial = await runCliCollect(
      runtime,
      ['--profile', PROFILE, '--dump-default-config'],
      env,
      workspace,
    );
    assert.equal(initial.code, 0, `dump-default-config failed: ${initial.stderr}`);
    const profileDir = path.join(home, 'profiles', PROFILE);
    assert.ok(profileDir.startsWith(root), 'profile directory must stay inside isolated temp root');
    assert.ok(fs.existsSync(path.join(profileDir, 'package.json')), 'isolated profile was not initialized');

    const manifestPath = path.join(profileDir, 'package.json');
    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    manifest.dependencies = manifest.dependencies ?? {};
    const packageJson = JSON.parse(fs.readFileSync(path.join(PACKAGE_ROOT, 'package.json'), 'utf8'));
    manifest.dependencies[packageJson.name] = packageJson.version;
    manifest.dsh = manifest.dsh ?? {};
    manifest.dsh.profile = manifest.dsh.profile ?? {};
    manifest.dsh.profile.bundles = manifest.dsh.profile.bundles ?? [];
    if (!manifest.dsh.profile.bundles.includes(packageJson.name)) {
      manifest.dsh.profile.bundles.push(packageJson.name);
    }
    fs.writeFileSync(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`, 'utf8');

    const dest = path.join(profileDir, 'node_modules', ...packageJson.name.split('/'));
    fs.mkdirSync(dest, { recursive: true });
    fs.copyFileSync(path.join(PACKAGE_ROOT, 'package.json'), path.join(dest, 'package.json'));
    fs.copyFileSync(path.join(PACKAGE_ROOT, 'cordis.patch.yml'), path.join(dest, 'cordis.patch.yml'));
    fs.cpSync(path.join(PACKAGE_ROOT, 'src'), path.join(dest, 'src'), { recursive: true });
    // The user-only Skill is installed into this temporary conversation home,
    // never into an existing user's profile or skills directory.
    fs.mkdirSync(path.join(home, 'skills'), { recursive: true });
    fs.cpSync(path.join(PACKAGE_ROOT, 'skills'), path.join(home, 'skills'), { recursive: true });

    const dump = await runCliCollect(
      runtime,
      ['--profile', PROFILE, '--dump-config'],
      env,
      workspace,
    );
    assert.equal(dump.code, 0, `dump-config failed: ${dump.stderr}`);
    assert.ok(dump.stdout.includes('id: preset-pezmax-study'), 'real SDK did not parse preset row');
    assert.ok(dump.stdout.includes("name: '@pezmax/dsh-study'"), 'real SDK did not resolve package row');
    assert.ok(dump.stdout.includes('configEnv: PEZMAX_DSH_CONFIG'), 'preset row config missing in composed tree');
    assert.ok(dump.stdout.includes('headroomTokens: 1024'), 'compaction config missing in composed tree');
    assert.ok(dump.stdout.includes('id: user-only-skills'), 'user-only Skill composition missing from real SDK tree');
    return { profileDir, dumpChars: dump.stdout.length };
  })();
}

function extractSessionEvents(client, sessionId) {
  return client.notifications
    .filter(item => item.method === 'session.event' && item.params?.sessionId === sessionId)
    .map(item => item.params.event);
}

function statusesFor(client, sessionId) {
  return client.notifications
    .filter(item => item.method === 'session.status' && item.params?.sessionId === sessionId)
    .map(item => item.params.status);
}

function assertNoSecretsInText(text, forbidden, label) {
  for (const fragment of forbidden) {
    assert.equal(text.includes(fragment), false, `${label} leaked ${fragment}`);
  }
}

function modelToolNames(body) {
  if (!Array.isArray(body.tools)) return [];
  return body.tools.map(tool => tool?.function?.name ?? tool?.name).filter(Boolean);
}

function findPersistedSessionLog(home, sessionId) {
  const sessionsRoot = path.join(home, 'sessions');
  assert.ok(fs.existsSync(sessionsRoot), 'isolated DSH_HOME has no sessions root');
  const candidates = [];
  const walk = (dir) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) walk(full);
      else if (entry.name.endsWith('.jsonl') || entry.name.endsWith('.jsonl.zstd')) candidates.push(full);
    }
  };
  walk(sessionsRoot);
  for (const file of candidates) {
    let text;
    try {
      const raw = fs.readFileSync(file);
      text = file.endsWith('.zstd')
        ? zlib.zstdDecompressSync(raw).toString('utf8')
        : raw.toString('utf8');
    } catch {
      continue;
    }
    const lines = text.split(/\r?\n/).filter(line => line.length > 0);
    if (lines.length === 0) continue;
    let header;
    try { header = JSON.parse(lines[0]); } catch { continue; }
    if (header?.type === 'session' && header.id === sessionId) {
      return { file, lines, header };
    }
  }
  throw new Error(`no persisted session log found for ${sessionId}`);
}

function assertLogHeader(log, sessionId, workspace) {
  assert.equal(log.header.type, 'session');
  assert.equal(log.header.id, sessionId);
  assert.equal(log.header.agentPreset, 'pezmax-study');
  assert.equal(path.resolve(log.header.cwd), path.resolve(workspace));
}

function assertEventSeqContiguous(log) {
  const rows = log.lines.slice(1).map(line => JSON.parse(line));
  const seqs = rows.map(row => {
    if (Number.isSafeInteger(row.seq)) return row.seq;
    if (Number.isSafeInteger(row.event?.seq)) return row.event.seq;
    return null;
  });
  if (seqs.every(seq => seq !== null)) {
    assert.deepEqual(seqs, Array.from({ length: seqs.length }, (_, index) => index));
  }
  return seqs;
}

async function runFirstProcess({ runtime, home, workspace, patchPath, env, sessionId }) {
  return withSdkProcess({ runtime, home, workspace, patchPath, env, label: 'first process' }, async (client) => {
    const init = await client.request('initialize', {
      cwd: workspace,
      provider: 'pezmax-smoke',
      model: 'pezmax-smoke-model',
      maxTokens: 512,
    });
    assert.equal(init.serverInfo.name, 'deepseek-harness-sdk-runtime');

    const prompt = await client.request('session/prompt', {
      sessionId,
      contentBlocks: [{ type: 'text', text: '请帮我检索高等数学资料，并给出一句学习建议。' }],
      timeZone: 'UTC',
    });
    assert.equal(typeof prompt.messageId, 'string');
    assert.ok(prompt.messageId.length > 0);
    assert.deepEqual(await client.request('session/wait', { sessionId }), {});

    const events = extractSessionEvents(client, sessionId);
    const statuses = statusesFor(client, sessionId);
    assert.ok(statuses.includes('running'), 'missing running status');
    assert.ok(statuses.includes('idle'), 'missing idle status');
    assert.ok(events.some(event => event.type === 'tool/call'
      && event.data?.name === 'search_resources'
      && event.data?.callId === 'call_smoke_1'), 'missing search_resources tool call event');
    assert.ok(events.some(event => event.type === 'tool/result'
      && event.data?.message?.toolCallId === 'call_smoke_1'), 'missing matching tool result event');
    assert.ok(events.some(event => event.type === 'assistant/message'
      && Array.isArray(event.data?.message?.content)
      && event.data.message.content.some(block => block?.type === 'reasoning'
        && typeof block.text === 'string' && block.text.includes(THINKING_1))),
    'reasoning block from the model fixture was not present in the durable session event');

    const projector = createSessionEventProjector({
      secrets: [FAKE_MODEL_KEY, FAKE_CATALOG_TOKEN, VISIBLE_FAKE_CREDENTIAL],
    });
    const projected = projector.projectMany(events);
    assert.ok(projected.length > 0, 'projection produced no records');
    for (const item of projected) {
      assert.equal(item.version, 1);
      assert.ok(item.type === 'message' || item.type === 'progress');
    }
    const projectedMessages = projected.filter(item => item.type === 'message');
    assert.ok(projectedMessages.some(item => item.role === 'user' && item.text.includes('检索高等数学资料')));
    const projectedAssistant = projectedMessages.filter(item => item.role === 'assistant');
    assert.ok(projectedAssistant.some(item => item.text.includes('已找到高等数学资料')));
    assert.ok(projectedAssistant.every(item => !item.text.includes(VISIBLE_FAKE_CREDENTIAL)));
    assert.ok(projectedAssistant.some(item => item.text.includes('[redacted]')));
    const projectedProgress = projected.filter(item => item.type === 'progress');
    assert.deepEqual(projectedProgress.map(item => [item.stage, item.status]), [
      ['search', 'running'],
      ['organize', 'done'],
    ]);
    assert.ok(projectedProgress.every(item => item.tool === 'search_resources'));
    const projectedSerialized = JSON.stringify(projected);
    assertNoSecretsInText(projectedSerialized, [
      THINKING_1, THINKING_2, 'SECRET_CHAIN_OF_THOUGHT',
      'hidden-thinking-credential-abc', VISIBLE_FAKE_CREDENTIAL,
      FAKE_MODEL_KEY, FAKE_CATALOG_TOKEN, 'arguments', 'kinds',
    ], 'public projection');
    assert.equal(projectedSerialized.includes('read'), false);
    assert.equal(projectedSerialized.includes('ocr'), false);
    assert.equal(projectedSerialized.includes('quiz'), false);
    assert.equal(projectedSerialized.includes('document'), false);

    // Explicit user-invocable Skill: only this turn gets the subject tool.
    const skillPrompt = await client.request('session/prompt', {
      sessionId,
      contentBlocks: [{ type: 'text', text: '/subject-manager 请新建一个科目：大学英语' }],
      timeZone: 'UTC',
    });
    assert.equal(typeof skillPrompt.messageId, 'string');
    assert.deepEqual(await client.request('session/wait', { sessionId }), {});
    const afterSkillEvents = extractSessionEvents(client, sessionId);
    assert.ok(afterSkillEvents.some(event => event.type === 'user/message'
      && event.data?.source?.kind === 'user'
      && JSON.stringify(event.data.content).includes('/subject-manager')),
    'literal explicit skill prompt was not claimed as a real user message');
    assert.ok(afterSkillEvents.some(event => event.type === 'user/message'
      && event.data?.source?.kind === 'skill-invocation'
      && event.data?.source?.name === 'subject-manager'),
    'real DSH skill loader did not inject the user-invoked subject-manager Skill');
    assert.ok(afterSkillEvents.some(event => event.type === 'tool/call'
      && event.data?.name === 'manage_subjects'
      && event.data?.callId === 'call_subject_1'),
    'manage_subjects was not registered/called after explicit Skill invocation');
    const subjectResults = afterSkillEvents.filter(event => event.type === 'tool/result');
    if (!subjectResults.some(event => event.data?.message?.toolCallId === 'call_subject_1'
      && JSON.stringify(event.data.message.content).includes('大学英语'))) {
      console.error('SUBJECT_TOOL_RESULTS', JSON.stringify(subjectResults).slice(0, 4000));
    }
    assert.ok(subjectResults.some(event => event.data?.message?.toolCallId === 'call_subject_1'
      && JSON.stringify(event.data.message.content).includes('大学英语')),
    'subject-management tool result missing or did not include the created subject');

    // The next ordinary human turn must not expose or retain subject management.
    await client.request('session/prompt', {
      sessionId,
      contentBlocks: [{ type: 'text', text: '请用一句话解释导数的定义。' }],
      timeZone: 'UTC',
    });
    assert.deepEqual(await client.request('session/wait', { sessionId }), {});
    const allEvents = extractSessionEvents(client, sessionId);
    assert.ok(allEvents.some(event => event.type === 'assistant/message'
      && event.data.message.content.some(block => block?.type === 'text' && block.text.includes('瞬时变化率'))),
    'ordinary prompt after the Skill turn did not complete');

    assert.deepEqual(await client.request('shutdown'), {});
    return {
      events,
      allEvents,
      statuses,
      projected,
      eventTypes: [...new Set(events.map(event => event.type))],
    };
  });
}

async function runResumeProcess({ runtime, home, workspace, patchPath, env, sessionId }) {
  return withSdkProcess({ runtime, home, workspace, patchPath, env, label: 'resume process' }, async (client) => {
    const init = await client.request('initialize', {
      cwd: workspace,
      provider: 'pezmax-smoke',
      model: 'pezmax-smoke-model',
      maxTokens: 512,
    });
    assert.equal(init.serverInfo.name, 'deepseek-harness-sdk-runtime');
    assert.deepEqual(await client.request('session/resume', { sessionId }), {});
    const cwd = await client.request('session/working-directory/get', { sessionId });
    assert.equal(path.resolve(cwd.cwd), path.resolve(workspace));

    await client.request('session/prompt', {
      sessionId,
      contentBlocks: [{ type: 'text', text: '继续（恢复验证）' }],
      timeZone: 'UTC',
    });
    assert.deepEqual(await client.request('session/wait', { sessionId }), {});

    const events = extractSessionEvents(client, sessionId);
    const statuses = statusesFor(client, sessionId);
    assert.ok(statuses.includes('running'));
    assert.ok(statuses.includes('idle'));
    assert.ok(events.some(event => event.type === 'assistant/message'
      && event.data?.message?.content?.some(block => block?.type === 'reasoning' && block.text === THINKING_3)),
    'resumed session did not capture reasoning from resume response');

    const projector = createSessionEventProjector({
      secrets: [FAKE_MODEL_KEY, FAKE_CATALOG_TOKEN, VISIBLE_FAKE_CREDENTIAL],
    });
    const projected = projector.projectMany(events);
    const projectedSerialized = JSON.stringify(projected);
    assertNoSecretsInText(projectedSerialized, [
      THINKING_3, 'SECRET_CHAIN_OF_THOUGHT', FAKE_MODEL_KEY, FAKE_CATALOG_TOKEN,
    ], 'resume projection');
    assert.ok(projected.some(item => item.type === 'message' && item.role === 'assistant'
      && item.text.includes('先前检索记录仍可用')));
    for (const item of projected) {
      assert.equal(item.version, 1);
      assert.ok(item.type === 'message' || item.type === 'progress');
    }

    assert.deepEqual(await client.request('shutdown'), {});
    return { events, statuses, projected };
  });
}

async function main() {
  const runtime = resolveRuntime();
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'pezmax-dsh-smoke-'));
  const home = path.join(root, 'dsh-home');
  const workspace = path.join(root, 'workspace');
  fs.mkdirSync(home, { recursive: true });
  fs.mkdirSync(workspace, { recursive: true });
  const keep = process.env.PEZMAX_SMOKE_KEEP === '1';
  let modelFixture;
  let catalogFixture;
  try {
    if (process.env.DSH_HOME) {
      assert.notEqual(path.resolve(home), path.resolve(process.env.DSH_HOME),
        'isolated DSH_HOME must differ from the inherited DSH_HOME');
    }
    const profile = await prepareIsolatedProfile(runtime, root, home, workspace);
    modelFixture = await startModelFixture();
    catalogFixture = await startCatalogFixture();
    const credentialsPath = path.join(home, '.credentials.yaml');
    assert.equal(fs.existsSync(credentialsPath), false, 'isolated credentials file must not pre-exist');

    const env = isolatedEnv(home, workspace);
    env.PEZMAX_DSH_CONFIG = JSON.stringify({
      catalog: {
        baseUrl: `http://127.0.0.1:${catalogFixture.port}/api`,
        tokenEnv: 'PEZMAX_DSH_CATALOG_TOKEN',
      },
      studyProfile: {
        text: STUDY_PROFILE_TEXT,
        maxChars: 360,
      },
    });
    env.PEZMAX_DSH_CATALOG_TOKEN = FAKE_CATALOG_TOKEN;
    env.PEZMAX_DSH_MODEL_KEY = FAKE_MODEL_KEY;

    const modelBaseUrl = `http://127.0.0.1:${modelFixture.port}/v1`;
    const patchOne = path.join(root, 'launch-pezmax.yml');
    const patchTwo = path.join(root, 'launch-resume-default-standard.yml');
    writeLaunchPatch(patchOne, 'pezmax-study', modelBaseUrl, credentialsPath);
    writeLaunchPatch(patchTwo, 'standard', modelBaseUrl, credentialsPath);

    const sessionId = `pezmax-smoke-${randomUUID()}`;
    const firstRun = await runFirstProcess({
      runtime,
      home,
      workspace,
      patchPath: patchOne,
      env,
      sessionId,
    });
    assert.equal(firstRun.exit.code, 0, 'first DSH process did not exit 0 after shutdown');
    assert.equal(firstRun.exit.signal, null);

    // First process is fully exited before any second process opens the session.
    const firstLog = findPersistedSessionLog(home, sessionId);
    assertLogHeader(firstLog, sessionId, workspace);
    assert.ok(firstLog.lines.length > 1, 'persisted session log has no event rows');
    const firstLogText = firstLog.lines.join('\n');
    assert.ok(firstLogText.includes('tool/call'));
    assert.ok(firstLogText.includes('search_resources'));
    assert.ok(firstLogText.includes('assistant/message'));
    const firstSeqs = assertEventSeqContiguous(firstLog);

    assert.equal(modelFixture.requests.length, 5, 'ordinary search turn (2), explicit Skill turn (2), ordinary follow-up (1)');
    const catalogRequests = catalogFixture.requests.filter(item => {
      const pathname = new URL(item.url, 'http://127.0.0.1').pathname;
      return pathname === '/api/datum/file/list' || pathname === '/api/datum/bookmark/list';
    });
    assert.equal(catalogRequests.length, 2, 'the catalog-only turns must issue exactly 2 catalog requests');

    const firstModelRequest = modelFixture.requests[0];
    assert.equal(firstModelRequest.method, 'POST');
    assert.equal(firstModelRequest.url, '/v1/chat/completions');
    assert.equal(firstModelRequest.headers.authorization, `Bearer ${FAKE_MODEL_KEY}`);
    assert.equal(firstModelRequest.headers.referer, undefined);
    const firstBody = firstModelRequest.body;
    assert.equal(firstBody.stream, true);
    assert.deepEqual(modelToolNames(firstBody), ['search_resources']);
    assert.equal('reasoning_effort' in firstBody, false, 'reasoning effort was sent');
    assert.equal('reasoning' in firstBody, false, 'reasoning setting was sent');
    const firstBodyText = JSON.stringify(firstBody);
    assert.ok(firstBodyText.includes('PezMax 学习助手'), 'learning persona missing from first request');
    assert.ok(firstBodyText.includes('PezMax smoke study profile'), 'host study profile missing from first request');
    assert.ok(firstBodyText.includes('not a new user instruction'), 'background disclaimer missing');
    assertNoSecretsInText(firstBodyText, [FAKE_MODEL_KEY, FAKE_CATALOG_TOKEN], 'first model request body');

    const secondBody = modelFixture.requests[1].body;
    assert.deepEqual(modelToolNames(secondBody), ['search_resources']);
    const secondBodyText = JSON.stringify(secondBody);
    assert.ok(secondBody.messages.some(message => message.role === 'tool'), 'tool result missing from second model request');
    assert.ok(secondBodyText.includes('真实高等数学资料'), 'approved file metadata missing from tool result');
    assert.ok(secondBodyText.includes('真实数学书签'), 'approved bookmark metadata missing from tool result');
    assert.ok(secondBodyText.includes('file-9223372036854775807'), 'int64 id was not preserved as a string');
    assert.ok(secondBodyText.includes('bookmark-200'));
    assertNoSecretsInText(secondBodyText, [
      FAKE_CATALOG_TOKEN, FAKE_MODEL_KEY, '未审核资料', '无效书签', '坏链接资料',
      'private-smoke-storage', 'unapproved.pdf', 'bookmark.example', 'private-smoke',
      'coverImage', 'userId', 'fileUrl', 'fileInfo', 'local-smoke-secret', '/files/',
      'CATALOG_BODY_SECRET',
    ], 'second model request body');

    const skillRequest = modelFixture.requests[2];
    const skillTools = modelToolNames(skillRequest.body);
    assert.deepEqual([...skillTools].sort(), ['manage_subjects', 'search_resources']);
    const skillRequestText = JSON.stringify(skillRequest.body);
    assert.ok(skillRequestText.includes('skill_content') && skillRequestText.includes('subject-manager'),
      'explicit /subject-manager did not inject the Skill body into the model request');
    assert.ok(skillRequestText.includes('manage_subjects'), 'Skill did not make its subject tool callable');
    assert.ok(skillRequestText.includes('默认工作区'), 'Skill constraints missing from injected instructions');
    assert.equal(skillRequestText.includes('fixture-only-secret-token'), false);

    const skillToolResultBody = modelFixture.requests[3].body;
    assert.deepEqual([...modelToolNames(skillToolResultBody)].sort(), ['manage_subjects', 'search_resources']);
    const skillToolResultText = JSON.stringify(skillToolResultBody);
    assert.ok(skillToolResultText.includes('大学英语') && skillToolResultText.includes('高等数学'),
      'subject tool result did not report the created subject');

    const ordinaryAfterSkillBody = modelFixture.requests[4].body;
    assert.deepEqual(modelToolNames(ordinaryAfterSkillBody), ['search_resources'],
      'the ordinary turn after the Skill invocation must revoke manage_subjects');

    const subjectRequests = catalogFixture.requests.filter(item => item.url.startsWith('/api/datum/assistant/'));
    assert.deepEqual(subjectRequests.map(item => `${item.method} ${item.url}`), [
      'POST /api/datum/assistant/subjects/manage',
    ]);
    for (const request of subjectRequests) {
      assert.equal(request.headers.authorization, `Bearer ${FAKE_CATALOG_TOKEN}`);
      assert.equal(request.headers.referer, undefined);
    }
    const subjectManage = subjectRequests[0];
    assert.deepEqual(subjectManage.body, { action: 'create', name: '大学英语' });
    assert.equal(Object.hasOwn(subjectManage.body, 'userId'), false);
    assert.equal(Object.hasOwn(subjectManage.body, 'url'), false);
    assert.equal(Object.hasOwn(subjectManage.body, 'token'), false);
    assert.deepEqual(catalogFixture.profile.subjects, ['高等数学', '程序设计', '大学英语']);
    assert.equal(catalogFixture.profile.major, '计算机科学与技术');
    assert.equal(catalogFixture.profile.grade, '本科二年级');
    assert.deepEqual(catalogFixture.profile.preferences, { language: 'zh' });
    assert.deepEqual(catalogFixture.conversations.map(item => item.workspace), ['高等数学', '程序设计']);

    for (const request of catalogRequests) {
      assert.equal(request.method, 'GET');
      assert.equal(request.headers.authorization, `Bearer ${FAKE_CATALOG_TOKEN}`);
      assert.equal(request.headers.referer, undefined);
    }
    const fileCatalogRequest = new URL(catalogRequests[0].url, 'http://127.0.0.1');
    assert.equal(fileCatalogRequest.pathname, '/api/datum/file/list');
    assert.equal(fileCatalogRequest.searchParams.get('keyword'), '高等数学');
    assert.equal(fileCatalogRequest.searchParams.get('fileSubject'), '高等数学');
    assert.equal(fileCatalogRequest.searchParams.get('pageSize'), '50');
    assert.equal(fileCatalogRequest.searchParams.get('pageNum'), '1');
    const bookmarkCatalogRequest = new URL(catalogRequests[1].url, 'http://127.0.0.1');
    assert.equal(bookmarkCatalogRequest.pathname, '/api/datum/bookmark/list');
    assert.equal(bookmarkCatalogRequest.searchParams.get('keyword'), '高等数学');
    assert.equal(bookmarkCatalogRequest.searchParams.get('subject'), '高等数学');
    for (const request of [fileCatalogRequest, bookmarkCatalogRequest]) {
      for (const forbidden of ['userId', 'status', 'url', 'method', 'host', 'token']) {
        assert.equal(request.searchParams.has(forbidden), false, `catalog query leaked ${forbidden}`);
      }
    }

    const resumed = await runResumeProcess({
      runtime,
      home,
      workspace,
      patchPath: patchTwo,
      env,
      sessionId,
    });
    assert.equal(resumed.exit.code, 0, 'resume DSH process did not exit 0 after shutdown');
    assert.equal(resumed.exit.signal, null);

    assert.equal(modelFixture.requests.length, 6, 'resume turn must issue exactly 1 additional model request');
    const resumeBody = modelFixture.requests.at(-1).body;
    assert.deepEqual(modelToolNames(resumeBody), ['search_resources']);
    const resumeBodyText = JSON.stringify(resumeBody);
    assert.ok(resumeBodyText.includes('PezMax 学习助手'),
      'resumed session did not mount stored pezmax-study preset while launch default was standard');
    assert.ok(resumeBodyText.includes('真实高等数学资料'),
      'restored session history missing prior catalog metadata');
    assert.ok(resumeBodyText.includes('真实数学书签'),
      'restored session history missing prior bookmark metadata');
    assertNoSecretsInText(resumeBodyText, [
      FAKE_CATALOG_TOKEN, FAKE_MODEL_KEY, '未审核资料', '无效书签',
      'private-smoke-storage', 'bookmark.example', 'userId', 'fileUrl', 'fileInfo',
      '/files/',
    ], 'resume model request body');

    const secondLog = findPersistedSessionLog(home, sessionId);
    assertLogHeader(secondLog, sessionId, workspace);
    assert.ok(secondLog.lines.length > firstLog.lines.length,
      'resume did not append new durable records');
    assert.deepEqual(
      secondLog.lines.slice(0, firstLog.lines.length),
      firstLog.lines,
      'prior persisted records were rewritten or lost on resume',
    );
    const secondSeqs = assertEventSeqContiguous(secondLog);
    assert.ok(secondSeqs.length >= firstSeqs.length);

    const result = {
      ok: true,
      runtime: {
        electronRunAsNode: runtime.electron,
        nodeEnv: 'PEZMAX_DSH_NODE',
        cliEnv: 'PEZMAX_DSH_CLI',
      },
      isolated: {
        homeInsideTemp: home.startsWith(root),
        profileInsideTemp: profile.profileDir.startsWith(root),
        bundleDumpChecked: true,
        credentialsFileExisted: false,
      },
      fixture: {
        modelRequests: modelFixture.requests.length,
        catalogRequests: catalogRequests.map(item => new URL(item.url, 'http://127.0.0.1').pathname),
        subjectManageRequests: subjectRequests.map(item => `${item.method} ${new URL(item.url, 'http://127.0.0.1').pathname}`),
      },
      firstTurn: {
        sessionId,
        statuses: firstRun.result.statuses,
        eventTypes: firstRun.result.eventTypes,
        toolsOffered: modelToolNames(firstBody),
        projectedMessages: firstRun.result.projected.filter(item => item.type === 'message').length,
        projectedProgress: firstRun.result.projected.filter(item => item.type === 'progress').map(item => `${item.stage}:${item.status}`),
        persistedRows: firstLog.lines.length - 1,
        persistedAgentPreset: firstLog.header.agentPreset,
        processExitCode: firstRun.exit.code,
      },
      resume: {
        launchDefaultPreset: 'standard',
        restoredAgentPreset: secondLog.header.agentPreset,
        toolsOffered: modelToolNames(resumeBody),
        priorRowsUnchanged: true,
        appendedRows: secondLog.lines.length - firstLog.lines.length,
        processExitCode: resumed.exit.code,
        processSequencedAfterFirstExit: true,
      },
      explicitSubjectSkill: {
        ordinaryTools: modelToolNames(firstBody),
        explicitSkillTools: skillTools,
        ordinaryAfterSkillTools: modelToolNames(ordinaryAfterSkillBody),
        createdSubject: '大学英语',
        currentSubjects: catalogFixture.profile.subjects,
        profileRevision: catalogFixture.profile.revision,
      },
      cleanup: {
        subprocessesTerminated: true,
        fixturesClosed: true,
        tempRootRemoved: !keep,
      },
    };
    console.log(JSON.stringify(result, null, 2));
  } finally {
    if (modelFixture) await modelFixture.close().catch(() => {});
    if (catalogFixture) await catalogFixture.close().catch(() => {});
    if (!keep) fs.rmSync(root, { recursive: true, force: true });
  }
}

main().catch((error) => {
  console.error(`PezMax DSH smoke failed: ${error?.stack ?? String(error)}`);
  process.exitCode = 1;
});
