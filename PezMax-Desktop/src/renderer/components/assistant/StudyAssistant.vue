<template>
  <AssistantTheme>
    <section class="study-shell" :class="{ collapsed }" :aria-label="t('title')">
      <aside class="study-sidebar">
        <header class="study-brand">
          <span class="study-brand-mark"><RobotOutlined /></span>
          <strong>{{ t('title') }}</strong>
        </header>
        <AButton class="study-new" type="primary" block @click="newConversation">
          <PlusOutlined />{{ t('newChat') }}
        </AButton>
        <div class="study-workspaces-head">
          <span>{{ t('workspaces') }}</span>
          <button type="button" class="study-icon-button" :aria-label="t('createSubject')" :title="t('createSubject')" @click="openCreateSubject">
            <PlusOutlined />
          </button>
        </div>
        <nav class="study-workspace-list" :aria-label="t('workspaces')">
          <section v-for="group in groups" :key="group.workspace" class="study-workspace-group">
            <div class="study-workspace-row" :class="{ active: state.workspace === group.workspace, dragging: dragState.subject === group.workspace,
              'drop-before': dragState.target === group.workspace && dragState.position === 'before',
              'drop-after': dragState.target === group.workspace && dragState.position === 'after' }" role="button" tabindex="0"
              :draggable="canReorderSubject(group.workspace)" :aria-label="workspaceLabel(group.workspace)"
              @click="chooseWorkspace(group.workspace)" @keydown.enter.prevent="chooseWorkspace(group.workspace)"
              @dragstart="onSubjectDragStart($event, group.workspace)" @dragend="clearDrag"
              @dragover="onWorkspaceDragOver($event, group.workspace)" @dragleave="onWorkspaceDragLeave($event, group.workspace)" @drop="onWorkspaceDrop($event, group.workspace)">
              <button type="button" class="study-workspace-toggle" :aria-label="t('toggleWorkspace')"
                :aria-expanded="!isGroupCollapsed(group.workspace)" @click.stop="toggleGroup(group.workspace)">
                <DownOutlined v-if="!isGroupCollapsed(group.workspace)" /><RightOutlined v-else />
              </button>
              <FolderOutlined class="study-workspace-folder" />
              <span class="study-workspace-name">{{ workspaceLabel(group.workspace) }}</span>
              <span v-if="group.rows.length" class="study-workspace-count">{{ group.rows.length }}</span>
              <ADropdown v-if="group.workspace !== 'global'" :trigger="['click']" placement="bottomRight">
                <button type="button" class="study-workspace-more" :aria-label="t('subjectActions')" :title="t('subjectActions')" @click.stop><MoreOutlined /></button>
                <template #overlay><AMenu>
                  <AMenuItem key="rename" @click="openRenameSubject(group.workspace)">{{ t('renameSubject') }}</AMenuItem>
                  <AMenuItem key="delete" @click="askDeleteSubject(group.workspace)">{{ t('deleteSubject') }}</AMenuItem>
                </AMenu></template>
              </ADropdown>
            </div>
            <div v-show="!isGroupCollapsed(group.workspace)" class="study-session-list">
              <button v-for="item in group.rows" :key="item.id" type="button" class="study-session"
                :class="{ selected: item.id === state.selected?.id, dragging: dragState.conversation === item.id,
                  'drop-session': dragState.target === item.id }" :draggable="item.state !== 'running'"
                @click="selectConversation(item)"
                @dragstart.stop="onConversationDragStart($event, item)" @dragend="clearDrag"
                @dragover.prevent.stop="onConversationDragOver($event, item)" @drop.prevent.stop="onConversationDrop($event, item)">
                <MessageOutlined /><span>{{ item.title || t('newChat') }}</span>
                <i v-if="item.state === 'running'" class="study-running-dot" :aria-label="t('generating')" />
                <MoreOutlined v-else class="study-more" @click.stop="beginEdit(item)" />
              </button>
            </div>
          </section>
        </nav>
        <footer class="study-sidebar-footer">
          <ADropdown :trigger="['click']" placement="topLeft">
            <button type="button" class="study-settings"><SettingOutlined />{{ t('settings') }}</button>
            <template #overlay><AMenu>
              <AMenuItem key="model" @click="state.modelOpen = true">{{ t('modelSettings') }}</AMenuItem>
              <AMenuItem key="profile" @click="openProfile">{{ t('configureProfile') }}</AMenuItem>
              <AMenuItem key="skill" @click="useSubjectSkill">{{ t('subjectSkillEntry') }}</AMenuItem>
              <AMenuItem key="legacy" @click="emit('legacy-assistant')">{{ t('backLegacy') }}</AMenuItem>
            </AMenu></template>
          </ADropdown>
        </footer>
      </aside>
      <section class="study-main">
        <header class="study-titlebar">
          <div class="study-title">
            <AButton type="text" :aria-label="t('toggleSidebar')" @click="collapsed = !collapsed"><MenuFoldOutlined v-if="!collapsed" /><MenuUnfoldOutlined v-else /></AButton>
            <template v-if="state.selected">
              <h1>{{ state.selected.title || t('newChat') }}</h1>
              <ATag :bordered="false">{{ workspaceLabel(state.selected.workspace) }}</ATag>
            </template>
            <template v-else><h1>{{ workspaceLabel(state.workspace) }}</h1></template>
          </div>
          <div class="study-title-actions"><span v-if="state.model.model" class="study-model-label">{{ state.model.model }}</span>
            <AButton v-if="copyableMessages.length" size="small" @click="copyConversation"><CopyOutlined />{{ t(copiedKey === 'conversation' ? 'copied' : copiedKey === 'failed' ? 'copyFailed' : 'copyConversation') }}</AButton>
            <AButton v-if="state.selected" size="small" @click="beginEdit(state.selected)"><EditOutlined />{{ t('rename') }}</AButton>
          </div>
        </header>
        <main ref="scrollArea" class="study-thread-scroll">
          <div class="study-thread">
            <AAlert v-if="!state.capabilities.enabled && state.ready" type="info" show-icon :message="t('ASSISTANT_UNAVAILABLE')" />
            <AAlert v-if="state.error" type="warning" show-icon :message="errorMessage" closable @close="state.error = ''; state.errorCode = ''" />
            <section v-if="!visibleEvents.length" class="study-welcome">
              <span class="study-welcome-mark" aria-hidden="true"><RobotOutlined /></span>
              <h2 class="study-welcome-title">{{ welcomeTitle }}</h2>
              <p class="study-welcome-subtitle">{{ t('welcomeBody') }}</p>
              <div v-if="suggestions.length" class="study-suggestions">
                <button v-for="suggestion in suggestions" :key="suggestion.key" type="button" class="study-suggestion" @click="draft = suggestion.text; draftOriginSeq = null">
                  <span>{{ suggestion.text }}</span><ArrowRightOutlined />
                </button>
              </div>
              <button v-if="state.capabilities.enabled" type="button" class="study-skill-entry" @click="useSubjectSkill"><RobotOutlined />{{ t('subjectSkillEntry') }}<span class="study-skill-token">/subject-manager</span></button>
              <p class="study-boundary"><SafetyCertificateOutlined />{{ t('catalogOnly') }}</p>
            </section>
            <template v-else>
              <template v-for="event in visibleEvents" :key="event.seq">
                <article v-if="event.kind === 'message'" class="study-message" :class="`study-${event.payload.role}`">
                  <div class="study-message-head">
                    <div class="study-message-identity"><UserOutlined v-if="event.payload.role === 'user'" /><RobotOutlined v-else />{{ event.payload.role === 'user' ? userStore.nickName || t('you') : t('title') }}</div>
                    <div class="study-message-actions">
                      <button type="button" class="study-message-action" :aria-label="t('copyMessage')" :title="t('copyMessage')" @click="copyMessage(event)"><CheckCircleOutlined v-if="copiedKey === `message:${event.seq}`" /><CopyOutlined v-else />{{ t(copiedKey === `message:${event.seq}` ? 'copied' : copiedKey === 'failed' ? 'copyFailed' : 'copy') }}</button>
                      <button v-if="event.payload.role === 'user'" type="button" class="study-message-action" :disabled="state.selected?.state === 'running' || !state.capabilities.enabled" :aria-label="t('editResend')" :title="t('editResend')" @click="editMessage(event)"><EditOutlined />{{ t('editResend') }}</button>
                    </div>
                  </div>
                  <div class="study-message-text">{{ event.payload.text }}</div>
                </article>
                <div v-else-if="event.kind === 'progress'" class="study-progress" role="status" :data-code="event.payload.code">
                  <CheckCircleOutlined v-if="event.payload.state === 'done'" /><LoadingOutlined v-else-if="event.payload.state === 'running'" spin /><InfoCircleOutlined v-else />
                  {{ progressLabel(event) }}<span v-if="event.payload.state !== 'running'"> · {{ t(event.payload.state) }}</span>
                </div>
                <div v-else-if="event.kind === 'turn' && event.payload.state !== 'accepted'" class="study-turn-status" :class="event.payload.state" role="status">
                  <component :is="turnIcons[event.payload.state] || InfoCircleOutlined" />{{ t(event.payload.state) }}
                </div>
              </template>
              <div v-if="state.selected?.state === 'running'" class="study-progress running" role="status"><LoadingOutlined spin />{{ state.stopping ? t('stopping') : t('generating') }}</div>
            </template>
          </div>
        </main>
        <footer class="study-composer">
          <div v-if="draftOriginSeq" class="study-edit-note"><InfoCircleOutlined /><span>{{ t('editNotice') }}</span><button type="button" @click="draftOriginSeq = null">{{ t('cancel') }}</button></div>
          <div class="study-composer-box">
            <ATextarea ref="composerInput" v-model:value="draft" :disabled="state.stopping || !state.capabilities.enabled" :maxlength="2000" :auto-size="{ minRows: 2, maxRows: 6 }"
              :placeholder="t('placeholder')" :aria-label="t('placeholder')" @keydown="composerKey" />
            <div class="study-composer-footer">
              <span class="study-composer-workspace" :title="workspaceLabel(state.workspace)"><FolderOutlined />{{ workspaceLabel(state.workspace) }}</span>
              <div class="study-composer-actions">
                <AButton v-if="state.selected?.state === 'running'" danger :disabled="state.stopping" @click="stop"><StopOutlined />{{ t('stop') }}</AButton>
                <AButton v-else type="primary" :loading="draftSending" :disabled="!draft.trim() || !state.capabilities.enabled" @click="submit"><SendOutlined />{{ t('send') }}</AButton>
              </div>
            </div>
          </div>
          <p class="study-disclaimer">{{ t('aiDisclaimer') }}</p>
        </footer>
      </section>
    </section>

    <AModal :open="state.modelOpen" :title="t('modelSettings')" :width="570" :mask-closable="false" :closable="modelReady" :keyboard="false">
      <AAlert type="info" show-icon :message="t('serverKey')" :description="t('serverKeyBody')" class="study-modal-note" />
      <AForm layout="vertical" @submit.prevent>
        <AFormItem :label="t('modelBaseUrl')" required><AInput v-model:value="modelDraft.baseUrl" placeholder="https://模型服务域名/v1" :disabled="modelSaving" /></AFormItem>
        <AFormItem :label="t('modelId')" required><AInput v-model:value="modelDraft.model" :disabled="modelSaving" /></AFormItem>
        <AFormItem :label="t('apiKey')" :required="!state.model.hasApiKey"><AInputPassword v-model:value="modelDraft.apiKey" autocomplete="new-password" :disabled="modelSaving" /></AFormItem>
        <ACheckbox v-model:checked="modelDraft.remember" :disabled="modelSaving">{{ t('rememberKey') }}</ACheckbox>
      </AForm>
      <AAlert v-if="modelError" type="error" :message="modelError" class="study-modal-note" />
      <template #footer><AButton v-if="modelReady" :disabled="modelSaving" @click="state.modelOpen = false">{{ t('cancel') }}</AButton>
        <AButton type="primary" :loading="modelSaving" @click="saveModel">{{ t('save') }}</AButton></template>
    </AModal>
    <AModal :open="state.profileOpen" :title="t('configureProfile')" :width="600" :mask-closable="false" @cancel="state.profileOpen = false">
      <p class="study-profile-help">{{ t('profileTitle') }}. {{ t('profileBody') }}</p>
      <AForm layout="vertical" @submit.prevent>
        <AFormItem :label="t('major')" required><AInput v-model:value="profileDraft.major" :maxlength="80" /></AFormItem>
        <AFormItem :label="t('grade')" required><AInput v-model:value="profileDraft.grade" :maxlength="40" /></AFormItem>
        <AFormItem :label="t('subjects')" required :extra="t('subjectHint')"><ASelect v-model:value="profileDraft.subjects" mode="tags" :token-separators="[',', '，']" :open="false" /></AFormItem>
        <AFormItem :label="t('goal')"><ATextarea v-model:value="profileDraft.goal" :maxlength="500" :rows="3" /></AFormItem>
      </AForm>
      <AAlert v-if="profileError" type="warning" :message="profileError" />
      <template #footer><AButton @click="state.profileOpen = false">{{ t('cancel') }}</AButton><AButton type="primary" :loading="profileSaving" @click="saveProfile">{{ t('save') }}</AButton></template>
    </AModal>
    <AModal :open="Boolean(editDraft)" :title="t('rename')" @cancel="editDraft = null">
      <AForm v-if="editDraft" layout="vertical"><AFormItem :label="t('editTitle')"><AInput v-model:value="editDraft.title" :maxlength="80" /></AFormItem>
        <AFormItem :label="t('workspace')"><ASelect v-model:value="editDraft.workspace" :options="workspaceOptions" /></AFormItem></AForm>
      <template #footer><AButton danger @click="archiveConversation">{{ t('archive') }}</AButton><AButton type="primary" @click="saveConversationEdit">{{ t('save') }}</AButton></template>
    </AModal>
    <AModal :open="subjectEditor.open" :title="subjectEditor.mode === 'create' ? t('createSubject') : t('renameSubject')" :width="440" :mask-closable="false" :closable="!subjectSaving" :keyboard="!subjectSaving" @cancel="closeSubjectEditor">
      <p class="study-modal-hint">{{ t('subjectEditorHint') }}</p>
      <AForm layout="vertical" @submit.prevent>
        <AFormItem :label="t('subjectName')" required>
          <AInput v-model:value="subjectEditor.name" :maxlength="64" :disabled="subjectSaving" :placeholder="t('subjectPlaceholder')" @keydown="subjectKey" />
        </AFormItem>
      </AForm>
      <AAlert v-if="subjectEditor.error" type="warning" :message="subjectEditor.error" />
      <template #footer>
        <AButton :disabled="subjectSaving" @click="closeSubjectEditor">{{ t('cancel') }}</AButton>
        <AButton type="primary" :loading="subjectSaving" @click="saveSubject">{{ t('save') }}</AButton>
      </template>
    </AModal>
    <AModal :open="Boolean(deleteTarget)" :title="t('deleteSubject')" :width="440" :mask-closable="false" :closable="!deleteSaving" :keyboard="!deleteSaving" @cancel="closeDeleteSubject">
      <p class="study-modal-hint">{{ t('deleteSubjectConfirm', { workspace: deleteTarget }) }}</p>
      <AAlert v-if="deleteError" type="warning" :message="deleteError" />
      <template #footer>
        <AButton :disabled="deleteSaving" @click="closeDeleteSubject">{{ t('cancel') }}</AButton>
        <AButton danger :loading="deleteSaving" @click="confirmDeleteSubject">{{ t('deleteSubjectConfirmAction') }}</AButton>
      </template>
    </AModal>
  </AssistantTheme>
