import fs from 'node:fs'
import { join, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createDlcService } from './dlc-service.mjs'
import { assistantScope } from './assistant-ipc.mjs'

const DLC_SCHEME = 'pezmax-dlc'
const ARTIFACT_ID = /^art_[0-9a-f]{16,64}$/
const SYNC_ID = '[A-Za-z0-9._:-]{1,128}'
const SYNC_PATHS = [
  ['GET', new RegExp('^/v1/study/memory$')],
  ['GET', new RegExp('^/v1/study/memory/context$')],
  ['GET', new RegExp('^/v1/study/sessions$')],
  ['GET', new RegExp(`^/v1/study/sessions/${SYNC_ID}$`)],
  ['POST', new RegExp('^/v1/study/sessions$')],
  ['POST', new RegExp(`^/v1/study/sessions/${SYNC_ID}/turns$`)],
  ['POST', new RegExp(`^/v1/study/sessions/${SYNC_ID}/turns/${SYNC_ID}/(start|finish|stop)$`)],
  ['POST', new RegExp(`^/v1/study/sessions/${SYNC_ID}/takeover$`)],
  ['POST', new RegExp('^/v1/study/memory/remember$')],
  ['PUT', new RegExp('^/v1/study/memory$')],
  ['PUT', new RegExp('^/v1/study/memory/enabled$')]
]

function safeError(error) {
  let code = typeof error?.code === 'string' ? error.code.slice(0, 80) : ''
  let message = typeof error?.message === 'string' ? error.message : '操作失败，请稍后重试'
  // Only short fixed Chinese messages from this module or the sync service
  // may cross IPC. Never echo filesystem paths, bearer text or upstream bodies.
  if (!/^(请|DLC|同步|当前|仅|不支持|助手|模型|API Key|请求|已停止|无法|接口|平台|文档|搜索|资源|本地|修|回|附|记忆|身份|服务|用户)/.test(message) ||
      message.length > 400 || /[\r\n\x00]/.test(message)) {
    message = '操作失败，请稍后重试'
  }
  const result = { ok: false, error: message }
  if (code) result.code = code
  if (Number.isInteger(error?.status)) result.status = error.status
  if (Number.isFinite(error?.currentRevision)) result.currentRevision = error.currentRevision
  return result
}

function success(data) { return { ok: true, data } }

