import request from '@/utils/request'

// The assistant endpoint is build/deploy configuration only. Runtime state,
// model text and conversation data must never select the destination because
// this module reuses the ordinary platform bearer and must not leak it to an
// arbitrary host.
const DEFAULT_BASE = '/datum/assistant'
const MAX_BASE_LENGTH = 2048
const SITE_BASE = 'https://assistant.invalid'

function isLoopbackHostname(hostname) {
  const host = String(hostname || '').toLowerCase().replace(/^\[|\]$/g, '')
  if (host === 'localhost' || host.endsWith('.localhost')) return true
  if (host === '::1') return true
  const parts = host.split('.')
  return (
    parts.length === 4 &&
    parts[0] === '127' &&
    parts.every(part => /^\d{1,3}$/.test(part) && Number(part) <= 255)
  )
}

function invalidBase(message) {
  return new Error(`VITE_ASSISTANT_API_URL ${message}`)
}

function resolveAssistantApiBase(rawUrl, devMode) {
  if (rawUrl === undefined || rawUrl === null) return DEFAULT_BASE
  const value = String(rawUrl).trim()
  if (!value) return DEFAULT_BASE
  if (value.length > MAX_BASE_LENGTH) {
    throw invalidBase(`must be at most ${MAX_BASE_LENGTH} characters`)
  }
  // Backslashes and embedded whitespace are parsed inconsistently by browsers,
  // so reject them before any URL interpretation.
  if (/[\u0000-\u001f\u007f\s\\]/.test(value)) {
    throw invalidBase('must not contain whitespace, control characters or backslashes')
  }

  if (value.startsWith('/')) {
    if (value.startsWith('//')) {
      throw invalidBase('relative paths must be site-internal (single leading slash)')
    }
    let parsed
    try {
      parsed = new URL(value, SITE_BASE)
    } catch {
      throw invalidBase('is not a valid site-relative path')
    }
    if (
      parsed.origin !== SITE_BASE ||
      parsed.username ||
      parsed.password ||
      parsed.search ||
      parsed.hash
    ) {
      throw invalidBase('relative paths must stay on this site without credentials, query or hash')
    }
    if (value.split('/').some(segment => segment === '.' || segment === '..')) {
      throw invalidBase('relative paths must not contain dot segments')
    }
    return parsed.pathname.replace(/\/+$/, '')
  }

  let parsed
  try {
    parsed = new URL(value)
  } catch {
    throw invalidBase('must be a site-relative path or an absolute URL')
  }
  if (parsed.username || parsed.password || parsed.search || parsed.hash) {
    throw invalidBase('must not embed credentials, query or hash')
  }
  if (parsed.protocol === 'https:') {
    // continue below
  } else if (parsed.protocol === 'http:' && devMode === true && isLoopbackHostname(parsed.hostname)) {
    // Explicit Vite dev mode may use loopback HTTP fixtures only.
  } else {
    throw invalidBase('must use HTTPS (loopback HTTP is allowed only in explicit dev mode)')
  }
  return `${parsed.origin}${parsed.pathname.replace(/\/+$/, '')}`
}

const env = import.meta.env || {}
// Read once from Vite's build-time env; no exported setter or request helper
// accepts a runtime URL override.
const base = resolveAssistantApiBase(env.VITE_ASSISTANT_API_URL, env.DEV === true)

// All DLC traffic authenticates with the ordinary platform bearer. Model keys
// are submitted only to the Go backend, never sent as the platform's token.
async function call(method, url, data) {
  const response = await request({ method, url, data, skipErrorMsg: true })
  return response?.data ?? response
}
export const assistantDlcApi = {
  capabilities: () => call('get', `${base}/capabilities`),
  getProfile: () => call('get', `${base}/profile`),
  saveProfile: data => call('put', `${base}/profile`, data),
  getModel: () => call('get', `${base}/model`),
  saveModel: data => call('put', `${base}/model`, data),
  list: () => call('get', `${base}/conversations`),
  create: data => call('post', `${base}/conversations`, data),
  get: id => call('get', `${base}/conversations/${encodeURIComponent(id)}`),
  update: (id, data) => call('patch', `${base}/conversations/${encodeURIComponent(id)}`, data),
  manageSubjects: data => call('post', `${base}/subjects/manage`, data),
  archive: id => call('post', `${base}/conversations/${encodeURIComponent(id)}/archive`, {}),
  events: (id, after) => call('get', `${base}/conversations/${encodeURIComponent(id)}/events?after=${Math.max(0, after)}&limit=100`),
  turn: (id, data) => call('post', `${base}/conversations/${encodeURIComponent(id)}/turns`, data),
  stop: (id, data) => call('post', `${base}/conversations/${encodeURIComponent(id)}/stop`, data)
}
export function assistantErrorCode(error) {
  return error?.response?.data?.error || error?.code || ''
}
