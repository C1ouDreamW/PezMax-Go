<template>
  <AModal
    :open="modelValue"
    title="DLC 内容包"
    :width="680"
    :footer="null"
    :destroy-on-close="true"
    @cancel="close"
  >
    <p class="dlc-intro">
      下载、启用或停用 PezMax 的内容包。内容包由发布者签名，安装前在客户端校验签名、大小和 SHA-256；
      模型 API Key、平台登录 token 不进入内容包。
    </p>
    <AAlert
      v-if="!signedIn"
      type="warning"
      show-icon
      message="请先登录"
      description="登录后 DLC 中心才能通过你的平台身份获取和下载内容包。"
    />
    <template v-else>
      <div class="dlc-toolbar">
        <AButton size="small" :loading="loading" @click="load">刷新目录</AButton>
        <span class="dlc-hint">安装在当前电脑；关闭窗口不会删除已安装包。</span>
      </div>
      <AAlert v-if="error" class="dlc-error" type="error" show-icon :message="error" />
      <div v-if="loading && !packages.length" class="dlc-empty"><ASpin size="small" /> 正在读取签名目录…</div>
      <div v-else-if="!error && loaded && !packages.length" class="dlc-empty">当前 DLC 目录中没有内容包。</div>
      <article v-for="item in packages" :key="item.id" class="dlc-card">
        <header class="dlc-card-head">
          <strong>{{ item.name }}</strong>
          <ATag color="blue">{{ item.version }}</ATag>
          <ATag v-if="item.installed && !item.updateAvailable" color="green">已安装</ATag>
          <ATag v-if="item.updateAvailable" color="orange">可更新到 {{ item.version }}</ATag>
          <ATag v-if="item.installed && item.enabled" color="cyan">已启用</ATag>
        </header>
        <p class="dlc-description">{{ item.description }}</p>
        <p class="dlc-meta">
          {{ formatSize(item.size) }} · 发布于 {{ formatDate(item.publishedAt) }} · 最低宿主版本 {{ item.minHostVersion }}
          <template v-if="item.installedVersion && item.installedVersion !== item.version">
            · 本机已装 {{ item.installedVersion }}
          </template>
        </p>
        <div class="dlc-actions">
          <AButton
            v-if="!item.installed"
            type="primary"
            :loading="busyId === item.id"
            :disabled="!!busyId && busyId !== item.id"
            @click="install(item)"
          >下载并安装</AButton>
          <AButton
            v-if="item.updateAvailable"
            type="primary"
            :loading="busyId === item.id"
            :disabled="!!busyId && busyId !== item.id"
            @click="install(item)"
          >更新到 {{ item.version }}</AButton>
          <AButton
            v-if="item.installed && item.enabled && !item.updateAvailable"
            type="primary"
            :disabled="busyId === item.id"
            @click="open(item.id)"
          >打开</AButton>
          <AButton
            v-if="item.installed"
            :loading="busyId === item.id"
            :disabled="!!busyId && busyId !== item.id"
            @click="toggle(item)"
          >{{ item.enabled ? '停用' : '启用' }}</AButton>
          <AButton
            v-if="item.installed"
            danger
            :loading="busyId === item.id"
            :disabled="!!busyId && busyId !== item.id"
            @click="remove(item)"
          >卸载</AButton>
          <span v-if="busyId === item.id" class="dlc-hint">正在处理，请稍候…</span>
        </div>
      </article>
      <p class="dlc-footnote">
        当前清单来自已通过 Ed25519 验签的目录；下载包校验失败时不会替换或覆盖本机已安装版本。
      </p>
    </template>
  </AModal>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { Alert as AAlert, Button as AButton, Modal as AModal, Spin as ASpin, Tag as ATag } from 'ant-design-vue'
import useUserStore from '@/store/modules/user'
import { dlcCall, dlcErrorText } from '@/api/dlc'

const props = defineProps({ modelValue: { type: Boolean, default: false } })
const emit = defineEmits(['update:modelValue', 'changed', 'open'])
const userStore = useUserStore()
const signedIn = computed(() => !!userStore.token)
const packages = ref([])
const loading = ref(false)
const loaded = ref(false)
const busyId = ref('')
const error = ref('')

function context() {
  return { token: userStore.token, userId: String(userStore.id ?? ''), nickName: userStore.nickName || '' }
}
function formatSize(size) {
  if (typeof size !== 'number' || size < 0) return '大小未知'
  if (size < 1024) return `${size} B`
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  return `${(size / 1024 / 1024).toFixed(1)} MB`
}
function formatDate(value) {
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleDateString()
}
function close() {
  if (!busyId.value) emit('update:modelValue', false)
}

async function load() {
  if (loading.value) return
  error.value = ''
  if (!signedIn.value) { packages.value = []; loaded.value = false; return }
  loading.value = true
  try {
    const result = await dlcCall('list', context())
    packages.value = Array.isArray(result?.packages) ? result.packages : []
    loaded.value = true
  } catch (err) {
    packages.value = []
    loaded.value = true
    error.value = dlcErrorText(err)
  } finally {
    loading.value = false
  }
}

async function act(id, operation) {
  if (busyId.value) return
  busyId.value = id
  error.value = ''
  try {
    await operation()
    await load()
    emit('changed')
  } catch (err) {
    error.value = dlcErrorText(err)
  } finally {
    busyId.value = ''
  }
}
function install(item) {
  return act(item.id, () => dlcCall('install', context(), item.id))
}
function toggle(item) {
  return act(item.id, () => dlcCall(item.enabled ? 'disable' : 'enable', item.id))
}
function remove(item) {
  return act(item.id, () => dlcCall('uninstall', item.id))
}
async function open(id) {
  if (busyId.value) return
  error.value = ''
  try {
    await dlcCall('open', context(), id)
    emit('open', id)
    emit('update:modelValue', false)
  } catch (err) {
    error.value = dlcErrorText(err)
  }
}

watch(() => props.modelValue, isOpen => {
  if (isOpen) void load()
})
watch(() => userStore.token, token => {
  if (!token) { packages.value = []; loaded.value = false; error.value = '' }
})
</script>

<style scoped>
.dlc-intro { margin: 4px 0 16px; color: var(--el-text-color-regular, #606266); line-height: 1.7; }
.dlc-toolbar { display: flex; align-items: center; gap: 12px; margin-bottom: 12px; }
.dlc-hint { color: var(--el-text-color-secondary, #909399); font-size: 12px; }
.dlc-error { margin-bottom: 12px; }
.dlc-empty { padding: 38px 0; text-align: center; color: var(--el-text-color-secondary, #909399); }
.dlc-card { border: 1px solid var(--el-border-color, #e5e7eb); border-radius: 12px; padding: 18px; margin-bottom: 12px; background: var(--el-bg-color, #fff); }
.dlc-card-head { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; font-size: 17px; }
.dlc-description { margin: 10px 0 6px; line-height: 1.7; color: var(--el-text-color-regular, #606266); white-space: pre-wrap; }
.dlc-meta { margin: 0 0 14px; color: var(--el-text-color-secondary, #909399); font-size: 12px; }
.dlc-actions { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.dlc-footnote { margin: 16px 0 2px; color: var(--el-text-color-secondary, #909399); font-size: 12px; line-height: 1.6; }
</style>
