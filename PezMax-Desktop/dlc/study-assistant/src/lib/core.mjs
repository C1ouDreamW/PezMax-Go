// Pure helpers for the study-assistant DLC page. Nothing here touches the network,
// the host bridge, or storage beyond the injected localStorage-like object, so the
// same code is exercised by Node unit tests and by the browser bundle.

export const DEVICE_STORAGE_KEY = 'pezmax.dlc.study-assistant.deviceId'
export const DEVICE_ID_PREFIX = 'dlc-device-'
export const DEVICE_ID_PATTERN = /^[A-Za-z0-9._:-]{8,128}$/
export const REQUEST_ID_PATTERN = /^[A-Za-z0-9_-]{1,100}$/
export const SESSION_ID_PATTERN = /^[A-Za-z0-9._:-]{1,128}$/
export const MAX_QUESTION_CHARS = 2000
export const MAX_HISTORY_PAIRS = 4
export const MAX_HISTORY_CHARS = 6000
export const MAX_SOURCES = 20
export const MAX_RESOURCES = 200

export const SOURCE_KINDS = Object.freeze(['web', 'catalog_file', 'catalog_ebook', 'knowledge'])
const BANNED_QUERY_KEYS = new Set([
  'token', 'access_token', 'api_key', 'apikey', 'key', 'bearer',
  'secret', 'password', 'sig', 'signature', 'authorization'
])
const UNSAFE_QUERY_MARKERS = ['bearer', 'access_token', 'api_key', 'apikey', 'token=', 'secret=', 'auth=']

const CODE_MESSAGES = Object.freeze({
  INVALID_INPUT: '请求格式无效',
  REVISION_CONFLICT: '修订号冲突',
  MEMORY_HIBERNATED: '记忆功能已关闭',
  REQUEST_REUSED: '请求标识已被其他内容使用',
  TURN_STALE: '回合已过期或不在当前状态',
  TURN_OWNER: '仅创建该回合的设备可执行',
  NO_ACTIVE_TURN: '当前没有活动回合',
  ARTIFACT_NOT_FOUND: '附件不存在',
  ARTIFACT_TOO_LARGE: '附件超过单文件大小上限',
  STORAGE_LIMIT: '用户存储空间不足',
  NOT_FOUND: '资源不存在',
  AUTH_REQUIRED: '需要登录身份',
  AUTH_INVALID: '身份验证失败',
  AUTH_UNAVAILABLE: '身份服务暂时不可用',
  SERVICE_DISABLED: '服务未启用',
  METHOD_NOT_ALLOWED: '不支持该请求方法',
  INTERNAL_ERROR: '服务暂时不可用'
})

export function isPlainObject(value) {
  return !!value && typeof value === 'object' && !Array.isArray(value)
}

export function utf8Bytes(text) {
  if (typeof text !== 'string') return 0
  // Counting code points avoids relying on TextEncoder, which jsdom windows do
  // not always expose, and matches Go's len(string) byte limits.
  let bytes = 0
  for (const char of text) {
    const cp = char.codePointAt(0)
    if (cp <= 0x7f) bytes += 1
    else if (cp <= 0x7ff) bytes += 2
    else if (cp <= 0xffff) bytes += 3
    else bytes += 4
  }
  return bytes
}

export function randomHex(length = 32) {
  const chars = '0123456789abcdef'
  let out = ''
  for (let i = 0; i < length; i += 1) out += chars[Math.floor(Math.random() * 16)]
  return out
}

export function fallbackUuid() {
  const bytes = randomHex(32).split('')
  bytes[12] = '4'
  bytes[16] = '8'
  return `${bytes.slice(0, 8).join('')}-${bytes.slice(8, 12).join('')}-${bytes.slice(12, 16).join('')}-${bytes.slice(16, 20).join('')}-${bytes.slice(20, 32).join('')}`
}

