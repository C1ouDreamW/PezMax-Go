import {
  createHash,
  createPublicKey,
  randomBytes,
  verify
} from 'node:crypto'
import fs from 'node:fs'
import { dirname, join, resolve, sep } from 'node:path'

export const DLC_MAX_PACKAGE_BYTES = 8 * 1024 * 1024
const ID_PATTERN = /^[a-z0-9][a-z0-9-]{1,48}$/
const VERSION_PATTERN = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/
const SHA256_PATTERN = /^[a-f0-9]{64}$/
const SIGNATURE_PATTERN = /^[A-Za-z0-9+/]+={0,2}$/

const MESSAGES = {
  DLC_NOT_CONFIGURED: 'DLC 服务或可信发布密钥尚未配置',
  DLC_CONFIG_INVALID: 'DLC 客户端配置无效',
  DLC_CATALOG_INVALID: 'DLC 目录验签或格式校验失败',
  DLC_AUTH_REQUIRED: '请先登录再使用 DLC 中心',
  DLC_PACKAGE_INVALID: 'DLC 安装包校验失败',
  DLC_PACKAGE_TOO_LARGE: 'DLC 安装包超过大小上限',
  DLC_NOT_FOUND: 'DLC 内容包不存在',
  DLC_NOT_INSTALLED: 'DLC 内容包尚未安装',
  DLC_BUSY: 'DLC 正在处理，请稍候',
  DLC_UNAVAILABLE: 'DLC 服务暂时不可用，请稍后重试'
}

function codedError(code, extra = {}) {
  const error = new Error(MESSAGES[code] || 'DLC 操作失败')
  error.code = code
  Object.assign(error, extra)
  return error
}

export function parseTrustKeys(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
  const result = {}
  for (const [keyId, value] of Object.entries(raw)) {
    if (typeof keyId !== 'string' || !/^[A-Za-z0-9._-]{1,80}$/.test(keyId) || typeof value !== 'string') continue
    try {
      const bytes = Buffer.from(value, 'base64')
      if (bytes.length !== 32) continue
      result[keyId] = bytes
    } catch { /* ignore malformed pinned key */ }
  }
  return result
}

export function resolveDlcEndpoint(rawUrl, allowInsecureHttp) {
  if (rawUrl === undefined || rawUrl === null || String(rawUrl).trim() === '') return ''
  const value = String(rawUrl).trim()
  if (value.length > 2048 || /[\s\x00-\x1f\x7f\\]/.test(value)) throw codedError('DLC_CONFIG_INVALID')
  let parsed
  try { parsed = new URL(value) } catch { throw codedError('DLC_CONFIG_INVALID') }
  if (parsed.username || parsed.password || parsed.search || parsed.hash) throw codedError('DLC_CONFIG_INVALID')
  if (parsed.protocol !== 'https:' && !(parsed.protocol === 'http:' && allowInsecureHttp === true)) {
    throw codedError('DLC_CONFIG_INVALID')
  }
  const pathname = parsed.pathname.replace(/\/+$/, '')
  return `${parsed.origin}${pathname}`
}

function parseVersion(text) {
  if (typeof text !== 'string') return null
  const match = VERSION_PATTERN.exec(text)
  if (!match) return null
  return [Number(match[1]), Number(match[2]), Number(match[3])]
}

function compareVersions(left, right) {
  for (let i = 0; i < 3; i += 1) if (left[i] !== right[i]) return left[i] < right[i] ? -1 : 1
  return 0
}

function ed25519PublicKey(raw) {
  // RFC 8410 SubjectPublicKeyInfo prefix for a raw 32-byte Ed25519 public key.
  const der = Buffer.concat([Buffer.from('302a300506032b6570032100', 'hex'), raw])
  return createPublicKey({ key: der, format: 'der', type: 'spki' })
}

