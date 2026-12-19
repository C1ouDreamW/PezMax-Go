<template>
  <div class="study-app">
    <aside class="sidebar">
      <div class="brand"><span class="brand-mark">L</span><div><b>Librarian</b><small>PezMax DLC</small></div></div>
      <button class="new-chat" @click="newSession">＋ 新会话</button>
      <div class="side-label">会话</div>
      <div class="session-list">
        <button v-for="item in sessions" :key="item.id" :class="['session-item', { active: current?.id === item.id }]" @click="selectSession(item.id)">
          <span class="session-title">{{ item.title }}</span>
          <small>{{ sessionState(item) }} · {{ formatSync(item.updatedAt) }}</small>
        </button>
        <p v-if="!sessions.length" class="side-empty">还没有会话，发第一条要求就会创建。</p>
      </div>
      <div class="side-account"><span>{{ user.nickName || user.userId || '本次登录' }}</span><small>{{ deviceId ? '本机执行设备' : '' }}</small></div>
    </aside>

    <main class="main">
      <header class="topbar">
        <div><h1>{{ current?.title || '新的学习会话' }}</h1><p>只在发起设备上用本机模型执行 · 最后同步 {{ lastSync || '尚未同步' }}</p></div>
        <div class="top-actions">
          <button @click="refreshAll">刷新</button>
          <button @click="openMemory">记忆</button>
          <button :class="{ warn: !modelConfig.hasApiKey }" @click="openModel">模型设置</button>
        </div>
      </header>

      <div v-if="error" class="alert"><span>{{ error }}</span><button @click="error = ''">关闭</button></div>
      <div v-if="notice" class="notice">{{ notice }}</div>

      <section ref="messagesEl" class="messages">
        <div v-if="!current" class="empty">
          <div class="empty-mark">✦</div>
          <h2>让 Librarian 从你的要求开始</h2>
          <p>可以问试卷结构、复习计划或解释一个概念。发送后，回合会同步到你的账号；只有本机设备执行模型调用。</p>
          <button class="primary" @click="newSession">新建会话</button>
        </div>
        <div v-else-if="!current.messages.length" class="empty">
          <div class="empty-mark">✦</div>
          <h2>这个会话还没有消息</h2>
          <p>在下方写下要求。想修改时直接补充；如果另一台设备正在执行，新要求会先排队。</p>
        </div>
        <template v-else>
          <article v-for="message in current.messages" :key="message.id" :class="['message', message.role]">
            <div class="avatar">{{ message.role === 'user' ? '你' : '助' }}</div>
            <div class="bubble">
              <div class="message-meta">{{ message.role === 'user' ? '你 · 发起设备要求' : 'Librarian' }}<span v-if="message.turnId === activeTurn?.id"> · 当前回合</span></div>
              <pre class="message-text">{{ message.text }}</pre>
              <div v-if="message.sources?.length" class="sources">
                <b>Sources</b>
                <template v-for="source in message.sources" :key="source.id">
                  <a v-if="source.kind === 'web' && source.href" :href="source.href" @click.prevent="openSource(source, message.turnId)">{{ source.title }} ↗</a>
                  <button v-else-if="source.kind === 'catalog_file' || source.kind === 'catalog_ebook'" class="source-button" :disabled="!sourceNode(message.turnId, source)" @click="openSource(source, message.turnId)">
                    {{ source.title }} <small>{{ sourceNode(message.turnId, source) ? '平台资料' : '本页无法解析平台节点' }}</small>
                  </button>
                  <span v-else class="source-static">{{ source.title }} <small>知识库来源</small></span>
                </template>
              </div>
              <div v-if="message.attachments?.length" class="attachments">
                <button v-for="attachment in message.attachments" :key="attachment.id" @click="saveAttachment(attachment)">
                  保存 {{ attachment.filename }} · {{ formatBytes(attachment.size) }}
                </button>
              </div>
            </div>
          </article>
        </template>
      </section>

      <footer class="composer">
        <div v-if="runningLocal || statusText" class="status"><span class="spinner"></span>{{ statusText || '正在本机生成…' }}</div>
        <textarea v-model="draft" :disabled="sending" :maxlength="2000" rows="2" placeholder="写下你的学习要求，Enter 发送，Shift+Enter 换行…" @keydown="handleKey"></textarea>
        <div class="composer-row">
          <small>记忆{{ memory?.enabled ? '已开启' : '已休眠' }} · 本版仅手动管理记忆</small>
          <div>
            <button v-if="canStop" class="danger" @click="stopTurn">停止当前回合</button>
            <button class="primary" :disabled="!draft.trim() || sending" @click="submit">发送</button>
          </div>
        </div>
      </footer>
    </main>

    <!-- model settings -->
    <div v-if="modelOpen" class="modal-mask" @click.self="modelOpen = false">
      <div class="modal">
        <h2>本机模型设置</h2>
        <p class="modal-note">API Key 只保存在本机的加密槽或本次内存中，不会进入 DLC、同步服务或云端 JSON；发送内容时只由本机 Agent 直连你填写的模型地址。</p>
        <label>接口地址<input v-model="modelForm.baseUrl" placeholder="https://服务商域名/v1" autocomplete="off" /></label>
        <label>模型 ID<input v-model="modelForm.model" placeholder="支持工具调用的模型 ID" autocomplete="off" /></label>
        <label>API Key<input v-model="modelForm.apiKey" type="password" :placeholder="modelConfig.hasApiKey ? '已配置 · 留空保留' : '输入你的 API Key'" autocomplete="new-password" /></label>
        <label class="check"><input v-model="modelForm.remember" type="checkbox" :disabled="!modelConfig.canRemember" /> 加密保存在本机（当前登录会话之外的持久模型槽）</label>
        <p v-if="!modelConfig.canRemember" class="hint">当前系统不支持安全加密保存，密钥仅在本机内存会话中使用。</p>
        <p v-if="modelMessage" class="modal-message">{{ modelMessage }}</p>
        <p v-if="modelError" class="modal-error">{{ modelError }}</p>
        <div class="modal-actions">
          <button @click="modelOpen = false">关闭</button>
          <button v-if="modelConfig.hasApiKey" class="danger" @click="forgetModelKey">移除本机 Key</button>
          <button class="primary" :disabled="modelBusy" @click="saveModel(false)">{{ modelBusy ? '保存中…' : '保存' }}</button>
          <button :disabled="modelBusy" @click="saveModel(true)">保存并测试连接</button>
        </div>
      </div>
    </div>

    <!-- memory -->
    <div v-if="memoryOpen" class="modal-mask" @click.self="memoryOpen = false">
      <div class="modal wide">
        <h2>学习记忆</h2>
        <p class="modal-note">关闭后会休眠：已有记录保留，但不会注入本机回答，也不会自动更新；仍可在这里手动纠正或清空。重新开启即恢复。此版不执行自动 remember。</p>
        <div class="memory-switch">
          <label><input type="checkbox" :checked="!!memory?.enabled" :disabled="memoryBusy" @change="toggleMemory" /> 记忆启用</label>
          <span>{{ memory ? `修订 ${memory.revision} · ${memory.enabled ? '已开启' : '已休眠'}` : '未读取' }}</span>
        </div>
        <p class="modal-note">直接编辑结构化 JSON。服务端严格校验未知字段、课程状态、补考尝试和带时区的考试时间；保存使用当前修订号，冲突时不会覆盖。</p>
        <textarea v-model="memoryText" class="memory-editor" spellcheck="false" rows="17"></textarea>
        <p v-if="memoryMessage" class="modal-message">{{ memoryMessage }}</p>
        <p v-if="memoryError" class="modal-error">{{ memoryError }}</p>
        <div class="modal-actions">
          <button @click="reloadMemory">重新读取</button>
          <button class="primary" :disabled="memoryBusy" @click="saveMemory">{{ memoryBusy ? '保存中…' : '保存手动修改' }}</button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  buildHistory, buildQuestion, extractMemoryContext, formatBytes, formatError, indexTurnResources,
  isPlainObject, isTransientTurnConflict, loadOrCreateDeviceId, makeRequestId, memoryContextPath,
  memoryEditorText, memoryEnabledPath, memoryPath, normalizeSources, normalizeAssistantResult,
  resolveSourceNode, sessionPath, sessionsPath, sliceChars, turnsPath, turnActionPath,
  validateMemoryJson
} from './lib/core.mjs'
import { callAssistant, callHostMethod, callSync, requireHost, subscribeProgress } from './lib/host.mjs'

