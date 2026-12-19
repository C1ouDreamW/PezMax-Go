import { createApp, h, nextTick, ref } from 'vue'
import ElementPlus from 'element-plus'
import 'element-plus/dist/index.css'
import MainEditor from '@/views/home/components/MainEditor.vue'
import SvgIcon from '@/components/SvgIcon/index.vue'
import 'virtual:svg-icons-register'
import { prepareStrialPages } from '@/utils/ink/strial-page.mjs'
import { InkDocumentStore } from '@/utils/ink/ink-store.mjs'

// 真实原型的只读探针，不替换引擎、输入处理或 HTTP 实现。
const stores = []
const originalLoad = InkDocumentStore.prototype.load
InkDocumentStore.prototype.load = function (...args) {
    stores.push(this)
    return originalLoad.apply(this, args)
}

const apiBase = import.meta.env.VITE_APP_BASE_API
window.localStorage.setItem('Admin-Token', 'mock-only-alpha-token')
const tab = {
    id: 'mock-pdf-tab',
    type: 'file',
    fileExt: 'pdf',
    title: 'Strial 本机生产模拟',
    url: `${apiBase}/mock/document.pdf`,
    originalData: { fileId: '42' }
}
const openTabs = Object.freeze([tab])
const generation = ref(0)
const app = createApp({
    setup: () => () =>
        h(MainEditor, {
            key: generation.value,
            openTabs,
            activeTab: tab.id
        })
})
app.use(ElementPlus)
    .use((await import('pinia')).createPinia())
    .component('SvgIcon', SvgIcon)
    .mount('#app')

window.localStorage.setItem('Admin-Token', 'mock-only-alpha-token')
const runtime = await prepareStrialPages()
const inputEvents = []
let lastPen = null
for (const type of [
    'pointerdown',
    'pointermove',
    'pointerup',
    'pointercancel',
    'gotpointercapture',
    'lostpointercapture'
]) {
    window.addEventListener(
        type,
        (event) => {
            if (event.isTrusted && type === 'pointerdown' && event.pointerType === 'pen')
                lastPen = { id: event.pointerId, element: event.target }
            inputEvents.push({
                type,
                pointerType: event.pointerType,
                pointerId: event.pointerId,
                pressure: event.pressure,
                buttons: event.buttons,
                trusted: event.isTrusted,
                x: event.clientX,
                y: event.clientY,
                targetTag: event.target?.tagName,
                targetClass: event.target?.getAttribute?.('class'),
                connected: event.target?.isConnected,
                hasCapture: event.target?.hasPointerCapture?.(event.pointerId) ?? null
            })
        },
        true
    )
}
const delayFrame = () => new Promise((resolve) => requestAnimationFrame(resolve))

async function interruptPen(kind) {
    if (!lastPen?.element.isConnected || !lastPen.element.hasPointerCapture(lastPen.id))
        throw new Error('测试笔没有实际指针捕获，不能验证中断')
    const recaptureCalls = []
    if (kind === 'recapture') {
        // 真正 release 的 lost 可能在浏览器交付时已携带 buttons=0（已实测）。
        // 注入按住按钮的 lost，核对生产分支用同一真实 pointerId 重新捕获；末点仍由真实 pointerup 交付。
        const original = lastPen.element.setPointerCapture.bind(lastPen.element)
        lastPen.element.setPointerCapture = (id) => {
            recaptureCalls.push(id)
            return original(id)
        }
        try {
            lastPen.element.dispatchEvent(
                new PointerEvent('lostpointercapture', {
                    pointerId: lastPen.id,
                    pointerType: 'pen',
                    pressure: lastPen.pressure || 0.4,
                    buttons: 1,
                    bubbles: true,
                    isPrimary: true
                })
            )
            await delayFrame()
        } finally {
            lastPen.element.setPointerCapture = original
        }
    } else
        lastPen.element.dispatchEvent(
            new PointerEvent(kind, {
                pointerId: lastPen.id,
                pointerType: 'pen',
                pressure: 0,
                buttons: 0,
                bubbles: true,
                isPrimary: true
            })
        )
    await delayFrame()
    return {
        kind,
        pointerId: lastPen.id,
        recaptureCalls,
        hasCapture: lastPen.element.hasPointerCapture(lastPen.id),
        events: inputEvents.slice(-12)
    }
}

const paths = () =>
    [...document.querySelectorAll('.ink-page[data-page="1"] .ink-layer > path')].map((path) => {
        const box = path.getBBox()
        return {
            d: path.getAttribute('d'),
            fill: path.getAttribute('fill'),
            opacity: path.getAttribute('opacity'),
            x: box.x,
            y: box.y,
            width: box.width,
            height: box.height
        }
    })
window.__inkProduction = Object.freeze({
    tab,
    apiBase,
    generation,
    inputEvents() {
        return structuredClone(inputEvents)
    },
    paths,
    stores() {
        return stores.map((store) => ({
            status: store.status,
            error: store.error,
            dirty: store.dirtyPages,
            pages: [...store.pages.entries()].map(([pageNo, entry]) => ({
                pageNo,
                version: entry.version,
                savedVersion: entry.savedVersion,
                projected: entry.page.strokes.length,
                active: entry.strial.active?.nativeId || null,
                styles: entry.strial.styles.size,
                state: (() => {
                    const value = entry.strial.document.runtime.state(entry.strial.document.handle)
                    return { ...value, revision: String(value.revision) }
                })()
            }))
        }))
    },
    interruptPen,
    async remount() {
        generation.value++
        await nextTick()
        await new Promise((resolve) => requestAnimationFrame(resolve))
    },
    engine() {
        return {
            abi: runtime.api.st_abi_version(),
            features: String(runtime.api.st_features()),
            identityApi: typeof runtime.api.st_begin_with_id === 'function',
            wasmBytes: runtime.memory.buffer.byteLength
        }
    }
})
window.__inkProductionReady = true
