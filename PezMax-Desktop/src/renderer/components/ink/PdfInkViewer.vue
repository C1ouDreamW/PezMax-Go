<template>
    <div class="pdf-ink-viewer" :class="{ 'ink-cached': !active }">
        <div class="ink-toolbar">
            <div class="ink-group">
                <button
                    class="ink-btn"
                    :class="{ active: !writing }"
                    title="阅读：笔记只显示不接管输入"
                    @click="writing = false"
                >
                    阅读
                </button>
                <button
                    class="ink-btn"
                    :class="{ active: writing }"
                    :disabled="!inkReady"
                    title="书写：在页面上记笔记"
                    @click="writing = true"
                >
                    书写
                </button>
            </div>
            <div class="ink-group" :class="{ muted: !writing }">
                <button
                    class="ink-btn"
                    :class="{ active: tool === 'pen' }"
                    title="钢笔"
                    @click="pickTool('pen')"
                >
                    钢笔
                </button>
                <button
                    class="ink-btn"
                    :class="{ active: tool === 'highlighter' }"
                    title="荧光笔"
                    @click="pickTool('highlighter')"
                >
                    荧光笔
                </button>
                <button
                    class="ink-btn"
                    :class="{ active: tool === 'eraser' }"
                    title="橡皮：整笔擦除（手写笔笔尾同效）"
                    @click="pickTool('eraser')"
                >
                    橡皮
                </button>
                <span class="ink-divider" />
                <button
                    v-for="color in palette"
                    :key="color"
                    class="ink-swatch"
                    :class="{ active: currentColor === color }"
                    :style="{ background: color }"
                    :title="color"
                    @click="setColor(color)"
                />
                <input
                    v-if="tool !== 'eraser'"
                    v-model.number="currentWidth"
                    class="ink-width"
                    type="range"
                    :min="tool === 'highlighter' ? 6 : 0.5"
                    :max="tool === 'highlighter' ? 30 : 8"
                    :step="tool === 'highlighter' ? 1 : 0.5"
                    :title="`粗细 ${currentWidth}`"
                />
            </div>
            <div class="ink-group">
                <button class="ink-btn" :disabled="!canUndo" title="撤销 (Ctrl+Z)" @click="undo">
                    撤销
                </button>
                <button class="ink-btn" :disabled="!canRedo" title="重做 (Ctrl+Y)" @click="redo">
                    重做
                </button>
                <button
                    class="ink-btn"
                    :disabled="!inkReady || !currentPageHasInk"
                    title="清空当前页笔记"
                    @click="clearCurrentPage"
                >
                    清空本页
                </button>
            </div>
            <div class="ink-group">
                <button class="ink-btn" title="缩小" @click="stepZoom(-1)">−</button>
                <button class="ink-btn ink-zoom" title="适应宽度" @click="zoom = 0">
                    {{ zoom ? `${Math.round(scale * 100)}%` : '适宽' }}
                </button>
                <button class="ink-btn" title="放大" @click="stepZoom(1)">＋</button>
            </div>
            <div class="ink-spacer" />
            <span class="ink-status" :class="statusClass" :title="statusError">{{
                statusText
            }}</span>
            <button v-if="status === 'error' && inkReady" class="ink-btn" @click="retrySave">
                重试
            </button>
            <button v-if="inkError" class="ink-btn" @click="loadInk">重新读取笔记</button>
            <el-dropdown trigger="click" @command="onMore">
                <button class="ink-btn" title="更多">更多</button>
                <template #dropdown>
                    <el-dropdown-menu>
                        <el-dropdown-item command="svg" :disabled="!currentPageHasInk"
                            >导出本页笔记 SVG</el-dropdown-item
                        >
                        <el-dropdown-item command="delete" :disabled="!identity || leaving" divided
                            >删除本文档全部笔记</el-dropdown-item
                        >
                    </el-dropdown-menu>
                </template>
            </el-dropdown>
            <button
                class="ink-btn ink-exit"
                title="回到原预览"
                :disabled="leaving"
                @click="requestExit"
            >
                {{ leaving ? '保存后退出…' : '退出笔记' }}
            </button>
        </div>

        <div v-if="inkError" class="ink-banner">笔记暂不可用：{{ inkError }}（文档仍可阅读）</div>

        <div ref="scroller" class="ink-scroll">
            <div v-if="loading" class="ink-placeholder">正在加载文档…</div>
            <div v-else-if="loadError" class="ink-placeholder error">{{ loadError }}</div>
            <div
                v-for="page in pages"
                :key="page.pageNo"
                :ref="(el) => observePage(el, page.pageNo)"
                class="ink-page"
                :data-page="page.pageNo"
                :style="{ width: `${page.w * scale}px`, height: `${page.h * scale}px` }"
            >
                <canvas :ref="(el) => setCanvas(el, page.pageNo)" class="ink-page-canvas" />
                <svg
                    class="ink-layer"
                    :class="{ writing: writing && inkReady, erasing: tool === 'eraser' }"
                    :viewBox="`0 0 ${page.w} ${page.h}`"
                    preserveAspectRatio="none"
                    @pointerdown="onPointerDown($event, page)"
                    @pointermove="onPointerMove"
                    @pointerup="onPointerUp"
                    @pointercancel="onPointerCancel"
                    @lostpointercapture="onLostPointerCapture"
                >
                    <path
                        v-for="stroke in visibleStrokes(page.pageNo)"
                        :key="stroke.id"
                        v-bind="attrsOf(stroke)"
                    />
                    <path v-if="live && live.pageNo === page.pageNo" v-bind="live.attrs" />
                </svg>
                <span class="ink-page-no">{{ page.pageNo }} / {{ pages.length }}</span>
            </div>
        </div>
    </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { InkDocumentStore } from '@/utils/ink/ink-store.mjs'