export function freshUuid() {
  try {
    const uuid = globalThis.crypto?.randomUUID?.()
    if (typeof uuid === 'string' && /^[0-9a-f-]{36}$/i.test(uuid)) return uuid
  } catch { /* fall through to Math.random */ }
  return fallbackUuid()
}

export function loadOrCreateDeviceId(storage) {
  let existing = ''
  try {
    if (typeof storage?.getItem === 'function') existing = storage.getItem(DEVICE_STORAGE_KEY) || ''
  } catch { existing = '' }
  if (typeof existing === 'string' && existing.startsWith(DEVICE_ID_PREFIX) && DEVICE_ID_PATTERN.test(existing)) {
    return existing
  }
  const next = `${DEVICE_ID_PREFIX}${freshUuid()}`
  try {
    if (typeof storage?.setItem === 'function') storage.setItem(DEVICE_STORAGE_KEY, next)
  } catch { /* localStorage may be unavailable; the page still works with an in-memory id */ }
  return next
}

export function makeRequestId() {
  return `req_${freshUuid().replace(/-/g, '')}`
}

function idPart(value, label) {
  if (typeof value !== 'string' || !SESSION_ID_PATTERN.test(value)) {
    throw new Error(`${label}格式无效`)
  }
  return value
}

export function sessionsPath() { return '/v1/study/sessions' }
export function sessionPath(sessionId) { return `/v1/study/sessions/${idPart(sessionId, '会话标识')}` }
export function turnsPath(sessionId) { return `${sessionPath(sessionId)}/turns` }
export function turnActionPath(sessionId, turnId, action) {
  if (!['start', 'finish', 'stop', 'rewrite'].includes(action)) throw new Error('不支持的回合操作')
  return `${sessionPath(sessionId)}/turns/${idPart(turnId, '回合标识')}/${action}`
}
export function memoryPath() { return '/v1/study/memory' }
export function memoryEnabledPath() { return '/v1/study/memory/enabled' }
export function memoryContextPath() { return '/v1/study/memory/context' }

// Defense in depth: the package only ever asks the host bridge for the exact
// study-sync routes in docs/dlc-packages.md. Relative URLs, absolute URLs and
// arbitrary paths are rejected before reaching window.dlcHost.
export function isAllowedSyncRequest(method, path) {
  const m = String(method || '').toUpperCase()
  if (typeof path !== 'string' || !path.startsWith('/v1/study/')) return false
  if (m === 'GET') {
    return path === '/v1/study/memory' || path === '/v1/study/memory/context' ||
      path === '/v1/study/sessions' || /^\/v1\/study\/sessions\/[A-Za-z0-9._:-]+$/.test(path)
  }
  if (m === 'PUT') {
    return path === '/v1/study/memory' || path === '/v1/study/memory/enabled' || path === '/v1/study/memory/markdown' ||
      path === '/v1/study/sessions/order'
  }
  if (m === 'PATCH' || m === 'DELETE') {
    return /^\/v1\/study\/sessions\/[A-Za-z0-9._:-]+$/.test(path)
  }
  if (m === 'POST') {
    return path === '/v1/study/sessions' ||
      /^\/v1\/study\/sessions\/[A-Za-z0-9._:-]+\/turns$/.test(path) ||
      /^\/v1\/study\/sessions\/[A-Za-z0-9._:-]+\/turns\/[A-Za-z0-9._:-]+\/(start|finish|stop|rewrite)$/.test(path)
  }
  return false
}

