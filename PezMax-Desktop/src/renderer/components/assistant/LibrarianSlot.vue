<template>
  <section class="librarian-slot" aria-label="Librarian">
    <iframe
      ref="frame"
      class="librarian-frame"
      :src="frameUrl"
      title="Librarian"
      sandbox="allow-scripts allow-same-origin"
      @load="onFrameLoad"
    />
  </section>
</template>

<script setup>
import { onBeforeUnmount, onMounted, ref } from 'vue'
import useUserStore from '@/store/modules/user'
import { dlcCall } from '@/api/dlc'

const PACKAGE_ID = 'study-assistant'
const frame = ref(null)
const frameUrl = `pezmax-dlc://${PACKAGE_ID}/index.html`
const userStore = useUserStore()
let channel = ''
let packageVersion = ''
let disposed = false
let stopProgress = () => {}
const allowedMethods = new Set([
  'context', 'sync', 'assistant', 'knowledge', 'uploadAnswerArtifact', 'saveArtifact', 'openExternal', 'openResource', 'copyText', 'saveSession'
])

function post(message) {
  const target = frame.value?.contentWindow
  if (!target) return
  target.postMessage({ ...message, source: 'pezmax-dlc-host', channel }, '*')
}
function reply(id, result) {
  if (!channel) return
  post({ type: 'reply', id, ...result })
}
function context() {
  return {
    token: userStore.token,
    userId: String(userStore.id ?? ''),
    nickName: userStore.nickName || ''
  }
}

async function onFrameLoad() {
  if (disposed) return
  try {
    const records = await dlcCall('installed')
    const record = Array.isArray(records)
      ? records.find(item => item.id === PACKAGE_ID && item.enabled && item.slot === 'assistant.workspace')
      : null
    if (!record) return
    packageVersion = record.version
    channel = globalThis.crypto.randomUUID()
    post({ type: 'init', packageId: PACKAGE_ID, packageVersion })
  } catch { /* the iframe stays inert if the slot cannot be resolved */ }
}

async function onMessage(event) {
  if (disposed || !event.source || event.source !== frame.value?.contentWindow) return
  const data = event.data
  if (!data || data.source !== 'pezmax-dlc-page' || data.channel !== channel || data.type !== 'request' ||
      typeof data.id !== 'string' || !allowedMethods.has(data.method)) return
  try {
    if (!userStore.token) {
      const error = new Error('请先登录再使用 Librarian')
      error.code = 'DLC_AUTH_REQUIRED'
      reply(data.id, { ok: false, error: error.message, code: error.code, status: 401 })
      return
    }
    const bridge = window.electronAPI?.dlc?.bridge
    if (typeof bridge !== 'function') throw new Error('DLC 宿主桥不可用')
    const result = await bridge(context(), data.method, data.args, PACKAGE_ID)
    if (result && typeof result === 'object') reply(data.id, result)
    else reply(data.id, { ok: false, error: 'DLC 宿主桥返回无效', code: 'DLC_UNAVAILABLE', status: 500 })
  } catch (error) {
    reply(data.id, { ok: false, error: error?.message || 'DLC 操作失败，请稍后重试', code: error?.code || 'DLC_UNAVAILABLE', status: error?.status || 500 })
  }
}

function onProgress(event) {
  if (!channel || disposed) return
  post({ type: 'progress', data: event })
}

onMounted(() => {
  window.addEventListener('message', onMessage)
  const progress = window.electronAPI?.dlc?.onHostProgress
  if (typeof progress === 'function') stopProgress = progress(onProgress) || (() => {})
})
onBeforeUnmount(() => {
  disposed = true
  window.removeEventListener('message', onMessage)
  stopProgress()
  channel = ''
  packageVersion = ''
})
</script>

<style scoped>
.librarian-slot {
  display: flex;
  flex: 1;
  width: 100%;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  border-radius: var(--ide-border-radius, 12px);
}
.librarian-frame {
  width: 100%;
  height: 100%;
  border: 0;
  background: #fff;
  display: block;
}
</style>
