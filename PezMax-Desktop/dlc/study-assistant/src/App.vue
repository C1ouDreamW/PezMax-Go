<template>
  <div class="study-app" :class="{ 'sidebar-collapsed': !sidebarOpen }" :style="{ gridTemplateColumns: (sidebarOpen ? '264px' : '0px') + ' minmax(0, 1fr)' }">
    <aside class="sidebar" :aria-hidden="!sidebarOpen">
      <div class="sidebar-inner">
        <div class="brand"><span class="brand-mark">L</span><div><b>Librarian</b><small>PezMax DLC · 本机执行</small></div></div>
        <button class="new-chat" title="新会话" @click="newSession"><span class="plus">＋</span> 新会话</button>
        <div class="side-label">最近会话</div>
        <div class="session-list">
          <div
            v-for="item in sessions"
            :key="item.id"
            class="session-row"
            :class="{ dragging: dragSessionId === item.id, 'drag-over': dragOverId === item.id && dragSessionId !== item.id }"
            draggable="true"
            @dragstart="onDragStart($event, item)"
            @dragover.prevent="onDragOver(item)"
            @drop.prevent="onDropSession(item)"
            @dragend="onDragEnd"
            @contextmenu.prevent.stop="openSessionMenu($event, item)"
          >
            <input
              v-if="renamingId === item.id"
              v-model="renameDraft"
              class="session-rename"
              :aria-label="'重命名会话'"
              maxlength="70"
              @click.stop
              @keydown.enter.prevent="commitRename(item)"
              @keydown.esc.prevent="cancelRename"
              @blur="commitRename(item)"
            />
            <template v-else>
              <button type="button" :class="['session-item', { active: current?.id === item.id }]" @click="selectSession(item.id)">
                <span class="session-title">{{ item.title || '未命名会话' }}</span>
                <small>{{ sessionState(item) }} · {{ formatSync(item.updatedAt) || '刚刚' }}</small>
              </button>
              <button type="button" class="session-more" title="会话操作" aria-label="会话操作" @click.stop="openSessionMenu($event, item)">⋯</button>
            </template>
          </div>
          <p v-if="!sessions.length" class="side-empty">还没有会话，写下第一条要求就会创建。</p>
        </div>
        <div class="side-account"><span class="account-dot"></span><span>{{ user.nickName || user.userId || '本次登录' }}</span><small>{{ deviceId ? '本机执行设备' : '' }}</small></div>
      </div>
    </aside>

    <main class="main">
      <header class="topbar">
        <div class="topbar-title">
          <button class="hamburger" :aria-label="sidebarOpen ? '收起会话栏' : '展开会话栏'" :aria-expanded="sidebarOpen" @click="sidebarOpen = !sidebarOpen"><span></span><span></span><span></span></button>
          <div><h1>{{ current?.title || (composingNew ? '新的学习会话' : 'Librarian') }}</h1><p>{{ current ? '本机执行 · 最后同步 ' + (lastSync || '尚未同步') : '本机资料优先 · PezMax DLC' }}</p></div>
        </div>
        <div class="top-actions">
          <button title="刷新会话" :disabled="loading" @click="refreshAll">刷新</button>
          <button title="导出当前会话为 Markdown" :disabled="!canSaveSession || savingSession" @click="saveCurrentSession">{{ savingSession ? '保存中…' : '保存会话' }}</button>
          <button title="管理本机 RAG 资料" @click="openKnowledge">本机资料<span v-if="localDocsCount" class="count-badge">{{ localDocsCount }}</span></button>
          <button :class="{ warn: !modelConfig.hasApiKey && !modelLoading }" @click="openModel">模型设置</button>
        </div>
      </header>

      <div v-if="error || syncError" class="alert" role="alert">
        <div class="alert-text"><span class="alert-icon">!</span><span>{{ error || syncError }}</span></div>
        <div class="alert-actions">
          <button v-if="errorRetry" @click="retryLast">重试</button>
          <button class="ghost" @click="clearAlert">关闭</button>
        </div>
      </div>
      <div v-if="notice" class="notice" role="status"><span>{{ notice }}</span><button class="ghost" @click="notice = ''">知道了</button></div>

      <section ref="messagesEl" class="messages" aria-live="polite">
        <div v-if="bootLoading" class="boot-skeleton" aria-label="正在加载 Librarian">
          <div class="skeleton line w40"></div><div class="skeleton line w70"></div><div class="skeleton line w55"></div><div class="skeleton card"></div>
        </div>

        <div v-else-if="!current" class="welcome">
          <div class="welcome-glow"></div>
          <div class="welcome-mark">✦</div>
          <p class="welcome-kicker">{{ greeting }}{{ user.nickName ? '，' + user.nickName : '' }}</p>
          <h2>今天想学点什么？</h2>
          <p class="welcome-sub">把问题交给我，我们一步步理清。</p>
          <div v-if="!modelConfig.hasApiKey && !modelLoading" class="setup-card">
            <div><strong>先连接你的模型</strong><p>填写接口地址、模型 ID 和 API Key 后即可开始提问。</p></div>
            <button class="primary" @click="openModel">配置模型 →</button>
          </div>
          <div v-else-if="modelLoading" class="config-loading"><span class="spinner"></span> 正在读取本机模型设置…</div>
          <div class="suggestion-grid">
            <button v-for="(item, index) in suggestions" :key="item.title" class="suggestion-card" :style="{ '--delay': index * 70 + 'ms' }" @click="useSuggestion(item.prompt)">
              <span class="suggestion-glyph">{{ item.glyph }}</span><strong>{{ item.title }}</strong><span>{{ item.desc }}</span>
            </button>
          </div>
          <div class="welcome-note"><span class="tiny-dot"></span>本机资料 {{ localDocsCount }} 份 · 仅本机执行 · Sources 可追溯</div>
        </div>

        <div v-else-if="!current.messages.length && !streamingText" class="welcome compact">
          <div class="welcome-mark small">✦</div>
          <h2>这个会话还没有消息</h2>
          <p class="welcome-sub">在下方写下你的问题。可以直接追加要求，排队中的回合会按顺序执行。</p>
          <div class="suggestion-grid two">
            <button v-for="item in suggestions.slice(0, 2)" :key="item.title" class="suggestion-card" @click="useSuggestion(item.prompt)"><span class="suggestion-glyph">{{ item.glyph }}</span><strong>{{ item.title }}</strong><span>{{ item.desc }}</span></button>
          </div>
        </div>

        <div v-else class="message-flow">
          <article v-for="message in current.messages" :key="message.id" :class="['message', message.role]">
            <div class="message-stack">
              <div class="bubble" :class="{ editing: editingMessageId === message.id }">
                <template v-if="message.role === 'user'">
                  <textarea v-if="editingMessageId === message.id" ref="editInputEl" v-model="editDraft" class="edit-textarea" :disabled="messageActionBusy" rows="3" maxlength="2000" aria-label="修改消息" @keydown="handleEditKey($event, message)"></textarea>
                  <p v-else class="plain-text">{{ message.text }}</p>
                </template>
                <div v-else class="message-text markdown-body" @click="handleMarkdownClick($event)"><div v-html="renderMarkdown(message.text)"></div></div>
                <div v-if="message.role === 'assistant' && documentAttachments(message).length" class="documents" aria-label="已生成的文档">
                  <div class="documents-label">文档已生成</div>
                  <div v-for="doc in documentAttachments(message)" :key="doc.id" class="document-card">
                    <div class="document-icon" :class="doc.format">{{ doc.format.toUpperCase() }}</div>
                    <div class="document-info">
                      <b>{{ doc.title || doc.filename }}</b>
                      <small>{{ doc.filename }} · {{ formatDocumentSize(doc.size) }}</small>
                    </div>
                    <button type="button" class="document-save" :disabled="savingAttachmentId === doc.id" :title="'保存到本机：' + doc.filename" @click="saveDocumentAttachment(doc)">{{ savingAttachmentId === doc.id ? '保存中…' : '保存到本机' }}</button>
                  </div>
                </div>
                <div v-if="message.sources?.length" class="sources">
                  <div class="sources-title"><span>Sources</span><small>{{ message.sources.length }} 个来源</small></div>
                  <template v-for="(source, sIndex) in message.sources" :key="source.id">
                    <a v-if="source.kind === 'web' && source.href" :href="source.href" class="source-row link" @click.prevent="openSource(source, message.turnId)"><span class="source-num">{{ sIndex + 1 }}</span><span>{{ source.title }}</span><small>网页 ↗</small></a>
                    <button v-else class="source-row" :class="{ disabled: source.kind !== 'knowledge' && !sourceNode(message.turnId, source) }" @click="source.kind === 'knowledge' ? openLocalEvidence(source, message.turnId) : openSource(source, message.turnId)">
                      <span class="source-num">{{ sIndex + 1 }}</span><span>{{ source.title }}</span><small>{{ source.kind === 'knowledge' ? '本机资料' + (source.location != null ? ' · 第 ' + source.location + ' 段' : '') : sourceNode(message.turnId, source) ? '平台资料 ↗' : '仅本机当轮可打开' }}</small>
                    </button>
                  </template>
                </div>
              </div>

              <div v-if="editingMessageId === message.id" class="edit-actions">
                <button type="button" :disabled="messageActionBusy" @click="cancelEdit">取消</button>
                <button type="button" class="edit-send" :disabled="messageActionBusy || !editDraft.trim()" @click="submitEdit(message)">{{ messageActionBusy ? '发送中…' : '发送' }}</button>
              </div>

              <div v-if="editingMessageId !== message.id" class="message-actions" :class="message.role">
                <button type="button" class="message-action" :class="{ copied: copiedId === message.id }" :title="copiedId === message.id ? '已复制' : '复制'" :aria-label="copiedId === message.id ? '已复制' : '复制'" @click="copyMessage(message)">
                  <svg v-if="copiedId === message.id" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.2 4.2L19 7"/></svg>
                  <svg v-else viewBox="0 0 24 24" aria-hidden="true"><rect x="8.5" y="8.5" width="11" height="11" rx="2.2"/><path d="M5.5 15.5V6.7a2.2 2.2 0 0 1 2.2-2.2h8.8"/></svg>
                </button>
                <button v-if="message.role === 'assistant'" type="button" class="message-action" :disabled="!canRewriteMessage(message)" title="重新生成本轮回答" aria-label="重新生成本轮回答" @click="rewriteAssistant(message)">
                  <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M20 12a8 8 0 1 1-2.35-5.65"/><path d="M20 4.5v5h-5"/></svg>
                </button>
                <button v-else type="button" class="message-action" :disabled="!canEditMessage()" title="修改这条消息" aria-label="修改这条消息" @click="startEdit(message)">
                  <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 20h4.2L19 9.2a2.25 2.25 0 0 0-3.2-3.2L5 16.8V20z"/><path d="M14.5 7.3l3.2 3.2"/></svg>
                </button>
              </div>
            </div>
          </article>
          <article v-if="streamingText" key="__streaming__" class="message assistant streaming">
            <div class="message-stack">
              <div class="bubble">
                <div class="live-label"><i></i>正在生成</div>
                <div class="message-text markdown-body" v-html="renderMarkdown(streamingText)"></div><span class="stream-cursor" aria-hidden="true"></span>
              </div>
            </div>
          </article>
        </div>
      </section>

      <footer class="composer">
        <div v-if="runningLocal || statusText" class="status"><span class="spinner"></span><span>{{ statusText || '正在本机生成…' }}</span></div>
        <div class="composer-card">
          <textarea ref="inputEl" v-model="draft" :disabled="sending" :maxlength="2000" rows="2" aria-label="消息" placeholder="给 Librarian 发消息，Enter 发送，Shift+Enter 换行…" @keydown="handleKey"></textarea>
          <div class="composer-toolbar">
            <div class="composer-tools">
              <button class="chip" :class="{ on: localDocsCount > 0 }" title="本机 RAG 资料" @click="openKnowledge"><span class="chip-dot"></span>{{ localDocsCount ? `本机资料 ${localDocsCount} 份 · 优先检索` : '本机资料 · 添加后可优先检索' }}</button>
            </div>
            <div class="composer-actions">
              <small v-if="modelConfig.hasApiKey && modelConfig.model" class="model-pill">{{ modelConfig.model }}</small>
              <button v-if="canStop" class="stop-button" title="停止当前回合" aria-label="停止当前回合" @click="stopTurn"><span></span></button>
              <button class="send-button" :disabled="!draft.trim() || sending" aria-label="发送" title="发送" @click="submit"><span>↑</span></button>
            </div>
          </div>
        </div>
        <p class="composer-footnote">内容由AI生成，可能会出错。</p>
      </footer>
    </main>

    <div v-if="modelOpen" class="modal-mask" @click.self="modelOpen = false">
        <div class="modal" role="dialog" aria-modal="true" aria-label="本机模型设置">
          <h2>本机模型设置</h2>
          <p class="modal-note">API Key 仅保存在本机加密槽或本次内存，不进入 DLC、同步服务或云端 JSON；只由本机 Agent 直连你填写的接口。</p>
          <label>接口地址<input v-model="modelForm.baseUrl" placeholder="https://服务商域名/v1" autocomplete="off" /></label>
          <label>模型 ID<input v-model="modelForm.model" placeholder="支持工具调用的模型 ID" autocomplete="off" /></label>
          <label>API Key<input v-model="modelForm.apiKey" type="password" :placeholder="modelConfig.hasApiKey ? '已配置 · 留空保留' : '输入你的 API Key'" autocomplete="new-password" /></label>
          <label class="check"><input v-model="modelForm.remember" type="checkbox" :disabled="!modelConfig.canRemember" /> 加密保存在本机（重启后仍可使用）</label>
          <p v-if="!modelConfig.canRemember" class="hint">当前系统不支持安全加密保存，密钥仅在本机内存会话中使用。</p>
          <p v-if="modelMessage" class="modal-message">{{ modelMessage }}</p>
          <p v-if="modelError" class="modal-error">{{ modelError }}</p>
          <div class="modal-actions">
            <button @click="modelOpen = false">关闭</button>
            <button v-if="modelConfig.hasApiKey" class="danger" @click="forgetModelKey">移除本机 Key</button>
            <button class="primary" :disabled="modelBusy" @click="saveModel(false)">{{ modelBusy ? '处理中…' : '保存' }}</button>
            <button :disabled="modelBusy" @click="saveModel(true)">保存并测试连接</button>
          </div>
        </div>
    </div>

    <template v-if="sessionMenu">
      <div class="session-menu-mask" @click="closeSessionMenu" @contextmenu.prevent="closeSessionMenu"></div>
      <div class="session-menu" role="menu" :style="{ left: sessionMenu.x + 'px', top: sessionMenu.y + 'px' }" @contextmenu.prevent>
        <template v-if="sessionMenu.mode === 'delete'">
          <p class="session-menu-title">删除这个会话？</p>
          <p class="session-menu-note">删除后无法恢复。</p>
          <div class="session-menu-row">
            <button type="button" @click="closeSessionMenu">取消</button>
            <button type="button" class="danger" :disabled="menuBusy" @click="confirmDeleteSession">{{ menuBusy ? '删除中…' : '删除' }}</button>
          </div>
        </template>
        <template v-else>
          <button type="button" role="menuitem" @click="beginRename(sessionMenu.item)">重命名</button>
          <button type="button" role="menuitem" class="danger-text" :disabled="!!sessionMenu.item.activeTurnId" :title="sessionMenu.item.activeTurnId ? '请先停止活动回合' : '删除会话'" @click="askDeleteSession">删除会话</button>
        </template>
      </div>
    </template>

    <div v-if="knowledgeOpen" class="modal-mask" @click.self="knowledgeOpen = false">
        <div class="modal wide" role="dialog" aria-modal="true" aria-label="本机资料 RAG">
          <h2>本机资料 <span class="modal-pill">RAG 优先</span></h2>
          <p class="modal-note">资料原文与切分片段只保存在这台设备，不会上传到平台。提问时先检索本机资料：找到相关片段且回答带已核验引用时直接回答；否则自动查找平台目录。</p>
          <p v-if="knowledgeError" class="modal-error">{{ knowledgeError }}</p><p v-if="knowledgeMessage" class="modal-message">{{ knowledgeMessage }}</p>
          <div v-if="knowledgeBusy && !knowledgeDocs.length" class="config-loading"><span class="spinner"></span>正在读取本机资料…</div>
          <div v-else-if="!knowledgeDocs.length" class="knowledge-empty">还没有本机资料。导入课程笔记、讲义或复习提纲，之后的提问会优先在这里检索。</div>
          <div v-else class="knowledge-list">
            <div v-for="doc in knowledgeDocs" :key="doc.documentId" class="knowledge-item">
              <div class="doc-icon">{{ String(doc.format || 'text').toUpperCase().slice(0, 3) }}</div>
              <div class="doc-meta"><strong>{{ doc.title }}</strong><small>{{ doc.chunks }} 个片段 · {{ doc.characters }} 字 · {{ formatSync(doc.created) }}</small></div>
              <button v-if="confirmDeleteId !== doc.documentId" class="ghost" :disabled="knowledgeBusy" @click="confirmDeleteId = doc.documentId">删除</button>
              <div v-else class="confirm-delete"><button class="ghost" @click="confirmDeleteId = ''">取消</button><button class="danger" :disabled="knowledgeBusy" @click="deleteKnowledge(doc.documentId)">确认删除</button></div>
            </div>
          </div>
          <div class="modal-actions"><button @click="knowledgeOpen = false">关闭</button><button :disabled="knowledgeBusy" @click="importKnowledge">{{ knowledgeBusy ? '处理中…' : '＋ 导入本机文档' }}</button></div>
          <p class="hint below">支持 PDF、EPUB、TXT、Markdown；仅在本机建立索引，原文不会离开设备。</p>
        </div>
    </div>

    <div v-if="evidence" class="modal-mask" @click.self="evidence = null">
        <div class="modal wide" role="dialog" aria-modal="true" aria-label="本机引用证据">
          <h2>本机引用依据</h2>
          <p class="modal-note">{{ evidence.title }} · {{ evidence.location != null ? '第 ' + evidence.location + ' 段' : '本机资料' }} · 以下为回答引用的原始片段</p>
          <blockquote class="evidence-text">{{ evidence.text }}</blockquote>
          <div class="modal-actions"><button @click="evidence = null">关闭</button></div>
        </div>
    </div>
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import 'katex/dist/katex.min.css'
import { renderMarkdown } from './lib/markdown.mjs'
import {
  buildHistory, buildQuestion, extractMemoryContext, formatError, indexTurnResources,
  isPlainObject, isTransientTurnConflict, loadOrCreateDeviceId, makeRequestId, memoryContextPath,
  normalizeSources, normalizeAssistantResult,
  resolveSourceNode, sessionPath, sessionsPath, sliceChars, titleFromRequest, turnActionPath, turnsPath
} from './lib/core.mjs'
import { callAssistant, callHostMethod, callKnowledge, callSync, requireHost, subscribeProgress } from './lib/host.mjs'