const host = requireHost()
const deviceId = loadOrCreateDeviceId(globalThis.localStorage)
const user = reactive({ userId: '', nickName: '' })
const sessions = ref([])
const current = ref(null)
const draft = ref('')
const sending = ref(false)
const runningLocal = ref(false)
const statusText = ref('')
const lastSync = ref('')
const error = ref('')
const notice = ref('')
const messagesEl = ref(null)
const activeTurn = computed(() => {
  if (!current.value?.activeTurnId) return null
  return current.value.turns.find(turn => turn.id === current.value.activeTurnId) || null
})
const canStop = computed(() => activeTurn.value && ['ready', 'running'].includes(activeTurn.value.state))
const modelConfig = reactive({ baseUrl: '', model: '', hasApiKey: false, remember: false, canRemember: false })
const modelForm = reactive({ baseUrl: '', model: '', apiKey: '', remember: false })
const modelOpen = ref(false), modelBusy = ref(false), modelMessage = ref(''), modelError = ref('')
const memory = ref(null), memoryText = ref(''), memoryOpen = ref(false), memoryBusy = ref(false)
const memoryMessage = ref(''), memoryError = ref('')
const resourceCache = new Map()
const cancelledTurns = new Set()
let executingTurnId = ''
let executingRequestId = ''
let orphanCount = 0
let disposed = false
let pollTimer = null
let stopProgress = () => {}

