// 一份文档的手写笔记状态：按页持有笔画、撤销/重做、防抖保存与冲突合并。
// 不依赖 Vue / DOM：api 与计时器均可注入，node --test 直接驱动。
//
// 同步模型（参 k_admin datum_ink.go）：
// - 每页独立保存整页文档，带 baseRevision；服务端版本不符回 409 并附当前页。
// - 409 时以 mergeStrokes 做三方合并，再以服务端版本重试；笔画不可变，合并无歧义。
// - 不逐点上报：停笔 debounceMs 后才保存；保存期间的新改动在保存结束后补存。

import { mergeStrokes, serializePage, emptyPage, INK_MAX_STROKES } from './ink-model.mjs'
import { StrialPage, prepareStrialPages } from './strial-page.mjs'

const MAX_CONFLICT_RETRIES = 3
const RETRY_DELAYS = [2000, 5000, 15000, 30000]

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
        this.pages = new Map() // 每页一个 Strial 引擎；这里只保留云端版本与 dirty generation。
        this.pageIndex = new Map() // 索引元数据：pageNo → {revision,size,updateTime}
        this.pageLoads = new Map() // 同一页的并发按需读取共享一个 Promise。
        this.runtime = null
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
        let loaded = new Map()
        try {
            this.runtime = await prepareStrialPages()
            const result = await this.api.getDocument(this.docKind, this.docKey)
            for (const remote of result?.pages || []) {
                const pageNo = Number(remote.pageNo)
                if (!Number.isInteger(pageNo) || pageNo < 1) continue
                const page = StrialPage.fromContent(this.runtime, remote.content, pageNo)
                loaded.set(pageNo, {
                    strial: page,
                    page: page.toWire(),
                    revision: Number(remote.revision) || 0,
                    baseIds: new Set(page.strokes().map((stroke) => stroke.id)),
                    version: 0,
                    savedVersion: 0
                })
            }
            if (this.disposed) throw new Error('笔记页面已释放')
            this.disposePages(this.pages)
            this.pages = loaded
            loaded = new Map()
            this.pageLoads.clear()
            this.pageIndex = new Map(
                [...this.pages.entries()].map(([pageNo, entry]) => [
                    pageNo,
                    { revision: entry.revision, size: 0, updateTime: '' }
                ])
            )
            this.setStatus('idle')
        } catch (error) {
            this.disposePages(loaded)
            this.setStatus('error', error?.message || '笔记读取失败')
            throw error
        }
    }

    // 轻量入口：只取每页的 revision/size/updateTime，不拉正文。PdfInkViewer
    // 使用它启动，然后用 ensurePageLoaded 在进入视口/落笔前按页取内容。
    async loadIndex() {
        this.setStatus('loading')
        try {
            this.runtime = await prepareStrialPages()
            const result = await this.api.getIndex(this.docKind, this.docKey)
            const catalog = new Map()
            for (const remote of result?.pages || []) {
                const pageNo = Number(remote.pageNo)
                if (!Number.isInteger(pageNo) || pageNo < 1) continue
                catalog.set(pageNo, {
                    revision: Number(remote.revision) || 0,
                    size: Number(remote.size) || 0,
                    updateTime: remote.updateTime || ''
                })
            }
            if (this.disposed) throw new Error('笔记页面已释放')
            this.disposePages(this.pages)
            this.pages = new Map()
            this.pageLoads.clear()
            this.pageIndex = catalog
            this.setStatus('idle')
        } catch (error) {
            this.setStatus('error', error?.message || '笔记索引读取失败')
            throw error
        }
    }

    hasIndexedPage(pageNo) {
        return this.pageIndex.has(pageNo)
    }

    // 确保某页已经可读：已加载直接返回；不在索引中的新页建空页；索引中
    // 的页按需读取正文并装载真实 revision。并发读取同一页只发一次请求。
    async ensurePageLoaded(pageNo, width, height) {
        if (this.pages.has(pageNo)) return this.pages.get(pageNo).page
        if (!this.pageIndex.has(pageNo)) return this.ensurePage(pageNo, width, height)
        let pending = this.pageLoads.get(pageNo)
        if (!pending) {
            pending = this.loadIndexedPage(pageNo).finally(() => {
                if (this.pageLoads.get(pageNo) === pending) this.pageLoads.delete(pageNo)
            })
            this.pageLoads.set(pageNo, pending)
        }
        await pending
        return this.pages.get(pageNo)?.page
    }

    async loadIndexedPage(pageNo) {
        const remote = await this.api.getPage(this.docKind, this.docKey, pageNo)
        if (this.disposed) throw new Error('笔记页面已释放')
        if (!remote || remote.notModified || remote.content === undefined) {
            throw new Error('笔记页正文未返回')
        }
        const strial = StrialPage.fromContent(this.runtime, remote.content, pageNo)
        const entry = {
            strial,
            page: strial.toWire(),
            revision: Number(remote.revision) || 0,
            baseIds: new Set(strial.strokes().map((stroke) => stroke.id)),
            version: 0,
            savedVersion: 0,
            etag: remote.etag || ''
        }
        this.pages.set(pageNo, entry)
        const indexed = this.pageIndex.get(pageNo) || {}
        this.pageIndex.set(pageNo, {
            ...indexed,
            revision: entry.revision,
            updateTime: remote.updateTime || indexed.updateTime || ''
        })
        this.onChange({ type: 'page', pageNo })
        return entry.page
    }

    disposePages(pages) {
        for (const entry of pages.values()) entry.strial.dispose()
    }

    syncProjection(entry) {
        entry.page = entry.strial.toWire()
        return entry.page
    }

    /** 取（必要时建）一页；尺寸取首次见到的 PDF 页尺寸，已存的页保留原尺寸。 */
    ensurePage(pageNo, width, height) {
        let entry = this.pages.get(pageNo)
        if (!entry) {
            const strial = StrialPage.fromContent(this.runtime, emptyPage(width, height), pageNo)
            entry = {
                strial,
                page: strial.toWire(),
                revision: 0,
                baseIds: new Set(),
                version: 0,
                savedVersion: 0
            }
            this.pages.set(pageNo, entry)
        } else if ((!entry.page.w || !entry.page.h) && width && height) {
            entry.page.w = width
            entry.page.h = height
            entry.strial.width = width
            entry.strial.height = height
        }
        return entry.page
    }

    strokes(pageNo) {
        return this.pages.get(pageNo)?.page.strokes || []
    }

    liveStroke(pageNo) {
        return this.pages.get(pageNo)?.strial.liveStroke() || null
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
        entry.strial.addStroke(stroke)
        this.record(entry)
        return true
    }

    beginStroke(pageNo, style) {
        const entry = this.pages.get(pageNo)
        if (!entry) throw new Error('笔记页尚未准备好')
        if (entry.page.strokes.length >= INK_MAX_STROKES) {
            this.setStatus('error', '本页笔画已达上限')
            throw new Error('本页笔画已达上限，无法继续新增')
        }
        const id = entry.strial.begin(style)
        // nativeId 同时作为 v1 外部 ID，避免出现两份随机数映射。
        entry.strial.styles.get(id).id = id
        return id
    }

    appendSamples(pageNo, samples, strokeId) {
        const page = this.pages.get(pageNo)?.strial
        if (!page || (strokeId && page.active?.nativeId !== strokeId))
            throw new Error('当前笔划已被替换，请重新落笔')
        page.append(samples)
    }

    finishStroke(pageNo, strokeId) {
        const entry = this.pages.get(pageNo)
        if (strokeId && entry?.strial.active?.nativeId !== strokeId) return false
        if (!entry?.strial.finish()) return false
        this.record(entry)
        return true
    }

    cancelStroke(pageNo, strokeId) {
        const entry = this.pages.get(pageNo)
        if (strokeId && entry?.strial.active?.nativeId !== strokeId) return false
        entry?.strial.cancel()
        if (entry) this.syncProjection(entry)
        return true
    }

    hitStroke(pageNo, x, y, radius) {
        const entry = this.pages.get(pageNo)
        const hit = entry?.strial.hit(x, y, radius)
        if (!hit) return null
        const id = entry.strial.document.runtime.identity(
            entry.strial.document.handle,
            hit.revision,
            hit.index
        )
        const externalId = entry.strial.styles.get(id)?.id
        return { index: hit.index, id: externalId }
    }

    removeStrokes(pageNo, ids) {
        const entry = this.pages.get(pageNo)
        if (!entry || ids.size === 0) return false
        const indices = entry.page.strokes
            .map((stroke, index) => (ids.has(stroke.id) ? index : -1))
            .filter((index) => index >= 0)
        return this.eraseIndices(pageNo, indices)
    }

    eraseIndices(pageNo, indices) {
        const entry = this.pages.get(pageNo)
        if (!entry || !entry.strial.eraseIndices([...new Set(indices)])) return false
        this.record(entry)
        return true
    }

    clearPage(pageNo) {
        const entry = this.pages.get(pageNo)
        if (!entry || entry.page.strokes.length === 0) return false
        if (!entry.strial.clear()) return false
        this.record(entry)
        return true
    }

    canUndo(pageNo) {
        return this.pages.get(pageNo)?.strial.canUndo || false
    }

    canRedo(pageNo) {
        return this.pages.get(pageNo)?.strial.canRedo || false
    }

    undo(pageNo) {
        const entry = this.pages.get(pageNo)
        if (!entry?.strial.undo()) return false
        this.record(entry)
        return true
    }

    redo(pageNo) {
        const entry = this.pages.get(pageNo)
        if (!entry?.strial.redo()) return false
        this.record(entry)
        return true
    }

    record(entry) {
        this.syncProjection(entry)
        const pageNo = [...this.pages].find(([, value]) => value === entry)?.[0]
        if (pageNo !== undefined) this.touch(pageNo)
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
        return (
            this.dirtyPages.length > 0 ||
            [...this.pages.values()].some(
                (entry) => entry.strial.document.runtime.state(entry.strial.document.handle).active
            )
        )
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
        const active = [...this.pages.values()].some(
            (entry) => entry.strial.document.runtime.state(entry.strial.document.handle).active
        )
        if (active) return Promise.reject(new Error('有一笔仍在书写，请先抬笔后保存'))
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
            if (entry.strial.document.runtime.state(entry.strial.document.handle).active) {
                throw new Error('有一笔仍在书写，未提交半笔到账号')
            }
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
                // 409 等待网络期间可以已经开始下一笔。绝不能销毁含活动笔的原生文档；
                // 留下完整本地状态，抬笔后防抖保存会重新读取远端并合并。
                if (entry.strial.document.runtime.state(entry.strial.document.handle).active) {
                    throw new Error('请先抬笔，完成当前笔迹后再合并远端笔记')
                }
                const remote = error.conflict.content ?? emptyPage(entry.page.w, entry.page.h)
                const server = StrialPage.fromContent(this.runtime, remote, pageNo)
                const serverStrokes = server.strokes()
                const serverIds = serverStrokes.map((stroke) => stroke.id)
                try {
                    const content = server.toWire()
                    content.strokes = mergeStrokes(entry.baseIds, entry.page.strokes, serverStrokes)
                    const merged = StrialPage.fromContent(this.runtime, content, pageNo)
                    entry.strial.dispose()
                    entry.strial = merged
                    this.syncProjection(entry)
                } finally {
                    server.dispose()
                }
                entry.revision = Number(error.conflict.revision) || 0
                entry.baseIds = new Set(serverIds)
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
        this.disposePages(this.pages)
        this.pages.clear()
        this.pageIndex.clear()
        this.pageLoads.clear()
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
        return pending.then(() => {
            if (!this.flushing) {
                this.disposePages(this.pages)
                this.pages.clear()
                this.pageIndex.clear()
                this.pageLoads.clear()
                this.onChange = () => {}
            }
        })
    }

    abandonUnsaved() {
        this.disposed = true
        if (this.timer) this.timers.clearTimeout(this.timer)
        this.timer = null
        this.disposePages(this.pages)
        this.pages.clear()
        this.pageIndex.clear()
        this.pageLoads.clear()
        this.onChange = () => {}
    }

    setStatus(status, error = '') {
        this.status = status
        this.error = error
        this.onChange({ type: 'status', status, error })
    }
}