import { pointerPagePoint, pointerSamples } from '@/utils/ink/ink-pointer.mjs'
import { createStroke, pageToSvg, strokeSvgAttributes } from '@/utils/ink/ink-model.mjs'
import { fetchPdfBytes, readLocalPdfBytes, resolveInkDocument } from '@/utils/ink/pdf-source.mjs'
import { inkApi } from '@/api/datum/ink'
import { getToken } from '@/utils/auth'
import { createInkFlushGuard, registerInkNavigationGuard } from '@/utils/ink/ink-lifecycle.mjs'

// PDF.js 分页渲染 + 每页一个 Strial WASM 引擎。页面 / 视口变换与 SVG 呈现仍归宿主，
// 缩放只改变显示比例。原 iframe 预览保持不动，本组件只在用户进入「手写笔记」时挂载。
const props = defineProps({
    source: { type: String, default: '' }, // 平台文件预览 URL
    localPath: { type: String, default: '' }, // 本地文件路径（type === 'local'）
    type: { type: String, default: '' },
    fileId: { type: [String, Number], default: '' },
    title: { type: String, default: '' },
    // 退出笔记后父组件仍保留本实例；仅停用可见性、输入与快捷键。
    active: { type: Boolean, default: true },
    // 测试可注入内存 API；生产固定走 inkApi，不新增另一套接口。
    api: { type: Object, default: () => inkApi }
})
const emit = defineEmits(['exit'])

const PEN_COLORS = ['#1f2937', '#dc2626', '#2563eb', '#16a34a', '#9333ea']
const MARKER_COLORS = ['#facc15', '#4ade80', '#60a5fa', '#f472b6']
const ZOOM_STEPS = [0.5, 0.75, 1, 1.25, 1.5, 2, 2.5, 3]
const ERASER_RADIUS_PX = 8

const writing = ref(true)
const tool = ref('pen')
const penColor = ref(PEN_COLORS[0])
const markerColor = ref(MARKER_COLORS[0])
const penWidth = ref(2)
const markerWidth = ref(14)
const zoom = ref(0) // 0 = 适应宽度
const fitScale = ref(1)
const scale = computed(() => zoom.value || fitScale.value)

const loading = ref(true)
const loadError = ref('')
const inkReady = ref(false)
const inkError = ref('')
const pages = shallowRef([]) // [{ pageNo, w, h }]，w/h 为 PDF 页尺寸（pt）
const currentPage = ref(1)
const renderTick = ref(0)
const status = ref('idle')
const statusError = ref('')
const leaving = ref(false)
const live = shallowRef(null) // 正在书写的一笔 { pageNo, attrs }
const erasing = shallowRef(null) // 正在擦除 { pageNo, ids:Set }
const scroller = ref(null)

let store = null
let pdf = null
// pdfjs-dist 6 的 PDFDocumentProxy 没有 destroy()，释放文档走 loadingTask.destroy()。
let loadingTask = null
let identity = null
let disposed = false
let unregisterInkNavigation = null
let pageObserver = null
let resizeObserver = null
let activePointer = null
let pointerLoading = null
let lossCancelFrame = 0
// 原生文档不是 Vue 可追踪对象；按钮只保留其历史的显式布尔投影。
const interacting = ref(false)
let penSeen = false
let liveFrame = 0
let rerenderTimer = 0
const canvases = new Map()
const pageElements = new Map()
const observed = new WeakSet()
const nearPages = new Set()
const pageRatios = new Map()
const rendered = new Map() // pageNo -> { scale, task }
const attrCache = new WeakMap()