function formatSync(value) {
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? '' : date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}
function sessionState(item) {
  return item.activeTurn?.state === 'running' ? '执行中' : item.activeTurn?.state === 'ready' ? '待执行' : '空闲'
}
function sourceNode(turnId, source) {
  return resolveSourceNode(resourceCache.get(turnId), source)
}
function scrollDown() {
  void nextTick(() => { if (messagesEl.value) messagesEl.value.scrollTop = messagesEl.value.scrollHeight })
}
function handleKey(event) {
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) { event.preventDefault(); void submit() }
}

async function refreshModel() {
  try {
    const config = await callAssistant(host, 'config', undefined)
    Object.assign(modelConfig, config || {})
  } catch (err) { modelError.value = formatError(err, '无法读取模型设置') }
}
async function openModel() {
  await refreshModel()
  modelForm.baseUrl = modelConfig.baseUrl || ''
  modelForm.model = modelConfig.model || ''
  modelForm.apiKey = ''
  modelForm.remember = !!modelConfig.remember
  modelMessage.value = ''; modelError.value = ''
  modelOpen.value = true
}
async function saveModel(testConnection) {
  if (modelBusy.value) return
  modelBusy.value = true; modelMessage.value = ''; modelError.value = ''
  try {
    const saved = await callAssistant(host, 'save', { ...modelForm })
    Object.assign(modelConfig, saved || {})
    modelForm.apiKey = ''
    if (testConnection) {
      await callAssistant(host, 'run', { requestId: makeRequestId(), test: true })
      modelMessage.value = '设置已保存，本机连接测试通过。'
    } else {
      modelMessage.value = '设置已保存。'
    }
  } catch (err) { modelError.value = formatError(err, '模型设置保存失败') }
  finally { modelBusy.value = false }
}
async function forgetModelKey() {
  if (modelBusy.value) return
  modelBusy.value = true; modelError.value = ''; modelMessage.value = ''
  try {
    Object.assign(modelConfig, await callAssistant(host, 'clear', undefined) || {})
    modelForm.apiKey = ''; modelForm.remember = false
    modelMessage.value = '本机保存的模型 Key 已移除。'
  } catch (err) { modelError.value = formatError(err, '移除模型 Key 失败') }
  finally { modelBusy.value = false }
}