export function verifyCatalogEnvelope(envelope, trustKeys) {
  if (!envelope || typeof envelope !== 'object' || Array.isArray(envelope)) throw codedError('DLC_CATALOG_INVALID')
  const { keyId, signature, payload } = envelope
  if (typeof keyId !== 'string' || typeof signature !== 'string' || typeof payload !== 'string' ||
      payload.length > 2 * 1024 * 1024 || !SIGNATURE_PATTERN.test(signature)) {
    throw codedError('DLC_CATALOG_INVALID')
  }
  const publicKey = trustKeys && trustKeys[keyId]
  if (!(publicKey instanceof Buffer) || publicKey.length !== 32) throw codedError('DLC_CATALOG_INVALID')
  let sig
  try { sig = Buffer.from(signature, 'base64') } catch { throw codedError('DLC_CATALOG_INVALID') }
  let valid = false
  try { valid = sig.length === 64 && verify(null, Buffer.from(payload, 'utf8'), ed25519PublicKey(publicKey), sig) }
  catch { valid = false }
  if (!valid) throw codedError('DLC_CATALOG_INVALID')
  let parsed
  try { parsed = JSON.parse(payload) } catch { throw codedError('DLC_CATALOG_INVALID') }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed) || parsed.schema !== 1 ||
      !Array.isArray(parsed.packages) || parsed.packages.length > 50) throw codedError('DLC_CATALOG_INVALID')
  const seen = new Set()
  const packages = []
  for (const item of parsed.packages) {
    if (!item || typeof item !== 'object' || Array.isArray(item)) throw codedError('DLC_CATALOG_INVALID')
    if (typeof item.id !== 'string' || !ID_PATTERN.test(item.id) || seen.has(item.id)) throw codedError('DLC_CATALOG_INVALID')
    if (parseVersion(item.version) === null || parseVersion(item.minHostVersion) === null) throw codedError('DLC_CATALOG_INVALID')
    if (typeof item.name !== 'string' || !item.name.trim() || item.name.length > 80 ||
        typeof item.description !== 'string' || item.description.length > 800 ||
        item.format !== 'html' ||
        !Number.isInteger(item.size) || item.size <= 0 || item.size > DLC_MAX_PACKAGE_BYTES ||
        typeof item.sha256 !== 'string' || !SHA256_PATTERN.test(item.sha256) ||
        typeof item.publishedAt !== 'string' || !Number.isFinite(Date.parse(item.publishedAt))) {
      throw codedError('DLC_CATALOG_INVALID')
    }
    seen.add(item.id)
    if (item.slot !== undefined && item.slot !== 'assistant.workspace') throw codedError('DLC_CATALOG_INVALID')
    packages.push({
      id: item.id, name: item.name.trim(), version: item.version, description: item.description,
      format: 'html', size: item.size, sha256: item.sha256, minHostVersion: item.minHostVersion,
      publishedAt: new Date(item.publishedAt).toISOString(), ...(item.slot ? { slot: item.slot } : {})
    })
  }
  return { schema: 1, packages, keyId }
}

function sha256(data) {
  return createHash('sha256').update(data).digest('hex')
}

function defaultState() {
  return { schema: 1, installed: {} }
}

function normaliseState(raw) {
  const state = defaultState()
  if (!raw || typeof raw !== 'object' || raw.schema !== 1 || !raw.installed || typeof raw.installed !== 'object') return state
  for (const [id, record] of Object.entries(raw.installed)) {
    if (!ID_PATTERN.test(id) || !record || typeof record !== 'object' || parseVersion(record.version) === null ||
        typeof record.sha256 !== 'string' || !SHA256_PATTERN.test(record.sha256) ||
        typeof record.enabled !== 'boolean' || typeof record.installedAt !== 'string' ||
        !Number.isFinite(Date.parse(record.installedAt))) continue
    state.installed[id] = {
      version: record.version, sha256: record.sha256, enabled: record.enabled,
      installedAt: new Date(record.installedAt).toISOString(),
      ...(record.slot === 'assistant.workspace' ? { slot: record.slot } : {})
    }
  }
  return state
}