const palette = computed(() => (tool.value === 'highlighter' ? MARKER_COLORS : PEN_COLORS))
const currentColor = computed(() =>
    tool.value === 'highlighter' ? markerColor.value : penColor.value
)
const currentWidth = computed({
    get: () => (tool.value === 'highlighter' ? markerWidth.value : penWidth.value),
    set: (value) => {
        if (tool.value === 'highlighter') markerWidth.value = value
        else penWidth.value = value
    }
})
const canUndo = ref(false)
const canRedo = ref(false)

function refreshInkControls() {
    canUndo.value = !interacting.value && Boolean(store?.canUndo(currentPage.value))
    canRedo.value = !interacting.value && Boolean(store?.canRedo(currentPage.value))
}
const currentPageHasInk = computed(
    () => renderTick.value >= 0 && Boolean(store?.strokes(currentPage.value).length)
)
const statusText = computed(() => {
    if (!inkReady.value) return inkError.value ? '笔记未加载' : '正在读取笔记…'
    return (
        {
            loading: '正在读取笔记…',
            pending: '未保存',
            saving: '保存中…',
            saved: '已同步到账号',
            error: statusError.value || '保存失败'
        }[status.value] || '笔记仅自己可见'
    )
})
const statusClass = computed(() => ({
    error: status.value === 'error',
    ok: status.value === 'saved'
}))

function pickTool(next) {
    tool.value = next
    writing.value = inkReady.value
}

function setColor(color) {
    if (tool.value === 'highlighter') markerColor.value = color
    else {
        penColor.value = color
        if (tool.value === 'eraser') tool.value = 'pen'
    }
}

function stepZoom(direction) {
    const current = scale.value
    const next =
        direction > 0
            ? ZOOM_STEPS.find((step) => step > current + 0.01)
            : [...ZOOM_STEPS].reverse().find((step) => step < current - 0.01)
    zoom.value = next ?? current
}

function attrsOf(stroke) {
    let attrs = attrCache.get(stroke)
    if (!attrs) {
        attrs = strokeSvgAttributes(stroke)
        attrCache.set(stroke, attrs)
    }
    return attrs
}

function visibleStrokes(pageNo) {
    void renderTick.value
    const strokes = store?.strokes(pageNo) || []
    const hidden = erasing.value?.pageNo === pageNo ? erasing.value.ids : null
    return hidden?.size ? strokes.filter((stroke) => !hidden.has(stroke.id)) : strokes
}

// ---------------------------------------------------------------------------
// 文档与笔记加载
// ---------------------------------------------------------------------------

async function openDocument() {
    loading.value = true
    loadError.value = ''
    try {
        let bytes
        if (props.type === 'local') bytes = await readLocalPdfBytes(props.localPath)
        else {
            const target = new URL(props.source, window.location.href)
            const backendSource =
                import.meta.env.VITE_APP_TARGET_URL ||
                import.meta.env.VITE_APP_BASE_API ||
                window.location.href
            const backend = new URL(backendSource, window.location.href)
            const accessToken = [window.location.origin, backend.origin].includes(target.origin)
                ? getToken()
                : ''
            bytes = await fetchPdfBytes(props.source, { accessToken })
        }
        // 先算身份再交给 PDF.js：getDocument 会把 buffer 转移给 worker。
        identity = await resolveInkDocument({ type: props.type, fileId: props.fileId, bytes })
        // Electron 39 尚无新 Map 提案方法；使用同版本官方 legacy 包及其配套 worker。
        const pdfjs = await import('pdfjs-dist/legacy/build/pdf.mjs')
        const { default: workerUrl } =
            await import('pdfjs-dist/legacy/build/pdf.worker.min.mjs?url')
        pdfjs.GlobalWorkerOptions.workerSrc = workerUrl
        const task = pdfjs.getDocument({
            data: bytes,
            isEvalSupported: false,
            useSystemFonts: true
        })
        loadingTask = task
        const password = new Promise((_resolve, reject) => {
            task.onPassword = () => {
                reject(new Error('PDF 已加密，暂不支持手写笔记'))
                void task.destroy()
            }
        })
        const documentProxy = await Promise.race([task.promise, password])
        if (disposed) {
            void task.destroy()
            return
        }
        pdf = documentProxy
        const sizes = []
        for (let pageNo = 1; pageNo <= pdf.numPages; pageNo++) {
            const page = await pdf.getPage(pageNo)
            const viewport = page.getViewport({ scale: 1 })
            sizes.push({ pageNo, w: viewport.width, h: viewport.height })
        }
        if (disposed) return
        pages.value = sizes
        updateFitScale()
    } catch (error) {
        if (!disposed) loadError.value = error?.message || '文档加载失败'
        return
    } finally {
        loading.value = false
    }
    await loadInk()
}

