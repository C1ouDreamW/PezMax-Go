import test from 'node:test'
import assert from 'node:assert/strict'
import { createStroke } from '../src/renderer/utils/ink/ink-model.mjs'
import { appendPointerSamples, pointerPagePoint } from '../src/renderer/utils/ink/ink-pointer.mjs'

const pressure = (event) => event.pressure || 0.5

test('scrolling during a stroke uses fresh page geometry', () => {
    const page = { w: 200, h: 400 }
    const before = pointerPagePoint({ clientX: 20, clientY: 50 }, page, { left: 10, top: 10, width: 100, height: 200 })
    const afterScroll = pointerPagePoint({ clientX: 20, clientY: 50 }, page, { left: 10, top: 30, width: 100, height: 200 })
    assert.deepEqual(before, { x: 20, y: 80 })
    assert.deepEqual(afterScroll, { x: 20, y: 40 })
})

test('pointerup and coalesced samples retain the final point and current rectangles', () => {
    const stroke = createStroke({ width: 2 }, 'tail')
    const rects = [
        { left: 0, top: 0, width: 100, height: 100 },
        { left: 0, top: 10, width: 100, height: 100 },
        { left: 0, top: 10, width: 100, height: 100 }
    ]
    appendPointerSamples(stroke, [
        { clientX: 10, clientY: 10, pressure: 0.4 },
        { clientX: 20, clientY: 30, pressure: 0.7 },
        { clientX: 30, clientY: 40, pressure: 0.8 }
    ], { w: 100, h: 100 }, () => rects.shift(), pressure)
    assert.deepEqual(stroke.pts, [10, 10, 0.4, 20, 20, 0.7, 30, 30, 0.8])
    assert.equal(pointerPagePoint({ clientX: 1, clientY: 1 }, { w: 100, h: 100 }, { width: 0, height: 0 }), null)
})