const host = requireHost()
const deviceId = loadOrCreateDeviceId(globalThis.localStorage)
const user = reactive({ userId: '', nickName: '' })
const sessions = ref([])
const current = ref(null)
const composingNew = ref(false)
const draft = ref('')
const sending = ref(false)
const loading = ref(false)
const bootLoading = ref(true)
const runningLocal = ref(false)
const statusText = ref('')
const streamingText = ref('')
const lastSync = ref('')
const error = ref('')
const syncError = ref('')
const errorRetry = ref(null)
const notice = ref('')
const sidebarOpen = ref(true)
const messagesEl = ref(null)
const inputEl = ref(null)
const editInputEl = ref(null)
const savingSession = ref(false)
const savingAttachmentId = ref('')
const copiedId = ref('')
const editingMessageId = ref('')
const editDraft = ref('')
const messageActionBusy = ref(false)
const sessionMenu = ref(null)
const renamingId = ref('')
const renameDraft = ref('')
const renameBusy = ref(false)
const menuBusy = ref(false)
const dragSessionId = ref('')
const dragOverId = ref('')
const orderBusy = ref(false)
const resourceCache = new Map()
const evidenceCache = new Map()
const activeTurn = computed(() => current.value?.activeTurnId ? (current.value.turns || []).find(turn => turn.id === current.value.activeTurnId) || null : null)
const lastTurn = computed(() => current.value?.turns?.at(-1) || null)
const canSaveSession = computed(() => !!current.value && (current.value.messages?.length || 0) > 0)
const canStop = computed(() => activeTurn.value && ['ready', 'running'].includes(activeTurn.value.state))
const modelConfig = reactive({ baseUrl: '', model: '', hasApiKey: false, remember: false, canRemember: false })
const modelForm = reactive({ baseUrl: '', model: '', apiKey: '', remember: false })
const modelOpen = ref(false), modelBusy = ref(false), modelMessage = ref(''), modelError = ref(''), modelLoading = ref(true)
const knowledgeOpen = ref(false), knowledgeBusy = ref(false), knowledgeDocs = ref([]), knowledgeError = ref(''), knowledgeMessage = ref(''), confirmDeleteId = ref('')
const localDocsCount = computed(() => knowledgeDocs.value.length)
const evidence = ref(null)
const suggestions = [
  { glyph: '∑', title: '梳理知识点', desc: '把一门课的复习重点整理成清晰提纲', prompt: '帮我梳理一门课的复习重点，整理成清晰的提纲，并标出我容易忽略的地方。' },
  { glyph: '◈', title: '制定复习计划', desc: '按剩余时间和考试节奏拆分任务', prompt: '根据我接下来的考试安排，制定一份可执行的复习计划，并说明每天的重点。' },
  { glyph: '▤', title: '理解一道题', desc: '一步步拆解思路，而不是只给答案', prompt: '我想理解一道题的解法。请先帮我建立思路框架，再一步步推导，并指出常见误区。' }
]
const greeting = computed(() => { const hour = new Date().getHours(); return hour < 6 ? '夜深了' : hour < 12 ? '早上好' : hour < 14 ? '中午好' : hour < 18 ? '下午好' : '晚上好' })
const cancelledTurns = new Set()
let executingTurnId = ''
let executingRequestId = ''
let orphanCount = 0
let disposed = false
let pollTimer = null
let stopProgress = () => {}
let copyTimer = null
let noticeTimer = null