async function loadInk() {
    inkError.value = ''
    inkReady.value = false
    if (!identity) {
        inkError.value = '无法识别该文档'
        writing.value = false
        return
    }
    void store?.dispose().catch(() => {})
    store = new InkDocumentStore({
        api: props.api,
        docKind: identity.docKind,
        docKey: identity.docKey,
        docTitle: props.title,
        onChange: (event) => {
            if (event.type === 'status') {
                status.value = event.status
                statusError.value = event.error
            }
            if (event.type === 'page') inkError.value = ''
            refreshInkControls()
            renderTick.value++
        }
    })
    try {
        await store.loadIndex()
        if (disposed) return
        inkReady.value = true
        for (const pageNo of nearPages) loadInkPage(pageNo)
    } catch (error) {
        if (disposed) return
        inkError.value = error?.message || '笔记读取失败'
        writing.value = false
    }
}

// 视口进入/渲染时只读取索引里真实存在的页；正文拉取完成会触发 onChange，
// 再刷新 SVG 层。失败不静默：解除书写入口并保留同一页的重试机会。
function loadInkPage(pageNo) {
    if (!store?.hasIndexedPage(pageNo)) return
    const dims = pages.value.find((page) => page.pageNo === pageNo)
    const current = store
    void current.ensurePageLoaded(pageNo, dims?.w, dims?.h).catch((error) => {
        if (disposed || store !== current) return
        inkError.value = error?.message || '笔记页读取失败'
        writing.value = false
        refreshInkControls()
        renderTick.value++
    })
}

// ---------------------------------------------------------------------------
// 页面渲染：只渲染视口附近的页，离开后释放画布内存
// ---------------------------------------------------------------------------

function updateFitScale() {
    const width = scroller.value?.clientWidth || 0
    const widest = Math.max(0, ...pages.value.map((page) => page.w))
    if (!width || !widest) return
    fitScale.value = Math.min(4, Math.max(0.25, (width - 56) / widest))
}

function setCanvas(element, pageNo) {
    if (element) canvases.set(pageNo, element)
    else canvases.delete(pageNo)
}

function observePage(element, pageNo) {
    if (!element) {
        pageElements.delete(pageNo)
        return
    }
    pageElements.set(pageNo, element)
    if (!observed.has(element) && pageObserver) {
        observed.add(element)
        pageObserver.observe(element)
    }
}

function onPagesIntersect(entries) {
    for (const entry of entries) {
        const pageNo = Number(entry.target.dataset.page)
        if (entry.isIntersecting) {
            nearPages.add(pageNo)
            void renderPage(pageNo)
            loadInkPage(pageNo)
        } else {
            nearPages.delete(pageNo)
            releasePage(pageNo)
        }
    }
}

// 当前页 = 视口内可见面积最大的页（清空本页 / 导出 SVG 的作用对象）。
function onVisibleRatio(entries) {
    for (const entry of entries)
        pageRatios.set(
            Number(entry.target.dataset.page),
            entry.isIntersecting ? entry.intersectionRect.width * entry.intersectionRect.height : 0
        )
    let best = currentPage.value
    let bestRatio = -1
    for (const [pageNo, ratio] of pageRatios) {
        if (ratio > bestRatio) {
            best = pageNo
            bestRatio = ratio
        }
    }
    currentPage.value = best
}
let ratioObserver = null

function releasePage(pageNo) {
    rendered.get(pageNo)?.task?.cancel?.()
    rendered.delete(pageNo)
    const canvas = canvases.get(pageNo)
    if (canvas) {
        canvas.width = 0
        canvas.height = 0
    }
}

async function renderPage(pageNo) {
    const canvas = canvases.get(pageNo)
    if (!canvas || !pdf) return
    const target = scale.value
    const current = rendered.get(pageNo)
    if (current && current.scale === target) return
    current?.task?.cancel?.()
    const entry = { scale: target, task: null }
    rendered.set(pageNo, entry)
    try {
        const page = await pdf.getPage(pageNo)
        if (rendered.get(pageNo) !== entry) return
        const viewport = page.getViewport({ scale: target * (window.devicePixelRatio || 1) })
        // 离屏绘制完成后再整体换上，缩放时不出现白屏闪烁。
        const offscreen = document.createElement('canvas')
        offscreen.width = Math.floor(viewport.width)
        offscreen.height = Math.floor(viewport.height)
        const context = offscreen.getContext('2d')
        entry.task = page.render({ canvas: offscreen, canvasContext: context, viewport })
        await entry.task.promise
        if (rendered.get(pageNo) !== entry || disposed) return
        canvas.width = offscreen.width
        canvas.height = offscreen.height
        canvas.getContext('2d').drawImage(offscreen, 0, 0)
        loadInkPage(pageNo)
    } catch (error) {
        if (rendered.get(pageNo) === entry) rendered.delete(pageNo)
        if (error?.name !== 'RenderingCancelledException')
            console.warn('[ink] 页面渲染失败', pageNo, error)
    }
}