export function errorInfo(error, fallback = '操作失败') {
  let code = ''
  let status = 0
  let currentRevision = null
  let message = ''
  if (typeof error === 'string') {
    message = error
  } else if (isPlainObject(error)) {
    const nested = isPlainObject(error.error) ? error.error : null
    if (typeof error.error === 'string' && !message) message = error.error
    if (nested) {
      if (typeof nested.code === 'string') code = nested.code
      if (typeof nested.message === 'string') message = nested.message
      const nestedStatus = nested.status ?? nested.statusCode
      if (Number.isInteger(Number(nestedStatus)) && Number(nestedStatus) > 0) status = Number(nestedStatus)
      if (typeof nested.currentRevision === 'number' && Number.isFinite(nested.currentRevision)) currentRevision = nested.currentRevision
    }
    if (typeof error.code === 'string') code = error.code
    if (typeof error.message === 'string' && !message) message = error.message
    const rawStatus = error.status ?? error.statusCode
    if (Number.isInteger(Number(rawStatus)) && Number(rawStatus) > 0 && !status) status = Number(rawStatus)
    if (typeof error.currentRevision === 'number' && Number.isFinite(error.currentRevision)) currentRevision = error.currentRevision
  }
  if (!message && code && CODE_MESSAGES[code]) message = CODE_MESSAGES[code]
  return { code, status, currentRevision, message: message || fallback }
}

export function formatError(error, fallback = '操作失败') {
  const info = errorInfo(error, fallback)
  if (info.code === 'REVISION_CONFLICT' && info.currentRevision != null) {
    return `${info.message || CODE_MESSAGES.REVISION_CONFLICT}（当前修订 ${info.currentRevision}）`
  }
  return info.message || fallback
}

export function isTransientTurnConflict(error) {
  const info = errorInfo(error)
  return info.code === 'TURN_STALE' || info.code === 'TURN_OWNER' || info.status === 409 || info.status === 403
}

export function sliceChars(text, maxChars) {
  if (typeof text !== 'string') return ''
  if (maxChars <= 0) return ''
  const chars = Array.from(text)
  return chars.length <= maxChars ? text : chars.slice(0, maxChars).join('')
}

export function charLength(text) {
  if (typeof text !== 'string') return 0
  return Array.from(text).length
}

// Build conversational history from persisted messages only. Failed turns
// leave user messages without replies; Agent bounded_history rejects histories
// that do not start with user and end with assistant, so only complete
// user/assistant pairs are kept, newest pairs first within the budget.
export function buildHistory(messages, currentTurn) {
  if (!Array.isArray(messages)) return []
  const currentId = currentTurn && typeof currentTurn.id === 'string' ? currentTurn.id : ''
  const currentUserMessageId = currentTurn && typeof currentTurn.userMessageId === 'string' ? currentTurn.userMessageId : ''
  const pairs = []
  let pendingUser = null
  for (const message of messages) {
    if (!isPlainObject(message)) continue
    if (currentId && message.turnId === currentId) continue
    if (currentUserMessageId && message.id === currentUserMessageId) continue
    const role = message.role
    if (role !== 'user' && role !== 'assistant') continue
    if (typeof message.text !== 'string' || !message.text.trim()) continue
    if (role === 'user') {
      pendingUser = message.text
    } else if (pendingUser !== null) {
      pairs.push([{ role: 'user', content: pendingUser }, { role: 'assistant', content: message.text }])
      pendingUser = null
    }
  }
  const selected = []
  let chars = 0
  for (let i = pairs.length - 1; i >= 0 && selected.length < MAX_HISTORY_PAIRS; i -= 1) {
    const pair = pairs[i]
    const pairChars = charLength(pair[0].content) + charLength(pair[1].content)
    if (selected.length > 0 && chars + pairChars > MAX_HISTORY_CHARS) break
    selected.push(pair)
    chars += pairChars
  }
  selected.reverse()
  return selected.flat()
}

export function extractMemoryContext(context) {
  if (!isPlainObject(context) || context.enabled !== true) return ''
  if (typeof context.markdown === 'string' && context.markdown.trim()) return context.markdown
  if (isPlainObject(context.memory)) {
    try { return JSON.stringify(context.memory) } catch { return '' }
  }
  return ''
}

