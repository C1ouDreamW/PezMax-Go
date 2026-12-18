import { createApp, defineComponent, h, nextTick, ref } from 'vue'
import ElementPlus from 'element-plus'
import 'element-plus/dist/index.css'
import PdfInkViewer from '@/components/ink/PdfInkViewer.vue'
import pdfUrl from './ink-smoke.pdf?url'

const clone = structuredClone
const pages = new Map()
const calls = []
const loads = []
const inputEvents = []
const mounted = ref(true)
const exitCount = ref(0)
let failuresRemaining = 0
let failureCount = 0

// 与生产 API 同签名；失败在写入前抛出，模拟真实网络/服务端故障。
const api = {
    async getIndex(kind, key) {
        loads.push({ kind, key })
        return {
            pages: [...pages.entries()].map(([pageNo, row]) => ({
                pageNo,
                revision: row.revision,
                size: JSON.stringify(row.content).length,
                updateTime: ''
            }))
        }
    },
    async getPage(_kind, _key, pageNo) {
        const row = pages.get(pageNo)
        if (!row) {
            const error = new Error('批注页不存在')
            error.response = { status: 404 }
            throw error
        }
        return {
            pageNo,
            revision: row.revision,
            size: JSON.stringify(row.content).length,
            updateTime: '',
            content: clone(row.content)
        }
    },
    async getDocument(kind, key) {
        loads.push({ kind, key })
        return {
            pages: [...pages.entries()].map(([pageNo, row]) => ({
                pageNo,
                revision: row.revision,
                content: clone(row.content)
            }))
        }
    },
    async savePage(payload) {
        const call = clone(payload)
        calls.push(call)
        if (failuresRemaining > 0) {
            failuresRemaining--
            failureCount++
            throw new Error('INK_SMOKE_FORCED_SAVE_FAILURE')
        }
        const previous = pages.get(payload.pageNo)
        if ((previous?.revision || 0) !== payload.baseRevision) {
            throw new Error(`unexpected baseRevision ${payload.baseRevision}`)
        }
        const revision = (previous?.revision || 0) + 1
        pages.set(payload.pageNo, { revision, content: clone(payload.content) })
        return { revision }
    },
    async deleteDocument(kind, key) {
        loads.push({ kind, key, deleted: true })
        pages.clear()
    }
}

const Host = defineComponent({
    setup() {
        return () =>
            mounted.value
                ? h(PdfInkViewer, {
                      source: pdfUrl,
                      fileId: 42,
                      title: 'Ink UI Smoke',
                      api,
                      onExit: () => {
                          exitCount.value++
                      }
                  })
                : h('div', { id: 'unmounted-proof' }, 'viewer unmounted')
    }
})

createApp(Host).use(ElementPlus).mount('#app')

function state() {
    return clone({
        mounted: mounted.value,
        exitCount: exitCount.value,
        failuresRemaining,
        failureCount,
        loads,
        calls,
        pages: Object.fromEntries(pages.entries())
    })
}

window.__inkSmoke = Object.freeze({
    api,
    state,
    setFailures(count) {
        failuresRemaining = Math.max(0, Number(count) || 0)
        return failuresRemaining
    },
    async unmount() {
        mounted.value = false
        await nextTick()
    },
    async mount() {
        mounted.value = true
        await nextTick()
    },
    inputEvents() {
        return clone(inputEvents)
    }
})
for (const type of [
    'pointerdown',
    'pointermove',
    'pointerup',
    'pointercancel',
    'mousedown',
    'mouseup',
    'gotpointercapture',
    'lostpointercapture'
]) {
    window.addEventListener(type, (event) => {
        inputEvents.push({
            type,
            pointerType: event.pointerType,
            button: event.button,
            buttons: event.buttons,
            clientX: event.clientX,
            clientY: event.clientY,
            target: event.target?.tagName,
            pointerId: event.pointerId,
            hasCapture: event.target?.hasPointerCapture?.(event.pointerId),
            className: String(event.target?.className?.baseVal ?? event.target?.className ?? ''),
            title: event.target?.title,
            defaultPrevented: event.defaultPrevented
        })
    })
}
window.__inkSmokeReady = true