watch(scale, async (next, previous) => {
    const element = scroller.value
    const ratio = element && element.scrollHeight ? element.scrollTop / element.scrollHeight : 0
    await nextTick()
    if (element && previous) element.scrollTop = ratio * element.scrollHeight
    clearTimeout(rerenderTimer)
    rerenderTimer = setTimeout(() => {
        for (const pageNo of nearPages) void renderPage(pageNo)
    }, 120)
})

// ---------------------------------------------------------------------------
// 书写与擦除
// ---------------------------------------------------------------------------

function samplesOf(event) {
    const coalesced = event.getCoalescedEvents?.()
    return coalesced && coalesced.length ? coalesced : [event]
}

// 合并事件没有 currentTarget；每个采样重新取矩形，滚动时也不沿用旧坐标。
function pagePoint(sample) {
    const { element, page } = activePointer
    return pointerPagePoint(sample, page, element.getBoundingClientRect())
}

async function onPointerDown(event, page) {
    if (!writing.value || !inkReady.value || activePointer || pointerLoading !== null) return
    if (event.pointerType === 'pen') penSeen = true
    else if (event.pointerType === 'touch' && penSeen) return // 用过手写笔后忽略手掌 / 手指触碰
    if (event.pointerType === 'mouse' && event.button !== 0) return
    event.preventDefault()
    const element = event.currentTarget
    const pointerId = event.pointerId
    const rawSamples = [...samplesOf(event)]
    const rect = element.getBoundingClientRect()
    // buttons & 32：手写笔笔尾橡皮
    const eraser = tool.value === 'eraser' || (event.buttons & 32) !== 0
    element.setPointerCapture?.(pointerId)
    pointerLoading = pointerId
    const currentStore = store
    try {
        // 索引中已有的页先按需拉取正文再落笔；新页由 ensurePageLoaded 建空页。
        await currentStore.ensurePageLoaded(page.pageNo, page.w, page.h)
    } catch (error) {
        if (pointerLoading === pointerId) pointerLoading = null
        if (element.hasPointerCapture?.(pointerId)) element.releasePointerCapture?.(pointerId)
        if (!disposed) failPointer(error)
        return
    }
    if (pointerLoading === pointerId) pointerLoading = null
    if (
        disposed ||
        activePointer ||
        store !== currentStore ||
        !writing.value ||
        !inkReady.value ||
        !element.hasPointerCapture?.(pointerId)
    ) {
        if (element.hasPointerCapture?.(pointerId)) element.releasePointerCapture?.(pointerId)
        return
    }
    activePointer = {
        id: pointerId,
        page,
        element,
        eraser,
        strokeId: null,
        ids: new Set()
    }
    interacting.value = true
    refreshInkControls()
    try {
        if (eraser) {
            erasing.value = { pageNo: page.pageNo, ids: new Set() }
            erasePointerPoints(rawSamples.map((sample) => pointerPagePoint(sample, page, rect)))
            return
        }
        const options =
            tool.value === 'highlighter'
                ? { tool: 'highlighter', color: markerColor.value, width: markerWidth.value }
                : { tool: 'pen', color: penColor.value, width: penWidth.value }
        activePointer.strokeId = store.beginStroke(page.pageNo, createStroke(options))
        // 已等待网络；初始采样按 pointerdown 当时的页面矩形换算，之后仍用
        // 现有 activePointer + pointerup 的最后坐标。
        appendPointerSamples(pointerSamples(rawSamples, page, () => rect))
        renderTick.value++
    } catch (error) {
        failPointer(error)
    }
}

function onPointerMove(event) {
    if (!activePointer || event.pointerId !== activePointer.id) return
    try {
        if (activePointer.eraser) eraseSamples(event)
        else addSamples(event)
    } catch (error) {
        failPointer(error)
    }
}

function appendPointerSamples(samples) {
    store.appendSamples(activePointer.page.pageNo, samples, activePointer.strokeId)
    if (!liveFrame) liveFrame = requestAnimationFrame(paintLive)
}