async function refreshMemoryDoc() {
  memory.value = await callSync(host, 'GET', memoryPath())
  memoryText.value = memoryEditorText(memory.value)
}
async function openMemory() {
  memoryMessage.value = ''; memoryError.value = ''; memoryOpen.value = true
  try { await refreshMemoryDoc() } catch (err) { memoryError.value = formatError(err, '读取记忆失败') }
}
async function reloadMemory() {
  memoryError.value = ''; memoryMessage.value = ''
  try { await refreshMemoryDoc() } catch (err) { memoryError.value = formatError(err, '读取记忆失败') }
}
async function toggleMemory(event) {
  if (!memory.value || memoryBusy.value) return
  memoryBusy.value = true; memoryError.value = ''; memoryMessage.value = ''
  try {
    memory.value = await callSync(host, 'PUT', memoryEnabledPath(), { enabled: !!event.target.checked, baseRevision: memory.value.revision })
    memoryMessage.value = memory.value.enabled ? '记忆已开启；下一轮回答会重新使用已保存的记录。' : '记忆已休眠；记录保留，本轮不会注入，自动更新被拒绝。'
  } catch (err) {
    event.target.checked = !!memory.value.enabled
    memoryError.value = formatError(err, '切换记忆失败')
  } finally { memoryBusy.value = false }
}
async function saveMemory() {
  if (memoryBusy.value || !memory.value) return
  const checked = validateMemoryJson(memoryText.value)
  if (!checked.ok) { memoryError.value = checked.error; return }
  memoryBusy.value = true; memoryError.value = ''; memoryMessage.value = ''
  try {
    memory.value = await callSync(host, 'PUT', memoryPath(), { ...checked.value, baseRevision: memory.value.revision })
    memoryText.value = memoryEditorText(memory.value)
    memoryMessage.value = '记忆已保存。未开启的字段已校验，服务端重新生成了可读投影。'
  } catch (err) {
    memoryError.value = formatError(err, '保存记忆失败')
  } finally { memoryBusy.value = false }
}

async function refreshSessions() {
  const result = await callSync(host, 'GET', sessionsPath())
  sessions.value = Array.isArray(result?.sessions) ? result.sessions : []
}
async function refreshCurrent(silent = false) {
  if (!current.value) return
  const result = await callSync(host, 'GET', sessionPath(current.value.id))
  current.value = result
  lastSync.value = formatSync(result.updatedAt)
  if (!silent) scrollDown()
  await driveIfNeeded()
}
async function refreshAll() {
  error.value = ''
  try {
    await refreshSessions()
    if (current.value) await refreshCurrent()
    if (sessions.value.length && !current.value) await selectSession(sessions.value[0].id)
  } catch (err) { error.value = formatError(err, '刷新同步失败') }
}
async function selectSession(id) {
  error.value = ''
  try {
    current.value = await callSync(host, 'GET', sessionPath(id))
    lastSync.value = formatSync(current.value.updatedAt)
    scrollDown()
    await driveIfNeeded()
  } catch (err) { error.value = formatError(err, '选择会话失败') }
}
async function newSession() {
  if (sending.value) return
  error.value = ''
  try {
    const created = await callSync(host, 'POST', sessionsPath(), { title: '新的学习会话' })
    current.value = created; lastSync.value = formatSync(created.updatedAt)
    await refreshSessions()
    scrollDown()
  } catch (err) { error.value = formatError(err, '新建会话失败') }
}

async function finishTurn(sessionId, turn, state, text, sources, attachments) {
  try {
    await callSync(host, 'POST', turnActionPath(sessionId, turn.id, 'finish'), {
      deviceId, generation: turn.generation, state, ...(state === 'completed' ? { text, sources, attachments } : {})
    })
    if (current.value?.id === sessionId) await refreshCurrent()
    if (state === 'failed') error.value = '本机助手未能完成这次回答；已通知其他设备这个回合失败。'
  } catch (err) {
    if (!isTransientTurnConflict(err)) error.value = formatError(err, '回合状态提交失败')
    else if (current.value?.id === sessionId) await refreshCurrent(true).catch(() => {})
  }
}

