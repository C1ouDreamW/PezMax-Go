<template>
  <AssistantTheme>
    <section class="study-shell" :class="{ collapsed }" :aria-label="t('title')">
      <aside class="study-sidebar">
        <header class="study-sidebar-header"><RobotOutlined /><strong>{{ t('title') }}</strong></header>
        <AButton class="study-new" type="primary" block @click="newConversation"><PlusOutlined />{{ t('newChat') }}</AButton>
        <AForm layout="vertical" class="study-workspace-picker">
          <AFormItem :label="t('workspace')">
            <ASelect :value="state.workspace" :options="workspaceOptions" @change="changeWorkspace" />
          </AFormItem>
        </AForm>
        <div class="study-session-list">
          <section v-for="group in groups" :key="group.workspace" class="study-session-group">
            <h2>{{ group.workspace === 'global' ? t('global') : group.workspace }}</h2>
            <button v-for="item in group.rows" :key="item.id" class="study-session"
              :class="{ selected: item.id === state.selected?.id }" @click="selectConversation(item)">
              <MessageOutlined /><span>{{ item.title || t('newChat') }}</span>
              <i v-if="item.state === 'running'" class="study-running-dot" :aria-label="t('generating')" />
              <MoreOutlined v-else class="study-more" @click.stop="beginEdit(item)" />
            </button>
          </section>
          <AEmpty v-if="!state.conversations.length && state.ready" :image="simpleImage" :description="t('empty')" />
        </div>
        <footer class="study-sidebar-footer">
          <ADropdown :trigger="['click']" placement="topLeft">
            <button class="study-settings"><SettingOutlined />{{ t('settings') }}</button>
            <template #overlay><AMenu>
              <AMenuItem key="model" @click="state.modelOpen = true">{{ t('modelSettings') }}</AMenuItem>
              <AMenuItem key="profile" @click="openProfile">{{ t('configureProfile') }}</AMenuItem>
              <AMenuItem key="legacy" @click="emit('legacy-assistant')">{{ t('backLegacy') }}</AMenuItem>
            </AMenu></template>
          </ADropdown>
        </footer>
      </aside>
      <section class="study-main">
        <header class="study-titlebar">
          <div class="study-title">
            <AButton type="text" :aria-label="t('toggleSidebar')" @click="collapsed = !collapsed"><MenuFoldOutlined v-if="!collapsed" /><MenuUnfoldOutlined v-else /></AButton>
            <MessageOutlined /><h1>{{ state.selected?.title || t('title') }}</h1>
            <ATag v-if="state.selected" :bordered="false">{{ state.selected.workspace === 'global' ? t('global') : state.selected.workspace }}</ATag>
          </div>
          <div class="study-title-actions"><span v-if="state.model.model" class="study-model-label">{{ state.model.model }}</span>
            <AButton v-if="state.selected" size="small" @click="beginEdit(state.selected)"><EditOutlined />{{ t('rename') }}</AButton>
          </div>
        </header>
        <main ref="scrollArea" class="study-thread-scroll">
          <div class="study-thread">
            <AAlert v-if="!state.capabilities.enabled && state.ready" type="info" show-icon :message="t('ASSISTANT_UNAVAILABLE')" />
            <AAlert v-if="state.error" type="warning" show-icon :message="errorMessage" closable @close="state.error = ''; state.errorCode = ''" />
            <section v-if="!visibleEvents.length" class="study-welcome">
              <span class="study-welcome-tag"><ReadOutlined /> {{ t('welcomeTag') }}</span>
              <h2>{{ greeting }}，{{ userStore.nickName || userStore.name || t('welcomeNoName') }}</h2>
              <h3>{{ t('welcomeTitle') }}</h3>
              <p>{{ t('welcomeBody') }}</p>
              <AButton v-if="state.profileOpen" type="primary" @click="openProfile"><ProfileOutlined />{{ t('configureProfile') }}</AButton>
              <div v-if="suggestions.length" class="study-suggestions">
                <button v-for="suggestion in suggestions" :key="suggestion.key" class="study-suggestion" @click="draft = suggestion.text">
                  <SearchOutlined v-if="suggestion.key === 'find'" /><MessageOutlined v-else />
                  <span>{{ suggestion.text }}</span><ArrowRightOutlined />
                </button>
              </div>
              <p class="study-boundary"><SafetyCertificateOutlined /> {{ t('catalogOnly') }}</p>
            </section>
            <template v-else>
              <template v-for="event in visibleEvents" :key="event.seq">
                <article v-if="event.kind === 'message'" class="study-message" :class="`study-${event.payload.role}`">
                  <div class="study-message-identity"><UserOutlined v-if="event.payload.role === 'user'" /><RobotOutlined v-else />{{ event.payload.role === 'user' ? userStore.nickName || t('you') : t('title') }}</div>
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
          <div class="study-composer-box">
            <ATextarea v-model:value="draft" :disabled="state.stopping || !state.capabilities.enabled" :maxlength="2000" :auto-size="{ minRows: 2, maxRows: 6 }"
              :placeholder="t('placeholder')" :aria-label="t('placeholder')" @keydown="composerKey" />
            <div class="study-composer-footer"><span>{{ t('noDocuments') }}</span>
              <AButton v-if="state.selected?.state === 'running'" danger :disabled="state.stopping" @click="stop"><StopOutlined />{{ t('stop') }}</AButton>
              <AButton v-else type="primary" :loading="draftSending" :disabled="!draft.trim() || !state.capabilities.enabled" @click="submit"><SendOutlined />{{ t('send') }}</AButton>
            </div>
          </div>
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
  </AssistantTheme>