export function createDlcService({
  rootDir, serviceUrl, trustKeys, allowInsecureHttp = false, hostVersion,
  fetchImpl = globalThis.fetch, now = () => new Date(), fsImpl = fs
}) {
  if (typeof rootDir !== 'string' || !rootDir || !hostVersion || parseVersion(hostVersion) === null) {
    throw codedError('DLC_CONFIG_INVALID')
  }
  if (typeof fetchImpl !== 'function') throw codedError('DLC_CONFIG_INVALID')
  const root = resolve(rootDir)
  const keys = parseTrustKeys(trustKeys)
  const endpoint = resolveDlcEndpoint(serviceUrl, allowInsecureHttp)
  const hostSemver = parseVersion(hostVersion)
  const statePath = join(root, 'state.json')
  let busy = false
  let state = loadState()

  function loadState() {
    try {
      const stat = fsImpl.statSync(statePath)
      if (!stat.isFile() || stat.size > 1024 * 1024) return defaultState()
      return normaliseState(JSON.parse(fsImpl.readFileSync(statePath, 'utf8')))
    } catch { return defaultState() }
  }

  function atomicWrite(target, data, mode = 0o600) {
    const dir = dirname(target)
    fsImpl.mkdirSync(dir, { recursive: true, mode: 0o700 })
    const temp = join(dir, `.tmp-${randomBytes(8).toString('hex')}`)
    try {
      fsImpl.writeFileSync(temp, data, { mode })
      fsImpl.renameSync(temp, target)
    } catch (error) {
      try { fsImpl.unlinkSync(temp) } catch { /* best effort */ }
      throw error
    }
  }

  function installedPath(id, version) {
    if (!ID_PATTERN.test(id) || parseVersion(version) === null) throw codedError('DLC_PACKAGE_INVALID')
    const candidate = join(root, 'installed', id, `${version}.html`)
    const rel = candidate.slice(root.length + 1)
    if (candidate !== root && candidate.startsWith(root + sep) && !rel.startsWith('..')) return candidate
    throw codedError('DLC_PACKAGE_INVALID')
  }

  function saveState(next) {
    atomicWrite(statePath, JSON.stringify(next), 0o600)
    state = next
  }

  function requireConfigured() {
    if (!endpoint || Object.keys(keys).length === 0) throw codedError('DLC_NOT_CONFIGURED')
  }

  function requireToken(token) {
    if (typeof token !== 'string' || !token || token.length > 8192 || /[\r\n\x00]/.test(token)) {
      throw codedError('DLC_AUTH_REQUIRED')
    }
  }

  async function request(url, token, accept) {
    let response
    try {
      response = await fetchImpl(url, { method: 'GET', headers: { Accept: accept, Authorization: `Bearer ${token}` } })
    } catch { throw codedError('DLC_UNAVAILABLE') }
    if (!response?.ok) {
      let code = 'DLC_UNAVAILABLE'
      try {
        const body = await response.clone().json()
        if (['AUTH_REQUIRED', 'AUTH_INVALID', 'DLC_UNAVAILABLE', 'DLC_NOT_FOUND'].includes(body?.error?.code)) code = body.error.code
      } catch { /* fixed fallback */ }
      throw codedError(code === 'AUTH_INVALID' ? 'DLC_AUTH_REQUIRED' : code)
    }
    return response
  }

  async function catalog(token) {
    requireConfigured()
    requireToken(token)
    const response = await request(`${endpoint}/v1/dlc/catalog`, token, 'application/json')
    let raw
    try { raw = await response.text() } catch { throw codedError('DLC_UNAVAILABLE') }
    if (raw.length > 4 * 1024 * 1024) throw codedError('DLC_CATALOG_INVALID')
    let envelope
    try { envelope = JSON.parse(raw) } catch { throw codedError('DLC_CATALOG_INVALID') }
    return verifyCatalogEnvelope(envelope, keys).packages
  }

  function findCatalog(packages, id) {
    if (typeof id !== 'string' || !ID_PATTERN.test(id)) throw codedError('DLC_PACKAGE_INVALID')
    const item = packages.find(pkg => pkg.id === id)
    if (!item) throw codedError('DLC_NOT_FOUND')
    if (compareVersions(hostSemver, parseVersion(item.minHostVersion)) < 0) throw codedError('DLC_PACKAGE_INVALID')
    return item
  }

  function decorated(packages) {
    return packages.map(pkg => {
      const record = state.installed[pkg.id]
      const installed = !!record && record.sha256 === pkg.sha256 && record.version === pkg.version
      return {
        ...pkg,
        installed,
        installedVersion: record?.version ?? null,
        enabled: record?.enabled ?? false,
        updateAvailable: !!record && compareVersions(parseVersion(pkg.version), parseVersion(record.version)) > 0
      }
    })
  }

  async function list(token) {
    const packages = await catalog(token)
    return { configured: true, packages: decorated(packages), state: state.installed }
  }

  function publicRecord(record, id) {
    return { id, ...record }
  }

  async function install(token, id) {
    if (busy) throw codedError('DLC_BUSY')
    const packages = await catalog(token)
    const item = findCatalog(packages, id)
    const previous = state.installed[id]
    if (previous && previous.version === item.version && previous.sha256 === item.sha256) {
      return { package: { ...item, ...previous, installed: true, updateAvailable: false } }
    }
    let response
    try {
      response = await request(`${endpoint}/v1/dlc/packages/${item.id}/${item.version}`, token, 'text/html')
    } catch (error) {
      if (error.code === 'DLC_NOT_FOUND') throw error
      throw codedError('DLC_UNAVAILABLE')
    }
    let data
    try {
      if (Number(response.headers?.get?.('content-length') || 0) > DLC_MAX_PACKAGE_BYTES) throw codedError('DLC_PACKAGE_TOO_LARGE')
      data = Buffer.from(await response.arrayBuffer())
    } catch (error) {
      if (error.code) throw error
      throw codedError('DLC_UNAVAILABLE')
    }
    if (data.length > DLC_MAX_PACKAGE_BYTES) throw codedError('DLC_PACKAGE_TOO_LARGE')
    if (data.length !== item.size || sha256(data) !== item.sha256) throw codedError('DLC_PACKAGE_INVALID')
    const start = data.toString('utf8', 0, Math.min(data.length, 300)).trimStart().toLowerCase()
    if (!/^<!doctype\s+html|^<html[\s>]/.test(start)) throw codedError('DLC_PACKAGE_INVALID')
    busy = true
    try {
      const target = installedPath(id, item.version)
      atomicWrite(target, data, 0o600)
      const next = { schema: 1, installed: { ...state.installed, [id]: {
        version: item.version, sha256: item.sha256,
        enabled: previous ? previous.enabled : true, installedAt: now().toISOString(),
        ...(item.slot ? { slot: item.slot } : {})
      } } }
      try { saveState(next) } catch { throw codedError('DLC_UNAVAILABLE') }
      if (previous && previous.version !== item.version) {
        try { fsImpl.unlinkSync(installedPath(id, previous.version)) } catch { /* unreachable after state switch */ }
      }
      return { package: { ...item, installed: true, enabled: next.installed[id].enabled,
        installedVersion: item.version, updateAvailable: false } }
    } finally {
      busy = false
    }
  }

  function transition(id, enabled) {
    if (typeof id !== 'string' || !ID_PATTERN.test(id)) throw codedError('DLC_PACKAGE_INVALID')
    const record = state.installed[id]
    if (!record) throw codedError('DLC_NOT_INSTALLED')
    if (record.enabled !== enabled) {
      saveState({ ...state, installed: { ...state.installed, [id]: { ...record, enabled } } })
    }
    return publicRecord({ ...record, enabled }, id)
  }

  function enable(id) { return transition(id, true) }
  function disable(id) { return transition(id, false) }

  function uninstall(id) {
    if (typeof id !== 'string' || !ID_PATTERN.test(id)) throw codedError('DLC_PACKAGE_INVALID')
    const record = state.installed[id]
    if (!record) throw codedError('DLC_NOT_INSTALLED')
    const { [id]: _removed, ...remaining } = state.installed
    saveState({ ...state, installed: remaining })
    try { fsImpl.unlinkSync(installedPath(id, record.version)) } catch { /* stale file is ignored */ }
    try { fsImpl.rmdirSync(join(root, 'installed', id)) } catch { /* directory can be absent/non-empty */ }
  }

  function readEnabledPackage(id) {
    if (typeof id !== 'string' || !ID_PATTERN.test(id)) throw codedError('DLC_NOT_FOUND')
    const record = state.installed[id]
    if (!record || !record.enabled) throw codedError('DLC_NOT_INSTALLED')
    let data
    try {
      const stat = fsImpl.statSync(installedPath(id, record.version))
      if (!stat.isFile() || stat.size > DLC_MAX_PACKAGE_BYTES) throw new Error('invalid')
      data = fsImpl.readFileSync(installedPath(id, record.version))
    } catch { throw codedError('DLC_NOT_INSTALLED') }
    if (sha256(data) !== record.sha256) throw codedError('DLC_NOT_INSTALLED')
    return { id, ...record, data }
  }

  function installedRecords() {
    return Object.entries(state.installed).map(([id, record]) => publicRecord(record, id))
  }

  return { root, list, install, enable, disable, uninstall, readEnabledPackage, installedRecords, getState: () => state }
}