function formatSync(value) {
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? '' : date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}
function sessionState(item) {
  return item.activeTurn?.state === 'running' ? '执行中' : item.activeTurn?.state === 'ready' ? '待执行' : '空闲'
}
function sourceNode(turnId, source) { return resolveSourceNode(resourceCache.get(turnId), source) }
function scrollDown(force = false) {
  void nextTick(() => {
    const el = messagesEl.value
    if (!el) return
    const near = el.scrollHeight - el.scrollTop - el.clientHeight < 140
    if (!force && !near) return
    el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
  })
}
function handleKey(event) {
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) { event.preventDefault(); void submit() }
}
function useSuggestion(prompt) {
  draft.value = prompt
  void nextTick(() => { inputEl.value?.focus() })
}
function clearAlert() { error.value = ''; syncError.value = ''; errorRetry.value = null }
function setError(err, fallback, retry = null) {
  error.value = formatError(err, fallback); errorRetry.value = retry; syncError.value = ''
}
function flashNotice(message) {
  notice.value = message
  if (noticeTimer) clearTimeout(noticeTimer)
  noticeTimer = setTimeout(() => { if (notice.value === message) notice.value = '' }, 1800)
}
async function retryLast() {
  const action = errorRetry.value
  clearAlert()
  if (typeof action === 'function') await action()
}
function handleMarkdownClick(event) {
  const anchor = event.target?.closest?.('a[href]')
  if (!anchor) return
  event.preventDefault()
  const href = anchor.getAttribute('href') || ''
  if (/^https?:\/\//i.test(href)) void callHostMethod(host, 'openExternal', href).catch(err => setError(err, '无法打开网页链接'))
}

async function refreshModel() {
  modelLoading.value = true
  try { Object.assign(modelConfig, (await callAssistant(host, 'config', undefined)) || {}) }
  catch (err) { modelError.value = formatError(err, '无法读取模型设置') }
  finally { modelLoading.value = false }
}
async function openModel() {
  await refreshModel()
  Object.assign(modelForm, { baseUrl: modelConfig.baseUrl || '', model: modelConfig.model || '', apiKey: '', remember: !!modelConfig.remember })
  modelMessage.value = ''; modelError.value = ''; modelOpen.value = true
}
async function saveModel(testConnection) {
  if (modelBusy.value) return
  modelBusy.value = true; modelMessage.value = ''; modelError.value = ''
  try {
    Object.assign(modelConfig, (await callAssistant(host, 'save', { ...modelForm })) || {})
    modelForm.apiKey = ''
    if (testConnection) { await callAssistant(host, 'run', { requestId: makeRequestId(), test: true }); modelMessage.value = '设置已保存，本机连接测试通过。' }
    else modelMessage.value = '设置已保存。'
  } catch (err) { modelError.value = formatError(err, '模型设置保存失败') }
  finally { modelBusy.value = false }
}
async function forgetModelKey() {
  if (modelBusy.value) return
  modelBusy.value = true; modelError.value = ''; modelMessage.value = ''
  try { Object.assign(modelConfig, (await callAssistant(host, 'clear', undefined)) || {}); modelForm.apiKey = ''; modelForm.remember = false; modelMessage.value = '本机保存的模型 Key 已移除。' }
  catch (err) { modelError.value = formatError(err, '移除模型 Key 失败') } finally { modelBusy.value = false }
}

async function refreshKnowledgeDocs() {
  const result = await callKnowledge(host, 'list', { requestId: makeRequestId() })
  knowledgeDocs.value = Array.isArray(result?.knowledge?.documents) ? result.knowledge.documents : []
}
async function openKnowledge() {
  knowledgeError.value = ''; knowledgeMessage.value = ''; confirmDeleteId.value = ''; knowledgeBusy.value = true
  try { await refreshKnowledgeDocs(); knowledgeOpen.value = true }
  catch (err) { setError(err, '读取本机资料失败'); knowledgeError.value = formatError(err, '读取本机资料失败'); knowledgeOpen.value = true }
  finally { knowledgeBusy.value = false }
}
async function importKnowledge() {
  if (knowledgeBusy.value) return
  knowledgeBusy.value = true; knowledgeError.value = ''; knowledgeMessage.value = ''
  try {
    const result = await callKnowledge(host, 'import', { requestId: makeRequestId() })
    const outcome = result?.knowledge || result || {}
    if (outcome.cancelled) knowledgeMessage.value = '已取消选择文件。'
    else { await refreshKnowledgeDocs(); knowledgeMessage.value = outcome.document?.inserted === false ? '这份资料已在本机索引中。' : '已在本机建立索引；之后的提问会优先检索它。' }
  } catch (err) { knowledgeError.value = formatError(err, '导入本机资料失败') }
  finally { knowledgeBusy.value = false }
}
async function deleteKnowledge(documentId) {
  if (knowledgeBusy.value) return
  knowledgeBusy.value = true; knowledgeError.value = ''; knowledgeMessage.value = ''
  try { await callKnowledge(host, 'delete', { requestId: makeRequestId(), documentId }); confirmDeleteId.value = ''; await refreshKnowledgeDocs(); knowledgeMessage.value = '已从本机资料库删除。' }
  catch (err) { knowledgeError.value = formatError(err, '删除本机资料失败') } finally { knowledgeBusy.value = false }
}

async function refreshSessions() { const result = await callSync(host, 'GET', sessionsPath()); sessions.value = Array.isArray(result?.sessions) ? result.sessions : [] }
async function refreshCurrent(silent = false) {
  if (!current.value) return
  const result = await callSync(host, 'GET', sessionPath(current.value.id))
  current.value = result; lastSync.value = formatSync(result.updatedAt); if (!silent) scrollDown()
  if (!result.activeTurnId && !streamingText.value) {
    // A completed/failed/stopped turn has no local run. Clear any late
    // progress status so an idle conversation can never look busy forever.
    executingTurnId = ''; executingRequestId = ''; runningLocal.value = false; statusText.value = ''
  }
  await driveIfNeeded()
}
async function refreshAll() {
  clearAlert(); loading.value = true
  try { await refreshSessions(); if (current.value) await refreshCurrent(); else if (!composingNew.value && sessions.value.length) await selectSession(sessions.value[0].id); flashNotice('已刷新同步状态') }
  catch (err) { setError(err, '刷新同步失败', refreshAll) } finally { loading.value = false }
}
async function selectSession(id) {
  error.value = ''; composingNew.value = false
  try { current.value = await callSync(host, 'GET', sessionPath(id)); lastSync.value = formatSync(current.value.updatedAt); streamingText.value = ''; scrollDown(true); await driveIfNeeded() }
  catch (err) { setError(err, '选择会话失败', () => selectSession(id)) }
}
async function newSession() {
  if (sending.value) return
  clearAlert(); notice.value = ''; streamingText.value = ''; closeSessionMenu(); cancelEdit()
  // A click is local only: create the server session when the first request is sent, with its title.
  current.value = null; composingNew.value = true; draft.value = ''; lastSync.value = ''
  sidebarOpen.value = false; await nextTick(); inputEl.value?.focus()
}

function openSessionMenu(event, item) {
  if (menuBusy.value) return
  const x = Math.max(8, Math.min(event.clientX || 0, (globalThis.innerWidth || 1200) - 190))
  const y = Math.max(8, Math.min(event.clientY || 0, (globalThis.innerHeight || 800) - 130))
  sessionMenu.value = { x, y, item, mode: 'menu' }
  editingMessageId.value = ''
}
function closeSessionMenu() {
  if (menuBusy.value) return
  sessionMenu.value = null
}
function askDeleteSession() {
  if (!sessionMenu.value) return
  sessionMenu.value = { ...sessionMenu.value, mode: 'delete' }
}
async function beginRename(item) {
  sessionMenu.value = null; renamingId.value = item.id; renameDraft.value = item.title || ''
  await nextTick()
  const input = document.querySelector('.session-rename')
  input?.focus(); input?.select?.()
}
function cancelRename() { renamingId.value = ''; renameDraft.value = '' }
async function commitRename(item) {
  if (renameBusy.value || renamingId.value !== item.id) return
  const title = renameDraft.value.replace(/\s+/g, ' ').trim()
  if (!title || title === item.title) { cancelRename(); return }
  renameBusy.value = true
  try {
    const updated = await callSync(host, 'PATCH', sessionPath(item.id), { title })
    const savedTitle = typeof updated?.title === 'string' && updated.title ? updated.title : title
    if (current.value?.id === item.id) current.value = { ...current.value, title: savedTitle }
    const local = sessions.value.find(s => s.id === item.id)
    if (local) local.title = savedTitle
    cancelRename(); await refreshSessions()
  } catch (err) { setError(err, '重命名会话失败'); cancelRename() }
  finally { renameBusy.value = false }
}
async function confirmDeleteSession() {
  if (menuBusy.value || !sessionMenu.value) return
  const item = sessionMenu.value.item
  menuBusy.value = true
  try {
    await callSync(host, 'DELETE', sessionPath(item.id))
    sessionMenu.value = null
    const wasCurrent = current.value?.id === item.id
    await refreshSessions()
    if (wasCurrent) {
      current.value = null; streamingText.value = ''; lastSync.value = ''
      if (sessions.value.length) await selectSession(sessions.value[0].id)
      else composingNew.value = true
    }
    flashNotice('会话已删除')
  } catch (err) { setError(err, '删除会话失败') }
  finally { menuBusy.value = false }
}
function onDragStart(event, item) {
  if (orderBusy.value || renamingId.value) { event.preventDefault(); return }
  dragSessionId.value = item.id; closeSessionMenu()
  try { event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData('text/plain', item.id) } catch { /* drag preview */ }
}
function onDragOver(item) {
  if (!dragSessionId.value || dragSessionId.value === item.id || orderBusy.value) return
  dragOverId.value = item.id
}
function onDragEnd() { dragSessionId.value = ''; dragOverId.value = '' }
async function onDropSession(target) {
  const sourceId = dragSessionId.value
  dragOverId.value = ''
  if (!sourceId || sourceId === target.id || orderBusy.value) return
  const list = [...sessions.value]
  const from = list.findIndex(s => s.id === sourceId)
  const to = list.findIndex(s => s.id === target.id)
  dragSessionId.value = ''
  if (from < 0 || to < 0) return
  const [moved] = list.splice(from, 1); list.splice(to, 0, moved)
  sessions.value = list; orderBusy.value = true
  try { await callSync(host, 'PUT', `${sessionsPath()}/order`, { ids: list.map(s => s.id) }) }
  catch (err) { setError(err, '保存会话顺序失败'); await refreshSessions().catch(() => {}) }
  finally { orderBusy.value = false }
}

function sessionMarkdown(session) {
  const lines = [`# ${session.title || '学习会话'}`, '']
  for (const message of session.messages || []) {
    if (!isPlainObject(message) || typeof message.text !== 'string') continue
    lines.push(message.role === 'user' ? '## 你' : '## Librarian', '', message.text.trim(), '')
    if (message.role === 'assistant' && Array.isArray(message.sources) && message.sources.length) {
      lines.push('### Sources', '')
      message.sources.forEach((source, index) => {
        const title = String(source?.title || '来源').replace(/\s+/g, ' ').trim()
        const href = source?.kind === 'web' && typeof source.href === 'string' ? ` – <${source.href}>` : ''
        lines.push(`${index + 1}. ${title}${href}`)
      })
      lines.push('')
    }
  }
  return lines.join('\n').trimEnd() + '\n'
}
  async function saveCurrentSession() {
  if (!current.value || savingSession.value || !canSaveSession.value) return
  savingSession.value = true; clearAlert()
  try {
    const title = String(current.value.title || '学习会话')
    const filename = `${title.replace(/[\\/:*?"<>|\x00-\x1f]/g, '_').trim().slice(0, 80) || '学习会话'}.md`
    const result = await callHostMethod(host, 'saveSession', { title, filename, content: sessionMarkdown(current.value) })
    if (result?.saved) flashNotice('会话已保存')
  } catch (err) { setError(err, '保存会话失败', saveCurrentSession) }
    finally { savingSession.value = false }
  }
  function formatDocumentSize(size) {
    if (!Number.isFinite(size) || size < 0) return ''
    if (size < 1024) return `${size} B`
    if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
    return `${(size / 1024 / 1024).toFixed(1)} MB`
  }
  function documentAttachments(message) {
    if (!Array.isArray(message?.attachments)) return []
    const out = []
    for (const att of message.attachments) {
      if (!att || typeof att !== 'object' || typeof att.id !== 'string' || !/^art_[0-9a-f]{16,64}$/.test(att.id)) continue
      const filename = typeof att.filename === 'string' ? att.filename : ''
      const format = (filename.toLowerCase().match(/\.(docx|pptx|xlsx|md)$/) || [])[1]
      if (!format) continue
      out.push({ ...att, filename, format, size: Number.isFinite(att.size) ? att.size : 0 })
    }
    return out
  }
  async function saveDocumentAttachment(doc) {
    if (!doc?.id || savingAttachmentId.value) return
    savingAttachmentId.value = doc.id
    try {
      const saved = await callHostMethod(host, 'saveArtifact', doc.id, doc.filename)
      if (saved?.saved) flashNotice(`文档已保存：${doc.filename}`)
    } catch (err) {
      setError(err, '保存生成文档失败', () => saveDocumentAttachment(doc))
    } finally {
      savingAttachmentId.value = ''
    }
  }
  async function copyMessage(message) {
  try {
    await callHostMethod(host, 'copyText', String(message.text ?? ''))
    copiedId.value = message.id
    if (copyTimer) clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { if (copiedId.value === message.id) copiedId.value = '' }, 1600)
  } catch (err) { setError(err, '复制失败') }
}
function canEditMessage() {
  return !!current.value && !!lastTurn.value && !activeTurn.value && !runningLocal.value && !sending.value && !messageActionBusy.value
}
function canRewriteMessage(message) {
  return !!current.value && !!lastTurn.value && message.role === 'assistant' && message.turnId === lastTurn.value.id &&
    lastTurn.value.state === 'completed' && !activeTurn.value && !runningLocal.value && !messageActionBusy.value
}
function startEdit(message) {
  if (!canEditMessage()) return
  editingMessageId.value = message.id; editDraft.value = message.text || ''
  void nextTick(() => {
    const target = editInputEl.value?.[0] || document.querySelector('.edit-textarea')
    target?.focus?.()
    if (target?.setSelectionRange) target.setSelectionRange(target.value.length, target.value.length)
  })
}
function cancelEdit() {
  if (messageActionBusy.value) return
  editingMessageId.value = ''; editDraft.value = ''
}
function handleEditKey(event, message) {
  if (event.key === 'Escape') { event.preventDefault(); cancelEdit(); return }
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
    event.preventDefault()
    void submitEdit(message)
  }
}
async function submitEdit(message) {
  const text = editDraft.value.trim()
  if (!text || messageActionBusy.value || !current.value) return
  if (!modelConfig.hasApiKey) { await openModel(); return }
  messageActionBusy.value = true; clearAlert()
  try {
    if (message.turnId === lastTurn.value?.id) {
      await callSync(host, 'POST', turnActionPath(current.value.id, message.turnId, 'rewrite'), { requestId: makeRequestId(), deviceId, text })
      editingMessageId.value = ''; editDraft.value = ''
      await refreshCurrent(); await refreshSessions()
    } else {
      const created = await callSync(host, 'POST', sessionsPath(), { title: titleFromRequest(text) })
      await callSync(host, 'POST', turnsPath(created.id), { requestId: makeRequestId(), deviceId, text })
      current.value = created; composingNew.value = false; editingMessageId.value = ''; editDraft.value = ''
      await refreshCurrent(); await refreshSessions()
    }
  } catch (err) { setError(err, '修改后重发失败') }
  finally { messageActionBusy.value = false }
}
async function rewriteAssistant(message) {
  if (!canRewriteMessage(message) || !current.value) return
  if (!modelConfig.hasApiKey) { await openModel(); return }
  messageActionBusy.value = true; clearAlert()
  try {
    await callSync(host, 'POST', turnActionPath(current.value.id, message.turnId, 'rewrite'), { requestId: makeRequestId(), deviceId })
    await refreshCurrent(); await refreshSessions()
  } catch (err) { setError(err, '重写回答失败') }
  finally { messageActionBusy.value = false }
}

