// Thin adapter over window.dlcHost. This file is the only place that touches
// the host bridge; it never fetches directly and never handles bearer tokens.
import { isAllowedSyncRequest, isPlainObject } from './core.mjs'

const ASSISTANT_ACTIONS = Object.freeze(['config', 'save', 'clear', 'run', 'cancel'])

export function readHost() {
  try {
    const host = globalThis?.window?.dlcHost
    return host && typeof host === 'object' ? host : null
  } catch {
    return null
  }
}

export function requireHost() {
  const host = readHost()
  if (!host || typeof host.sync !== 'function' || typeof host.assistant !== 'function') {
    throw new Error('DLC 宿主桥不可用，请从 PezMax DLC 中心打开本包')
  }
  return host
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