async function executeTurn(sessionId, turn) {
  executingTurnId = turn.id; executingRequestId = turn.requestId
  runningLocal.value = true; statusText.value = '正在读取记忆并启动本机助手…'
  orphanCount = 0
  let started = false
  let memoryTextForPrompt = ''
  try {
    try {
      const context = await callSync(host, 'GET', memoryContextPath())
      memoryTextForPrompt = extractMemoryContext(context)
    } catch { memoryTextForPrompt = '' }
    if (memory.value) { /* the run always re-reads context; never inject disabled records */ }
    const userMessage = (current.value?.messages || []).find(message => message.id === turn.userMessageId)
    const sourceText = userMessage?.text || ''
    if (!sourceText.trim()) throw new Error('当前回合没有用户要求')
    const question = buildQuestion(sourceText, memoryTextForPrompt)
    const history = buildHistory(current.value.messages, turn)
    await callSync(host, 'POST', turnActionPath(sessionId, turn.id, 'start'), { deviceId, generation: turn.generation })
    started = true
    statusText.value = '正在本机生成回答…'
    const raw = await callAssistant(host, 'run', { requestId: turn.requestId, question, history })
    if (cancelledTurns.has(turn.id) || disposed) return
    const result = normalizeAssistantResult(raw)
    if (!result.content.trim()) throw new Error('本机模型没有返回文字回答')
    let attachments = []
    try {
      const artifact = await callHostMethod(host, 'uploadAnswerArtifact', {
        title: 'Librarian 回答 · ' + new Date().toLocaleString(),
        filename: `study-answer-${Date.now()}.md`, content: result.content
      })
      if (artifact?.id) attachments = [artifact.id]
    } catch { /* answer still syncs without an optional markdown artifact */ }
    if (cancelledTurns.has(turn.id) || disposed) return
    const indexed = indexTurnResources(result.sources, result.resources)
    resourceCache.set(turn.id, indexed)
    await finishTurn(sessionId, turn, 'completed', result.content, result.sources, attachments)
  } catch (err) {
    if (!cancelledTurns.has(turn.id) && !disposed) {
      if (isTransientTurnConflict(err)) {
        if (current.value?.id === sessionId) await refreshCurrent(true).catch(() => {})
      } else if (started) {
        await finishTurn(sessionId, turn, 'failed', '', [], [])
        error.value = formatError(err, '本机助手执行失败')
      } else {
        error.value = formatError(err, '无法开始本机执行')
      }
    }
  } finally {
    cancelledTurns.delete(turn.id)
    executingTurnId = ''; executingRequestId = ''
    runningLocal.value = false; statusText.value = ''
    if (!disposed && current.value?.id === sessionId) await refreshCurrent(true).catch(() => {})
  }
}

async function driveIfNeeded() {
  const session = current.value
  const turn = activeTurn.value
  if (!session || !turn || disposed) {
    if (!turn && !runningLocal.value) statusText.value = ''
    return
  }
  if (turn.originDeviceId !== deviceId) {
    statusText.value = turn.state === 'running' ? '另一台设备正在执行这个回合，等待其完成…' : '这个回合由另一台设备执行；若需立即接手可在该设备上使用接管。'
    orphanCount = 0
    return
  }
  if (turn.state === 'ready' && !executingTurnId) {
    void executeTurn(session.id, { ...turn })
    return
  }
  if (turn.state === 'queued') statusText.value = '上一个回合完成后，你的排队要求会自动开始。'
  if (turn.state === 'running' && !runningLocal.value) {
    orphanCount += 1
    statusText.value = '检测到已中断的本机回合，正在确认状态…'
    if (orphanCount >= 2) {
      orphanCount = 0
      await finishTurn(session.id, turn, 'failed', '', [], [])
    }
  }
  if (!turn || !['ready', 'running', 'queued'].includes(turn.state)) statusText.value = ''
}

