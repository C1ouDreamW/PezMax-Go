import test from 'node:test'
import assert from 'node:assert/strict'
import {
    createNativeStrokeId,
    loadStrialRuntime,
    StrialDocument
} from '../src/renderer/utils/ink/strial-runtime.mjs'

test('stroke reads keep scalars valid when identity allocation grows WASM memory', async () => {
    const runtime = await loadStrialRuntime()
    const document = new StrialDocument(runtime)
    const identity = runtime.identity
    try {
        document.begin(2, 0x112233ff, createNativeStrokeId())
        document.append([{ x: 1, y: 2, timeUs: 0n, pressure: 0, flags: 0 }])
        document.finish()
        const revision = runtime.state(document.handle).revision
        runtime.identity = (...args) => {
            const value = identity.apply(runtime, args)
            runtime.memory.grow(1)
            return value
        }
        const stroke = document.stroke(0, revision, {
            alpha: 1,
            minWidthRatio: 1,
            pressureEnabled: 0
        })
        assert.deepEqual(stroke.pts, [1, 2, 0.5])
        assert.equal(stroke.strialBrush[0].width, 2)
    } finally {
        runtime.identity = identity
        document.dispose()
    }
})