async function finishTurn(sessionId, turn, state, text, sources, attachments) {
  try {
    await callSync(host, 'POST', turnActionPath(sessionId, turn.id, 'finish'), { deviceId, generation: turn.generation, state, ...(state === 'completed' ? { text, sources, attachments } : {}) })
    if (current.value?.id === sessionId) await refreshCurrent()
    if (state === 'failed') setError(new Error('本机助手未能完成这次回答，已将该回合标记为失败。'), '回答生成失败')
  } catch (err) {
    if (!isTransientTurnConflict(err)) setError(err, '回合状态提交失败')
    else if (current.value?.id === sessionId) await refreshCurrent(true).catch(() => {})
  }
}

async function runLocalFirst(turn, sourceText) {
  const docs = (await callKnowledge(host, 'list', { requestId: makeRequestId() }))?.knowledge?.documents || []
  knowledgeDocs.value = docs
  if (!docs.length) return null
  const documentIds = docs.map(doc => doc.documentId)
  statusText.value = `正在优先检索本机资料（${docs.length} 份）…`
  const question = sliceChars(sourceText, 2000)
  const found = await callKnowledge(host, 'search', { requestId: turn.requestId, question, documentIds })
  const foundDoc = found?.knowledge || found || {}
  const chunks = foundDoc?.retrieval?.chunks || []
  if (!chunks.length) { statusText.value = '本机资料没有匹配片段，正在回退平台目录…'; return null }
  statusText.value = '正在基于本机资料生成并核对引用…'
  const ragRaw = await callKnowledge(host, 'ask', { requestId: turn.requestId, question, documentIds })
  const rag = ragRaw?.knowledge || ragRaw || {}
  const retrieval = rag?.retrieval?.chunks || chunks
  if (!Array.isArray(rag?.answers) || !rag.answers.length || typeof rag.content !== 'string' || !rag.content.trim()) { statusText.value = '本机资料证据不足，正在回退平台目录…'; return null }
  return { result: { content: rag.content, sources: normalizeSources(rag.sources), resources: [] }, chunks: retrieval }
}

