// 一份文档的手写笔记状态：按页持有笔画、撤销/重做、防抖保存与冲突合并。
// 不依赖 Vue / DOM：api 与计时器均可注入，node --test 直接驱动。
//
// 同步模型（参 k_admin datum_ink.go）：
// - 每页独立保存整页文档，带 baseRevision；服务端版本不符回 409 并附当前页。
// - 409 时以 mergeStrokes 做三方合并，再以服务端版本重试；笔画不可变，合并无歧义。
// - 不逐点上报：停笔 debounceMs 后才保存；保存期间的新改动在保存结束后补存。

import { mergeStrokes, parseStoredPage, serializePage, emptyPage, INK_MAX_STROKES } from './ink-model.mjs'

const MAX_CONFLICT_RETRIES = 3
const RETRY_DELAYS = [2000, 5000, 15000, 30000]
const HISTORY_LIMIT = 200

export class InkConflictError extends Error {}

/**
 * @param {object} options
 * @param {{ getDocument(kind:string, key:string): Promise<{pages:Array}>, savePage(payload:object): Promise<{revision:number}> }} options.api
 *   savePage 遇版本冲突须抛出带 `conflict`（服务端当前页 {revision, content}）的错误。
 */
export class InkDocumentStore {
    constructor({
        api,
        docKind,
        docKey,
        docTitle = '',
        debounceMs = 1200,
        timers = globalThis,
        onChange = () => {}
    }) {
        this.api = api
        this.docKind = docKind
        this.docKey = docKey
        this.docTitle = docTitle
        this.debounceMs = debounceMs
        this.timers = timers
        this.onChange = onChange
        this.pages = new Map() // pageNo -> { page, revision, baseIds:Set, version, savedVersion }
        this.undoStack = []
        this.redoStack = []
        this.status = 'idle' // idle | loading | pending | saving | saved | error
        this.error = ''
        this.timer = null
        this.retryIndex = 0
        this.flushing = null
        this.disposed = false
    }

    // -------------------------------------------------------------------
    // 读取
    // -------------------------------------------------------------------

    async load() {
        this.setStatus('loading')
        try {
            const result = await this.api.getDocument(this.docKind, this.docKey)
            for (const remote of result?.pages || []) {
                const pageNo = Number(remote.pageNo)
                if (!Number.isInteger(pageNo) || pageNo < 1) continue
                const page = parseStoredPage(remote.content)
                this.pages.set(pageNo, {
                    page,
                    revision: Number(remote.revision) || 0,
                    baseIds: new Set(page.strokes.map((stroke) => stroke.id)),
                    version: 0,
                    savedVersion: 0
                })
            }
            this.setStatus('idle')
        } catch (error) {
            this.setStatus('error', error?.message || '笔记读取失败')
            throw error
        }
    }

    /** 取（必要时建）一页；尺寸取首次见到的 PDF 页尺寸，已存的页保留原尺寸。 */
    ensurePage(pageNo, width, height) {
        let entry = this.pages.get(pageNo)
        if (!entry) {
            entry = {
                page: emptyPage(width, height),
                revision: 0,
                baseIds: new Set(),
                version: 0,
                savedVersion: 0
            }
            this.pages.set(pageNo, entry)
        } else if ((!entry.page.w || !entry.page.h) && width && height) {
            entry.page.w = width
            entry.page.h = height
        }
        return entry.page
    }

    strokes(pageNo) {
        return this.pages.get(pageNo)?.page.strokes || []
    }

    // -------------------------------------------------------------------
    // 编辑（全部可撤销）
    // -------------------------------------------------------------------

    addStroke(pageNo, stroke) {
        const entry = this.pages.get(pageNo)
        if (!entry || stroke.pts.length < 3) return false
        if (entry.page.strokes.length >= INK_MAX_STROKES) {
            this.setStatus('error', '本页笔画已达上限')
            return false
        }
        entry.page.strokes.push(stroke)
        this.record({ type: 'add', pageNo, strokes: [stroke] })
        return true
    }

    removeStrokes(pageNo, ids) {
        const entry = this.pages.get(pageNo)
        if (!entry || ids.size === 0) return false
        const removed = []
        entry.page.strokes = entry.page.strokes.filter((stroke, index) => {
            if (!ids.has(stroke.id)) return true
            removed.push({ stroke, index })
            return false
        })
        if (removed.length === 0) return false
        this.record({ type: 'remove', pageNo, removed })
        return true
    }

    clearPage(pageNo) {
        const entry = this.pages.get(pageNo)
        if (!entry || entry.page.strokes.length === 0) return false
        return this.removeStrokes(pageNo, new Set(entry.page.strokes.map((stroke) => stroke.id)))
    }

    get canUndo() {
        return this.undoStack.length > 0
    }

    get canRedo() {
        return this.redoStack.length > 0
    }

    undo() {
        const op = this.undoStack.pop()
        if (!op) return null
        this.applyInverse(op)
        this.redoStack.push(op)
        this.touch(op.pageNo)
        return op.pageNo
    }

    redo() {
        const op = this.redoStack.pop()
        if (!op) return null
        this.applyForward(op)
        this.undoStack.push(op)
        this.touch(op.pageNo)
        return op.pageNo
    }

    record(op) {
        this.undoStack.push(op)
        if (this.undoStack.length > HISTORY_LIMIT) this.undoStack.shift()
        this.redoStack = []
        this.touch(op.pageNo)
    }