function addSamples(event) {
    appendPointerSamples(
        pointerSamples(samplesOf(event), activePointer.page, () =>
            activePointer.element.getBoundingClientRect()
        )
    )
}

function paintLive() {
    liveFrame = 0
    if (!activePointer?.strokeId) return
    try {
        const stroke = store.liveStroke(activePointer.page.pageNo)
        live.value = stroke
            ? { pageNo: activePointer.page.pageNo, attrs: strokeSvgAttributes(stroke) }
            : null
    } catch (error) {
        failPointer(error)
    }
}

function erasePointerPoints(points) {
    const { page } = activePointer
    const radius = ERASER_RADIUS_PX / scale.value
    const hits = new Set(erasing.value.ids)
    for (const point of points) {
        if (!point) continue
        // 宿主插值输入位置；距离命中交给 Strial，保留旧的快速拖擦意图。
        const previous = activePointer.lastErase
        const distance = previous ? Math.hypot(point.x - previous.x, point.y - previous.y) : 0
        const steps = Math.max(1, Math.ceil(distance / Math.max(radius / 2, 0.5)))
        for (let i = 0; i <= steps; i++) {
            const t = previous ? i / steps : 1
            const x = previous ? previous.x + (point.x - previous.x) * t : point.x
            const y = previous ? previous.y + (point.y - previous.y) * t : point.y
            const hit = store.hitStroke(page.pageNo, x, y, radius)
            if (hit) {
                // 只隐藏而不加入抬笔集合会造成界面已擦除、账号里却仍在。
                hits.add(hit.id)
                activePointer.ids.add(hit.id)
            }
        }
        activePointer.lastErase = point
    }
    if (hits.size !== erasing.value.ids.size) erasing.value = { pageNo: page.pageNo, ids: hits }
}

function eraseSamples(event) {
    erasePointerPoints(samplesOf(event).map(pagePoint))
}

function onPointerUp(event) {
    if (!activePointer || event.pointerId !== activePointer.id) return
    const { page, eraser, strokeId } = activePointer
    try {
        if (eraser) eraseSamples(event)
        else addSamples(event)
        // 409 合并会改变原生下标，抬笔只能按不可变 ID 重新定位。
        if (eraser) store.removeStrokes(page.pageNo, activePointer.ids)
        else if (!store.finishStroke(page.pageNo, strokeId)) {
            throw new Error('笔划状态已变化，请重新落笔')
        }
        activePointer = null
        clearInteraction()
        renderTick.value++
    } catch (error) {
        failPointer(error)
    }
}

function onPointerCancel(event) {
    if (!activePointer || event.pointerId !== activePointer.id) return
    const pointer = activePointer
    clearInteraction()
    if (pointer && !pointer.eraser) store.cancelStroke(pointer.page.pageNo, pointer.strokeId)
    refreshInkControls()
    renderTick.value++
}

function onLostPointerCapture(event) {
    if (!activePointer || event.pointerId !== activePointer.id) return
    // 丢失捕获不等于输入已取消；真实点流仍可继续到 pointerup。
    // 对仍按下的指针尝试恢复捕获，只有在它已失效时才丢弃未完成笔划。
    if (event.buttons !== 0 && activePointer.element.isConnected) {
        try {
            activePointer.element.setPointerCapture?.(event.pointerId)
            return
        } catch {
            /* 落到统一的取消路径，不提交半截笔迹。 */
        }
    }
    const pointer = activePointer
    // Electron 会在真实 pointerup 邻近位置再发 buttons=0 的 lostcapture。
    // 若此刻取消，就会把本来完整的笔划丢掉；先让同批输入处理抬笔。
    if (lossCancelFrame) cancelAnimationFrame(lossCancelFrame)
    lossCancelFrame = requestAnimationFrame(() => {
        lossCancelFrame = 0
        if (activePointer === pointer) onPointerCancel(event)
    })
}

function clearInteraction() {
    if (lossCancelFrame) cancelAnimationFrame(lossCancelFrame)
    lossCancelFrame = 0
    if (liveFrame) cancelAnimationFrame(liveFrame)
    liveFrame = 0
    activePointer = null
    pointerLoading = null
    erasing.value = null
    live.value = null
    interacting.value = false
    refreshInkControls()
}

function failPointer(error) {
    const pointer = activePointer
    clearInteraction()
    if (pointer && !pointer.eraser) store.cancelStroke(pointer.page.pageNo, pointer.strokeId)
    inkError.value = error?.message || '笔迹采样失败，请重新读取笔记'
    writing.value = false
    renderTick.value++
    refreshInkControls()
}