async function executeTurn(sessionId, turn) {
  executingTurnId = turn.id; executingRequestId = turn.requestId; streamingText.value = ''
  runningLocal.value = true; statusText.value = '正在读取记忆并启动本机助手…'; orphanCount = 0
  let started = false
  try {
    let memoryTextForPrompt = ''
    try { memoryTextForPrompt = extractMemoryContext(await callSync(host, 'GET', memoryContextPath())) } catch { memoryTextForPrompt = '' }
    const userMessage = (current.value?.messages || []).find(message => message.id === turn.userMessageId)
    const sourceText = userMessage?.text || ''
    if (!sourceText.trim()) throw new Error('当前回合没有用户要求')
    const question = buildQuestion(sourceText, memoryTextForPrompt)
    const history = buildHistory(current.value.messages, turn)
    await callSync(host, 'POST', turnActionPath(sessionId, turn.id, 'start'), { deviceId, generation: turn.generation })
    started = true
    let result = null, localChunks = null
    try {
      const local = await runLocalFirst(turn, sourceText)
      if (local) { result = local.result; localChunks = local.chunks }
    } catch (err) {
      if (cancelledTurns.has(turn.id) || disposed) return
      // Local RAG is best-effort; a transient local store issue must not block the normal answer.
      statusText.value = '本机资料暂时不可用，已切换到平台目录…'
    }
    if (cancelledTurns.has(turn.id) || disposed) return
    if (!result) {
      statusText.value = '正在通过本机助手生成回答…'
      const raw = await callAssistant(host, 'run', { requestId: turn.requestId, question, history })
      if (cancelledTurns.has(turn.id) || disposed) return
      result = normalizeAssistantResult(raw)
    }
    if (!result.content.trim()) throw new Error('本机模型没有返回文字回答')
    streamingText.value = ''
    if (cancelledTurns.has(turn.id) || disposed) return
      resourceCache.set(turn.id, indexTurnResources(result.sources, result.resources))
      if (localChunks?.length) evidenceCache.set(turn.id, localChunks)
      const attachments = result.documents.filter(doc => doc.attachmentId).map(doc => doc.attachmentId)
      const stagingErrors = result.documents.filter(doc => doc.error).map(doc => doc.error)
      await finishTurn(sessionId, turn, 'completed', result.content, result.sources, attachments)
      if (stagingErrors.length) setError(new Error(stagingErrors[0]), '生成文档暂存失败')
  } catch (err) {
    if (!cancelledTurns.has(turn.id) && !disposed) {
      if (isTransientTurnConflict(err)) { if (current.value?.id === sessionId) await refreshCurrent(true).catch(() => {}) }
      else if (started) { await finishTurn(sessionId, turn, 'failed', '', [], []); draft.value = current.value?.messages?.filter(m => m.role === 'user')?.at(-1)?.text || draft.value; setError(err, '本机助手执行失败，可直接重试发送。', submit) }
      else { setError(err, '无法开始本机执行', submit) }
    }
  } finally {
    cancelledTurns.delete(turn.id)
    if (executingRequestId === turn.requestId) { executingTurnId = ''; executingRequestId = ''; streamingText.value = ''; runningLocal.value = false; statusText.value = '' }
    if (!disposed && current.value?.id === sessionId) await refreshCurrent(true).catch(() => {})
  }
}

async function driveIfNeeded() {
  const session = current.value, turn = activeTurn.value
  if (!session || !turn || disposed) { if (!turn && !runningLocal.value) statusText.value = ''; return }
  if (turn.originDeviceId !== deviceId) { statusText.value = turn.state === 'running' ? '另一台设备正在执行这个回合，等待其完成…' : '这个回合由另一台设备执行；若需立即接手可在该设备上使用接管。'; orphanCount = 0; return }
  if (turn.state === 'ready' && !executingTurnId) { void executeTurn(session.id, { ...turn }); return }
  if (turn.state === 'queued') statusText.value = '上一个回合完成后，你的排队要求会自动开始。'
  if (turn.state === 'running' && !runningLocal.value) {
    orphanCount += 1; statusText.value = '检测到已中断的本机回合，正在确认状态…'
    if (orphanCount >= 2) { orphanCount = 0; await finishTurn(session.id, turn, 'failed', '', [], []) }
  }
  if (!['ready', 'running', 'queued'].includes(turn.state)) statusText.value = ''
}

async function submit() {
  const text = draft.value.trim()
  if (!text || sending.value) return
  if (!modelConfig.hasApiKey) { await openModel(); return }
  sending.value = true; error.value = ''; notice.value = ''; errorRetry.value = null
  try {
    if (!current.value) {
      const created = await callSync(host, 'POST', sessionsPath(), { title: titleFromRequest(text) })
      current.value = created; composingNew.value = false; lastSync.value = formatSync(created.updatedAt)
    }
    await callSync(host, 'POST', turnsPath(current.value.id), { requestId: makeRequestId(), deviceId, text })
    draft.value = ''
    await refreshCurrent(); await refreshSessions()
  } catch (err) { setError(err, '发送请求失败', submit) }
  finally { sending.value = false }
}
async function stopTurn() {
  const turn = activeTurn.value
  if (!turn || !current.value) return
  error.value = ''
  const ourRun = executingTurnId === turn.id
  if (ourRun) { cancelledTurns.add(turn.id); streamingText.value = '' }
  try {
    await callSync(host, 'POST', turnActionPath(current.value.id, turn.id, 'stop'), { deviceId, generation: turn.generation })
    if (ourRun && executingRequestId) await callAssistant(host, 'cancel', { requestId: executingRequestId })
    await refreshCurrent(); notice.value = '已停止当前回合'
  } catch (err) { setError(err, '停止回合失败') }
}
async function openSource(source, turnId) {
  try {
    if (source.kind === 'web') await callHostMethod(host, 'openExternal', source.href)
    else if (source.kind === 'catalog_file' || source.kind === 'catalog_ebook') {
      const node = sourceNode(turnId, source)
      if (!node) throw new Error('这轮回答没有保留可打开的平台临时节点；在当前设备刚生成的回答中可打开平台资料。')
      await callHostMethod(host, 'openResource', node)
    } else if (source.kind === 'knowledge') await openLocalEvidence(source, turnId)
  } catch (err) { setError(err, '无法打开来源') }
}
function openLocalEvidence(source, turnId) {
  const chunks = evidenceCache.get(turnId) || []
  const hit = chunks.find(chunk => chunk.documentId === source.documentId && (source.location == null || chunk.location === source.location))
  if (!hit) { notice.value = '历史回合未缓存本机原文片段；可以在本页重新提问以核对本机引用。'; return }
  evidence.value = { title: hit.title || source.title, location: hit.location, text: hit.text }
}
watch(() => current.value?.id, () => { orphanCount = 0 })

onMounted(async () => {
  stopProgress = subscribeProgress(host, event => {
    if (disposed || event?.requestId !== executingRequestId) return
    if (typeof event.delta === 'string' && event.delta) {
      streamingText.value += event.delta; statusText.value = '正在生成回答…'; scrollDown(); return
    }
    if (typeof event.status === 'string' && event.status.trim()) statusText.value = event.status
  })
  try { const ctx = await callHostMethod(host, 'context'); user.userId = ctx?.userId || ''; user.nickName = ctx?.nickName || '' } catch { /* display fallback */ }
  try {
    await Promise.all([
      refreshModel(), refreshSessions().catch(err => { syncError.value = formatError(err, '同步暂时不可用') }),
      refreshKnowledgeDocs().catch(() => {})
    ])
    if (sessions.value.length) await selectSession(sessions.value[0].id)
  } finally { bootLoading.value = false }
  pollTimer = setInterval(async () => {
    if (disposed) return
    try {
      if (!orderBusy.value && !dragSessionId.value) await refreshSessions()
      syncError.value = ''
      if (current.value) await refreshCurrent(true)
      else if (!composingNew.value && sessions.value.length) await selectSession(sessions.value[0].id)
    } catch (err) { if (!error.value) syncError.value = formatError(err, '同步暂时不可用，已保留当前页面') }
  }, 1400)
})
onBeforeUnmount(() => {
  disposed = true; if (pollTimer) clearInterval(pollTimer); if (copyTimer) clearTimeout(copyTimer); if (noticeTimer) clearTimeout(noticeTimer); stopProgress()
  if (executingRequestId) void callAssistant(host, 'cancel', { requestId: executingRequestId }).catch(() => {})
})
</script>

