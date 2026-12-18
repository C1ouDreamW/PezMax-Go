import test from 'node:test'
import assert from 'node:assert/strict'
import { InkDocumentStore } from '../src/renderer/utils/ink/ink-store.mjs'
import {
    appendPoint,
    createStroke,
    serializePage,
    emptyPage,
    INK_MAX_STROKES
} from '../src/renderer/utils/ink/ink-model.mjs'

// 手动计时器：测试显式推进，不靠 sleep 同步。
function manualTimers() {
    let next = 1
    const pending = new Map()
    return {
        setTimeout(fn, delay) {
            const id = next++
            pending.set(id, { fn, delay })
            return id
        },
        clearTimeout(id) {
            pending.delete(id)
        },
        delays: () => [...pending.values()].map((entry) => entry.delay),
        async fire() {
            const entries = [...pending.entries()]
            pending.clear()
            for (const [, entry] of entries) entry.fn()
            await new Promise((resolve) => setImmediate(resolve))
        }
    }
}

// 内存版服务端：与 datum_ink.go 同一条件写语义（baseRevision 不符即 409）。
function fakeServer() {
    const pages = new Map()
    const calls = []
    return {
        pages,
        calls,
        async getDocument() {
            return {
                pages: [...pages.entries()].map(([pageNo, row]) => ({
                    pageNo,
                    revision: row.revision,
                    content: structuredClone(row.content)
                }))
            }
        },
        async getIndex() {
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
                content: structuredClone(row.content),
                etag: `"${row.revision}"`
            }
        },
        async savePage(payload) {
            calls.push(structuredClone(payload))
            const row = pages.get(payload.pageNo)
            const current = row?.revision || 0
            if (payload.baseRevision !== current) {
                const error = new Error('conflict')
                error.conflict = {
                    revision: current,
                    content: row ? structuredClone(row.content) : null
                }
                throw error
            }
            pages.set(payload.pageNo, {
                revision: current + 1,
                content: structuredClone(payload.content)
            })
            return { revision: current + 1 }
        },
        async deleteDocument() {
            pages.clear()
        }
    }
}

const stroke = (id, x = 1) => {
    const value = createStroke({}, id)
    appendPoint(value, x, 1)
    appendPoint(value, x + 10, 11)
    return value
}

const newStore = (server, timers) =>
    new InkDocumentStore({
        api: server,
        docKind: 'file',
        docKey: '1007',
        docTitle: '高数',
        timers,
        debounceMs: 1000
    })

test('edits are debounced into one save per page with the server revision', async () => {
    const server = fakeServer()
    const timers = manualTimers()
    const store = newStore(server, timers)
    await store.load()
    store.ensurePage(1, 595, 842)
    store.addStroke(1, stroke('a'))
    store.addStroke(1, stroke('b'))
    assert.deepEqual(timers.delays(), [1000])
    assert.equal(store.status, 'pending', '停笔后到保存前显示未保存')
    assert.equal(server.calls.length, 0, '停笔前不上报')
    await timers.fire()
    assert.equal(server.calls.length, 1)
    assert.equal(server.calls[0].baseRevision, 0)
    assert.equal(server.calls[0].docTitle, '高数')
    assert.deepEqual(
        server.calls[0].content.strokes.map((s) => s.id),
        ['a', 'b']
    )
    assert.equal(store.hasUnsaved(), false)
    assert.equal(store.status, 'saved')

    store.addStroke(1, stroke('c'))
    assert.equal(store.status, 'pending', '已同步后再编辑不能仍显示已同步')
    await store.flush()
    assert.equal(server.calls[1].baseRevision, 1)
})

