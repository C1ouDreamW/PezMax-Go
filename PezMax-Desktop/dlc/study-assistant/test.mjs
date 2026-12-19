import assert from 'node:assert/strict'
import { existsSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import test from 'node:test'
import {
  buildHistory, buildQuestion, extractMemoryContext, isAllowedSyncRequest, isSafeHttpUrl,
  loadOrCreateDeviceId, makeRequestId, memoryEditorText, normalizeGeneratedDocuments, normalizeSources,
  normalizeAssistantResult, titleFromRequest, turnActionPath, validateMemoryJson
} from './src/lib/core.mjs'
import { callAssistant, callSync, unwrapHostResult } from './src/lib/host.mjs'

const root = dirname(fileURLToPath(import.meta.url))

test('DLC host adapter only reaches the allow-listed study sync requests', async () => {
  const seen = []
  const host = {
    async sync(...args) { seen.push(args); return { ok: true, data: { fine: true } } },
    async assistant(...args) { if (args[0] === 'config') return { ok: true, data: { model: 'local' } } }
  }
  assert.equal(isAllowedSyncRequest('GET', '/v1/study/memory/context'), true)
  assert.equal(isAllowedSyncRequest('POST', '/v1/study/sessions/ses_x/turns'), true)
  assert.equal(isAllowedSyncRequest('POST', '/v1/study/sessions/ses_x/turns/turn_x/rewrite'), true)
  assert.equal(isAllowedSyncRequest('PATCH', '/v1/study/sessions/ses_x'), true)
  assert.equal(isAllowedSyncRequest('DELETE', '/v1/study/sessions/ses_x'), true)
  assert.equal(isAllowedSyncRequest('PUT', '/v1/study/sessions/order'), true)
  assert.equal(isAllowedSyncRequest('PUT', '/v1/study/memory/markdown'), true)
  assert.equal(isAllowedSyncRequest('PATCH', '/v1/study/sessions/../../admin'), false)
  assert.equal(turnActionPath(`ses_${'a'.repeat(32)}`, `turn_${'b'.repeat(32)}`, 'rewrite'), `/v1/study/sessions/ses_${'a'.repeat(32)}/turns/turn_${'b'.repeat(32)}/rewrite`)
  assert.throws(() => turnActionPath(`ses_${'a'.repeat(32)}`, `turn_${'b'.repeat(32)}`, 'delete-all'), /不支持的回合操作/)
  assert.equal(isAllowedSyncRequest('GET', 'https://evil.example/v1/study/memory'), false)
  assert.equal(isAllowedSyncRequest('GET', '/v1/study/memory/context?token=x'), false)
  assert.equal(isAllowedSyncRequest('DELETE', '/v1/study/memory'), false)
  assert.equal(isAllowedSyncRequest('POST', '/v1/dlc/catalog'), false)
  await assert.rejects(callSync(host, 'GET', '/v1/dlc/catalog'), /不支持/)
  await assert.rejects(callAssistant(host, 'upload', {}), /不支持/)
  assert.throws(() => unwrapHostResult({ ok: false, error: '已过期', code: 'TURN_STALE', status: 409 }),
    error => error.code === 'TURN_STALE' && error.status === 409)
})

test('memory is appended only for an enabled context, limited to the local question budget', () => {
  assert.equal(extractMemoryContext({ enabled: false, memory: { major: 'secret' }, markdown: 'secret' }), '')
  const md = 'x'.repeat(1800)
  const q = buildQuestion('请总结', md)
  assert.ok(q.includes('请总结') && q.includes('本机学习记忆上下文'))
  assert.ok(Array.from(q).length <= 2000)
  assert.equal(q.includes('secret'), false)
})

test('history uses only persisted complete user/assistant pairs and excludes the live turn', () => {
  const messages = [
    { id: 'u1', turnId: 't1', role: 'user', text: '第一问' },
    { id: 'a1', turnId: 't1', role: 'assistant', text: '第一答' },
    { id: 'u2', turnId: 't2', role: 'user', text: '正在执行的新问题' },
    { id: 'a-orphan', turnId: 't-orphan', role: 'assistant', text: '不应出现' }
  ]
  assert.deepEqual(buildHistory(messages, { id: 't2', userMessageId: 'u2' }),
    [{ role: 'user', content: '第一问' }, { role: 'assistant', content: '第一答' }])
  assert.deepEqual(buildHistory(messages, { id: 't-orphan' }).map(x => x.content), ['第一问', '第一答'])
})

test('device and request identifiers are stable and valid for both local worker and sync service', () => {
  const values = new Map()
  const storage = { getItem: key => values.get(key) || null, setItem: (key, value) => values.set(key, value) }
  const first = loadOrCreateDeviceId(storage)
  assert.equal(first, loadOrCreateDeviceId(storage))
  assert.match(first, /^dlc-device-[A-Za-z0-9-]+$/)
  assert.match(makeRequestId(), /^req_[a-z0-9]{32}$/)
})

test('only real http(s) sources without token-like query keys survive result normalization', () => {
  assert.equal(isSafeHttpUrl('https://example.test/course'), true)
  assert.equal(isSafeHttpUrl('javascript:alert(1)'), false)
  assert.equal(isSafeHttpUrl('https://example.test/?token=secret'), false)
  const valid = normalizeSources([
    { id: 's1', kind: 'web', title: '真实网页', href: 'https://example.test/paper' },
    { id: 's2', kind: 'catalog_file', title: '高数卷', resourceId: '1052' },
    { id: 's3', kind: 'knowledge', title: '本机笔记', documentId: 'a'.repeat(32) },
    { id: 's4', kind: 'web', title: 'bad', href: 'data:text/html,x' }
  ])
  assert.deepEqual(valid.map(s => s.id), ['s1', 's2', 's3'])
  assert.equal(normalizeAssistantResult({ content: '正文', sources: valid, resources: [{ kind: 'file', id: 'file-1052', node: { type: 'file' } }] }).resources.length, 1)
})

test('JSON memory editor rejects unknown fields and invalid timestamps without silently dropping', () => {
  const empty = validateMemoryJson(memoryEditorText({ major: '', grade: null, courses: [], preferences: [] }))
  assert.equal(empty.ok, true)
  assert.equal(validateMemoryJson(JSON.stringify({ ...empty.value, apiKey: 'x' })).ok, false)
  assert.equal(validateMemoryJson(JSON.stringify({ ...empty.value, grade: { value: '大二', asOfTerm: '2026秋' },
    courses: [{ id: 'c1', name: '高等数学', term: '2026秋', status: 'active', examAt: 'not-a-time', attempts: [] }],
    preferences: [] })).ok, false)
  assert.equal(memoryEditorText({ major: 'x', grade: { value: '大一', asOfTerm: '2025春' }, courses: [], preferences: [] }).includes('apiKey'), false)
})

test('generated documents are metadata-only for the renderer and strict about approved formats', () => {
  const art = `art_${'a'.repeat(32)}`
  const md = {
    format: 'md', title: '复习笔记', filename: '复习笔记.md', size: 120,
    mediaType: 'text/markdown', attachmentId: art
  }
  assert.deepEqual(normalizeGeneratedDocuments([md]), [{
    skill: 'academic-documents', theme: 'academic-clear', format: 'md', title: '复习笔记',
    filename: '复习笔记.md', size: 120, mediaType: 'text/markdown', attachmentId: art
  }])
  const rejected = normalizeGeneratedDocuments([
    { ...md, filename: '../evil.md' }, { ...md, filename: 'evil.exe' }, { ...md, size: 9e9 },
    { ...md, mediaType: 'text/html' }, { ...md, format: 'exe' }, { ...md, attachmentId: 'javascript:1' },
    { ...md, format: 'pptx', filename: 'deck.md', mediaType: 'application/vnd.openxmlformats-officedocument.presentationml.presentation' }
  ])
  assert.deepEqual(rejected, [])
  const failed = normalizeGeneratedDocuments([{ ...md, attachmentId: '', error: '文档已生成，但本机暂存同步失败，请稍后重试' }])
  assert.equal(failed[0].error, '文档已生成，但本机暂存同步失败，请稍后重试')
  assert.equal(normalizeGeneratedDocuments([{ ...md, attachmentId: '', error: 'x'.repeat(500) }])[0].error.length, 180)
  const normalized = normalizeAssistantResult({ content: '已生成', documents: [md, { format: 'exe' }], sources: [] })
  assert.equal(normalized.documents.length, 1)
  assert.equal(normalized.documents[0].attachmentId, art)
  assert.equal('base64' in normalized.documents[0], false)
})

test('built package is one self-contained signed-DLC HTML file with no direct network access', () => {
  const out = join(root, 'dist', 'study-assistant.html')
  if (!existsSync(out)) return
  const html = readFileSync(out, 'utf8')
  assert.match(html, /^<!doctype html>/i)
  assert.equal(/<script\b[^>]*\bsrc=|<link\b[^>]*\brel=["']stylesheet["']/i.test(html), false)
  // KaTeX's parser has an internal `fetch()` token method; reject real network calls only.
  assert.equal(/(?:window|globalThis|self)\.fetch\s*\(|(?<![.\w])fetch\s*\(\s*["'`]/.test(html), false)
  assert.equal(/new\s+XMLHttpRequest|new\s+WebSocket|navigator\.sendBeacon/.test(html), false)
  assert.ok(html.includes('Librarian') && !html.includes('我的知识库'))
  assert.ok(html.includes('katex-display') || html.includes('.katex'))
  assert.ok(!html.includes('>你</div>') && !html.includes('avatar'))
  assert.ok(html.includes('内容由AI生成，可能会出错。'))
  assert.ok(html.includes('保存会话') && html.includes('重新生成本轮回答') && html.includes('修改这条消息'))
  assert.ok(html.includes('message-action') && html.includes('edit-textarea') && html.includes('edit-send'))
  assert.ok(html.includes('session-menu') && html.includes('session-rename'))
  assert.ok(html.includes('document-card') && html.includes('保存到本机') && html.includes('academic-documents'))
  assert.ok(!html.includes('本版仅手动管理记忆') && !html.includes('记忆启用') && !html.includes('打开记忆'))
  assert.ok(!html.includes('保存 study-answer') && !html.includes('回答附件'))
})

test('first request gives a concise deterministic session title without losing unicode', () => {
  assert.equal(titleFromRequest('  帮我梳理## 离散数学期末重点\n并列出公式  '), '梳理 离散数学期末重点 并列出公式')
  assert.equal(titleFromRequest('# 请制定复习计划：线性代数'), '制定复习计划：线性代数')
  assert.equal(titleFromRequest('   \n#  '), '新的学习会话')
  const long = titleFromRequest('📐'.repeat(50) + '考试')
  assert.equal(Array.from(long).length, 28)
  assert.ok(long.endsWith('…'))
  assert.ok(!long.includes('\n'))
})