export function buildQuestion(draft, memoryContext) {
  const base = sliceChars(String(draft ?? '').trim(), MAX_QUESTION_CHARS)
  const memory = typeof memoryContext === 'string' ? memoryContext.trim() : ''
  if (!base || !memory) return base
  const header = '\n\n【本机学习记忆上下文】\n'
  const remaining = MAX_QUESTION_CHARS - charLength(base) - charLength(header)
  if (remaining <= 0) return base
  const memoryChars = charLength(memory)
  const clipped = memoryChars > remaining
    ? `${sliceChars(memory, Math.max(0, remaining - 1))}…`
    : memory
  return `${base}${header}${clipped}`
}

export function isSafeHttpUrl(value) {
  if (typeof value !== 'string') return false
  if (!value || value.length > 2048) return false
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code <= 0x20 || code === 0x7f) return false
  }
  if (value.includes('\\')) return false
  let url
  try { url = new URL(value) } catch { return false }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') return false
  if (url.username || url.password) return false
  if (!url.hostname) return false
  if (url.search) {
    const lowerQuery = url.search.toLowerCase()
    if (UNSAFE_QUERY_MARKERS.some((marker) => lowerQuery.includes(marker))) return false
    for (const [key, val] of url.searchParams) {
      if (BANNED_QUERY_KEYS.has(key.toLowerCase())) return false
      if (String(val).toLowerCase().includes('bearer ')) return false
    }
  }
  return true
}

// Validate and copy only declared fields from the result actually returned by
// the local Agent. Invalid entries are dropped rather than rewritten.
export function normalizeSources(value) {
  if (!Array.isArray(value)) return []
  const out = []
  const seen = new Set()
  for (const raw of value.slice(0, MAX_SOURCES)) {
    if (!isPlainObject(raw)) continue
    const { id, kind, title } = raw
    if (typeof id !== 'string' || !/^[A-Za-z0-9._:-]{1,40}$/.test(id) || seen.has(id)) continue
    if (!SOURCE_KINDS.includes(kind)) continue
    if (typeof title !== 'string' || !title.trim() || utf8Bytes(title) > 300) continue

    let href = ''
    if (raw.href !== undefined && raw.href !== null) {
      if (typeof raw.href !== 'string') continue
      if (raw.href !== '') {
        if (!isSafeHttpUrl(raw.href)) continue
        href = raw.href
      }
    }
    let resourceId = ''
    if (raw.resourceId !== undefined && raw.resourceId !== null) {
      if (typeof raw.resourceId !== 'string') continue
      if (raw.resourceId !== '') {
        if (!/^[0-9]{1,32}$/.test(raw.resourceId)) continue
        resourceId = raw.resourceId
      }
    }
    let documentId = ''
    if (raw.documentId !== undefined && raw.documentId !== null) {
      if (typeof raw.documentId !== 'string') continue
      if (raw.documentId !== '') {
        if (!/^[a-f0-9]{32}$/.test(raw.documentId)) continue
        documentId = raw.documentId
      }
    }
    let revision = ''
    if (raw.revision !== undefined && raw.revision !== null) {
      if (typeof raw.revision !== 'string') continue
      if (raw.revision !== '') {
        if (!/^[a-f0-9]{64}$/.test(raw.revision)) continue
        revision = raw.revision
      }
    }
    let location = null
    if (raw.location !== undefined && raw.location !== null) {
      if (!Number.isInteger(raw.location) || raw.location < 0 || raw.location > (1 << 30)) continue
      location = raw.location
    }
    if (kind === 'web' && !href) continue
    if ((kind === 'catalog_file' || kind === 'catalog_ebook') && !resourceId) continue
    if (kind === 'knowledge' && !documentId) continue

    const source = { id, kind, title }
    if (href) source.href = href
    if (resourceId) source.resourceId = resourceId
    if (documentId) source.documentId = documentId
    if (revision) source.revision = revision
    if (location !== null) source.location = location
    seen.add(id)
    out.push(source)
  }
  return out
}

export function normalizeResources(value) {
  if (!Array.isArray(value)) return []
  return value.slice(0, MAX_RESOURCES).filter(isPlainObject)
}