async function submit() {
  const text = draft.value.trim()
  if (!text || sending.value) return
  if (!modelConfig.hasApiKey) { await openModel(); return }
  sending.value = true; error.value = ''; notice.value = ''
  try {
    if (!current.value) await newSession()
    if (!current.value) throw new Error('无法创建会话')
    await callSync(host, 'POST', turnsPath(current.value.id), { requestId: makeRequestId(), deviceId, text })
    draft.value = ''
    await refreshCurrent()
    await refreshSessions()
  } catch (err) { error.value = formatError(err, '发送请求失败') }
  finally { sending.value = false }
}
async function stopTurn() {
  const turn = activeTurn.value
  if (!turn || !current.value) return
  error.value = ''
  const ourRun = executingTurnId === turn.id
  if (ourRun) cancelledTurns.add(turn.id)
  try {
    await callSync(host, 'POST', turnActionPath(current.value.id, turn.id, 'stop'), { deviceId, generation: turn.generation })
    if (ourRun && executingRequestId) await callAssistant(host, 'cancel', { requestId: executingRequestId })
    await refreshCurrent()
  } catch (err) { error.value = formatError(err, '停止回合失败') }
}
async function openSource(source, turnId) {
  try {
    if (source.kind === 'web') await callHostMethod(host, 'openExternal', source.href)
    else if (source.kind === 'catalog_file' || source.kind === 'catalog_ebook') {
      const node = sourceNode(turnId, source)
      if (!node) throw new Error('当前会话后续页面不保存本机临时资源节点，只能显示为平台引用；请在产生该回答的设备上打开。')
      await callHostMethod(host, 'openResource', node)
    }
  } catch (err) { error.value = formatError(err, '无法打开来源') }
}
async function saveAttachment(attachment) {
  if (!attachment?.id) return
  error.value = ''
  try {
    const result = await callHostMethod(host, 'saveArtifact', attachment.id, attachment.filename)
    notice.value = result?.saved ? `已保存 ${attachment.filename}` : '已取消保存'
  } catch (err) { error.value = formatError(err, '保存附件失败') }
}

watch(() => current.value?.id, () => { orphanCount = 0 })

onMounted(async () => {
  stopProgress = subscribeProgress(host, event => {
    if (disposed || event?.requestId !== executingRequestId) return
    if (typeof event.status === 'string' && event.status.trim()) statusText.value = event.status
  })
  try {
    const ctx = await callHostMethod(host, 'context')
    user.userId = ctx?.userId || ''; user.nickName = ctx?.nickName || ''
  } catch { /* display fallback */ }
  await Promise.all([
    refreshModel(), refreshSessions(),
    callSync(host, 'GET', memoryPath()).then(doc => { memory.value = doc }).catch(() => {})
  ])
  if (sessions.value.length) await selectSession(sessions.value[0].id)
  pollTimer = setInterval(async () => {
    if (disposed) return
    try {
      await refreshSessions()
      if (current.value) await refreshCurrent(true)
      else if (sessions.value.length) await selectSession(sessions.value[0].id)
    } catch (err) { error.value = formatError(err, '同步暂时不可用，已保留当前页面') }
  }, 1400)
})

onBeforeUnmount(() => {
  disposed = true
  if (pollTimer) clearInterval(pollTimer)
  stopProgress()
  if (executingRequestId) void callAssistant(host, 'cancel', { requestId: executingRequestId }).catch(() => {})
})
</script>

