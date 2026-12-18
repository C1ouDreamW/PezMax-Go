import test from 'node:test'
import assert from 'node:assert/strict'
import {
    pointerPagePoint,
    pointerSamples,
    pressureFromPointer
} from '../src/renderer/utils/ink/ink-pointer.mjs'

const rect = (top = 10) => ({ left: 10, top, width: 100, height: 200 })

test('scrolling during a stroke uses fresh page geometry', () => {
    const page = { w: 200, h: 400 }
    assert.deepEqual(pointerPagePoint({ clientX: 20, clientY: 50 }, page, rect()), { x: 20, y: 80 })
    assert.deepEqual(pointerPagePoint({ clientX: 20, clientY: 50 }, page, rect(30)), {
        x: 20,
        y: 40
    })
})

test('pointerup and coalesced samples retain the final point, pressure and current rectangles', () => {
    const rects = [
        { left: 0, top: 0, width: 100, height: 100 },
        { left: 0, top: 10, width: 100, height: 100 },
        { left: 0, top: 10, width: 100, height: 100 }
    ]
    const values = pointerSamples(
        [
            { clientX: 10, clientY: 10, pressure: 0.4, pointerType: 'pen', timeStamp: 0.016 },
            { clientX: 20, clientY: 30, pressure: 0.7, pointerType: 'pen', timeStamp: 16 },
            { clientX: 20, clientY: 30, pressure: 0, pointerType: 'pen', timeStamp: 17 }
        ],
        { w: 100, h: 100 },
        () => rects.shift()
    )
    assert.deepEqual(values, [
        { x: 10, y: 10, pressure: 0.4, flags: 1, timeUs: 16n },
        { x: 20, y: 20, pressure: 0.7, flags: 1, timeUs: 16000n },
        { x: 20, y: 20, pressure: 0, flags: 1, timeUs: 17000n }
    ])
    assert.equal(
        pointerPagePoint({ clientX: 1, clientY: 1 }, { w: 100, h: 100 }, { width: 0, height: 0 }),
        null
    )
})

test('mouse and unavailable pressure have zero pressure and flag, not a fabricated 0.5', () => {
    assert.deepEqual(pressureFromPointer({ pointerType: 'mouse', pressure: 0.5 }), {
        pressure: 0,
        flags: 0
    })
    assert.deepEqual(pressureFromPointer({ pointerType: 'touch', pressure: 0.5 }), {
        pressure: 0,
        flags: 0
    })
    assert.deepEqual(pressureFromPointer({ pointerType: 'pen', pressure: 0 }), {
        pressure: 0,
        flags: 1
    })
    assert.deepEqual(pressureFromPointer({ pointerType: 'pen', pressure: 0.85 }), {
        pressure: 0.85,
        flags: 1
    })
    assert.throws(() => pressureFromPointer({ pointerType: 'pen', pressure: 2 }), /超出/)
})