export const GENERATED_DOCUMENT_FORMATS = Object.freeze(['docx', 'pptx', 'xlsx', 'md'])
const GENERATED_MIME = {
  docx: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
  pptx: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
  xlsx: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
  md: 'text/markdown'
}

// The fixed documents skill stages files through the trusted desktop main
// process. The renderer only receives bounded metadata + an artifact id; it
// never accepts model-authored paths, URLs or base64 file data.
export function normalizeGeneratedDocuments(value) {
  if (!Array.isArray(value)) return []
  const result = []
  for (const raw of value.slice(0, 3)) {
    if (!isPlainObject(raw) || !GENERATED_DOCUMENT_FORMATS.includes(raw.format)) continue
    const title = typeof raw.title === 'string' ? raw.title.trim().slice(0, 200) : ''
    const filename = typeof raw.filename === 'string' ? raw.filename.slice(0, 180) : ''
    if (!title || !filename || !/^[^/\\\x00-\x1f]+$/.test(filename) ||
        !filename.toLowerCase().endsWith(`.${raw.format}`) || raw.mediaType !== GENERATED_MIME[raw.format] ||
        !Number.isSafeInteger(raw.size) || raw.size < 0 || raw.size > 4 * 1024 * 1024) continue
    const attachmentId = typeof raw.attachmentId === 'string' && /^art_[0-9a-f]{16,64}$/.test(raw.attachmentId) ? raw.attachmentId : ''
    const error = !attachmentId && typeof raw.error === 'string' ? raw.error.trim().slice(0, 180) : ''
    result.push({
      skill: 'academic-documents', theme: 'academic-clear', format: raw.format, title, filename,
      size: raw.size, mediaType: GENERATED_MIME[raw.format],
      ...(attachmentId ? { attachmentId } : {}),
      ...(error ? { error } : {})
    })
  }
  return result
}

export function normalizeAssistantResult(raw) {
  const content = isPlainObject(raw) && typeof raw.content === 'string' ? raw.content : ''
  const sources = normalizeSources(raw?.sources)
  const resources = normalizeResources(raw?.resources)
  const documents = normalizeGeneratedDocuments(raw?.documents)
  return { content, sources, resources, documents }
}

