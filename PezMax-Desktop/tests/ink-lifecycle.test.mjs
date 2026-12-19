import test from 'node:test'
import assert from 'node:assert/strict'
import {
    confirmInkNavigation,
    createInkFlushGuard,
    registerInkNavigationGuard
} from '../src/renderer/utils/ink/ink-lifecycle.mjs'

const fakeStore = ({ dirty = true, error = null } = {}) => ({
    calls: 0,
    abandoned: false,
    hasUnsaved() {
        return dirty
    },
    async flush() {
        this.calls++
        if (error) throw error
        dirty = false
    },
    abandonUnsaved() {
        this.abandoned = true
    }
})

test('navigation guard saves before leaving and shares an in-flight decision', async () => {
    const store = fakeStore()
    const guard = createInkFlushGuard(() => store, () => true)
    const [first, second] = await Promise.all([guard(), guard()])
    assert.equal(first, true)
    assert.equal(second, true)
    assert.equal(store.calls, 1, '重复点击不能触发多次保存或确认框')

    const remove = registerInkNavigationGuard(guard)
    assert.equal(await confirmInkNavigation(), true)
    remove()
    assert.equal(await confirmInkNavigation(), true, '没有活动笔迹时导航不受影响')
})

test('failed save keeps the view by default; explicit discard stops future sync', async () => {
    const store = fakeStore({ error: new Error('offline') })
    let prompts = 0
    const guard = createInkFlushGuard(() => store, async () => {
        prompts++
        return prompts > 1
    })
    assert.equal(await guard(), false)
    assert.equal(store.abandoned, false)
    assert.equal(await guard(), true)
    assert.equal(store.abandoned, true)
    assert.equal(prompts, 2, '失败必须可见，不能静默吞掉')
})