export function isAllowedSyncRequest(method, path) {
  if (typeof method !== 'string' || typeof path !== 'string') return false
  if (!path.startsWith('/v1/study/') || /[?#\s\x00-\x1f\x7f\\]/.test(path)) return false
  return SYNC_PATHS.some(([verb, expression]) => verb === method.toUpperCase() && expression.test(path))
}

export function isSafeExternalHttpUrl(value) {
  if (typeof value !== 'string' || value.length > 2048 || /[\s\x00-\x1f\x7f]/.test(value)) return false
  try {
    const parsed = new URL(value)
    return (parsed.protocol === 'https:' || parsed.protocol === 'http:') && !!parsed.hostname &&
      !parsed.username && !parsed.password
  } catch { return false }
}

function safeFilename(raw, fallback = 'attachment.md') {
  let value = typeof raw === 'string' ? raw.replace(/[\\/]/g, '_') : ''
  value = value.split('').filter(char => char.charCodeAt(0) >= 0x20 && char !== '\x7f' &&
    !'"\'<>|?*'.includes(char)).join('').trim().slice(0, 180)
  if (!value || value === '.' || value === '..') return fallback
  return value
}

export function registerDlcIpc({
  ipcMain, app, protocol, dialog, shell, BrowserWindow, fsImpl = fs,
  getMainWindow, getAssistantService, catalogBaseUrl,
  serviceUrl, trustKeys, allowInsecureHttp
}) {
  const __dirname = dirname(fileURLToPath(import.meta.url))
  const manager = createDlcService({
    rootDir: join(app.getPath('userData'), 'dlc'),
    serviceUrl, trustKeys, allowInsecureHttp, hostVersion: app.getVersion()
  })
  const windows = new Map()
  const contexts = new Map()
  const byId = new Map()
  let closed = false

  function mainWindow() { return getMainWindow?.() || null }
  function fromMainWindow(event) {
    const win = mainWindow()
    if (!win || win.isDestroyed() || event.sender !== win.webContents || event.senderFrame !== win.webContents.mainFrame) {
      throw Object.assign(new Error('请从 PezMax 主窗口使用 DLC 中心'), { code: 'DLC_AUTH_REQUIRED' })
    }
  }
  function fromDlcWindow(event) {
    const win = windows.get(event.sender)
    const ctx = contexts.get(event.sender.id)
    if (!win || win.isDestroyed() || !ctx || event.senderFrame !== event.sender.mainFrame) {
      throw Object.assign(new Error('请从 PezMax DLC 窗口打开本包'), { code: 'DLC_NOT_CONFIGURED' })
    }
    return ctx
  }
  function contextFor(token, userId, nickName) {
    const tokenText = typeof token === 'string' ? token : ''
    if (!tokenText || tokenText.length > 8192 || /[\r\n\x00]/.test(tokenText)) {
      throw Object.assign(new Error('请先登录再使用 DLC 中心'), { code: 'DLC_AUTH_REQUIRED' })
    }
    return {
      token: tokenText, userId: String(userId ?? '').slice(0, 160),
      nickName: String(nickName ?? '').slice(0, 120)
    }
  }

  function windowTitle(id) { return `PezMax DLC · ${id}` }
  function closeDlcWindow(id) {
    const win = byId.get(id)
    if (!win) return
    byId.delete(id)
    try { if (!win.isDestroyed()) win.close() } catch { /* ignore */ }
  }
  function closeAll() {
    for (const id of [...byId.keys()]) closeDlcWindow(id)
  }
  function openWindow(id, context) {
    const pkg = manager.readEnabledPackage(id)
    const existing = byId.get(id)
    if (existing && !existing.isDestroyed()) {
      if (existing.isMinimized()) existing.restore()
      existing.show()
      existing.focus()
      return { opened: true, reused: true }
    }
    const win = new BrowserWindow({
      width: 1180, height: 820, minWidth: 900, minHeight: 600, show: false,
      autoHideMenuBar: true, backgroundColor: '#f7f9fc', title: windowTitle(id),
      webPreferences: {
        preload: join(__dirname, '../preload/dlc.js'),
        contextIsolation: true, nodeIntegration: false, sandbox: true, webSecurity: true
      }
    })
    const owner = win.webContents.id
    windows.set(win.webContents, win)
    contexts.set(owner, { ...context, packageId: id, packageVersion: pkg.version })
    byId.set(id, win)
    win.on('ready-to-show', () => { if (!win.isDestroyed()) win.show() })
    win.on('closed', () => {
      contexts.delete(owner)
      windows.delete(win.webContents)
      if (byId.get(id) === win) byId.delete(id)
      try { getAssistantService()?.cancelOwner(owner) } catch { /* service may be gone during quit */ }
    })
    // A renderer cannot navigate this window out of its installed package.
    win.webContents.on('will-navigate', (event, url) => {
      if (!String(url).startsWith(`${DLC_SCHEME}://${id}/`)) event.preventDefault()
    })
    win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }))
    void win.loadURL(`${DLC_SCHEME}://${id}/index.html`)
    return { opened: true, reused: false }
  }

  protocol.handle(DLC_SCHEME, async request => {
    try {
      const url = new URL(request.url)
      if (url.pathname !== '/index.html' || !url.hostname) return new Response('Not found', { status: 404 })
      const pkg = manager.readEnabledPackage(url.hostname)
      return new Response(pkg.data, {
        status: 200,
        headers: {
          'Content-Type': 'text/html; charset=utf-8',
          'Cache-Control': 'no-store',
          'X-Content-Type-Options': 'nosniff',
          'Content-Security-Policy':
            "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; connect-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'"
        }
      })
    } catch { return new Response('Not found', { status: 404, headers: { 'Cache-Control': 'no-store' } }) }
  })

  async function syncFetch(ctx, method, path, body) {
    if (!isAllowedSyncRequest(method, path)) throw Object.assign(new Error('不支持的同步请求路径或方法'), { code: 'INVALID_INPUT', status: 400 })
    let response
    try {
      const headers = { Accept: 'application/json', Authorization: `Bearer ${ctx.token}` }
      const init = { method, headers }
      if (body !== undefined) {
        headers['Content-Type'] = 'application/json'
        init.body = JSON.stringify(body)
      }
      response = await fetch(`${serviceUrl.replace(/\/+$/, '')}${path}`, init)
    } catch { throw Object.assign(new Error('同步服务暂时不可用，请稍后重试'), { code: 'DLC_UNAVAILABLE' }) }
    let raw
    try { raw = await response.text() } catch { throw Object.assign(new Error('同步服务暂时不可用，请稍后重试'), { code: 'DLC_UNAVAILABLE' }) }
    let parsed = null
    try { parsed = raw ? JSON.parse(raw) : {} } catch { parsed = null }
    if (!response.ok) {
      const failure = parsed?.error
      const error = new Error(failure?.message || '同步请求失败，请稍后重试')
      error.code = failure?.code || 'DLC_UNAVAILABLE'
      error.status = response.status
      if (Number.isFinite(parsed?.currentRevision)) error.currentRevision = parsed.currentRevision
      throw error
    }
    if (parsed === null) throw Object.assign(new Error('同步响应格式无效'), { code: 'DLC_UNAVAILABLE' })
    return parsed
  }

  function assistantCall(ctx, action, payload) {
    const service = getAssistantService?.()
    if (!service) throw new Error('助手模块尚未就绪，请稍后重试')
    const scope = assistantScope({ server: catalogBaseUrl, userId: ctx.userId })
    const owner = ctx.owner
    if (action === 'config') return service.publicConfig(scope)
    if (action === 'save') return service.save(scope, payload)
    if (action === 'clear') return service.clear(scope)
    if (action === 'cancel') return service.cancel(payload?.requestId, owner)
    if (action === 'run') {
      const input = { ...(payload || {}), platformToken: ctx.token }
      return service.run(scope, input, owner, event => {
        const win = windows.get(eventSenderForOwner(owner))
        if (win && !win.isDestroyed()) {
          try { win.webContents.send('dlc:assistant-progress', { ...event, requestId: input.requestId }) } catch { /* window closed */ }
        }
      })
    }
    throw new Error('不支持的助手操作')
  }
  function eventSenderForOwner(owner) { return [...windows.values()].find(win => win.webContents.id === owner)?.webContents }

  async function uploadAnswerArtifact(ctx, payload) {
    const title = typeof payload?.title === 'string' ? payload.title.trim().slice(0, 200) : ''
    const filename = safeFilename(payload?.filename, 'answer.md')
    const content = payload?.content
    if (!title || typeof content !== 'string' || !content.trim() || Buffer.byteLength(content, 'utf8') > 2 * 1024 * 1024 ||
        !filename.toLowerCase().endsWith('.md')) throw new Error('回答附件内容或文件名无效')
    const form = new FormData()
    form.set('title', title)
    form.append('file', new Blob([content], { type: 'text/markdown;charset=utf-8' }), filename)
    let response
    try {
      response = await fetch(`${serviceUrl.replace(/\/+$/, '')}/v1/study/artifacts`, {
        method: 'POST', headers: { Accept: 'application/json', Authorization: `Bearer ${ctx.token}` }, body: form
      })
    } catch { throw Object.assign(new Error('同步服务暂时不可用，请稍后重试'), { code: 'DLC_UNAVAILABLE' }) }
    let raw
    try { raw = await response.text() } catch { throw new Error('回答附件上传失败，请稍后重试') }
    let parsed = null
    try { parsed = JSON.parse(raw) } catch { parsed = null }
    if (!response.ok || !parsed?.id) {
      const failure = parsed?.error
      const error = new Error(failure?.message || '回答附件上传失败，请稍后重试')
      if (failure?.code) error.code = failure.code
      error.status = response.status
      throw error
    }
    return parsed
  }

  async function saveArtifact(ctx, artifactId, filename) {
    if (!ARTIFACT_ID.test(String(artifactId || ''))) throw new Error('附件标识无效')
    const safe = safeFilename(filename, 'attachment.bin')
    let response
    try {
      response = await fetch(`${serviceUrl.replace(/\/+$/, '')}/v1/study/artifacts/${artifactId}`, {
        method: 'GET', headers: { Authorization: `Bearer ${ctx.token}` }
      })
    } catch { throw Object.assign(new Error('同步服务暂时不可用，请稍后重试'), { code: 'DLC_UNAVAILABLE' }) }
    if (!response.ok) {
      let parsed = null
      try { parsed = JSON.parse(await response.text()) } catch { parsed = null }
      const error = new Error(parsed?.error?.message || '附件下载失败，请稍后重试')
      if (parsed?.error?.code) error.code = parsed.error.code
      error.status = response.status
      throw error
    }
    let data
    try { data = Buffer.from(await response.arrayBuffer()) } catch { throw new Error('附件下载失败，请稍后重试') }
    if (data.length > 32 * 1024 * 1024) throw new Error('附件超过本机下载上限')
    const result = await dialog.showSaveDialog(mainWindow(), { title: '保存回答附件', defaultPath: safe })
    if (result.canceled || !result.filePath) return { saved: false }
    try { fsImpl.writeFileSync(result.filePath, data) } catch { throw new Error('附件保存失败，请选择有权限的目录') }
    return { saved: true }
  }

  function senderGuard(handler) {
    return async (event, ...args) => {
      try {
        fromMainWindow(event)
        return success(await handler(...args))
      } catch (error) { return safeError(error) }
    }
  }
  function hostGuard(handler) {
    return async (event, ...args) => {
      try {
        const ctx = fromDlcWindow(event)
        return success(await handler(ctx, ...args))
      } catch (error) { return safeError(error) }
    }
  }

  function ctxFromMain(args, token, userId, nickName) {
    const context = contextFor(token, userId, nickName)
    return { ...context, userId: context.userId }
  }

  ipcMain.handle('dlc:list', senderGuard(async context => {
    const ctx = ctxFromMain(context, context?.token, context?.userId, context?.nickName)
    return manager.list(ctx.token)
  }))
  ipcMain.handle('dlc:install', senderGuard(async (context, id) => {
    const ctx = ctxFromMain(context, context?.token, context?.userId, context?.nickName)
    const result = await manager.install(ctx.token, id)
    closeDlcWindow(id)
    return result
  }))
  ipcMain.handle('dlc:enable', senderGuard(async id => manager.enable(id)))
  ipcMain.handle('dlc:disable', senderGuard(async id => { const result = manager.disable(id); closeDlcWindow(id); return result }))
  ipcMain.handle('dlc:uninstall', senderGuard(async id => { const result = manager.uninstall(id); closeDlcWindow(id); return result }))
  ipcMain.handle('dlc:open', senderGuard(async (context, id) => {
    const ctx = ctxFromMain(context, context?.token, context?.userId, context?.nickName)
    return openWindow(id, ctx)
  }))
  ipcMain.handle('dlc:closeAll', senderGuard(async () => { closeAll(); return { closed: true } }))

  ipcMain.handle('dlc:host-context', hostGuard(async ctx => ({
    userId: ctx.userId, nickName: ctx.nickName, packageId: ctx.packageId, packageVersion: ctx.packageVersion
  })))
  ipcMain.handle('dlc:host-sync', hostGuard(async (ctx, args) => {
    const method = String(args?.method || '').toUpperCase()
    const path = args?.path
    if (!isAllowedSyncRequest(method, path)) throw Object.assign(new Error('不支持的同步请求路径或方法'), { code: 'INVALID_INPUT', status: 400 })
    return syncFetch(ctx, method, path, args?.body)
  }))
  ipcMain.handle('dlc:host-assistant', hostGuard(async (ctx, args) => {
    const action = args?.action
    if (!['config', 'save', 'clear', 'run', 'cancel'].includes(action)) throw new Error('不支持的助手操作')
    return assistantCall(ctx, action, args?.payload)
  }))
  ipcMain.handle('dlc:host-upload-artifact', hostGuard(async (ctx, payload) => uploadAnswerArtifact(ctx, payload)))
  ipcMain.handle('dlc:host-save-artifact', hostGuard(async (ctx, args) => saveArtifact(ctx, args?.artifactId, args?.filename)))
  ipcMain.handle('dlc:host-open-external', hostGuard(async (_ctx, args) => {
    if (!isSafeExternalHttpUrl(args?.url)) throw new Error('仅允许打开真实的网页链接')
    await shell.openExternal(args.url)
    return { opened: true }
  }))
  ipcMain.handle('dlc:host-open-resource', hostGuard(async (_ctx, resource) => {
    if (!resource || typeof resource !== 'object' || !['file', 'ebook', 'bookmark'].includes(resource.type) ||
        typeof resource.id !== 'string' || !resource.id || typeof resource.label !== 'string' ||
        resource.label.length > 300 || JSON.stringify(resource).length > 128 * 1024) {
      throw new Error('平台资料节点无效，无法打开')
    }
    const win = mainWindow()
    if (!win || win.isDestroyed()) throw new Error('PezMax 主窗口不可用，无法打开资料')
    win.webContents.send('dlc:open-resource', resource)
    if (win.isMinimized()) win.restore()
    win.show()
    win.focus()
    return { opened: true }
  }))

  return { manager, closeAll, dispose() { if (!closed) { closed = true; closeAll() } } }
}