test('index startup is metadata-only and lazy pages share one request', async () => {
    const server = fakeServer()
    server.pages.set(1, { revision: 2, content: serializePage(emptyPage(100, 100)) })
    server.pages.set(2, { revision: 1, content: serializePage(emptyPage(100, 100)) })
    const pageCalls = []
    let indexCalls = 0
    let documentCalls = 0
    const getIndex = server.getIndex
    const getPage = server.getPage
    const getDocument = server.getDocument
    server.getIndex = async () => {
        indexCalls++
        return getIndex()
    }
    server.getPage = async (kind, key, pageNo) => {
        pageCalls.push(pageNo)
        return getPage(kind, key, pageNo)
    }
    server.getDocument = async (...args) => {
        documentCalls++
        return getDocument(...args)
    }
    const store = newStore(server, manualTimers())
    await store.loadIndex()
    assert.equal(documentCalls, 0, 'loadIndex must not call the legacy document endpoint')
    assert.equal(indexCalls, 1)
    assert.deepEqual(pageCalls, [], 'opening the document must not fetch page content')
    assert.equal(store.pages.size, 0)
    assert.equal(store.hasIndexedPage(1), true)
    assert.equal(store.pageIndex.get(1).revision, 2)

    const [first, second] = await Promise.all([
        store.ensurePageLoaded(1, 100, 100),
        store.ensurePageLoaded(1, 100, 100)
    ])
    assert.deepEqual(pageCalls, [1])
    assert.equal(store.pages.size, 1)
    assert.equal(store.pages.get(1).revision, 2)
    assert.equal(first, second, 'concurrent callers share the same page')
    assert.equal(server.calls.length, 0)

    await store.ensurePageLoaded(3, 100, 100)
    assert.deepEqual(pageCalls, [1], 'pages absent from the index are created locally, not fetched')
    assert.equal(store.pages.get(3).revision, 0)
})

test('an indexed page loads before editing and saves against its server revision', async () => {
    const server = fakeServer()
    const page = emptyPage(100, 100)
    page.strokes.push(stroke('remote'))
    server.pages.set(1, { revision: 2, content: serializePage(page) })
    const store = newStore(server, manualTimers())
    await store.loadIndex()
    assert.equal(store.pages.has(1), false)
    await store.ensurePageLoaded(1, 100, 100)
    assert.deepEqual(
        store.strokes(1).map((entry) => entry.id),
        ['remote']
    )
    store.addStroke(1, stroke('local'))
    await store.flush()
    assert.equal(server.calls.at(-1).baseRevision, 2)
    assert.equal(server.pages.get(1).revision, 3)
    assert.deepEqual(
        server.pages.get(1).content.strokes.map((entry) => entry.id),
        ['remote', 'local']
    )
})

test('a failed lazy page read leaves no editable blank page and can be retried', async () => {
    const server = fakeServer()
    server.pages.set(1, { revision: 1, content: serializePage(emptyPage(100, 100)) })
    const getPage = server.getPage
    let failOnce = true
    server.getPage = async (...args) => {
        if (failOnce) {
            failOnce = false
            throw new Error('network unavailable')
        }
        return getPage(...args)
    }
    const store = newStore(server, manualTimers())
    await store.loadIndex()
    await assert.rejects(store.ensurePageLoaded(1, 100, 100), /network unavailable/)
    assert.equal(store.pages.has(1), false, 'a failed read must not manufacture revision 0')
    await store.ensurePageLoaded(1, 100, 100)
    assert.equal(store.pages.get(1).revision, 1)
})

test('the real begin path enforces the shared cloud stroke limit before opening a stroke', async () => {
    const store = newStore(fakeServer(), manualTimers())
    await store.load()
    store.ensurePage(1, 100, 100)
    store.pages.get(1).page.strokes = Array.from({ length: INK_MAX_STROKES }, (_, index) => ({
        id: String(index)
    }))
    assert.throws(() => store.beginStroke(1, stroke('overflow')), /本页笔画已达上限/)
    assert.equal(store.pages.get(1).strial.active, null)
    assert.equal(
        store.pages.get(1).strial.document.runtime.state(store.pages.get(1).strial.document.handle)
            .active,
        false
    )
})