</template>
<script setup>
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { Alert as AAlert, Button as AButton, Checkbox as ACheckbox, Dropdown as ADropdown, Empty as AEmpty, Form as AForm, FormItem as AFormItem, Input as AInput, InputPassword as AInputPassword, Menu as AMenu, MenuItem as AMenuItem, Modal as AModal, Select as ASelect, Tag as ATag, Textarea as ATextarea } from 'ant-design-vue'
import { ArrowRightOutlined, CheckCircleOutlined, EditOutlined, InfoCircleOutlined, LoadingOutlined, MenuFoldOutlined, MenuUnfoldOutlined, MessageOutlined, MoreOutlined, PlusOutlined, ProfileOutlined, ReadOutlined, RobotOutlined, SafetyCertificateOutlined, SearchOutlined, SendOutlined, SettingOutlined, StopOutlined, UserOutlined } from '@ant-design/icons-vue'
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
const draft = ref('')
const draftSending = ref(false)
const scrollArea = ref(null)
const simpleImage = AEmpty.PRESENTED_IMAGE_SIMPLE
const modelDraft = reactive({ baseUrl: '', model: '', apiKey: '', remember: false })
const profileDraft = reactive({ major: '', grade: '', subjects: [], goal: '', preferences: {} })
const modelSaving = ref(false), profileSaving = ref(false)
const modelError = ref(''), profileError = ref('')
const editDraft = ref(null)
const turnIcons = { failed: InfoCircleOutlined, stopped: StopOutlined, completed: CheckCircleOutlined }
const modelReady = computed(() => Boolean(state.model.model && state.model.hasApiKey))
const groups = computed(() => groupConversations(state.conversations, state.profile))
const workspaceOptions = computed(() => [...new Set(['global', ...state.profile.subjects, ...state.conversations.map(item => item.workspace), editDraft.value?.workspace].filter(Boolean))].map(value => ({ value, label: value === 'global' ? t('global') : value })))
const visibleEvents = computed(() => state.events.filter(event => event.payload))
const suggestions = computed(() => workspaceSuggestions(state.profile).slice(0, 2).flatMap(subject => [
  { key: 'find', text: t('subjectFind', { subject }) },
  { key: 'review', text: t('subjectReview', { subject }) }
]))
const greeting = computed(() => { const hour = new Date().getHours(); return t(hour < 12 ? 'greetingMorning' : hour < 18 ? 'greetingAfternoon' : 'greetingEvening') })
const errorMessage = computed(() => {
  const key = state.error === state.errorCode ? state.errorCode : ''
  const translated = t(key)
  return translated === key ? t(state.errorCode.startsWith('ASSISTANT_') ? 'requestFailed' : 'catalogPartial') : translated
})
const progressLabel = event => t(event.payload.code === 'searching' ? 'progressSearching' : event.payload.code === 'reading' ? 'progressReading' : 'progressSummarizing')
const errorText = error => t(assistantErrorCode(error) === 'ASSISTANT_MASTER_KEY' ? 'masterKeyHelp' : 'requestFailed')
watch(() => state.modelOpen, open => {
  if (open) { Object.assign(modelDraft, { baseUrl: state.model.baseUrl, model: state.model.model, remember: state.model.remember, apiKey: '' }); modelError.value = '' }
}, { immediate: true })
watch(() => [state.nextAfter, draft.value], async () => { await nextTick(); if (scrollArea.value && draft.value.length === 0) scrollArea.value.scrollTop = scrollArea.value.scrollHeight })
watch(() => [userStore.id, userStore.token], ([id, token], previous) => {
  session.dispose()
  Object.assign(modelDraft, { baseUrl: '', model: '', apiKey: '', remember: false })
  Object.assign(profileDraft, { major: '', grade: '', subjects: [], goal: '', preferences: {} })
  modelError.value = ''
  profileError.value = ''
  if (id && token && props.enabled) initializeSession()
})
const initializeSession = async () => {
  try { await session.initialize(); if ((!state.profile.major || !state.profile.grade || !state.profile.subjects.length) && !state.modelOpen && !state.profileOpen) state.profileOpen = true; state.ready = true }
  catch { state.ready = true }
}
const newConversation = () => session.newConversation().catch(() => {})
const selectConversation = item => session.select(item).catch(() => {})
const changeWorkspace = value => {
  if (state.selected) session.update(state.selected, value).catch(error => { state.error = t('saveFailed'); state.errorCode = assistantErrorCode(error) })
  else state.workspace = value
}
const composerKey = event => { if (event.key === 'Enter' && !event.shiftKey && !event.isComposing && event.keyCode !== 229) { event.preventDefault(); submit() } }
const submit = async () => {
  if (!modelReady.value) { state.modelOpen = true; return }
  if (draftSending.value || state.busy || state.selected?.state === 'running') return
  draftSending.value = true
  const text = draft.value
  draft.value = ''
  try { await session.send(text) } catch { if (!draft.value) draft.value = text }
  finally { draftSending.value = false }
}
const stop = () => session.stop().catch(() => {})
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
onUnmounted(() => session.dispose())
</script>
<style scoped>
.study-shell { --study-border: var(--ide-border, #e5e7eb); display: grid; grid-template-columns: 264px minmax(0, 1fr); height: 100%; min-height: 0; overflow: hidden; background: var(--ide-editor-bg, #fff); color: var(--ide-text, #292929); border: 1px solid var(--study-border); border-radius: 10px; }
.study-shell.collapsed { grid-template-columns: 0 minmax(0, 1fr); }
.study-sidebar { min-width: 0; overflow: hidden; display: flex; flex-direction: column; background: var(--ide-sidebar-bg, #f7f8fa); border-right: 1px solid var(--study-border); }
.study-sidebar-header { display: flex; align-items: center; gap: 9px; padding: 20px 18px 14px; color: var(--ide-text-active, #1f2937); font-size: 16px; }
.study-sidebar-header :deep(svg) { color: var(--ide-accent, #2878d7); }
.study-new { margin: 10px 16px 8px; width: calc(100% - 32px); }
.study-workspace-picker { padding: 6px 16px 0; }
.study-workspace-picker :deep(.ant-form-item) { margin-bottom: 10px; }
.study-workspace-picker :deep(.ant-form-item-label) { padding-bottom: 4px; }
.study-workspace-picker :deep(.ant-form-item-label > label) { color: var(--ide-text-light, #707780); font-size: 12px; }
.study-session-list { flex: 1; min-height: 0; overflow: auto; padding: 8px 8px; }
.study-session-group h2 { padding: 10px 9px 6px; margin: 0; font-size: 11px; font-weight: 500; color: var(--ide-text-light, #7e8594); }
.study-session { display: flex; align-items: center; gap: 9px; width: 100%; min-height: 39px; padding: 8px 10px; margin-bottom: 2px; color: var(--ide-text, #393d45); text-align: left; background: transparent; border: 0; border-radius: 7px; cursor: pointer; }
.study-session > span { overflow: hidden; flex: 1; text-overflow: ellipsis; white-space: nowrap; }
.study-session:hover, .study-session.selected { background: var(--ide-hover, #e8eff7); }
.study-more { font-size: 11px; opacity: .65; }
.study-running-dot { width: 6px; height: 6px; background: #3f9b65; border-radius: 50%; flex-shrink: 0; }
.study-sidebar-footer { border-top: 1px solid var(--study-border); padding: 9px 12px; }
.study-settings { display: flex; align-items: center; gap: 8px; border: 0; background: transparent; color: var(--ide-text-light, #646b75); padding: 7px 8px; width: 100%; border-radius: 7px; cursor: pointer; }
.study-settings:hover { background: var(--ide-hover, #e8edf4); }
.study-main { display: grid; grid-template-rows: auto minmax(0, 1fr) auto; min-width: 0; min-height: 0; }
.study-titlebar { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 20px; min-height: 60px; border-bottom: 1px solid var(--study-border); }
.study-title { display: flex; align-items: center; gap: 9px; min-width: 0; }
.study-title h1 { max-width: 38vw; margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 16px; color: var(--ide-text-active, #242a31); }
.study-title-actions { display: flex; align-items: center; gap: 10px; }
.study-model-label { max-width: 180px; overflow: hidden; text-overflow: ellipsis; color: var(--ide-text-light, #737a83); font-size: 11px; }
.study-thread-scroll { min-height: 0; overflow-y: auto; overscroll-behavior: contain; }
.study-thread { max-width: 820px; margin: 0 auto; padding: 28px 30px 32px; }
.study-thread > :deep(.ant-alert) { margin-bottom: 16px; }
.study-welcome { padding: 7vh 0 24px; }
.study-welcome-tag { display: inline-flex; align-items: center; gap: 8px; color: var(--ide-accent, #377ec2); font-size: 13px; }
.study-welcome h2 { margin: 18px 0 0; font-size: clamp(27px, 3vw, 36px); font-weight: 550; color: var(--ide-text-active, #202a36); }
.study-welcome h3 { margin: 10px 0; font-size: 23px; font-weight: 450; color: var(--ide-text, #515b66); }
.study-welcome > p:not(.study-boundary) { max-width: 560px; color: var(--ide-text-light, #747e88); line-height: 1.8; margin-bottom: 24px; }
.study-suggestions { display: grid; grid-template-columns: 1fr 1fr; gap: 11px; margin: 28px 0; }
.study-suggestion { display: flex; align-items: flex-start; gap: 10px; padding: 16px; text-align: left; border: 1px solid var(--study-border); border-radius: 10px; background: var(--ide-bg, #fff); color: var(--ide-text, #454c56); cursor: pointer; }
.study-suggestion:hover { border-color: var(--ide-accent, #6a9bd4); background: var(--ide-hover, #f1f7fc); }
.study-suggestion > span { flex: 1; line-height: 1.65; }
.study-suggestion :deep(svg) { margin-top: 4px; }
.study-boundary { display: flex; gap: 7px; align-items: center; margin-top: 25px; color: var(--ide-text-light, #77828e); font-size: 12px; }
.study-message { margin: 22px 0; }
.study-message-identity { display: flex; align-items: center; gap: 7px; color: var(--ide-text-light, #75808c); font-size: 12px; margin-bottom: 10px; }
.study-message-text { white-space: pre-wrap; word-break: break-word; line-height: 1.85; }
.study-user .study-message-text { width: fit-content; max-width: 90%; margin-left: auto; padding: 11px 15px; background: var(--ide-user-bubble, #edf3fa); border-radius: 10px 10px 2px 10px; }
.study-user .study-message-identity { justify-content: flex-end; }
.study-progress { display: flex; align-items: center; gap: 7px; color: var(--ide-text-light, #74808b); font-size: 12px; margin: 11px 0; }
.study-progress.running { margin: 4px 0; }
.study-turn-status { display: flex; align-items: center; gap: 6px; font-size: 12px; color: #358453; margin: 10px 0; padding-top: 10px; border-top: 1px dashed var(--study-border); }
.study-turn-status.stopped { color: var(--ide-text-light, #77818c); }
.study-turn-status.failed { color: #bd5e4b; }
.study-composer { padding: 6px 28px 22px; }
.study-composer-box { max-width: 820px; margin: auto; border: 1px solid var(--study-border); border-radius: 12px; padding: 10px; background: var(--ide-bg, #fff); box-shadow: 0 3px 12px rgb(30 55 80 / 4%); }
.study-composer-box :deep(textarea) { border: 0; box-shadow: none; background: transparent; resize: none; }
.study-composer-footer { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 2px 2px 0; }
.study-composer-footer > span { font-size: 11px; color: var(--ide-text-light, #8a9099); }
.study-modal-note { margin: 10px 0 20px; }
.study-profile-help { color: var(--ide-text-light, #707b86); line-height: 1.7; }
@media (max-width: 680px) { .study-shell { grid-template-columns: 210px minmax(0, 1fr); } .study-titlebar { padding: 8px 9px; } .study-title h1 { max-width: 31vw; } .study-model-label, .study-title-actions > .ant-btn { display: none; } .study-thread { padding: 20px 18px; } .study-composer { padding: 5px 12px 14px; } .study-composer-footer > span { max-width: 65%; } .study-suggestions { grid-template-columns: 1fr; } .study-welcome { padding-top: 4vh; } }
</style>
