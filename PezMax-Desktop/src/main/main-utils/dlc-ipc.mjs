import fs from 'node:fs'
import { createHash } from 'node:crypto'
import { join } from 'node:path'
import { createDlcService } from './dlc-service.mjs'
import { assistantScope } from './assistant-ipc.mjs'

const DLC_SCHEME = 'pezmax-dlc'
const ARTIFACT_ID = /^art_[0-9a-f]{16,64}$/
const GENERATED_DOCUMENT = {
  docx: { ext: '.docx', mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', zip: true },
  pptx: { ext: '.pptx', mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation', zip: true },
  xlsx: { ext: '.xlsx', mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', zip: true },
  md: { ext: '.md', mime: 'text/markdown', zip: false }
}
const MAX_GENERATED_DOCUMENTS = 3
const MAX_GENERATED_DOCUMENT_BYTES = 4 * 1024 * 1024
const SYNC_ID = '[A-Za-z0-9._:-]{1,128}'
const SYNC_PATHS = [
  ['GET', new RegExp('^/v1/study/memory$')],
  ['GET', new RegExp('^/v1/study/memory/context$')],
  ['GET', new RegExp('^/v1/study/sessions$')],
  ['GET', new RegExp(`^/v1/study/sessions/${SYNC_ID}$`)],
  ['POST', new RegExp('^/v1/study/sessions$')],
  ['POST', new RegExp(`^/v1/study/sessions/${SYNC_ID}/turns$`)],
  ['POST', new RegExp(`^/v1/study/sessions/${SYNC_ID}/turns/${SYNC_ID}/(start|finish|stop)$`)],
  ['POST', new RegExp(`^/v1/study/sessions/${SYNC_ID}/turns/${SYNC_ID}/rewrite$`)],
  ['POST', new RegExp(`^/v1/study/sessions/${SYNC_ID}/takeover$`)],
  ['PATCH', new RegExp(`^/v1/study/sessions/${SYNC_ID}$`)],
  ['DELETE', new RegExp(`^/v1/study/sessions/${SYNC_ID}$`)],
  ['PUT', new RegExp('^/v1/study/sessions/order$')],
  ['POST', new RegExp('^/v1/study/memory/remember$')],
  ['PUT', new RegExp('^/v1/study/memory$')],
  ['PUT', new RegExp('^/v1/study/memory/enabled$')],
  ['PUT', new RegExp('^/v1/study/memory/markdown$')]
]

function safeError(error) {
  let code = typeof error?.code === 'string' ? error.code.slice(0, 80) : ''
  let message = typeof error?.message === 'string' ? error.message : '操作失败，请稍后重试'
  // Only short fixed Chinese messages from this module or the sync service
  // may cross IPC. Never echo filesystem paths, bearer text or upstream bodies.
  if (!/^(请|DLC|同步|当前|仅|不支持|助手|模型|API Key|请求|已停止|无法|附件|接口|平台|文档|搜索|资源|本地|修|回|附|记忆|身份|服务|用户)/.test(message) ||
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
    !'"\'<>|?*:'.includes(char)).join('').trim().slice(0, 180)
  if (!value || value === '.' || value === '..') return fallback
  return value
}

export function registerDlcIpc({
  ipcMain, app, protocol, dialog, shell, clipboard, fsImpl = fs,
  getMainWindow, getAssistantService, catalogBaseUrl,
  serviceUrl, trustKeys, allowInsecureHttp
}) {
  const manager = createDlcService({
    rootDir: join(app.getPath('userData'), 'dlc'),
    hostVersion: app.getVersion(), serviceUrl, trustKeys, allowInsecureHttp
  })
  let closed = false

  function mainWindow() { return getMainWindow?.() || null }
  function fromMainWindow(event) {
    const win = mainWindow()
    if (!win || win.isDestroyed() || event.sender !== win.webContents || event.senderFrame !== win.webContents.mainFrame) {
      throw Object.assign(new Error('请从 PezMax 主窗口使用 DLC 中心'), { code: 'DLC_AUTH_REQUIRED' })
    }
    return win
  }
  function contextFor(token, userId, nickName, owner) {
    const tokenText = typeof token === 'string' ? token : ''
    if (!tokenText || tokenText.length > 8192 || /[\r\n\x00]/.test(tokenText)) {
      throw Object.assign(new Error('请先登录再使用 DLC 中心'), { code: 'DLC_AUTH_REQUIRED' })
    }
    return {
      token: tokenText, userId: String(userId ?? '').slice(0, 160),
      nickName: String(nickName ?? '').slice(0, 120), owner
    }
  }
  function slotPackage(id) {
    if (typeof id !== 'string' || id.length > 80) throw Object.assign(new Error('DLC 内容包无效'), { code: 'DLC_PACKAGE_INVALID' })
    const record = manager.installedRecords().find(item => item.id === id && item.enabled && item.slot === 'assistant.workspace')
    if (!record) throw Object.assign(new Error('DLC 内容包尚未安装或未启用'), { code: 'DLC_NOT_INSTALLED' })
    return record
  }

  // Embedded DLC pages are served from the installed enabled package. The
  // sandboxed iframe has no preload/Electron API; all IO goes through RPC below.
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
            "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'"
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

    async function stageGeneratedDocuments(ctx, result) {
      if (!result || typeof result !== 'object' || !Array.isArray(result.documents)) return result
      const candidates = result.documents.slice(0, MAX_GENERATED_DOCUMENTS)
      delete result.documents
      const staged = []
      for (const raw of candidates) {
        const base = raw && typeof raw === 'object' ? raw : {}
        const format = typeof base.format === 'string' ? base.format : ''
        const rule = GENERATED_DOCUMENT[format]
        const fail = (message) => {
          staged.push({
            id: typeof base.id === 'string' ? base.id.slice(0, 40) : '', skill: 'academic-documents',
            theme: 'academic-clear', format, title: typeof base.title === 'string' ? base.title.slice(0, 200) : '',
            filename: typeof base.filename === 'string' ? safeFilename(base.filename, '') : '',
            size: Number.isSafeInteger(base.size) ? base.size : 0, ...(typeof base.sha256 === 'string' ? { sha256: base.sha256.slice(0, 64) } : {}),
            ...(rule ? { mediaType: rule.mime } : {}), error: message
          })
        }
        if (!rule) { fail('文档格式不受固定 skill 支持'); continue }
        const filename = safeFilename(base.filename, '')
        if (typeof base.id !== 'string' || !/^doc_[0-9a-f]{20}$/.test(base.id) ||
            typeof base.title !== 'string' || !base.title.trim() || base.title.length > 200 ||
            typeof base.filename !== 'string' || !base.filename || filename !== base.filename ||
            !filename.toLowerCase().endsWith(rule.ext) || filename.length > 180 ||
            base.skill !== 'academic-documents' || base.theme !== 'academic-clear' ||
            base.mediaType !== rule.mime || !Number.isSafeInteger(base.size) || base.size < 64 || base.size > MAX_GENERATED_DOCUMENT_BYTES ||
            typeof base.sha256 !== 'string' || !/^[0-9a-f]{64}$/.test(base.sha256) ||
            typeof base.base64 !== 'string' || base.base64.length < 80 || base.base64.length > Math.ceil(MAX_GENERATED_DOCUMENT_BYTES / 3) * 4 + 4 ||
            !/^[A-Za-z0-9+/]+={0,2}$/.test(base.base64)) {
          fail('生成的文档元数据无效，未保存'); continue
        }
        let data
        try { data = Buffer.from(base.base64, 'base64') } catch { data = null }
        if (!data || data.length !== base.size || createHash('sha256').update(data).digest('hex') !== base.sha256 ||
            (rule.zip ? !(data[0] === 0x50 && data[1] === 0x4b && data[2] === 0x03 && data[3] === 0x04) : data.includes(0))) {
          fail('生成的文档内容校验失败，未保存'); continue
        }
        try {
          const form = new FormData()
          form.set('title', base.title)
          form.append('file', new Blob([data], { type: rule.mime }), filename)
          let response
          try {
            response = await fetch(`${serviceUrl.replace(/\/+$/, '')}/v1/study/artifacts`, {
              method: 'POST', headers: { Accept: 'application/json', Authorization: `Bearer ${ctx.token}` }, body: form
            })
          } catch { throw new Error('unavailable') }
          let parsed = null
          try { parsed = JSON.parse(await response.text()) } catch { parsed = null }
          if (!response.ok || !ARTIFACT_ID.test(String(parsed?.id || ''))) throw new Error('failed')
          staged.push({
            id: base.id, skill: base.skill, theme: base.theme, format, title: base.title, filename,
            size: base.size, sha256: base.sha256, mediaType: rule.mime, attachmentId: parsed.id
          })
        } catch {
          fail('文档已生成，但本机暂存同步失败，请稍后重试')
        }
      }
      result.documents = staged
      return result
    }
    async function assistantCall(ctx, action, payload) {
    const service = getAssistantService?.()
    if (!service) throw new Error('助手模块尚未就绪，请稍后重试')
    const scope = assistantScope({ server: catalogBaseUrl, userId: ctx.userId })
    const owner = ctx.owner
    if (action === 'config') return service.publicConfig(scope)
    if (action === 'save') return service.save(scope, payload)
    if (action === 'clear') return service.clear(scope)
    if (action === 'cancel') return service.cancel(payload?.requestId, owner)
    if (action === 'knowledge') return knowledgeCall(service, scope, payload, owner)
      if (action === 'run') {
        const input = { ...(payload || {}), platformToken: ctx.token }
        const result = await service.run(scope, input, owner, event => {
          const win = mainWindow()
          if (win && !win.isDestroyed()) {
            try { win.webContents.send('dlc:assistant-progress', { ...event, requestId: input.requestId }) } catch { /* window closed */ }
          }
        })
        return stageGeneratedDocuments(ctx, result)
      }
    throw new Error('不支持的助手操作')
  }
  function forwardProgress(event, requestId) {
    const win = mainWindow()
    if (!win || win.isDestroyed()) return
    try { win.webContents.send('dlc:assistant-progress', { ...event, requestId }) } catch { /* window closed */ }
  }
  function knowledgeCall(service, scope, payload, owner) {
    if (!service.runLocalRag || !payload || typeof payload !== 'object') throw new Error('不支持的本机资料操作')
    if (typeof payload.requestId !== 'string' || !/^[a-zA-Z0-9_-]{1,100}$/.test(payload.requestId)) {
      throw new Error('请求标识无效')
    }
    const input = payload
    return service.runLocalRag(scope, input, owner, event => {
      forwardProgress({ ...event, requestId: input.requestId }, input.requestId)
    })
  }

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
    if (!ARTIFACT_ID.test(String(artifactId || ''))) throw Object.assign(new Error('附件标识无效'), { code: 'INVALID_INPUT' })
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
      const result = await dialog.showSaveDialog(mainWindow(), { title: '保存生成文档', defaultPath: safe })
    if (result.canceled || !result.filePath) return { saved: false }
    try { fsImpl.writeFileSync(result.filePath, data) } catch { throw new Error('附件保存失败，请选择有权限的目录') }
    return { saved: true }
  }

  function senderGuard(handler) {
    return async (event, ...args) => {
      try {
        const win = fromMainWindow(event)
        return success(await handler(win, ...args))
      } catch (error) { return safeError(error) }
    }
  }

  function ctxFromMain(context, owner) {
    return contextFor(context?.token, context?.userId, context?.nickName, owner)
  }

  ipcMain.handle('dlc:list', senderGuard(async (_win, context) => {
    const ctx = ctxFromMain(context, _win.webContents.id)
    return manager.list(ctx.token)
  }))
  ipcMain.handle('dlc:install', senderGuard(async (_win, context, id) => {
    const ctx = ctxFromMain(context, _win.webContents.id)
    const result = await manager.install(ctx.token, id)
    return { ...result, slotReady: result.package?.slot === 'assistant.workspace' && result.package?.enabled === true }
  }))
  ipcMain.handle('dlc:enable', senderGuard(async (_win, id) => manager.enable(id)))
  ipcMain.handle('dlc:disable', senderGuard(async (_win, id) => manager.disable(id)))
  ipcMain.handle('dlc:uninstall', senderGuard(async (_win, id) => manager.uninstall(id)))
  ipcMain.handle('dlc:open', senderGuard(async (win, context, id) => {
    const ctx = ctxFromMain(context, win.webContents.id)
    const record = slotPackage(id || 'study-assistant')
    // This validates login context plus installed/enabled slot, but does not
    // create a window. HomeWorkspace mounts the embedded iframe on this result.
    void ctx
    return { opened: true, embedded: true, package: { id: record.id, version: record.version, slot: record.slot } }
  }))
  ipcMain.handle('dlc:closeAll', senderGuard(async () => ({ closed: true })))
  ipcMain.handle('dlc:installed', senderGuard(async () => manager.installedRecords()))

  ipcMain.handle('dlc:bridge', async (event, request) => {
    try {
      const win = fromMainWindow(event)
      const ctx = contextFor(request?.context?.token, request?.context?.userId, request?.context?.nickName, win.webContents.id)
      const packageId = request?.packageId
      const record = slotPackage(packageId)
      const args = request?.args
      switch (request?.method) {
        case 'context':
          return success({
            userId: ctx.userId, nickName: ctx.nickName,
            packageId: record.id, packageVersion: record.version
          })
        case 'sync':
          return success(await syncFetch(ctx, String(args?.method || '').toUpperCase(), args?.path, args?.body))
        case 'assistant': {
          if (!['config', 'save', 'clear', 'run', 'cancel', 'knowledge'].includes(args?.action)) throw new Error('不支持的助手操作')
          return success(await assistantCall(ctx, args.action, args?.payload))
        }
        case 'knowledge': {
          if (!['list', 'import', 'delete', 'search', 'ask'].includes(args?.action)) throw new Error('不支持的本机资料操作')
          const service = getAssistantService?.()
          if (!service) throw new Error('助手模块尚未就绪，请稍后重试')
          const scope = assistantScope({ server: catalogBaseUrl, userId: ctx.userId })
          return success(await knowledgeCall(service, scope, { ...(args?.payload || {}), action: args.action }, ctx.owner))
        }
        case 'uploadAnswerArtifact':
          return success(await uploadAnswerArtifact(ctx, args))
        case 'saveArtifact':
          return success(await saveArtifact(ctx, args?.artifactId, args?.filename))
        case 'openExternal':
          if (!isSafeExternalHttpUrl(args?.url)) throw new Error('仅允许打开真实的网页链接')
          await shell.openExternal(args.url)
          return success({ opened: true })
        case 'openResource': {
          const resource = args
          if (!resource || typeof resource !== 'object' || !['file', 'ebook', 'bookmark'].includes(resource.type) ||
              typeof resource.id !== 'string' || !resource.id || typeof resource.label !== 'string' ||
              resource.label.length > 300 || JSON.stringify(resource).length > 128 * 1024) {
            throw new Error('平台资料节点无效，无法打开')
          }
          win.webContents.send('dlc:open-resource', resource)
          if (win.isMinimized()) win.restore()
          win.show()
          win.focus()
          return success({ opened: true })
        }
        case 'copyText': {
          const text = args?.text
          if (typeof text !== 'string' || !text || Buffer.byteLength(text, 'utf8') > 1024 * 1024) throw new Error('无法复制空内容或超大文本')
          if (!clipboard || typeof clipboard.writeText !== 'function') throw new Error('无法访问本机剪贴板')
          clipboard.writeText(text)
          return success({ copied: true })
        }
        case 'saveSession': {
          const content = args?.content
          if (typeof content !== 'string' || !content.trim() || Buffer.byteLength(content, 'utf8') > 8 * 1024 * 1024) {
            throw new Error('无法保存空会话或超大内容')
          }
          if (args?.title !== undefined && (typeof args.title !== 'string' || args.title.length > 300)) throw new Error('无法保存：会话标题无效')
          let filename = safeFilename(args?.filename, 'session.md')
          if (!/\.md$/i.test(filename)) filename += '.md'
          const win = mainWindow()
          if (!win) throw new Error('无法保存会话：主窗口不可用')
          const result = await dialog.showSaveDialog(win, {
            title: '保存会话',
            defaultPath: filename,
            filters: [{ name: 'Markdown', extensions: ['md'] }]
          })
          if (result.canceled || !result.filePath) return success({ saved: false })
          try {
            fsImpl.writeFileSync(result.filePath, content, 'utf8')
          } catch {
            throw new Error('无法写入所选位置，请选择有权限的文件夹后重试')
          }
          return success({ saved: true })
        }
        default:
          throw Object.assign(new Error('DLC 宿主桥操作无效'), { code: 'INVALID_INPUT', status: 400 })
      }
    } catch (error) { return safeError(error) }
  })

  return { manager, closeAll() {}, dispose() { closed = true } }
}