// ---------------------------------------------------------------------------
// 工具栏动作
// ---------------------------------------------------------------------------

function undo() {
    if (!activePointer) store?.undo(currentPage.value)
}

function redo() {
    if (!activePointer) store?.redo(currentPage.value)
}

async function clearCurrentPage() {
    const pageNo = currentPage.value
    try {
        await ElMessageBox.confirm(
            `清空第 ${pageNo} 页的全部笔记？可用「撤销」恢复。`,
            '清空本页',
            { type: 'warning', confirmButtonText: '清空', cancelButtonText: '取消' }
        )
    } catch {
        return
    }
    store?.clearPage(pageNo)
}

function retrySave() {
    void store?.flush().catch(() => {})
}

function exportCurrentPageSvg() {
    const entry = store?.pages.get(currentPage.value)
    if (!entry?.page.strokes.length) return
    const blob = new Blob([pageToSvg(entry.page)], { type: 'image/svg+xml' })
    const url = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = `${(props.title || '笔记').replace(/[\\/:*?"<>|]/g, '_')}-第${currentPage.value}页.svg`
    anchor.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
}

async function deleteAllInk() {
    try {
        await ElMessageBox.confirm('删除本文档在你账号下的全部笔记？此操作不可撤销。', '删除笔记', {
            type: 'warning',
            confirmButtonText: '删除',
            cancelButtonText: '取消'
        })
    } catch {
        return
    }
    try {
        await store.deleteAll()
        // 整份笔记读取失败时仍允许显式重置，清空后直接回到可书写状态。
        inkError.value = ''
        inkReady.value = true
        writing.value = true
        ElMessage.success('已删除本文档全部笔记')
    } catch (error) {
        ElMessage.error(error?.message || '笔记删除失败')
    }
}

function onMore(command) {
    if (command === 'svg') exportCurrentPageSvg()
    else if (command === 'delete') void deleteAllInk()
}

function onKeydown(event) {
    if (!props.active || !inkReady.value || !(event.ctrlKey || event.metaKey)) return
    const target = event.target
    if (target?.closest?.('input, textarea, [contenteditable="true"]')) return
    const key = event.key.toLowerCase()
    if (key === 'z' && !event.shiftKey) {
        event.preventDefault()
        undo()
    } else if (key === 'y' || (key === 'z' && event.shiftKey)) {
        event.preventDefault()
        redo()
    }
}

const leaveWithFlush = createInkFlushGuard(
    () => store,
    async () => {
        try {
            await ElMessageBox.confirm(
                '本次修改尚未同步到账号。选择「继续编辑」可保留笔迹并重试；放弃修改后才会离开。',
                '笔迹尚未保存',
                {
                    type: 'warning',
                    confirmButtonText: '继续编辑',
                    cancelButtonText: '放弃修改并离开'
                }
            )
            return false
        } catch (action) {
            return action === 'cancel'
        }
    }
)

async function requestExit() {
    leaving.value = true
    try {
        const allowed = await leaveWithFlush()
        if (allowed) emit('exit')
    } finally {
        leaving.value = false
    }
}

function onBeforeUnload(event) {
    if (!store?.hasUnsaved()) return
    event.preventDefault()
    // Electron 用 returnValue=false 表示拒绝本次 beforeunload，提示由原生窗口呈现。
    event.returnValue = false
}

// ---------------------------------------------------------------------------
// 生命周期
// ---------------------------------------------------------------------------

onMounted(() => {
    pageObserver = new IntersectionObserver(onPagesIntersect, {
        root: scroller.value,
        rootMargin: '800px 0px'
    })
    ratioObserver = new IntersectionObserver(onVisibleRatio, {
        root: scroller.value,
        threshold: [0, 0.25, 0.5, 0.75, 1]
    })
    resizeObserver = new ResizeObserver(() => updateFitScale())
    resizeObserver.observe(scroller.value)
    window.addEventListener('keydown', onKeydown)
    window.addEventListener('beforeunload', onBeforeUnload)
    unregisterInkNavigation = registerInkNavigationGuard(leaveWithFlush)
    void openDocument()
})

// 新页加入后补挂可见度观察（pageObserver 在 observePage 中挂）。
watch(pages, async () => {
    await nextTick()
    for (const element of pageElements.values()) ratioObserver?.observe(element)
})

watch(currentPage, refreshInkControls)