<style>
:root { color-scheme: light; font-family: "Segoe UI", "Microsoft YaHei", system-ui, sans-serif; }
* { box-sizing: border-box; }
html, body, #app { height: 100%; margin: 0; }
body { background: #f3f6fb; color: #243142; }
button, textarea, input { font: inherit; }
button { cursor: pointer; border: 1px solid #d5deea; background: #fff; color: #304055; border-radius: 8px; padding: 7px 11px; }
button:hover:not(:disabled) { border-color: #7da4e8; color: #245fb8; }
button:disabled { opacity: .45; cursor: not-allowed; }
button.primary { background: #2f6fd0; border-color: #2f6fd0; color: #fff; }
button.primary:hover:not(:disabled) { background: #245fb8; color: #fff; }
button.danger { color: #b83a3a; border-color: #efc0c0; }
.study-app { display: grid; grid-template-columns: 268px minmax(0, 1fr); height: 100%; overflow: hidden; }
.sidebar { display: flex; flex-direction: column; padding: 22px 16px 14px; background: linear-gradient(160deg, #eef4ff 0%, #f7f9fc 70%); border-right: 1px solid #dbe5f1; min-height: 0; }
.brand { display: flex; align-items: center; gap: 11px; margin-bottom: 22px; }
.brand-mark { width: 40px; height: 40px; display: grid; place-items: center; background: #2f6fd0; color: white; border-radius: 12px; font-size: 20px; font-weight: 700; box-shadow: 0 5px 14px rgba(47,111,208,.25); }
.brand b { display: block; font-size: 17px; } .brand small { color: #7d8ba0; font-size: 11px; }
.new-chat { width: 100%; padding: 11px; background: #fff; border-color: #b8cceb; color: #245fb8; font-weight: 600; margin-bottom: 20px; }
.side-label { font-size: 11px; color: #8896ab; letter-spacing: .12em; margin: 0 4px 8px; text-transform: uppercase; }
.session-list { flex: 1; overflow-y: auto; min-height: 0; display: flex; flex-direction: column; gap: 5px; }
.session-item { text-align: left; border: 0; background: transparent; padding: 10px 11px; border-radius: 9px; display: grid; gap: 4px; }
.session-item.active { background: #e1edff; }
.session-title { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; font-size: 13px; font-weight: 600; }
.session-item small { color: #8795a8; font-size: 11px; }
.side-empty { font-size: 12px; color: #8896ab; padding: 10px 6px; line-height: 1.7; }
.side-account { border-top: 1px solid #dbe5f1; margin-top: 10px; padding: 13px 4px 0; display: grid; gap: 3px; font-size: 12px; }
.side-account small { color: #8795a8; }
.main { display: grid; grid-template-rows: auto auto auto minmax(0,1fr) auto; min-width: 0; min-height: 0; background: #fff; }
.topbar { display: flex; justify-content: space-between; align-items: center; gap: 18px; padding: 20px 26px 16px; border-bottom: 1px solid #e6edf5; }
.topbar h1 { margin: 0 0 5px; font-size: 19px; } .topbar p { margin: 0; font-size: 11px; color: #8795a8; }
.top-actions { display: flex; gap: 7px; } .top-actions button.warn { border-color: #e9c973; background: #fff9e9; color: #92680c; }
.alert { display: flex; align-items: center; justify-content: space-between; gap: 18px; padding: 9px 26px; background: #fff0f0; color: #aa2f2f; border-bottom: 1px solid #f3cfcf; font-size: 13px; }
.notice { padding: 8px 26px; background: #edf8f2; color: #2b6950; border-bottom: 1px solid #cce8d9; font-size: 12px; }
.messages { padding: 24px 30px 12px; overflow-y: auto; background: linear-gradient(180deg, #fbfcff, #f6f9ff 38%, #f8fbff); }
.empty { max-width: 480px; margin: 70px auto 0; text-align: center; color: #66788f; line-height: 1.8; }
.empty-mark { width: 52px; height: 52px; margin: 0 auto 18px; border-radius: 16px; display: grid; place-items: center; background: #e4efff; color: #2f6fd0; font-size: 25px; }
.empty h2 { color: #243142; font-size: 21px; margin: 0 0 8px; } .empty p { font-size: 13px; margin: 0 0 22px; }
.message { display: flex; gap: 12px; margin-bottom: 19px; max-width: 980px; }
.message.user { flex-direction: row-reverse; margin-left: auto; }
.avatar { width: 34px; height: 34px; flex: none; border-radius: 11px; display: grid; place-items: center; font-size: 12px; font-weight: 700; background: #e9f1ff; color: #2f6fd0; margin-top: 2px; }
.message.user .avatar { background: #2f6fd0; color: #fff; }
.bubble { min-width: 0; border: 1px solid #e2eaf4; background: #fff; border-radius: 14px; padding: 12px 15px 10px; box-shadow: 0 5px 16px rgba(38,61,105,.045); }
.message.user .bubble { background: #eef4ff; border-color: #d5e3f9; }
.message-meta { font-size: 11px; color: #8a98ac; margin-bottom: 7px; }
.message-text { margin: 0; font-family: inherit; font-size: 14px; line-height: 1.78; white-space: pre-wrap; word-break: break-word; color: #283649; }
.sources { border-top: 1px dashed #d9e3f0; margin-top: 12px; padding-top: 9px; display: flex; flex-direction: column; gap: 6px; font-size: 12px; }
.sources b { color: #56667b; letter-spacing: .04em; font-size: 11px; }
.sources a { color: #2b62b6; text-decoration: underline; text-underline-offset: 2px; }
.source-button { text-align: left; border: 0; padding: 0; background: transparent; color: #2b62b6; border-radius: 0; }
.source-button small { color: #8a98ac; margin-left: 4px; }
.source-static { color: #536479; } .source-static small { color: #8a98ac; }
.attachments { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 10px; }
.attachments button { font-size: 12px; padding: 5px 9px; text-align: left; background: #f4f9ff; border-color: #cfe1f5; color: #245fb8; }
.composer { padding: 14px 26px 18px; border-top: 1px solid #e6edf5; background: #fff; }
.composer textarea { width: 100%; resize: vertical; min-height: 58px; max-height: 190px; padding: 12px 14px; border: 1px solid #cbd9eb; border-radius: 12px; outline: none; line-height: 1.6; background: #fff; color: #243142; }
.composer textarea:focus { border-color: #6f9fe4; box-shadow: 0 0 0 3px rgba(47,111,208,.09); }
.composer-row { display: flex; align-items: center; justify-content: space-between; margin-top: 6px; gap: 12px; }
.composer-row small { font-size: 11px; color: #8a98ac; }
.composer-row > div { display: flex; gap: 8px; }
.status { display: flex; align-items: center; gap: 8px; color: #3e6aad; font-size: 12px; margin-bottom: 8px; }
.spinner { width: 12px; height: 12px; border: 2px solid #c4d9f8; border-top-color: #2f6fd0; border-radius: 50%; animation: spin .8s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.modal-mask { position: fixed; inset: 0; background: rgba(21,38,62,.36); display: grid; place-items: center; padding: 24px; z-index: 10; }
.modal { width: min(560px, 100%); max-height: 92vh; overflow-y: auto; background: #fff; border-radius: 16px; padding: 24px; box-shadow: 0 24px 70px rgba(16,32,53,.28); }
.modal.wide { width: min(700px, 100%); }
.modal h2 { margin: 0 0 9px; font-size: 18px; }
.modal-note { color: #67788e; font-size: 12px; line-height: 1.7; margin: 0 0 14px; }
.modal label { display: block; font-size: 12px; color: #506277; margin-bottom: 13px; }
.modal label input:not([type=checkbox]) { display: block; width: 100%; margin-top: 6px; padding: 9px 10px; border: 1px solid #cbd9eb; border-radius: 8px; outline: none; font-size: 13px; }
.modal label.check { display: flex; gap: 6px; align-items: center; }
.hint { color: #8a98ac; font-size: 11px; margin: -7px 0 12px; }
.modal-message { color: #2b6950; font-size: 12px; }.modal-error { color: #aa2f2f; font-size: 12px; }
.modal-actions { display: flex; justify-content: flex-end; gap: 8px; flex-wrap: wrap; margin-top: 18px; }
.memory-switch { display: flex; align-items: center; justify-content: space-between; background: #f2f6fc; border-radius: 9px; padding: 11px 13px; margin-bottom: 12px; font-size: 12px; color: #65768c; }
.memory-switch label { margin: 0; color: #263850; font-size: 13px; display: flex; gap: 7px; align-items: center; }
.memory-editor { width: 100%; padding: 12px; border: 1px solid #cbd9eb; border-radius: 9px; resize: vertical; font-family: ui-monospace, Consolas, monospace; font-size: 12px; line-height: 1.55; color: #263850; }
@media (max-width: 900px) { .study-app { grid-template-columns: 200px minmax(0,1fr); } .topbar { align-items: flex-start; flex-direction: column; } }
</style>