</template>
<script setup>
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { Alert as AAlert, Button as AButton, Checkbox as ACheckbox, Dropdown as ADropdown, Form as AForm, FormItem as AFormItem, Input as AInput, InputPassword as AInputPassword, Menu as AMenu, MenuItem as AMenuItem, Modal as AModal, Select as ASelect, Tag as ATag, Textarea as ATextarea } from 'ant-design-vue'
import { ArrowRightOutlined, CheckCircleOutlined, CopyOutlined, DownOutlined, EditOutlined, FolderOutlined, InfoCircleOutlined, LoadingOutlined, MenuFoldOutlined, MenuUnfoldOutlined, MessageOutlined, MoreOutlined, PlusOutlined, RightOutlined, RobotOutlined, SafetyCertificateOutlined, SendOutlined, SettingOutlined, StopOutlined, UserOutlined } from '@ant-design/icons-vue'
import AssistantTheme from './AssistantTheme.vue'
import { assistantDlcApi, assistantErrorCode } from '@/api/assistantDlc'
import { createDlcSession, groupConversations, workspaceSuggestions } from '@/utils/assistant-dlc-session'
import { assistantTranslator } from '@/utils/assistant-dlc-i18n'
import useUserStore from '@/store/modules/user'

const props = defineProps({ active: { type: Boolean, default: true }, enabled: { type: Boolean, default: true } })
const emit = defineEmits(['legacy-assistant'])
const userStore = useUserStore()
const t = assistantTranslator('zh')
const session = createDlcSession({ request: assistantDlcApi, wrapState: reactive })
const state = session.state
const collapsed = ref(false)
const collapsedGroups = reactive({})
const draft = ref('')
const draftSending = ref(false)
const draftOriginSeq = ref(null)
const copiedKey = ref('')
let copyTimer = null
const dragState = reactive({ kind: '', subject: '', conversation: '', target: '', position: 'before' })
const scrollArea = ref(null)
const composerInput = ref(null)
const modelDraft = reactive({ baseUrl: '', model: '', apiKey: '', remember: false })
const profileDraft = reactive({ major: '', grade: '', subjects: [], goal: '', preferences: {} })
const modelSaving = ref(false), profileSaving = ref(false)
const modelError = ref(''), profileError = ref('')
const editDraft = ref(null)
const subjectEditor = reactive({ open: false, mode: 'create', original: '', name: '', error: '' })
const subjectSaving = ref(false)
const deleteTarget = ref(''), deleteSaving = ref(false), deleteError = ref('')
const turnIcons = { failed: InfoCircleOutlined, stopped: StopOutlined, completed: CheckCircleOutlined }
const modelReady = computed(() => Boolean(state.model.model && state.model.hasApiKey))
const groups = computed(() => groupConversations(state.conversations, state.profile))
const workspaceLabel = workspace => (!workspace || workspace === 'global' ? t('global') : workspace)
const isGroupCollapsed = workspace => Boolean(collapsedGroups[workspace])
const toggleGroup = workspace => { collapsedGroups[workspace] = !collapsedGroups[workspace] }
const workspaceOptions = computed(() => [...new Set(['global', ...state.profile.subjects, ...state.conversations.map(item => item.workspace), editDraft.value?.workspace].filter(Boolean))].map(value => ({ value, label: workspaceLabel(value) })))
const visibleEvents = computed(() => state.events.filter(event => event.payload))
const copyableMessages = computed(() => visibleEvents.value.filter(event => event.kind === 'message' && typeof event.payload?.text === 'string' && event.payload.text.length > 0))
const welcomeTitle = computed(() => state.workspace === 'global' ? t('welcomeTitle') : t('workspaceGreeting', { workspace: state.workspace }))
const suggestions = computed(() => {
  const focused = state.workspace === 'global' ? workspaceSuggestions(state.profile).slice(0, 2) : [state.workspace]
  return focused.flatMap(subject => [
    { key: `find:${subject}`, text: t('subjectFind', { subject }) },
    { key: `review:${subject}`, text: t('subjectReview', { subject }) }
  ])
})
const errorMessage = computed(() => {
  const key = state.error === state.errorCode ? state.errorCode : ''
  const translated = t(key)
  return translated === key ? t(state.errorCode.startsWith('ASSISTANT_') ? 'requestFailed' : 'catalogPartial') : translated
})
const progressLabel = event => t(event.payload.code === 'searching' ? 'progressSearching' : event.payload.code === 'reading' ? 'progressReading' : 'progressSummarizing')
const errorText = error => t(assistantErrorCode(error) === 'ASSISTANT_MASTER_KEY' ? 'masterKeyHelp' : 'requestFailed')
const subjectErrorKeys = {
  ASSISTANT_SUBJECT_REQUIRED: 'subjectRequired',
  ASSISTANT_SUBJECT_INVALID: 'subjectInvalid',
  ASSISTANT_SUBJECT_RESERVED: 'subjectReserved',
  ASSISTANT_SUBJECT_DUPLICATE: 'subjectDuplicate',
  ASSISTANT_SUBJECT_LIMIT: 'subjectLimit'
}
const subjectErrorText = error => t(subjectErrorKeys[assistantErrorCode(error)] || 'subjectSaveFailed')
watch(() => state.modelOpen, open => {
  if (open) { Object.assign(modelDraft, { baseUrl: state.model.baseUrl, model: state.model.model, remember: state.model.remember, apiKey: '' }); modelError.value = '' }
}, { immediate: true })
watch(() => [state.nextAfter, draft.value], async () => { await nextTick(); if (scrollArea.value && draft.value.length === 0) scrollArea.value.scrollTop = scrollArea.value.scrollHeight })
watch(() => state.workspace, workspace => { if (workspace) collapsedGroups[workspace] = false })
watch(() => state.selected?.id, () => { draftOriginSeq.value = null })
watch(() => [userStore.id, userStore.token], ([id, token]) => {
  session.dispose()
  Object.assign(modelDraft, { baseUrl: '', model: '', apiKey: '', remember: false })
  Object.assign(profileDraft, { major: '', grade: '', subjects: [], goal: '', preferences: {} })
  modelError.value = ''
  profileError.value = ''
  subjectEditor.open = false
  subjectEditor.error = ''
  deleteTarget.value = ''
  deleteError.value = ''
  if (id && token && props.enabled) initializeSession()
})
const initializeSession = async () => {
  try { await session.initialize(); if ((!state.profile.major || !state.profile.grade || !state.profile.subjects.length) && !state.modelOpen && !state.profileOpen) state.profileOpen = true; state.ready = true }
  catch { state.ready = true }
}
const newConversation = async () => {
  try { await session.newConversation() }
  catch (error) { state.error = t('requestFailed'); state.errorCode = assistantErrorCode(error) }
}
const chooseWorkspace = workspace => session.chooseWorkspace(workspace)
const selectConversation = item => session.select(item).catch(error => { state.error = t('requestFailed'); state.errorCode = assistantErrorCode(error) })
const composerKey = event => { if (event.key === 'Enter' && !event.shiftKey && !event.isComposing && event.keyCode !== 229) { event.preventDefault(); submit() } }
const subjectKey = event => { if (event.key === 'Enter' && !event.isComposing && event.keyCode !== 229) { event.preventDefault(); saveSubject() } }
const submit = async () => {
  if (!modelReady.value) { state.modelOpen = true; return }
  if (draftSending.value || state.busy || state.selected?.state === 'running') return
  draftSending.value = true
  const text = draft.value
  draft.value = ''
  try { await session.send(text); draftOriginSeq.value = null } catch { if (!draft.value) draft.value = text }
  finally { draftSending.value = false }
}
const stop = () => session.stop().catch(error => { state.error = t('requestFailed'); state.errorCode = assistantErrorCode(error) })
const openProfile = () => { Object.assign(profileDraft, state.profile, { subjects: [...state.profile.subjects], preferences: { ...state.profile.preferences } }); profileError.value = ''; state.profileOpen = true }
const saveProfile = async () => {
  profileError.value = ''
  if (!profileDraft.major.trim() || !profileDraft.grade.trim() || !profileDraft.subjects.length) { profileError.value = t('profileRequired'); return }
  profileSaving.value = true
  try { await session.saveProfile(profileDraft) } catch (error) { profileError.value = errorText(error) }
  finally { profileSaving.value = false }
}
const saveModel = async () => {
  modelError.value = ''
  if (!modelDraft.baseUrl.trim() || !modelDraft.model.trim() || (!modelDraft.apiKey.trim() && !state.model.hasApiKey)) { modelError.value = t('modelRequiredBody'); return }
  modelSaving.value = true
  try { await session.saveModel({ ...modelDraft, apiKey: modelDraft.apiKey.trim() }); modelDraft.apiKey = ''; if (!state.profile.major || !state.profile.grade || !state.profile.subjects.length) state.profileOpen = true }
  catch (error) { modelError.value = errorText(error) }
  finally { modelSaving.value = false }
}
const notifyCopied = (key, ok) => {
  copiedKey.value = ok ? key : 'failed'
  if (copyTimer) clearTimeout(copyTimer)
  copyTimer = setTimeout(() => { copiedKey.value = ''; copyTimer = null }, 1800)
}
const writeClipboard = async text => {
  if (globalThis.navigator?.clipboard?.writeText) {
    await globalThis.navigator.clipboard.writeText(text)
    return
  }
  const doc = globalThis.document
  const area = doc?.createElement?.('textarea')
  if (!area || !doc.body) throw new Error('clipboard unavailable')
  area.value = text
  area.style.position = 'fixed'
  area.style.opacity = '0'
  doc.body.appendChild(area)
  try {
    area.select()
    if (!doc.execCommand('copy')) throw new Error('copy failed')
  } finally { area.remove() }
}
const copyMessage = async event => {
  try { await writeClipboard(event.payload.text); notifyCopied(`message:${event.seq}`, true) }
  catch { notifyCopied('failed', false) }
}
const formatConversation = () => copyableMessages.value.map(event => `${event.payload.role === 'user' ? (userStore.nickName || t('you')) : t('title')}\n${event.payload.text}`).join('\n\n')
const copyConversation = async () => {
  try { await writeClipboard(formatConversation()); notifyCopied('conversation', true) }
  catch { notifyCopied('failed', false) }
}
const editMessage = event => {
  if (event.payload.role !== 'user' || state.selected?.state === 'running') return
  draft.value = event.payload.text
  draftOriginSeq.value = event.seq
  nextTick(() => composerInput.value?.focus?.())
}
const useSubjectSkill = () => {
  draft.value = '/subject-manager '
  draftOriginSeq.value = null
  nextTick(() => composerInput.value?.focus?.())
}
const canReorderSubject = workspace => workspace !== 'global' && (state.profile.subjects || []).includes(workspace)
const clearDrag = () => { dragState.kind = ''; dragState.subject = ''; dragState.conversation = ''; dragState.target = ''; dragState.position = 'before' }
const onSubjectDragStart = (event, workspace) => {
  if (!canReorderSubject(workspace)) { event.preventDefault?.(); return }
  dragState.kind = 'subject'; dragState.subject = workspace; dragState.conversation = ''; dragState.target = ''
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move'
    event.dataTransfer.setData('application/x-pezmax-subject', workspace)
    event.dataTransfer.setData('text/plain', workspace)
  }
}
const onConversationDragStart = (event, item) => {
  if (item.state === 'running') { event.preventDefault?.(); return }
  dragState.kind = 'conversation'; dragState.conversation = item.id; dragState.subject = ''; dragState.target = ''
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move'
    event.dataTransfer.setData('application/x-pezmax-conversation', item.id)
    event.dataTransfer.setData('text/plain', item.title || '')
  }
}
const dragPosition = (event, target) => {
  const rect = event.currentTarget?.getBoundingClientRect?.()
  if (!rect) return 'before'
  return event.clientY < rect.top + rect.height / 2 ? 'before' : 'after'
}
const onWorkspaceDragOver = (event, workspace) => {
  if (dragState.kind === 'subject') {
    if (!canReorderSubject(dragState.subject) || dragState.subject === workspace) return
    dragState.target = workspace
    dragState.position = dragPosition(event, workspace)
  } else if (dragState.kind === 'conversation') {
    dragState.target = workspace
    dragState.position = 'before'
  } else return
  event.preventDefault?.()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
}
const onWorkspaceDragLeave = (event, workspace) => {
  const related = event.relatedTarget
  if (!related || !event.currentTarget?.contains?.(related)) {
    if (dragState.target === workspace) dragState.target = ''
  }
}
const showActionError = error => {
  state.error = subjectErrorText(error)
  state.errorCode = assistantErrorCode(error)
}
const onWorkspaceDrop = async (event, workspace) => {
  event.preventDefault?.()
  const kind = dragState.kind
  const subject = dragState.subject
  const conversationID = dragState.conversation
  const position = dragState.position
  clearDrag()
  try {
    if (kind === 'subject' && subject && subject !== workspace && canReorderSubject(workspace))
      await session.reorderSubject(subject, workspace, position)
    else if (kind === 'conversation' && conversationID)
      await session.moveConversation(conversationID, workspace)
  } catch (error) { showActionError(error) }
}
const onConversationDragOver = (event, item) => {
  if (dragState.kind !== 'conversation' || dragState.conversation === item.id) return
  dragState.target = item.id
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
}
const onConversationDrop = async (event, item) => {
  event.preventDefault?.()
  const kind = dragState.kind
  const conversationID = dragState.conversation
  clearDrag()
  if (kind !== 'conversation' || !conversationID || conversationID === item.id) return
  try { await session.moveConversation(conversationID, item.workspace || 'global') }
  catch (error) { showActionError(error) }
}
const openCreateSubject = () => { Object.assign(subjectEditor, { open: true, mode: 'create', original: '', name: '', error: '' }) }
const openRenameSubject = workspace => {
  if (workspace === 'global') return
  Object.assign(subjectEditor, { open: true, mode: 'rename', original: workspace, name: workspace, error: '' })
}
const closeSubjectEditor = () => { if (!subjectSaving.value) { subjectEditor.open = false; subjectEditor.error = '' } }
const saveSubject = async () => {
  if (subjectSaving.value) return
  subjectEditor.error = ''
  subjectSaving.value = true
  try {
    if (subjectEditor.mode === 'create') await session.createSubject(subjectEditor.name)
    else await session.renameSubject(subjectEditor.original, subjectEditor.name)
    subjectEditor.open = false
  } catch (error) { subjectEditor.error = subjectErrorText(error) }
  finally { subjectSaving.value = false }
}
const askDeleteSubject = workspace => {
  if (workspace === 'global') return
  deleteError.value = ''
  deleteTarget.value = workspace
}
const closeDeleteSubject = () => { if (!deleteSaving.value) { deleteTarget.value = ''; deleteError.value = '' } }
const confirmDeleteSubject = async () => {
  if (deleteSaving.value || !deleteTarget.value) return
  deleteSaving.value = true
  deleteError.value = ''
  try { await session.deleteSubject(deleteTarget.value); deleteTarget.value = '' }
  catch (error) { deleteError.value = subjectErrorText(error) }
  finally { deleteSaving.value = false }
}
const beginEdit = item => { const conversation = item?.detail ? state.conversations.find(row => row.id === state.selected?.id) : item; editDraft.value = conversation ? { ...conversation } : null }
const saveConversationEdit = async () => {
  try { await session.update(editDraft.value, editDraft.value.workspace, editDraft.value.title); editDraft.value = null }
  catch (error) { state.error = t('saveFailed'); state.errorCode = assistantErrorCode(error) }
}
const archiveConversation = async () => {
  if (!window.confirm(t('archiveConfirm'))) return
  try { await session.archive(editDraft.value); editDraft.value = null; state.error = ''; state.errorCode = '' }
  catch (error) { state.error = t('requestFailed'); state.errorCode = assistantErrorCode(error) }
}
watch(() => props.active, active => { if (active) session.poll() })
onMounted(() => { if (props.active && props.enabled) void initializeSession() })
onUnmounted(() => { if (copyTimer) clearTimeout(copyTimer); session.dispose() })
</script>
<style scoped>
.study-shell { --study-border: var(--ide-border, #e2e8f0); display: grid; grid-template-columns: 256px minmax(0, 1fr); width: 100%; min-width: 0; height: 100%; min-height: 0; flex: 1; overflow: hidden; background: var(--ide-editor-bg, #fff); color: var(--ide-text, #29323d); border: 1px solid var(--study-border); border-radius: 12px; }
.study-shell.collapsed { grid-template-columns: 0 minmax(0, 1fr); }
.study-sidebar { min-width: 0; overflow: hidden; display: flex; flex-direction: column; background: var(--ide-sidebar-bg, #f7f9fb); border-right: 1px solid var(--study-border); }
.study-brand { display: flex; align-items: center; gap: 9px; padding: 16px 16px 13px; color: var(--ide-text-active, #1c2835); font-size: 16px; }
.study-brand-mark { display: inline-flex; align-items: center; justify-content: center; width: 27px; height: 27px; border-radius: 8px; color: var(--ide-accent, #3b82d0); background: var(--ide-accent-soft, #e9f2fd); font-size: 16px; }
.study-brand strong { font-weight: 700; letter-spacing: -.01em; }
.study-new { margin: 0 14px 8px; width: calc(100% - 28px); height: 38px; border-radius: 10px; display: flex; align-items: center; justify-content: center; gap: 6px; font-weight: 600; box-shadow: 0 3px 9px rgba(40, 102, 180, .14); }
.study-workspaces-head { display: flex; align-items: center; justify-content: space-between; padding: 12px 12px 5px 18px; color: var(--ide-text-light, #7d8998); font-size: 12px; font-weight: 600; letter-spacing: .03em; }
.study-icon-button { display: inline-flex; align-items: center; justify-content: center; width: 26px; height: 26px; border: 0; border-radius: 7px; padding: 0; background: transparent; color: var(--ide-text-light, #7c8a9a); cursor: pointer; font-size: 14px; }
.study-icon-button:hover, .study-icon-button:focus-visible { background: var(--ide-hover, #e9eff6); color: var(--ide-text-active, #253344); outline: none; }
.study-workspace-list { flex: 1; min-height: 0; overflow-y: auto; padding: 2px 8px 10px; }
.study-workspace-group + .study-workspace-group { margin-top: 2px; }
.study-workspace-row { display: flex; align-items: center; gap: 5px; min-height: 35px; padding: 3px 6px 3px 3px; border-radius: 8px; color: var(--ide-text, #3f4b59); cursor: pointer; user-select: none; transition: background-color .15s ease, color .15s ease; }
.study-workspace-row:hover { background: var(--ide-hover, #edf2f7); }
.study-workspace-row.active { background: var(--ide-hover, #e8eff7); color: var(--ide-text-active, #172434); }
.study-workspace-row:focus-visible { outline: 2px solid var(--ide-accent, #3b82d0); outline-offset: -2px; }
.study-workspace-row[draggable="true"] { cursor: grab; }
.study-workspace-row[draggable="true"]:active { cursor: grabbing; }
.study-workspace-row.dragging, .study-session.dragging { opacity: .45; }
.study-workspace-row.drop-before { box-shadow: inset 0 2px 0 var(--ide-accent, #3b82d0); background: var(--ide-hover, #edf2f7); }
.study-workspace-row.drop-after { box-shadow: inset 0 -2px 0 var(--ide-accent, #3b82d0); background: var(--ide-hover, #edf2f7); }
.study-workspace-toggle { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 21px; height: 24px; border: 0; border-radius: 5px; padding: 0; background: transparent; color: var(--ide-text-light, #8995a4); cursor: pointer; font-size: 10px; }
.study-workspace-toggle:hover { background: rgba(80, 100, 125, .09); color: var(--ide-text, #354356); }
.study-workspace-folder { flex: none; color: var(--ide-text-light, #7e8c9d); font-size: 14px; }
.study-workspace-row.active .study-workspace-folder { color: var(--ide-accent, #3b82d0); }
.study-workspace-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 13.5px; font-weight: 550; line-height: 1.5; }
.study-workspace-count { flex: none; min-width: 10px; color: var(--ide-text-light, #96a2b0); font-size: 11px; font-variant-numeric: tabular-nums; text-align: center; }
.study-workspace-more { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 24px; height: 24px; border: 0; border-radius: 6px; padding: 0; background: transparent; color: var(--ide-text-light, #7d8a99); cursor: pointer; font-size: 13px; opacity: 0; transition: opacity .15s ease, background-color .15s ease; }
.study-workspace-row:hover .study-workspace-more, .study-workspace-row:focus-within .study-workspace-more { opacity: 1; }
.study-workspace-more:hover, .study-workspace-more:focus-visible { background: rgba(80, 100, 125, .12); color: var(--ide-text-active, #243241); outline: none; }
.study-session-list { display: flex; flex-direction: column; gap: 2px; padding: 2px 0 5px 19px; }
.study-session { display: flex; align-items: center; gap: 7px; width: 100%; min-height: 32px; margin: 0; padding: 6px 8px 6px 10px; border: 0; border-radius: 7px; background: transparent; color: var(--ide-text-light, #627182); font-size: 12.5px; line-height: 1.45; text-align: left; cursor: pointer; transition: background-color .15s ease, color .15s ease; }
.study-session > .anticon { flex: none; font-size: 12px; opacity: .65; }
.study-session > span { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.study-session:hover { background: var(--ide-hover, #edf2f7); color: var(--ide-text, #2b3847); }
.study-session.selected { background: var(--ide-hover, #e8eff7); color: var(--ide-text-active, #172434); font-weight: 600; }
.study-session[draggable="true"] { cursor: grab; }
.study-session[draggable="true"]:active { cursor: grabbing; }
.study-session.drop-session { outline: 2px dashed var(--ide-accent, #6aa0df); outline-offset: -2px; background: var(--ide-hover, #edf2f7); }
.study-more { flex: none; font-size: 11px; opacity: .45; }
.study-session:hover .study-more, .study-session.selected .study-more { opacity: .8; }
.study-running-dot { flex: none; width: 6px; height: 6px; background: #3f9b65; border-radius: 50%; margin: 0 5px 0 2px; }
.study-sidebar-footer { flex: none; border-top: 1px solid var(--study-border); padding: 8px 10px; }
.study-settings { display: flex; align-items: center; gap: 8px; width: 100%; padding: 7px 9px; border: 0; border-radius: 8px; background: transparent; color: var(--ide-text-light, #667586); font-size: 12.5px; cursor: pointer; text-align: left; }
.study-settings:hover, .study-settings:focus-visible { background: var(--ide-hover, #e9eff6); color: var(--ide-text, #2c3a49); outline: none; }
.study-main { display: grid; grid-template-rows: auto minmax(0, 1fr) auto; min-width: 0; min-height: 0; background: var(--ide-editor-bg, #fff); }
.study-titlebar { display: flex; align-items: center; justify-content: space-between; gap: 12px; min-height: 56px; padding: 10px 18px 10px 14px; border-bottom: 1px solid var(--study-border); }
.study-title { display: flex; align-items: center; gap: 8px; min-width: 0; }
.study-title > .ant-btn { flex: none; color: var(--ide-text-light, #6e7d8e); width: 32px; height: 32px; }
.study-title h1 { max-width: 42vw; margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 15px; font-weight: 600; color: var(--ide-text-active, #1e2a37); }
.study-title .ant-tag { margin: 0; padding: 0 8px; border-radius: 999px; font-size: 11px; line-height: 20px; color: var(--ide-text-light, #6e7d8e); background: var(--ide-hover, #f1f5f9); }
.study-title-actions { display: flex; align-items: center; gap: 10px; flex: none; }
.study-model-label { max-width: 180px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--ide-text-light, #7d8998); font-size: 11px; }
.study-thread-scroll { min-height: 0; overflow-y: auto; overscroll-behavior: contain; }
.study-thread { display: flex; flex-direction: column; min-height: 100%; max-width: 840px; margin: 0 auto; padding: 26px 30px 26px; }
.study-thread > .ant-alert { margin-bottom: 14px; }
.study-welcome { flex: 1; display: flex; flex-direction: column; align-items: center; justify-content: center; width: 100%; max-width: 680px; margin: 0 auto; padding: 3vh 0 5vh; text-align: center; }
.study-welcome-mark { display: inline-flex; align-items: center; justify-content: center; width: 52px; height: 52px; margin-bottom: 18px; border: 1px solid var(--study-border); border-radius: 15px; color: var(--ide-accent, #3b82d0); background: var(--ide-accent-soft, #eff5fc); font-size: 24px; box-shadow: 0 5px 16px rgba(34, 72, 112, .07); }
.study-welcome-title { margin: 0; color: var(--ide-text-active, #1a2531); font-size: clamp(25px, 2.7vw, 31px); font-weight: 600; line-height: 1.35; letter-spacing: -.025em; }
.study-welcome-subtitle { max-width: 500px; margin: 11px 0 0; color: var(--ide-text-light, #768495); font-size: 14px; line-height: 1.75; }
.study-suggestions { display: flex; flex-wrap: wrap; justify-content: center; gap: 10px; max-width: 640px; margin-top: 26px; }
.study-suggestion { display: inline-flex; align-items: center; gap: 8px; max-width: 100%; padding: 8px 13px 8px 14px; border: 1px solid var(--study-border); border-radius: 999px; background: var(--ide-bg, #fff); color: var(--ide-text, #536172); font-size: 12.5px; line-height: 1.5; text-align: left; cursor: pointer; transition: border-color .15s ease, color .15s ease, background-color .15s ease; }
.study-suggestion > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.study-suggestion > .anticon { flex: none; font-size: 10px; opacity: .5; }
.study-suggestion:hover, .study-suggestion:focus-visible { border-color: var(--ide-accent, #6aa0df); color: var(--ide-text-active, #24364b); background: var(--ide-hover, #f5f9fe); outline: none; }
.study-skill-entry { display: inline-flex; align-items: center; gap: 6px; margin-top: 14px; padding: 4px 9px; border: 1px dashed var(--study-border); border-radius: 7px; background: transparent; color: var(--ide-text-light, #788697); font-size: 11.5px; line-height: 1.55; cursor: pointer; }
.study-skill-entry > .anticon { font-size: 12px; }
.study-skill-token { padding-left: 5px; border-left: 1px solid var(--study-border); color: var(--ide-accent, #3b82d0); font: 11px Consolas, monospace; }
.study-skill-entry:hover, .study-skill-entry:focus-visible { color: var(--ide-text-active, #24364b); border-color: var(--ide-accent, #6aa0df); outline: none; }
.study-boundary { display: inline-flex; align-items: center; gap: 6px; margin: 22px 0 0; color: var(--ide-text-light, #8d99a7); font-size: 12px; line-height: 1.6; }
.study-message { margin: 20px 0; }
.study-message-head { display: flex; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 5px; }
.study-message-identity { display: flex; align-items: center; gap: 7px; color: var(--ide-text-light, #7a8898); font-size: 12px; }
.study-message-actions { display: flex; align-items: center; gap: 2px; opacity: .58; transition: opacity .15s ease; }
.study-message:hover .study-message-actions, .study-message:focus-within .study-message-actions { opacity: 1; }
.study-message-action { display: inline-flex; align-items: center; gap: 4px; padding: 3px 6px; border: 0; border-radius: 6px; background: transparent; color: var(--ide-text-light, #748393); font-size: 11.5px; line-height: 1.4; cursor: pointer; }
.study-message-action > .anticon { font-size: 11.5px; }
.study-message-action:hover, .study-message-action:focus-visible { background: var(--ide-hover, #edf2f7); color: var(--ide-text-active, #24364b); outline: none; }
.study-message-action:disabled { opacity: .35; cursor: not-allowed; }
.study-message-text { white-space: pre-wrap; word-break: break-word; line-height: 1.85; }
.study-user .study-message-text { width: fit-content; max-width: 90%; margin-left: auto; padding: 10px 14px; background: var(--ide-user-bubble, #eef4fb); border-radius: 12px 12px 3px 12px; }
.study-progress { display: flex; align-items: center; gap: 7px; margin: 11px 0; color: var(--ide-text-light, #748191); font-size: 12px; }
.study-progress.running { margin: 4px 0; }
.study-turn-status { display: flex; align-items: center; gap: 6px; margin: 10px 0; padding-top: 10px; border-top: 1px dashed var(--study-border); color: #358453; font-size: 12px; }
.study-turn-status.stopped { color: var(--ide-text-light, #77818c); }
.study-turn-status.failed { color: #bd5e4b; }
.study-composer { padding: 4px 28px 16px; }
.study-edit-note { display: flex; align-items: center; gap: 7px; max-width: 820px; margin: 0 auto 8px; padding: 6px 10px; border: 1px solid #f1d9a0; border-radius: 8px; background: #fff8e8; color: #86601f; font-size: 12px; line-height: 1.5; }
.study-edit-note > span { flex: 1; min-width: 0; }
.study-edit-note > button { flex: none; padding: 0; border: 0; background: transparent; color: inherit; font-size: 12px; text-decoration: underline; cursor: pointer; }
.study-composer-box { max-width: 820px; margin: 0 auto; padding: 11px 11px 8px 14px; border: 1px solid var(--study-border); border-radius: 16px; background: var(--ide-bg, #fff); box-shadow: 0 4px 18px rgba(34, 63, 92, .06); transition: border-color .15s ease, box-shadow .15s ease; }
.study-composer-box:focus-within { border-color: var(--ide-accent, #8fb8e5); box-shadow: 0 5px 22px rgba(34, 84, 140, .1); }
.study-composer-box :deep(textarea) { border: 0; box-shadow: none; background: transparent; resize: none; color: var(--ide-text, #2a3745); font-size: 14px; line-height: 1.65; padding: 0; }
.study-composer-box :deep(textarea::placeholder) { color: var(--ide-text-light, #98a4b1); }
.study-composer-footer { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 5px 2px 0; }
.study-composer-workspace { display: inline-flex; align-items: center; gap: 5px; min-width: 0; max-width: 55%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; padding: 3px 7px; border-radius: 6px; background: var(--ide-hover, #f3f6fa); color: var(--ide-text-light, #738091); font-size: 11.5px; line-height: 1.5; }
.study-composer-workspace > .anticon { flex: none; font-size: 11px; }
.study-composer-actions { display: flex; align-items: center; gap: 8px; margin-left: auto; }
.study-disclaimer { max-width: 820px; margin: 9px auto 0; color: var(--ide-text-light, #95a1ae); font-size: 11.5px; line-height: 1.5; text-align: center; letter-spacing: .01em; }
.study-modal-note { margin: 10px 0 20px; }
.study-profile-help, .study-modal-hint { color: var(--ide-text-light, #707b86); line-height: 1.7; }
.study-modal-hint { margin: 0 0 14px; font-size: 13px; }
@media (max-width: 680px) {
  .study-shell { grid-template-columns: 212px minmax(0, 1fr); }
  .study-titlebar { padding: 8px 10px; }
  .study-title h1 { max-width: 32vw; }
  .study-model-label, .study-title-actions > .ant-btn { display: none; }
  .study-thread { padding: 18px 16px; }
  .study-composer { padding: 4px 12px 12px; }
  .study-suggestion { font-size: 12px; }
}
</style>