onBeforeUnmount(() => {
    disposed = true
    const pointer = activePointer
    clearInteraction()
    if (pointer && !pointer.eraser) store.cancelStroke(pointer.page.pageNo, pointer.strokeId)
    window.removeEventListener('keydown', onKeydown)
    window.removeEventListener('beforeunload', onBeforeUnload)
    unregisterInkNavigation?.()
    pageObserver?.disconnect()
    ratioObserver?.disconnect()
    resizeObserver?.disconnect()
    clearTimeout(rerenderTimer)
    if (liveFrame) cancelAnimationFrame(liveFrame)
    liveFrame = 0
    activePointer = null
    live.value = null
    erasing.value = null
    for (const pageNo of [...rendered.keys()]) releasePage(pageNo)
    // 关闭标签 / 退出笔记时尽力保存未落库的笔画，不阻塞卸载。
    void store?.dispose().catch(() => {})
    void loadingTask?.destroy()
})
</script>

<style scoped>
.pdf-ink-viewer {
    position: absolute;
    inset: 0;
    display: flex;
    flex-direction: column;
    background: var(--ide-editor-bg, #f5f5f5);
}
.pdf-ink-viewer.ink-cached {
    visibility: hidden;
    pointer-events: none;
}
.ink-toolbar {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    padding: 6px 12px;
    border-bottom: 1px solid var(--ide-border);
    background: var(--ide-panel-bg, #fff);
    color: var(--ide-text);
    font-size: 12px;
    max-height: 42%;
    overflow: auto;
    align-content: flex-start;
    scrollbar-width: thin;
}
.ink-group {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    min-width: 0;
    gap: 4px;
}
.ink-group.muted {
    opacity: 0.45;
}
.ink-divider {
    width: 1px;
    height: 18px;
    margin: 0 4px;
    background: var(--ide-border);
}
.ink-spacer {
    flex: 1;
}
.ink-btn {
    min-height: 30px;
    padding: 0 10px;
    border: 1px solid var(--ide-border);
    border-radius: 6px;
    background: transparent;
    color: var(--ide-text);
    cursor: pointer;
    font-size: 12px;
}
.ink-btn:hover:not(:disabled) {
    border-color: var(--ide-accent);
    color: var(--ide-accent);
}
.ink-btn.active {
    border-color: var(--ide-accent);
    background: rgba(var(--ide-accent-rgb, 64, 158, 255), 0.12);
    color: var(--ide-accent);
}
.ink-btn:disabled {
    opacity: 0.4;
    cursor: not-allowed;
}
.ink-zoom {
    min-width: 52px;
}
.ink-exit {
    border-color: var(--ide-accent);
    color: var(--ide-accent);
}
.ink-swatch {
    width: 18px;
    height: 18px;
    padding: 0;
    border: 2px solid transparent;
    border-radius: 50%;
    cursor: pointer;
    box-shadow: 0 0 0 1px var(--ide-border);
}
.ink-swatch.active {
    border-color: var(--ide-bg, #fff);
    box-shadow: 0 0 0 2px var(--ide-accent);
}
.ink-width {
    width: 84px;
}
.ink-status {
    color: var(--ide-text-light);
    overflow-wrap: anywhere;
}
.ink-status.error {
    color: #dc2626;
}
.ink-status.ok {
    color: #16a34a;
}
.ink-banner {
    padding: 6px 12px;
    background: rgba(245, 158, 11, 0.12);
    color: #b45309;
    font-size: 12px;
}
.ink-scroll {
    position: relative;
    flex: 1;
    overflow: auto;
    padding: 16px 24px 96px;
}
.ink-placeholder {
    padding: 48px;
    text-align: center;
    color: var(--ide-text-light);
}
.ink-placeholder.error {
    color: #dc2626;
}
.ink-page {
    position: relative;
    margin: 0 auto 16px;
    background: #fff;
    box-shadow: 0 1px 6px rgba(0, 0, 0, 0.18);
}
.ink-page-canvas {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
}
.ink-layer {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    pointer-events: none;
    overflow: visible;
}
.ink-layer.writing {
    pointer-events: auto;
    touch-action: none;
    cursor: crosshair;
}
.ink-layer.writing.erasing {
    cursor: cell;
}
.ink-page-no {
    position: absolute;
    right: 8px;
    bottom: -14px;
    font-size: 10px;
    color: var(--ide-text-light);
    user-select: none;
}

@media (max-width: 560px) {
    .ink-toolbar {
        gap: 6px;
        padding: 6px 8px;
    }
    .ink-spacer {
        display: none;
    }
    .ink-btn {
        padding: 0 7px;
    }
}

@media (pointer: coarse) {
    .ink-btn {
        min-height: 40px;
        padding: 0 12px;
        font-size: 13px;
    }
    .ink-swatch {
        width: 28px;
        height: 28px;
    }
}
</style>