    applyForward(op) {
        const entry = this.pages.get(op.pageNo)
        if (!entry) return
        if (op.type === 'add') {
            const present = new Set(entry.page.strokes.map((stroke) => stroke.id))
            for (const stroke of op.strokes)
                if (!present.has(stroke.id)) entry.page.strokes.push(stroke)
        } else {
            const ids = new Set(op.removed.map(({ stroke }) => stroke.id))
            entry.page.strokes = entry.page.strokes.filter((stroke) => !ids.has(stroke.id))
        }
    }

    // 合并后笔画位置可能已变化：按记录的下标尽量放回，越界则追加；已存在的不重复插入。
    applyInverse(op) {
        const entry = this.pages.get(op.pageNo)
        if (!entry) return
        if (op.type === 'add') {
            const ids = new Set(op.strokes.map((stroke) => stroke.id))
            entry.page.strokes = entry.page.strokes.filter((stroke) => !ids.has(stroke.id))
        } else {
            const present = new Set(entry.page.strokes.map((stroke) => stroke.id))
            for (const { stroke, index } of op.removed) {
                if (present.has(stroke.id)) continue
                entry.page.strokes.splice(Math.min(index, entry.page.strokes.length), 0, stroke)
            }
        }
    }

    touch(pageNo) {
        const entry = this.pages.get(pageNo)
        if (entry) entry.version++
        // 编辑后立即显示「未保存」，不能沿用上一轮的「已同步」；保存中则由保存结束时判定。
        if (this.status !== 'saving') this.setStatus('pending')
        this.onChange({ type: 'edit', pageNo })
        this.schedule(this.debounceMs)
    }

    // -------------------------------------------------------------------
    // 保存
    // -------------------------------------------------------------------

    get dirtyPages() {
        return [...this.pages.entries()]
            .filter(([, entry]) => entry.version !== entry.savedVersion)
            .map(([pageNo]) => pageNo)
    }

    hasUnsaved() {
        return this.dirtyPages.length > 0
    }

    schedule(delay) {
        if (this.disposed) return
        if (this.timer) this.timers.clearTimeout(this.timer)
        this.timer = this.timers.setTimeout(() => {
            this.timer = null
            void this.flush().catch(() => {})
        }, delay)
    }

    /** 立即保存全部脏页；并发调用共享同一轮保存。 */
    flush() {
        if (this.timer) {
            this.timers.clearTimeout(this.timer)
            this.timer = null
        }
        if (this.flushing)
            return this.flushing.then(() => (this.hasUnsaved() ? this.flush() : undefined))
        if (!this.hasUnsaved()) return Promise.resolve()
        this.flushing = this.runFlush().finally(() => {
            this.flushing = null
        })
        return this.flushing
    }

    async runFlush() {
        this.setStatus('saving')
        try {
            for (const pageNo of this.dirtyPages) await this.savePage(pageNo)
            this.retryIndex = 0
            // 保存期间又有新笔画：补一轮防抖保存。
            if (this.hasUnsaved()) {
                this.setStatus('pending')
                this.schedule(this.debounceMs)
            } else this.setStatus('saved')
        } catch (error) {
            this.setStatus('error', error?.message || '笔记保存失败')
            const delay = RETRY_DELAYS[Math.min(this.retryIndex, RETRY_DELAYS.length - 1)]
            this.retryIndex++
            this.schedule(delay)
            throw error
        }
    }

    async savePage(pageNo) {
        const entry = this.pages.get(pageNo)
        for (let attempt = 0; attempt <= MAX_CONFLICT_RETRIES; attempt++) {
            const version = entry.version
            const content = serializePage(entry.page)
            try {
                const result = await this.api.savePage({
                    docKind: this.docKind,
                    docKey: this.docKey,
                    docTitle: this.docTitle,
                    pageNo,
                    baseRevision: entry.revision,
                    content
                })
                entry.revision = Number(result?.revision) || entry.revision + 1
                entry.baseIds = new Set(content.strokes.map((stroke) => stroke.id))
                entry.savedVersion = version
                return
            } catch (error) {
                if (!error?.conflict) throw error
                const server = parseStoredPage(error.conflict.content, entry.page.w, entry.page.h)
                entry.page.strokes = mergeStrokes(entry.baseIds, entry.page.strokes, server.strokes)
                entry.revision = Number(error.conflict.revision) || 0
                entry.baseIds = new Set(server.strokes.map((stroke) => stroke.id))
                entry.version++
                this.onChange({ type: 'merge', pageNo })
            }
        }
        throw new InkConflictError('笔记在多台设备上同时修改，请稍后重试')
    }

    async deleteAll() {
        if (this.timer) this.timers.clearTimeout(this.timer)
        this.timer = null
        if (this.flushing) await this.flushing.catch(() => {})
        await this.api.deleteDocument(this.docKind, this.docKey)
        this.pages.clear()
        this.undoStack = []
        this.redoStack = []
        this.setStatus('idle')
        this.onChange({ type: 'reset' })
    }

    /** 调用方负责明示导航/卸载，并显示失败；不把失败吞成“已安全退出”。 */
    dispose() {
        if (this.disposed) return Promise.resolve()
        const pending = this.hasUnsaved() ? this.flush() : Promise.resolve()
        this.disposed = true
        if (this.timer) this.timers.clearTimeout(this.timer)
        this.timer = null
        return pending
    }

    abandonUnsaved() {
        this.disposed = true
        if (this.timer) this.timers.clearTimeout(this.timer)
        this.timer = null
    }

    setStatus(status, error = '') {
        this.status = status
        this.error = error
        this.onChange({ type: 'status', status, error })
    }
}