test('undo / redo restore strokes and mark the page dirty again', async () => {
    const server = fakeServer()
    const store = newStore(server, manualTimers())
    await store.load()
    store.ensurePage(1, 100, 100)
    store.addStroke(1, stroke('a'))
    store.addStroke(1, stroke('b'))
    store.removeStrokes(1, new Set(['a']))
    assert.deepEqual(
        store.strokes(1).map((s) => s.id),
        ['b']
    )
    store.undo(1)
    assert.deepEqual(
        store.strokes(1).map((s) => s.id),
        ['a', 'b'],
        '撤销擦除放回原位置'
    )
    store.undo(1)
    assert.deepEqual(
        store.strokes(1).map((s) => s.id),
        ['a']
    )
    store.redo(1)
    assert.deepEqual(
        store.strokes(1).map((s) => s.id),
        ['a', 'b']
    )
    store.addStroke(1, stroke('c'))
    assert.equal(store.canRedo(1), false, '新编辑清空重做栈')
    store.clearPage(1)
    assert.equal(store.strokes(1).length, 0)
    store.undo(1)
    assert.deepEqual(
        store.strokes(1).map((s) => s.id),
        ['a', 'b', 'c']
    )
})

test('ordinary saves keep the native document, redo history and stroke identity', async () => {
    const server = fakeServer()
    const store = newStore(server, manualTimers())
    await store.load()
    store.ensurePage(1, 100, 100)
    store.addStroke(1, stroke('a'))
    store.addStroke(1, stroke('b'))
    await store.flush()
    const nativeId = store.strokes(1)[1].strial.strokeId
    assert.equal(store.undo(1), true)
    const entry = store.pages.get(1)
    const handle = entry.strial.document.handle
    await store.flush()
    assert.equal(entry.strial.document.handle, handle, '普通保存不得替换原生 handle')
    assert.equal(store.canRedo(1), true)
    assert.equal(store.redo(1), true)
    assert.equal(store.strokes(1)[1].strial.strokeId, nativeId)
    assert.deepEqual(
        store.strokes(1).map((stroke) => stroke.id),
        ['a', 'b']
    )
})

test('a 409 does not discard a stroke started while the request was in flight', async () => {
    const server = fakeServer()
    const store = newStore(server, manualTimers())
    await store.load()
    store.ensurePage(1, 100, 100)
    store.addStroke(1, stroke('base'))
    await store.flush()
    server.pages.get(1).revision++
    store.addStroke(1, stroke('local'))

    let releaseConflict
    const savePage = server.savePage
    server.savePage = async () => {
        await new Promise((resolve) => {
            releaseConflict = resolve
        })
        const row = server.pages.get(1)
        const error = new Error('conflict')
        error.conflict = { revision: row.revision, content: structuredClone(row.content) }
        throw error
    }
    const inflight = store.flush()
    await new Promise((resolve) => setImmediate(resolve))
    const nativeId = store.beginStroke(1, stroke('active'))
    store.appendSamples(
        1,
        [
            { x: 40, y: 60, pressure: 0, flags: 0, timeUs: 0n },
            { x: 70, y: 80, pressure: 0, flags: 0, timeUs: 16000n }
        ],
        nativeId
    )
    releaseConflict()
    await assert.rejects(inflight, /请先抬笔/)
    const entry = store.pages.get(1)
    assert.equal(entry.strial.active.nativeId, nativeId, '活动笔的引擎和外部 ID 必须原样保留')
    server.savePage = savePage
    assert.equal(store.finishStroke(1, nativeId), true)
    await store.flush()
    assert.equal(store.strokes(1).at(-1).strial.strokeId, nativeId)
    assert.equal(server.pages.get(1).content.strokes.at(-1).strial.strokeId, nativeId)
    assert.equal(server.pages.get(1).revision, 3)
})

