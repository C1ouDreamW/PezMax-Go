// Embedded DLC pages have no preload/Electron API. A random parent channel is
// handed to the page after load; only that parent may answer RPC requests.
// This module never receives the platform bearer or model API key.
import { isAllowedSyncRequest, isPlainObject } from './core.mjs'

const ASSISTANT_ACTIONS = Object.freeze(['config', 'save', 'clear', 'run', 'cancel'])
let channel = ''
let sequence = 0
let ready = false
const queued = []
const pending = new Map()
const progressListeners = new Set()
let rpcTimeout = 195000

if (typeof window !== 'undefined' && window.parent && window.parent !== window) {
  window.addEventListener('message', event => {
    if (event.source !== window.parent) return
    const data = event.data
    if (!isPlainObject(data) || data.source !== 'pezmax-dlc-host' || typeof data.channel !== 'string') return
    if (data.type === 'init' && !ready) {
      channel = data.channel
      ready = true
      while (queued.length) queued.shift()()
    } else if (data.channel === channel && data.type === 'reply' && typeof data.id === 'string') {
      const waiter = pending.get(data.id)
      if (!waiter) return
      pending.delete(data.id)
      clearTimeout(waiter.timer)
      waiter.resolve(data)
    } else if (data.channel === channel && data.type === 'progress') {
      for (const listener of progressListeners) {
        try { listener(data.data) } catch { /* progress display must not break RPC */ }
      }
    }
  })
}

function send(method, args) {
  return new Promise((resolve, reject) => {
    const dispatch = () => {
      if (!ready || !channel) { reject(new Error('DLC 宿主桥尚未就绪')); return }
      const id = `rpc_${Date.now().toString(36)}_${++sequence}_${Math.random().toString(36).slice(2, 8)}`
      const timer = setTimeout(() => {
        pending.delete(id)
        reject(new Error('DLC 宿主桥响应超时'))
      }, rpcTimeout)
      pending.set(id, { resolve, timer })
      try {
        window.parent.postMessage({ source: 'pezmax-dlc-page', type: 'request', channel, id, method, args }, '*')
      } catch (error) {
        pending.delete(id)
        clearTimeout(timer)
        reject(error)
      }
    }
    if (!ready) queued.push(dispatch)
    else dispatch()
  })
}

export function requireHost() {
  if (typeof window === 'undefined' || !window.parent || window.parent === window) {
    throw new Error('请从 PezMax 的 Librarian 内嵌页面进入')
  }
  return {
    context: () => send('context'),
    sync: (method, path, body) => {
      if (!isAllowedSyncRequest(method, path)) throw new Error('不支持的同步请求路径或方法')
      return send('sync', { method, path, body })
    },
    assistant: (action, payload) => {
      if (!ASSISTANT_ACTIONS.includes(action)) throw new Error('不支持的助手操作')
      return send('assistant', { action, payload })
    },
    knowledge: (action, payload) => {
      if (!['list', 'import', 'delete', 'search', 'ask'].includes(action)) throw new Error('不支持的本机资料操作')
      return send('knowledge', { action, payload })
    },
    onAssistantProgress: callback => {
      progressListeners.add(callback)
      return () => progressListeners.delete(callback)
    },
    uploadAnswerArtifact: payload => send('uploadAnswerArtifact', payload),
    saveArtifact: (artifactId, filename) => send('saveArtifact', { artifactId, filename }),
    openExternal: url => send('openExternal', { url }),
    openResource: resource => send('openResource', resource),
    copyText: text => send('copyText', { text }),
    saveSession: payload => send('saveSession', payload)
  }
}

export function unwrapHostResult(result) {
  if (isPlainObject(result) && result.ok === true && 'data' in result) return result.data
  if (isPlainObject(result) && result.ok === false) {
    const error = new Error(typeof result.error === 'string' && result.error ? result.error : '操作失败')
    if (typeof result.code === 'string') error.code = result.code
    if (typeof result.currentRevision === 'number') error.currentRevision = result.currentRevision
    if (Number.isInteger(result.status)) error.status = result.status
    throw error
  }
  return result
}

export async function callSync(host, method, path, body) {
  if (!host || typeof host.sync !== 'function') throw new Error('DLC 宿主桥不可用')
  if (!isAllowedSyncRequest(method, path)) throw new Error('不支持的同步请求路径或方法')
  const args = body === undefined ? [method, path] : [method, path, body]
  return unwrapHostResult(await host.sync(...args))
}

export async function callAssistant(host, action, payload) {
  if (!host || typeof host.assistant !== 'function') throw new Error('DLC 宿主桥不可用')
  if (!ASSISTANT_ACTIONS.includes(action)) throw new Error('不支持的助手操作')
  return unwrapHostResult(await host.assistant(action, payload))
}

export async function callKnowledge(host, action, payload = {}) {
  if (!host || typeof host.knowledge !== 'function') throw new Error('DLC 宿主桥不可用')
  if (!['list', 'import', 'delete', 'search', 'ask'].includes(action)) throw new Error('不支持的本机资料操作')
  return unwrapHostResult(await host.knowledge(action, payload))
}

export async function callHostMethod(host, name, ...args) {
  if (!host || typeof host[name] !== 'function') throw new Error(`当前宿主不支持 ${name} 操作`)
  return unwrapHostResult(await host[name](...args))
}

export function subscribeProgress(host, callback) {
  if (!host || typeof host.onAssistantProgress !== 'function') return () => {}
  let unsubscribe = null
  try {
    const value = host.onAssistantProgress(callback)
    if (typeof value === 'function') unsubscribe = value
  } catch { /* progress display is optional; do not break the page */ }
  let active = true
  return () => {
    if (!active) return
    active = false
    if (typeof unsubscribe === 'function') {
      try { unsubscribe() } catch { /* ignore late unsubscription errors */ }
    }
  }
}