// A sidebar title is derived once from the first request, on the device that
// creates the session. Pure and deterministic so every device sees the title.
export function titleFromRequest(text, max = 28) {
  const clean = String(text ?? '')
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/[#>*_`~\[\]()]/g, ' ')
    .replace(/^\s*(?:请|麻烦|帮我|帮忙|我想|我要|能否|可以)+\s*/u, '')
    .replace(/\s+/g, ' ')
    .replace(/^[\s:：,，、.。!！?？-]+|[\s:：,，、.。!！?？-]+$/g, '')
    .trim()
  const chars = Array.from(clean)
  if (!chars.length) return '新的学习会话'
  if (chars.length <= max) return clean
  return chars.slice(0, max - 1).join('').trimEnd() + '…'
}

function resourceKindMatches(sourceKind) {
  if (sourceKind === 'catalog_file') return 'file'
  if (sourceKind === 'catalog_ebook') return 'ebook'
  return ''
}

function resourceRawId(item, kind) {
  if (typeof item.rawId === 'string' || typeof item.rawId === 'number') return String(item.rawId)
  if (isPlainObject(item.node) && (typeof item.node.rawId === 'string' || typeof item.node.rawId === 'number')) {
    return String(item.node.rawId)
  }
  if (typeof item.id === 'string' && item.id.startsWith(`${kind}-`)) return item.id.slice(kind.length + 1)
  const previewKey = kind === 'file' ? 'fileId' : 'ebookId'
  if (item[previewKey] !== undefined && item[previewKey] !== null) return String(item[previewKey])
  if (isPlainObject(item.fileInfo) && item.fileInfo[previewKey] !== undefined) return String(item.fileInfo[previewKey])
  if (isPlainObject(item.originalData) && item.originalData[previewKey] !== undefined) return String(item.originalData[previewKey])
  return ''
}

export function findResourceNode(resources, source) {
  if (!Array.isArray(resources) || !isPlainObject(source)) return null
  const kind = resourceKindMatches(source.kind)
  if (!kind || typeof source.resourceId !== 'string') return null
  for (const item of resources) {
    if (!isPlainObject(item)) continue
    const itemKind = item.kind ?? item.type ?? (isPlainObject(item.node) ? item.node.type : '')
    if (itemKind !== kind) continue
    if (resourceRawId(item, kind) !== source.resourceId) continue
    if (isPlainObject(item.node) && item.node.type) return item.node
    if (typeof item.type === 'string') return item
  }
  return null
}

// Keep the current turn's raw local resource nodes in page memory only. They
// are never synced or persisted; historical turns have no nodes and stay as
// explicit unresolved platform references.
export function indexTurnResources(sources, resources) {
  const bySourceId = {}
  const items = []
  if (!Array.isArray(sources)) return { bySourceId, items }
  for (const source of sources) {
    if (!['catalog_file', 'catalog_ebook'].includes(source?.kind)) continue
    const node = findResourceNode(resources, source)
    if (!node) continue
    bySourceId[source.id] = node
    items.push({ kind: source.kind, resourceId: source.resourceId, node })
  }
  return { bySourceId, items }
}

export function resolveSourceNode(turnResources, source) {
  if (!isPlainObject(turnResources) || !isPlainObject(source)) return null
  if (isPlainObject(turnResources.bySourceId) && turnResources.bySourceId[source.id]) {
    return turnResources.bySourceId[source.id]
  }
  if (Array.isArray(turnResources.items)) {
    const match = turnResources.items.find((item) =>
      item && item.kind === source.kind && item.resourceId === source.resourceId)
    if (match && match.node) return match.node
  }
  return null
}

// ---- Memory document helpers ------------------------------------------------

const MEMORY_TOP_KEYS = ['major', 'grade', 'courses', 'preferences']
const GRADE_KEYS = ['value', 'asOfTerm']
const COURSE_KEYS = ['id', 'name', 'term', 'status', 'examAt', 'attempts']
const ATTEMPT_KEYS = ['id', 'kind', 'status', 'examAt', 'note']
const PREFERENCE_KEYS = ['id', 'topic', 'value', 'scope', 'source']
const MEMORY_ID_PATTERN = /^[A-Za-z0-9._:-]{1,128}$/
const COURSE_STATUSES = ['active', 'done', 'retake', 'archived']
const ATTEMPT_KINDS = ['regular', 'retake']
const ATTEMPT_STATUSES = ['planned', 'pending', 'done', 'unknown']
const RFC3339_PATTERN = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/

function validRFC3339(value) {
  if (typeof value !== 'string' || !RFC3339_PATTERN.test(value)) return false
  return !Number.isNaN(Date.parse(value))
}

function unknownKeys(value, allowed) {
  return Object.keys(value).filter((key) => !allowed.includes(key))
}

function memoryTextError(value, path, maxBytes, required) {
  if (typeof value !== 'string') return `${path} 必须是字符串`
  if (required && !value.trim()) return `${path} 不能为空`
  if (utf8Bytes(value) > maxBytes) return `${path} 长度超过上限（${maxBytes} 字节）`
  return ''
}

function validateAttempt(raw, path, seenIds) {
  if (!isPlainObject(raw)) return { error: `${path} 必须是对象` }
  const bad = unknownKeys(raw, ATTEMPT_KEYS)
  if (bad.length) return { error: `${path} 含不支持的字段：${bad.join('、')}` }
  if (typeof raw.id !== 'string' || !MEMORY_ID_PATTERN.test(raw.id)) return { error: `${path}.id 格式无效` }
  if (seenIds.has(raw.id)) return { error: `${path}.id 重复：${raw.id}` }
  seenIds.add(raw.id)
  if (typeof raw.kind !== 'string' || !ATTEMPT_KINDS.includes(raw.kind)) {
    return { error: `${path}.kind 无效（仅允许 regular/retake）` }
  }
  if (typeof raw.status !== 'string' || !ATTEMPT_STATUSES.includes(raw.status)) {
    return { error: `${path}.status 无效（仅允许 planned/pending/done/unknown）` }
  }
  const attempt = { id: raw.id, kind: raw.kind, status: raw.status }
  if (raw.examAt !== undefined && raw.examAt !== null && raw.examAt !== '') {
    if (!validRFC3339(raw.examAt)) return { error: `${path}.examAt 需为带时区的 RFC3339 时间` }
    attempt.examAt = raw.examAt
  }
  if (raw.note !== undefined && raw.note !== null && raw.note !== '') {
    const err = memoryTextError(raw.note, `${path}.note`, 1000, false)
    if (err) return { error: err }
    attempt.note = raw.note
  }
  return { value: attempt }
}

function validateCourse(raw, path, seenCourses) {
  if (!isPlainObject(raw)) return { error: `${path} 必须是对象` }
  const bad = unknownKeys(raw, COURSE_KEYS)
  if (bad.length) return { error: `${path} 含不支持的字段：${bad.join('、')}` }
  if (typeof raw.id !== 'string' || !MEMORY_ID_PATTERN.test(raw.id)) return { error: `${path}.id 格式无效` }
  if (seenCourses.has(raw.id)) return { error: `${path}.id 重复：${raw.id}` }
  seenCourses.add(raw.id)
  let err = memoryTextError(raw.name, `${path}.name`, 200, true)
  if (err) return { error: err }
  err = memoryTextError(raw.term, `${path}.term`, 64, true)
  if (err) return { error: err }
  if (typeof raw.status !== 'string' || !COURSE_STATUSES.includes(raw.status)) {
    return { error: `${path}.status 无效（仅允许 active/done/retake/archived）` }
  }
  const course = { id: raw.id, name: raw.name, term: raw.term, status: raw.status, attempts: [] }
  if (raw.examAt !== undefined && raw.examAt !== null && raw.examAt !== '') {
    if (!validRFC3339(raw.examAt)) return { error: `${path}.examAt 需为带时区的 RFC3339 时间` }
    course.examAt = raw.examAt
  }
  if (raw.attempts !== undefined && raw.attempts !== null) {
    if (!Array.isArray(raw.attempts)) return { error: `${path}.attempts 必须是数组` }
    if (raw.attempts.length > 50) return { error: `${path}.attempts 超过 50 条上限` }
    const seenAttempts = new Set()
    for (let i = 0; i < raw.attempts.length; i += 1) {
      const checked = validateAttempt(raw.attempts[i], `${path}.attempts[${i}]`, seenAttempts)
      if (checked.error) return { error: checked.error }
      course.attempts.push(checked.value)
    }
  }
  return { value: course }
}

function validatePreference(raw, path, seenPrefs) {
  if (!isPlainObject(raw)) return { error: `${path} 必须是对象` }
  const bad = unknownKeys(raw, PREFERENCE_KEYS)
  if (bad.length) return { error: `${path} 含不支持的字段：${bad.join('、')}` }
  if (typeof raw.id !== 'string' || !MEMORY_ID_PATTERN.test(raw.id)) return { error: `${path}.id 格式无效` }
  if (seenPrefs.has(raw.id)) return { error: `${path}.id 重复：${raw.id}` }
  seenPrefs.add(raw.id)
  let err = memoryTextError(raw.topic, `${path}.topic`, 128, true)
  if (err) return { error: err }
  err = memoryTextError(raw.value, `${path}.value`, 2000, true)
  if (err) return { error: err }
  const pref = { id: raw.id, topic: raw.topic, value: raw.value }
  if (raw.scope !== undefined && raw.scope !== null && raw.scope !== '') {
    err = memoryTextError(raw.scope, `${path}.scope`, 128, false)
    if (err) return { error: err }
    pref.scope = raw.scope
  }
  if (raw.source !== undefined && raw.source !== null && raw.source !== '') {
    err = memoryTextError(raw.source, `${path}.source`, 500, false)
    if (err) return { error: err }
    pref.source = raw.source
  }
  return { value: pref }
}

export function validateMemoryJson(text) {
  let parsed
  try {
    parsed = JSON.parse(String(text ?? ''))
  } catch (error) {
    return { ok: false, error: `JSON 无法解析：${error?.message || '格式错误'}` }
  }
  if (!isPlainObject(parsed)) return { ok: false, error: '根节点必须是 JSON 对象' }
  const badTop = unknownKeys(parsed, MEMORY_TOP_KEYS)
  if (badTop.length) {
    return { ok: false, error: `不支持的字段：${badTop.join('、')}（不会静默丢弃，请删除后再保存）` }
  }
  for (const key of MEMORY_TOP_KEYS) {
    if (!(key in parsed)) return { ok: false, error: `缺少字段：${key}（无年级时请填写 "grade": null）` }
  }
  let err = memoryTextError(parsed.major, 'major', 200, false)
  if (err) return { ok: false, error: err }

  let grade = null
  if (parsed.grade !== null) {
    if (!isPlainObject(parsed.grade)) return { ok: false, error: 'grade 必须是对象或 null' }
    const badGrade = unknownKeys(parsed.grade, GRADE_KEYS)
    if (badGrade.length) {
      return { ok: false, error: `grade 含不支持的字段：${badGrade.join('、')}（不会静默丢弃）` }
    }
    err = memoryTextError(parsed.grade.value, 'grade.value', 100, true)
    if (err) return { ok: false, error: err }
    err = memoryTextError(parsed.grade.asOfTerm, 'grade.asOfTerm', 64, true)
    if (err) return { ok: false, error: err }
    grade = { value: parsed.grade.value, asOfTerm: parsed.grade.asOfTerm }
  }

  if (!Array.isArray(parsed.courses)) return { ok: false, error: 'courses 必须是数组' }
  if (parsed.courses.length > 100) return { ok: false, error: 'courses 超过 100 条上限' }
  const seenCourses = new Set()
  const courses = []
  for (let i = 0; i < parsed.courses.length; i += 1) {
    const checked = validateCourse(parsed.courses[i], `courses[${i}]`, seenCourses)
    if (checked.error) return { ok: false, error: checked.error }
    courses.push(checked.value)
  }

  if (!Array.isArray(parsed.preferences)) return { ok: false, error: 'preferences 必须是数组' }
  if (parsed.preferences.length > 200) return { ok: false, error: 'preferences 超过 200 条上限' }
  const seenPrefs = new Set()
  const preferences = []
  for (let i = 0; i < parsed.preferences.length; i += 1) {
    const checked = validatePreference(parsed.preferences[i], `preferences[${i}]`, seenPrefs)
    if (checked.error) return { ok: false, error: checked.error }
    preferences.push(checked.value)
  }

  return { ok: true, value: { major: parsed.major, grade, courses, preferences } }
}

export function emptyMemoryPayload() {
  return { major: '', grade: null, courses: [], preferences: [] }
}

export function memoryEditorText(doc) {
  const source = isPlainObject(doc) ? doc : {}
  const payload = {
    major: typeof source.major === 'string' ? source.major : '',
    grade: isPlainObject(source.grade) ? source.grade : null,
    courses: Array.isArray(source.courses) ? source.courses : [],
    preferences: Array.isArray(source.preferences) ? source.preferences : []
  }
  return JSON.stringify(payload, null, 2)
}

export function formatBytes(size) {
  if (!Number.isFinite(Number(size)) || Number(size) < 0) return '未知大小'
  const bytes = Number(size)
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}