test('eraser identities are remapped after a concurrent merge changes native indices', async () => {
    const server = fakeServer()
    const store = newStore(server, manualTimers())
    await store.load()
    store.ensurePage(1, 100, 100)
    store.addStroke(1, stroke('a'))
    store.addStroke(1, stroke('b', 50))
    await store.flush()
    const remote = structuredClone(server.pages.get(1).content)
    remote.strokes.shift()
    const foreign = structuredClone(remote.strokes[0])
    foreign.id = 'd'
    foreign.strial.strokeId = '30000000000000000000000000000001'
    foreign.strial.legacyId = 'd'
    remote.strokes.push(foreign)
    server.pages.get(1).content = remote
    server.pages.get(1).revision++
    store.addStroke(1, stroke('c', 80))

    let releaseConflict
    const savePage = server.savePage
    server.savePage = async () => {
        await new Promise((resolve) => {
            releaseConflict = resolve
        })
        const row = server.pages.get(1)
        const error = new Error('conflict')
        error.conflict = { revision: row.revision, content: structuredClone(row.content) }
        throw error
    }
    const inflight = store.flush()
    await new Promise((resolve) => setImmediate(resolve))
    const hit = store.hitStroke(1, 50, 1, 2)
    assert.equal(hit.id, 'b')
    assert.equal(hit.index, 1)
    server.savePage = savePage
    releaseConflict()
    await inflight
    assert.deepEqual(
        store.strokes(1).map((stroke) => stroke.id),
        ['b', 'd', 'c']
    )
    store.removeStrokes(1, new Set([hit.id]))
    assert.deepEqual(
        store.strokes(1).map((stroke) => stroke.id),
        ['d', 'c']
    )
    await store.flush()
    assert.deepEqual(
        server.pages.get(1).content.strokes.map((stroke) => stroke.id),
        ['d', 'c']
    )
})

test('a conflicting save merges both devices and retries on the server revision', async () => {
    const server = fakeServer()
    const shared = emptyPage(100, 100)
    shared.strokes.push(stroke('a'), stroke('b'))
    server.pages.set(1, { revision: 1, content: serializePage(shared) })

    const store = newStore(server, manualTimers())
    await store.load()
    // 另一台设备：删掉 b、加 y，服务端版本前进到 2
    const other = emptyPage(100, 100)
    other.strokes.push(stroke('a'), stroke('y'))
    server.pages.set(1, { revision: 2, content: serializePage(other) })
    // 本机：删 a、加 x
    store.removeStrokes(1, new Set(['a']))
    store.addStroke(1, stroke('x'))
    await store.flush()

    const calls = server.calls.map((call) => call.baseRevision)
    assert.deepEqual(calls, [1, 2], '先以旧版本被拒，再以服务端版本重试')
    const saved = server.pages.get(1)
    assert.equal(saved.revision, 3)
    assert.deepEqual(
        saved.content.strokes.map((s) => s.id),
        ['y', 'x']
    )
    assert.deepEqual(
        store.strokes(1).map((s) => s.id),
        ['y', 'x']
    )
    assert.equal(store.hasUnsaved(), false)
})

test('network failure keeps the page dirty and schedules a backoff retry', async () => {
    const server = fakeServer()
    const timers = manualTimers()
    const store = newStore(server, timers)
    await store.load()
    store.ensurePage(2, 100, 100)
    store.addStroke(2, stroke('a'))
    const save = server.savePage
    server.savePage = async () => {
        throw new Error('后端接口连接异常')
    }
    await assert.rejects(store.flush(), /后端接口连接异常/)
    assert.equal(store.status, 'error')
    assert.equal(store.hasUnsaved(), true)
    assert.deepEqual(timers.delays(), [2000])
    server.savePage = save
    await timers.fire()
    assert.equal(server.pages.get(2).revision, 1)
    assert.equal(store.hasUnsaved(), false)
})