<style>
:root { color-scheme: light; font-family: "Segoe UI Variable", "Segoe UI", "Microsoft YaHei", system-ui, sans-serif; --ink:#1b2638; --muted:#75849a; --line:#e5ebf4; --blue:#2e6ce5; --blue-deep:#1e55c4; --panel:#f5f8fd; }
* { box-sizing: border-box; }
html, body, #app { height: 100%; margin: 0; }
body { background:#fff; color:var(--ink); overflow:hidden; }
button, textarea, input { font:inherit; }
button { cursor:pointer; border:1px solid #dce4f0; background:#fff; color:#344258; border-radius:9px; padding:7px 11px; transition: background .18s ease, border-color .18s ease, color .18s ease, transform .18s cubic-bezier(.22,1,.36,1), box-shadow .18s ease; }
button:hover:not(:disabled) { border-color:#a8c0ee; color:var(--blue-deep); background:#f8fbff; }
button:active:not(:disabled) { transform:scale(.97); }
button:focus-visible, textarea:focus-visible, input:focus-visible, a:focus-visible { outline:2px solid #6d9cf4; outline-offset:2px; }
button:disabled { opacity:.42; cursor:not-allowed; }
button.primary { background:var(--blue); border-color:var(--blue); color:#fff; }
button.primary:hover:not(:disabled) { background:var(--blue-deep); color:#fff; }
button.danger { color:#b73535; border-color:#efc9c9; background:#fff8f8; }
button.ghost { border-color:transparent; background:transparent; color:var(--muted); padding:5px 8px; }
.study-app { display:grid; height:100%; overflow:hidden; transition:grid-template-columns .32s cubic-bezier(.22,1,.36,1); }
.sidebar { min-width:0; overflow:hidden; background:linear-gradient(170deg,#f2f6ff,#f8faff 55%,#f4f8fd); border-right:1px solid var(--line); transition:opacity .2s ease, border-color .2s ease; }
.sidebar-collapsed .sidebar { opacity:0; border-right-color:transparent; pointer-events:none; }
.sidebar-inner { width:264px; height:100%; display:flex; flex-direction:column; padding:20px 14px 14px; }
.brand { display:flex; align-items:center; gap:11px; padding:0 4px; margin-bottom:20px; }
.brand-mark { width:38px; height:38px; display:grid; place-items:center; background:linear-gradient(145deg,#4d8af4,#235bd4); color:#fff; border-radius:12px; font-size:19px; font-weight:700; box-shadow:0 6px 16px rgba(46,108,229,.24); }
.brand b { display:block; font-size:17px; letter-spacing:-.2px; } .brand small { color:var(--muted); font-size:10.5px; }
.new-chat { width:100%; padding:10px 12px; margin-bottom:20px; background:#fff; border-color:#cddcf5; color:var(--blue-deep); font-weight:600; text-align:left; box-shadow:0 2px 8px rgba(46,108,229,.06); }
.new-chat .plus { margin-right:7px; font-size:15px; }
.side-label { font-size:10.5px; color:#8998ac; letter-spacing:.1em; margin:0 6px 8px; }
.session-list { flex:1; overflow-y:auto; min-height:0; display:flex; flex-direction:column; gap:4px; padding-right:2px; scrollbar-width:thin; }
.session-item { text-align:left; border:0; background:transparent; padding:10px 11px; border-radius:11px; display:grid; gap:4px; transition:background .18s ease, transform .18s ease; }
.session-item:hover { background:rgba(255,255,255,.72); border-color:transparent; }
.session-item.active { background:#e3edff; box-shadow:inset 3px 0 0 var(--blue); }
.session-title { white-space:nowrap; overflow:hidden; text-overflow:ellipsis; font-size:13.5px; font-weight:600; }
.session-item small { color:#8695a9; font-size:10.5px; }
.side-empty { font-size:12px; color:var(--muted); padding:8px 7px; line-height:1.7; }
.side-account { border-top:1px solid var(--line); margin-top:10px; padding:13px 5px 0; display:grid; grid-template-columns:auto 1fr; gap:2px 8px; font-size:12px; }
.side-account small { grid-column:2; color:#8a99ad; font-size:10.5px; } .account-dot { width:7px; height:7px; border-radius:50%; background:#40a674; margin-top:5px; }

.main { display:flex; flex-direction:column; min-width:0; min-height:0; height:100%; background:#fff; }
.topbar { display:flex; align-items:center; justify-content:space-between; gap:16px; padding:15px 24px; border-bottom:1px solid var(--line); background:rgba(255,255,255,.92); backdrop-filter:blur(12px); z-index:2; }
.topbar-title { display:flex; align-items:center; gap:12px; min-width:0; }
.topbar-title > div { min-width:0; }
.topbar h1 { margin:0 0 3px; font-size:17px; font-weight:650; letter-spacing:-.2px; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; max-width:48vw; }
.topbar p { margin:0; font-size:10.5px; color:#8795a9; }
.hamburger { width:36px; height:36px; padding:0; display:flex; flex-direction:column; align-items:center; justify-content:center; gap:4px; border-color:transparent; background:transparent; flex:none; }
.hamburger span { display:block; width:16px; height:1.6px; background:#53647c; border-radius:2px; transition:transform .2s ease; }
.hamburger:hover span:first-child { transform:translateY(-1px); } .hamburger:hover span:last-child { transform:translateY(1px); }
.top-actions { display:flex; align-items:center; gap:5px; flex-wrap:wrap; justify-content:flex-end; }
.top-actions button { border-color:transparent; background:transparent; font-size:12px; padding:6px 9px; }
.top-actions button:hover { background:var(--panel); border-color:transparent; }
.top-actions button.warn { background:#fff8e8; color:#8e6509; }
.count-badge { display:inline-grid; place-items:center; min-width:17px; height:17px; padding:0 4px; margin-left:5px; border-radius:9px; background:#e3edff; color:var(--blue-deep); font-size:10px; font-weight:600; }
.alert { display:flex; align-items:center; justify-content:space-between; gap:16px; padding:10px 24px; background:#fff4f2; color:#9b3b32; border-bottom:1px solid #f2d8d3; font-size:12.5px; }
.alert-text { display:flex; align-items:center; gap:9px; line-height:1.6; } .alert-icon { display:grid; place-items:center; width:17px; height:17px; border-radius:50%; background:#e57b6d; color:#fff; font-size:11px; font-weight:700; flex:none; }
.alert-actions { display:flex; gap:6px; flex:none; } .alert button { font-size:11px; padding:4px 8px; background:#fff; border-color:#ecc7c2; color:#92352c; }
.notice { display:flex; align-items:center; justify-content:space-between; gap:12px; padding:8px 24px; background:#eff8f3; color:#287052; border-bottom:1px solid #d2e9de; font-size:12px; }

.messages { flex:1; min-height:0; overflow-y:auto; padding:28px 28px 18px; background:linear-gradient(180deg,#fff 0%,#fbfdff 60%,#f7faff 100%); scroll-behavior:smooth; scrollbar-width:thin; }
.welcome { max-width:760px; margin:5vh auto 0; text-align:center; padding:12px 8px 20px; position:relative; animation:welcomeIn .5s cubic-bezier(.22,1,.36,1) both; }
.welcome-glow { position:absolute; left:50%; top:-50px; width:360px; height:190px; transform:translateX(-50%); background:radial-gradient(ellipse,rgba(76,139,244,.13),transparent 68%); pointer-events:none; }
.welcome-mark { width:50px; height:50px; margin:0 auto 16px; display:grid; place-items:center; border-radius:16px; background:linear-gradient(145deg,#edf4ff,#dae8ff); color:var(--blue); font-size:24px; box-shadow:0 8px 22px rgba(46,108,229,.11); }
.welcome-mark.small { width:42px; height:42px; font-size:20px; }
.welcome-kicker { margin:0 0 8px; color:var(--blue-deep); font-size:12.5px; letter-spacing:.02em; font-weight:600; }
.welcome h2 { margin:0 0 10px; font-size:clamp(25px,3.2vw,34px); font-weight:650; letter-spacing:-.8px; line-height:1.25; color:#16243a; }
.welcome.compact { margin-top:3vh; } .welcome.compact h2 { font-size:25px; }
.welcome-sub { margin:0 auto 22px; max-width:510px; font-size:13px; line-height:1.8; color:#718198; }
.setup-card { display:flex; align-items:center; justify-content:space-between; text-align:left; gap:16px; max-width:560px; margin:0 auto 18px; padding:15px 16px; border:1px solid #dbe7fb; border-radius:14px; background:#fff; box-shadow:0 5px 20px rgba(46,108,229,.06); }
.setup-card strong { display:block; font-size:13px; margin-bottom:3px; } .setup-card p { margin:0; color:var(--muted); font-size:11.5px; line-height:1.6; }
.config-loading { display:flex; justify-content:center; align-items:center; gap:8px; font-size:12px; color:var(--muted); margin:14px 0; }
.suggestion-grid { display:grid; grid-template-columns:repeat(3,minmax(0,1fr)); gap:10px; max-width:720px; margin:0 auto; }
.suggestion-grid.two { grid-template-columns:repeat(2,minmax(0,1fr)); max-width:550px; }
.suggestion-card { display:flex; flex-direction:column; align-items:flex-start; gap:5px; text-align:left; white-space:normal; padding:14px 14px 13px; border-radius:14px; border:1px solid #e1e9f4; background:rgba(255,255,255,.86); box-shadow:0 2px 8px rgba(35,65,110,.035); animation:cardIn .45s cubic-bezier(.22,1,.36,1) both; animation-delay:var(--delay,0ms); }
.suggestion-card:hover { transform:translateY(-2px); border-color:#b8cef4; box-shadow:0 8px 20px rgba(46,108,229,.09); background:#fff; }
.suggestion-glyph { width:28px; height:28px; display:grid; place-items:center; border-radius:9px; background:#edf4ff; color:var(--blue-deep); font-size:15px; margin-bottom:3px; }
.suggestion-card strong { font-size:12.5px; font-weight:650; color:#263750; margin-top:2px; }
.suggestion-card > span:last-child { font-size:11px; color:#7e8da2; line-height:1.65; }
.welcome-note { display:inline-flex; align-items:center; gap:6px; margin-top:18px; font-size:10.5px; color:#99a6b8; } .tiny-dot { width:5px; height:5px; border-radius:50%; background:#59b68c; }
.boot-skeleton { max-width:640px; margin:8vh auto 0; display:flex; flex-direction:column; gap:12px; }
.skeleton { background:linear-gradient(90deg,#edf2f9 25%,#f7faff 37%,#edf2f9 63%); background-size:400% 100%; animation:shimmer 1.4s ease infinite; border-radius:10px; }
.skeleton.line { height:14px; } .w40{width:40%}.w70{width:70%}.w55{width:55%} .skeleton.card { height:130px; margin-top:18px; border-radius:16px; }
.message-flow { max-width:860px; margin:0 auto; display:flex; flex-direction:column; gap:28px; }
.message { display:flex; width:100%; justify-content:flex-start; }
.message.user { justify-content:flex-end; }
.message-stack { min-width:0; max-width:100%; display:flex; flex-direction:column; align-items:flex-start; }
.message.assistant .message-stack { width:100%; }
.message.user .message-stack { align-items:flex-end; max-width:78%; }
.message.user .bubble { width:100%; background:#eff6ff; border-color:transparent; border-radius:20px; border-bottom-right-radius:7px; padding:11px 16px 10px; box-shadow:none; }
.message.assistant .bubble { width:100%; background:transparent; border-color:transparent; padding:0 2px; box-shadow:none; }
.bubble { border:1px solid var(--line); border-radius:16px; padding:12px 15px; min-width:0; box-shadow:0 3px 12px rgba(35,65,110,.035); }
.message-meta { font-size:10.5px; color:#8e9cb0; margin-bottom:6px; display:flex; align-items:center; gap:8px; }
.message.user .message-meta { justify-content:flex-end; }
.plain-text { margin:0; font-size:14px; line-height:1.72; white-space:pre-wrap; word-break:break-word; color:#1c2e49; }
.markdown-body { font-size:14px; line-height:1.82; color:#26364b; word-break:break-word; }
.markdown-body > div > :first-child { margin-top:0; } .markdown-body > div > :last-child { margin-bottom:0; }
.markdown-body p { margin:.68em 0; } .markdown-body h1,.markdown-body h2,.markdown-body h3,.markdown-body h4 { color:#17263c; line-height:1.4; margin:1.1em 0 .5em; font-weight:650; } .markdown-body h1{font-size:1.45em}.markdown-body h2{font-size:1.28em}.markdown-body h3{font-size:1.12em}
.markdown-body ul,.markdown-body ol { padding-left:1.5em; margin:.6em 0; } .markdown-body li { margin:.24em 0; }
.markdown-body code { font-family:"Cascadia Code",Consolas,monospace; font-size:.88em; background:#eef3fa; border-radius:5px; padding:.15em .38em; }
.markdown-body pre { background:#162033; color:#e7edf8; border-radius:12px; padding:13px 15px; overflow-x:auto; line-height:1.65; margin:.85em 0; } .markdown-body pre code { background:transparent; color:inherit; padding:0; font-size:12.5px; }
.markdown-body blockquote { margin:.8em 0; padding:.2em 14px; border-left:3px solid #a9c3f3; color:#5d708b; background:#f7faff; border-radius:0 8px 8px 0; }
.markdown-body table { border-collapse:collapse; width:100%; max-width:100%; display:block; overflow-x:auto; margin:.8em 0; font-size:.92em; } .markdown-body th,.markdown-body td { border:1px solid #dbe4f0; padding:6px 10px; text-align:left; } .markdown-body th { background:#f1f6fd; font-weight:600; }
.markdown-body a { color:var(--blue); text-underline-offset:3px; } .markdown-body hr { border:0; border-top:1px solid var(--line); margin:1.2em 0; }
.markdown-body .katex-display { overflow-x:auto; overflow-y:hidden; padding:4px 0; margin:.8em 0; } .markdown-body .katex { font-size:1.07em; }
.live-label { display:inline-flex; align-items:center; gap:5px; color:var(--blue); font-size:10.5px; } .live-label i { width:6px; height:6px; border-radius:50%; background:var(--blue); animation:pulse 1.2s ease-in-out infinite; }
.stream-cursor { display:inline-block; width:7px; height:15px; background:var(--blue); border-radius:1.5px; margin-left:2px; vertical-align:-2px; animation:blink 1s steps(2) infinite; }
  .documents { margin-top:14px; display:flex; flex-direction:column; gap:7px; }
  .documents-label { font-size:10px; font-weight:650; color:#6d7f95; letter-spacing:.08em; }
  .document-card { display:flex; align-items:center; gap:11px; width:100%; max-width:640px; padding:10px 12px; border:1px solid #d9e3ed; border-radius:12px; background:#fbfcfe; }
  .document-icon { flex:none; display:grid; place-items:center; width:42px; height:46px; border-radius:6px 12px 6px 6px; background:#1f365c; color:#fff; font-family:Calibri, "Segoe UI", sans-serif; font-size:9.5px; font-weight:700; letter-spacing:.04em; }
  .document-icon.pptx { background:#2b6f73; } .document-icon.xlsx { background:#2d654f; } .document-icon.md { background:#53657c; }
  .document-info { display:flex; flex-direction:column; gap:3px; min-width:0; flex:1; }
  .document-info b { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; font-size:13px; font-weight:650; color:#203653; }
  .document-info small { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; font-size:11px; color:#78899e; }
  .document-save { flex:none; padding:6px 11px; border:1px solid #c8d4e1; border-radius:8px; background:#fff; color:#254463; font-size:11.5px; white-space:nowrap; transition:background .16s ease, border-color .16s ease; }
  .document-save:hover:not(:disabled) { background:#eef3f8; border-color:#aebfd1; }
  .document-save:disabled { opacity:.55; }
  .sources { margin-top:13px; padding-top:10px; border-top:1px solid #e8eef6; display:flex; flex-direction:column; gap:5px; }
.sources-title { display:flex; align-items:center; gap:7px; font-size:10.5px; font-weight:650; color:#697b93; text-transform:uppercase; letter-spacing:.07em; } .sources-title small { font-weight:400; color:#9aa8ba; text-transform:none; letter-spacing:0; }
.source-row { display:flex; align-items:center; gap:8px; text-align:left; border:1px solid transparent; background:#f7f9fd; padding:5px 8px; border-radius:8px; color:#39557d; font-size:12px; width:100%; line-height:1.55; text-decoration:none; } .source-row:hover:not(.disabled) { background:#edf4ff; border-color:#d1e1fa; color:var(--blue-deep); }
.source-row.disabled { opacity:.62; cursor:default; } .source-row.link { color:var(--blue-deep); }
.source-num { flex:none; display:grid; place-items:center; width:17px; height:17px; border-radius:5px; background:#e5effd; color:#4f77b4; font-size:10px; font-weight:650; } .source-row > span:nth-child(2) { min-width:0; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; } .source-row small { margin-left:auto; flex:none; color:#8e9eb2; font-size:10px; }
.attachments { display:flex; flex-wrap:wrap; gap:6px; margin-top:10px; } .attachments button { font-size:11.5px; padding:5px 9px; background:#f4f8ff; border-color:#d7e5fb; color:#3566b0; } .clip { margin-right:5px; }
.composer { flex:none; padding:10px 28px 12px; background:#fff; border-top:1px solid #edf1f7; }
.composer-card { max-width:900px; margin:0 auto; border:1px solid #d7e1ef; border-radius:20px; background:#fff; padding:11px 13px 9px 15px; box-shadow:0 6px 24px rgba(35,65,110,.07); transition:border-color .2s ease, box-shadow .2s ease; }
.composer-card:focus-within { border-color:#8cb0f0; box-shadow:0 0 0 3px rgba(46,108,229,.09),0 8px 26px rgba(35,65,110,.08); }
.composer textarea { display:block; width:100%; resize:none; border:0; outline:none; background:transparent; min-height:46px; max-height:160px; padding:2px 2px 4px; line-height:1.65; font-size:14px; color:#1e2e45; } .composer textarea::placeholder { color:#a0adbe; }
.composer-toolbar { display:flex; align-items:center; justify-content:space-between; gap:12px; margin-top:4px; }
.composer-tools { min-width:0; display:flex; align-items:center; gap:6px; }
.chip { display:inline-flex; align-items:center; gap:6px; font-size:11px; color:#6f8097; background:#f6f9fd; border-color:#e5edf7; border-radius:999px; padding:5px 9px; max-width:320px; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; } .chip.on { color:#2f63ae; background:#eff5ff; border-color:#d5e4fb; } .chip-dot { width:6px; height:6px; border-radius:50%; background:#a8b6c8; } .chip.on .chip-dot { background:#4da37e; }
.composer-actions { display:flex; align-items:center; gap:8px; flex:none; } .model-pill { max-width:140px; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; color:#97a4b6; font-size:10px; }
.send-button { width:34px; height:34px; padding:0; border-radius:50%; border-color:var(--blue); background:var(--blue); color:#fff; display:grid; place-items:center; box-shadow:0 5px 12px rgba(46,108,229,.24); } .send-button span { font-size:19px; line-height:1; font-weight:500; margin-top:-1px; } .send-button:hover:not(:disabled) { background:var(--blue-deep); border-color:var(--blue-deep); color:#fff; transform:translateY(-1px); box-shadow:0 7px 16px rgba(46,108,229,.28); } .send-button:disabled { background:#d7e0ed; border-color:#d7e0ed; color:#fff; box-shadow:none; }
.stop-button { width:32px; height:32px; padding:0; border-radius:50%; display:grid; place-items:center; background:#fff; border-color:#e2e8f0; } .stop-button span { width:9px; height:9px; border-radius:2px; background:#44546a; }
.composer-footnote { text-align:center; color:#a1adbd; font-size:10px; margin:7px 0 0; }
.status { max-width:900px; margin:0 auto 8px; display:flex; align-items:center; gap:8px; color:#4973b3; font-size:11.5px; padding:2px 4px; }
.spinner { width:11px; height:11px; flex:none; border:1.7px solid #cadcf8; border-top-color:#3972d4; border-radius:50%; animation:spin .8s linear infinite; }

.modal-mask { position:fixed; inset:0; background:rgba(22,38,61,.34); backdrop-filter:blur(3px); display:grid; place-items:center; padding:24px; z-index:20; }
.modal { width:min(570px,100%); max-height:90vh; overflow-y:auto; background:#fff; border:1px solid rgba(255,255,255,.6); border-radius:18px; padding:24px; box-shadow:0 26px 80px rgba(15,31,58,.25); }
.modal.wide { width:min(720px,100%); } .modal h2 { margin:0 0 9px; font-size:18px; display:flex; align-items:center; gap:9px; }
.modal-pill { font-size:10px; font-weight:600; color:#2c66bb; background:#eaf2ff; border:1px solid #d5e4fb; padding:2px 7px; border-radius:999px; }
.modal-note { color:#6c7e96; font-size:12px; line-height:1.75; margin:0 0 15px; }
.modal label { display:block; font-size:12px; color:#506278; margin-bottom:13px; } .modal label input:not([type=checkbox]) { display:block; width:100%; margin-top:6px; padding:9px 11px; border:1px solid #d4dfed; border-radius:9px; outline:none; font-size:13px; } .modal label.check { display:flex; gap:7px; align-items:center; } .hint { color:#8d9cb0; font-size:11px; margin:-6px 0 12px; line-height:1.65; } .hint.below { margin:12px 0 0; }
.modal-message { color:#267056; background:#f0faf5; border:1px solid #d7ede3; border-radius:8px; padding:8px 10px; font-size:12px; line-height:1.6; margin:10px 0; } .modal-error { color:#a13a32; background:#fff5f3; border:1px solid #f3dcd8; border-radius:8px; padding:8px 10px; font-size:12px; line-height:1.6; margin:10px 0; }
.modal-actions { display:flex; justify-content:flex-end; gap:8px; flex-wrap:wrap; margin-top:18px; }
.memory-switch { display:flex; align-items:center; justify-content:space-between; background:#f4f8fd; border:1px solid #e3ecf7; border-radius:10px; padding:10px 13px; margin-bottom:12px; font-size:12px; color:#687a92; } .memory-switch label { margin:0; color:#283b55; font-size:13px; display:flex; gap:8px; align-items:center; }
.memory-editor { width:100%; padding:12px; border:1px solid #d4dfed; border-radius:10px; resize:vertical; font-family:ui-monospace,Consolas,monospace; font-size:12px; line-height:1.55; color:#263850; }
.knowledge-empty { border:1px dashed #d3deec; border-radius:12px; padding:26px 18px; text-align:center; color:#7b8ca2; font-size:12.5px; line-height:1.8; background:#fbfdff; }
.knowledge-list { display:flex; flex-direction:column; gap:7px; } .knowledge-item { display:flex; align-items:center; gap:10px; padding:9px 10px; border:1px solid #e3ebf5; border-radius:11px; background:#fcfdff; }
.doc-icon { width:36px; height:36px; flex:none; display:grid; place-items:center; border-radius:9px; background:#edf4ff; color:#3b6ec1; font-size:9px; font-weight:700; letter-spacing:.03em; } .doc-meta { flex:1; min-width:0; display:flex; flex-direction:column; gap:2px; } .doc-meta strong { font-size:12.5px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; } .doc-meta small { font-size:10.5px; color:#8a9ab0; } .confirm-delete { display:flex; gap:4px; } .confirm-delete button { padding:4px 7px; font-size:11px; }
.evidence-text { margin:0; padding:14px 16px; border-left:3px solid #8fb2ef; background:#f7faff; border-radius:0 10px 10px 0; white-space:pre-wrap; font-size:13px; line-height:1.85; color:#334960; }

.message-enter-active { transition:opacity .32s ease, transform .32s cubic-bezier(.22,1,.36,1); } .message-enter-from { opacity:0; transform:translateY(8px); } .message-leave-active { display:none; }
.message-move { transition:transform .3s ease; }
.banner-enter-active,.banner-leave-active { transition:opacity .2s ease, transform .22s ease; } .banner-enter-from,.banner-leave-to { opacity:0; transform:translateY(-6px); }
.modal-enter-active,.modal-leave-active { transition:opacity .2s ease; } .modal-enter-active .modal,.modal-leave-active .modal { transition:transform .24s cubic-bezier(.22,1,.36,1), opacity .2s ease; } .modal-enter-from,.modal-leave-to { opacity:0; } .modal-enter-from .modal,.modal-leave-to .modal { opacity:0; transform:translateY(10px) scale(.975); }
.slide-up-enter-active,.slide-up-leave-active { transition:opacity .2s ease, transform .22s ease; } .slide-up-enter-from,.slide-up-leave-to { opacity:0; transform:translateY(5px); }
@keyframes welcomeIn { from { opacity:0; transform:translateY(10px); } to { opacity:1; transform:none; } }
@keyframes cardIn { from { opacity:0; transform:translateY(8px); } to { opacity:1; transform:none; } }
@keyframes shimmer { 0% { background-position:100% 0; } 100% { background-position:-100% 0; } }
@keyframes spin { to { transform:rotate(360deg); } }
@keyframes pulse { 0%,100% { opacity:.35; transform:scale(.85); } 50% { opacity:1; transform:scale(1); } }
@keyframes blink { 50% { opacity:0; } }
@keyframes messageIn { from { opacity:0; transform:translateY(7px); } to { opacity:1; transform:none; } }
@keyframes bannerIn { from { opacity:0; transform:translateY(-4px); } to { opacity:1; transform:none; } }
@keyframes fadeIn { from { opacity:0; } to { opacity:1; } }
@keyframes modalIn { from { opacity:0; transform:translateY(8px) scale(.985); } to { opacity:1; transform:none; } }
.alert, .notice { animation:bannerIn .18s ease both; }
.message { animation:messageIn .28s cubic-bezier(.22,1,.36,1) both; }
.status, .edit-actions { animation:bannerIn .18s ease both; }
.modal-mask { animation:fadeIn .16s ease both; }
.modal { animation:modalIn .22s cubic-bezier(.22,1,.36,1) both; }

.session-row { position:relative; display:flex; align-items:stretch; border-radius:11px; transition:opacity .18s ease, box-shadow .18s ease, transform .18s ease; }
.session-row .session-item { flex:1; min-width:0; width:100%; padding-right:30px; }
.session-row:hover .session-item:not(.active) { background:rgba(255,255,255,.72); }
.session-row.dragging { opacity:.4; transform:scale(.985); }
.session-row.drag-over { box-shadow:0 -2px 0 var(--blue); }
.session-more { position:absolute; right:4px; top:50%; transform:translateY(-50%); width:25px; height:25px; padding:0; border:0; border-radius:7px; background:transparent; color:#7f91a8; opacity:0; font-size:15px; line-height:1; transition:opacity .15s ease, background .15s ease; }
.session-row:hover .session-more, .session-more:focus-visible { opacity:1; }
.session-more:hover:not(:disabled) { background:#dbe8fb; color:var(--blue-deep); border-color:transparent; }
.session-rename { width:100%; margin:0; padding:9px 10px; border:1px solid #7da4e8; border-radius:10px; background:#fff; font-size:12.5px; outline:none; box-shadow:0 0 0 3px rgba(46,108,229,.1); }
.session-menu-mask { position:fixed; inset:0; z-index:35; }
.session-menu { position:fixed; z-index:36; width:178px; display:flex; flex-direction:column; gap:2px; padding:6px; background:#fff; border:1px solid var(--line); border-radius:12px; box-shadow:0 14px 38px rgba(20,40,75,.18); animation:menuIn .14s ease both; }
.session-menu > button { width:100%; border:0; background:transparent; text-align:left; padding:7px 9px; font-size:12px; }
.session-menu > button:hover:not(:disabled) { background:var(--panel); }
.session-menu .danger-text { color:#b43b3b; }
.session-menu-title { margin:4px 6px 2px; font-size:12.5px; font-weight:650; color:#25364e; }
.session-menu-note { margin:0 6px 4px; font-size:11px; color:var(--muted); }
.session-menu-row { display:flex; justify-content:flex-end; gap:6px; margin-top:4px; }
.session-menu-row button { width:auto; }
@keyframes menuIn { from { opacity:0; transform:translateY(-4px) scale(.97); } to { opacity:1; transform:none; } }
.message-actions { display:flex; align-items:center; gap:2px; margin-top:7px; padding:0 1px; }
.message.user .message-actions { justify-content:flex-end; }
.message-action { width:30px; height:30px; display:inline-grid; place-items:center; padding:0; border:0; border-radius:9px; background:transparent; color:#98a5b7; transition:background .16s ease, color .16s ease, transform .16s ease; }
.message-action svg { width:17px; height:17px; fill:none; stroke:currentColor; stroke-width:1.65; stroke-linecap:round; stroke-linejoin:round; pointer-events:none; }
.message-action:hover:not(:disabled) { background:#eef4fb; color:#42658f; border-color:transparent; transform:translateY(-1px); }
.message-action:active:not(:disabled) { transform:scale(.94); }
.message-action.copied { color:#2f8a68; }
.message-action:disabled { opacity:.28; }
.message.user .message-actions .message-action { color:#8f9db0; }
.message .bubble.editing { background:#eff6ff; border-color:transparent; box-shadow:0 0 0 2px rgba(46,108,229,.1); }
.edit-textarea { display:block; width:100%; margin:0; padding:0; border:0; outline:none; resize:none; background:transparent; color:#1c2e49; font-size:14px; line-height:1.72; min-height:54px; }
.edit-textarea:disabled { opacity:.7; }
.edit-actions { display:flex; justify-content:flex-end; gap:7px; margin-top:8px; padding-right:2px; }
.edit-actions button { padding:5px 13px; font-size:11.5px; border-radius:999px; border-color:#dbe5f1; background:#fff; color:#5a6e87; }
.edit-actions button.edit-send { background:var(--blue); border-color:var(--blue); color:#fff; }
.edit-actions button.edit-send:hover:not(:disabled) { background:var(--blue-deep); color:#fff; }
.live-label { margin-bottom:7px; }

@media (max-width: 860px) { .topbar { align-items:flex-start; padding:12px 14px; } .topbar p { display:none; } .messages { padding:20px 15px 12px; } .composer { padding:9px 14px 10px; } .suggestion-grid { grid-template-columns:1fr; max-width:420px; } .suggestion-card { flex-direction:row; flex-wrap:wrap; align-items:center; } .suggestion-glyph { margin-bottom:0; } .suggestion-card > span:last-child { flex-basis:100%; } .alert { padding:9px 14px; } .model-pill { display:none; } }
@media (prefers-reduced-motion: reduce) { *, *::before, *::after { animation-duration:.01ms !important; animation-iteration-count:1 !important; transition-duration:.01ms !important; scroll-behavior:auto !important; } }
</style>