test('edits made while a save is in flight are saved afterwards', async () => {
    const server = fakeServer()
    const timers = manualTimers()
    const store = newStore(server, timers)
    await store.load()
    store.ensurePage(1, 100, 100)
    store.addStroke(1, stroke('a'))
    let release
    const save = server.savePage
    server.savePage = async (payload) => {
        await new Promise((resolve) => (release = resolve))
        return save(payload)
    }
    const inflight = store.flush()
    await new Promise((resolve) => setImmediate(resolve))
    store.addStroke(1, stroke('b'))
    release()
    await inflight
    assert.equal(store.hasUnsaved(), true, '飞行中的新笔画不算已保存')
    assert.equal(store.status, 'pending')
    server.savePage = save
    await store.flush()
    assert.deepEqual(
        server.pages.get(1).content.strokes.map((s) => s.id),
        ['a', 'b']
    )
})

test('dispose flushes pending edits and stops scheduling', async () => {
    const server = fakeServer()
    const timers = manualTimers()
    const store = newStore(server, timers)
    await store.load()
    store.ensurePage(1, 100, 100)
    store.addStroke(1, stroke('a'))
    await store.dispose()
    assert.equal(server.pages.get(1).revision, 1)
    store.addStroke(1, stroke('b'))
    assert.deepEqual(timers.delays(), [], '释放后不再排保存')
})

test('future cloud versions never degrade to an empty page or overwrite newer data', async () => {
    const server = fakeServer()
    const future = emptyPage(100, 100)
    future.v = 2
    future.strokes.push(stroke('future-stroke'))
    server.pages.set(1, { revision: 7, content: future })
    const store = newStore(server, manualTimers())
    await assert.rejects(store.load(), /版本不受支持/)
    assert.equal(server.calls.length, 0, '读取失败时不得尝试保存')

    const current = emptyPage(100, 100)
    current.strokes.push(stroke('base'))
    server.pages.set(1, { revision: 1, content: serializePage(current) })
    await store.load()
    store.removeStrokes(1, new Set(['base']))
    server.pages.set(1, { revision: 2, content: future })
    await assert.rejects(store.flush(), /版本不受支持/)
    assert.equal(server.calls.length, 1, '不识别 409 内容时禁止自动合并重试')
    assert.equal(server.pages.get(1).content.v, 2, '未知版本原数据保持不变')
})

test('malformed supported cloud data also blocks reads instead of dropping strokes', async () => {
    const server = fakeServer()
    const content = serializePage(emptyPage(100, 100))
    content.strokes.push({ id: 'truncated', pts: [1, 2] })
    server.pages.set(1, { revision: 3, content })
    await assert.rejects(newStore(server, manualTimers()).load(), /无法完整读取/)
})

test('dispose exposes save failures to the caller and stops retry scheduling', async () => {
    const server = fakeServer()
    const timers = manualTimers()
    const store = newStore(server, timers)
    await store.load()
    store.ensurePage(1, 100, 100)
    store.addStroke(1, stroke('a'))
    server.savePage = async () => {
        throw new Error('offline')
    }
    await assert.rejects(store.dispose(), /offline/)
    assert.equal(store.hasUnsaved(), true, '失败不能被标成已保存')
    assert.deepEqual(timers.delays(), [], '卸载后不能偷偷安排无人可见的重试')
})

test('a null cloud page receives PDF dimensions before saving and reloading', async () => {
    const server = fakeServer()
    server.pages.set(1, { revision: 0, content: null })
    const store = newStore(server, manualTimers())
    await store.load()
    store.ensurePage(1, 100, 200)
    assert.equal(store.addStroke(1, stroke('first')), true)
    await store.flush()
    assert.equal(server.pages.get(1).content.w, 100)
    assert.equal(server.pages.get(1).content.h, 200)
    const reopened = newStore(server, manualTimers())
    await assert.doesNotReject(reopened.load())
    assert.equal(reopened.strokes(1).length, 1)
    await store.dispose()
    await reopened.dispose()
})
