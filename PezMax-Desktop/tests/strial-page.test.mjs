import test from 'node:test'
import assert from 'node:assert/strict'
import { StrialPage, prepareStrialPages } from '../src/renderer/utils/ink/strial-page.mjs'
import { strialDocumentMetadata } from '../src/renderer/utils/ink/strial-protocol.mjs'
import {
    emptyPage,
    mergeStrokes,
    strokeSvgAttributes
} from '../src/renderer/utils/ink/ink-model.mjs'

function legacy(id = 'legacy-a', pts = [0.123456, 10.987654, 0.5, 20.234567, 10.876543, 0.5]) {
    const page = emptyPage(100, 100)
    page.strokes.push({ id, tool: 'pen', color: '#102030', width: 2, opacity: 1, pts })
    return page
}

async function load(t, content) {
    const page = StrialPage.fromContent(await prepareStrialPages(), content, 1)
    t.after(() => page.dispose())
    return page
}

function append(page, id, x) {
    const nativeId = page.begin({ tool: 'pen', color: '#102030', width: 2, opacity: 1 })
    page.styles.get(nativeId).id = id
    page.append([
        { x, y: 40, pressure: 0, flags: 0, timeUs: 0n },
        { x: x + 10, y: 40, pressure: 0, flags: 0, timeUs: 16000n }
    ])
    assert.equal(page.finish(), true)
}

test('legacy IDs migrate deterministically across two independently editing clients', async (t) => {
    const content = legacy()
    const first = await load(t, content)
    const second = await load(t, content)
    assert.equal(first.strokes()[0].strial.strokeId, second.strokes()[0].strial.strokeId)
    append(first, 'local', 50)
    append(second, 'remote', 70)
    const merged = mergeStrokes(['legacy-a'], first.strokes(), second.strokes())
    assert.deepEqual(
        merged.map((stroke) => stroke.id),
        ['legacy-a', 'remote', 'local']
    )
    assert.deepEqual(
        structuredClone(merged),
        structuredClone([...second.toWire().strokes, first.toWire().strokes[1]])
    )
})

test('legacy 32-bit and zero external IDs migrate without native collisions', async (t) => {
    const page = await load(t, legacy('23456789abcdef0123456789abcdef01'))
    const stroke = page.strokes()[0]
    assert.equal(stroke.id, '23456789abcdef0123456789abcdef01')
    assert.equal(stroke.strial.legacyId, stroke.id)
    assert.notEqual(stroke.strial.strokeId, stroke.id)
    const reopened = await load(t, page.toWire())
    assert.deepEqual(reopened.toWire(), page.toWire())
    assert.equal(reopened.canUndo, false)
    assert.equal(reopened.canRedo, false)
    const zero = await load(t, legacy('0'.repeat(32)))
    assert.ok(!/^0+$/.test(zero.strokes()[0].strial.strokeId))
    const pair = legacy('1234567890abcdef12')
    pair.strokes.push({ ...pair.strokes[0], id: '100000000000001234567890abcdef12' })
    const distinct = await load(t, pair)
    assert.equal(new Set(distinct.strokes().map((row) => row.strial.strokeId)).size, 2)
})

test('native f64 coordinates and f32 pressure rebuild identical SVG after saving', async (t) => {
    const first = await load(
        t,
        legacy('precise', [0.123456, 10.987654, 0.1234, 30.456789, 40.765432, 0.4321])
    )
    const before = first.strokes().map(strokeSvgAttributes)
    const content = first.toWire()
    assert.equal(content.strokes[0].pts[0], 0.123456)
    assert.equal(content.strokes[0].pts[2], Math.fround(0.1234))
    const restored = await load(t, content)
    assert.deepEqual(restored.toWire(), content)
    assert.deepEqual(restored.strokes().map(strokeSvgAttributes), before)
})

test('legacy constant 0.5 pressure retains unavailable presence and original width', async (t) => {
    const page = await load(t, legacy())
    const stroke = page.strokes()[0]
    assert.deepEqual(stroke.strial.pressureFlags, [0, 0])
    assert.equal(stroke.strial.brush.pressureEnabled, 0)
    assert.ok(stroke.strialBrush.every((point) => point.width === 2))
})

test('per-stroke brush configuration survives both projection and real geometry', async (t) => {
    const content = legacy('custom-brush', [10, 20, 0.25, 40, 60, 1])
    content.strial = strialDocumentMetadata()
    content.strokes[0].strial = {
        v: 1,
        strokeId: '3'.repeat(31) + '1',
        timeUs: ['0', '16000'],
        pressureFlags: [1, 1],
        brush: { alpha: 1, minWidthRatio: 0.9, pressureEnabled: 1 }
    }
    const page = await load(t, content)
    const stroke = page.strokes()[0]
    assert.equal(stroke.strialBrush[0].x, 10)
    assert.equal(stroke.strialBrush[0].width, 1.85) // 2 * (0.9 + 0.1 * 0.25)。
    assert.deepEqual(page.toWire().strokes[0].strial.brush, content.strokes[0].strial.brush)
    const reopened = await load(t, page.toWire())
    assert.deepEqual(
        reopened.strokes().map(strokeSvgAttributes),
        page.strokes().map(strokeSvgAttributes)
    )
    assert.deepEqual(reopened.toWire(), page.toWire())
})

test('a new pen stroke keeps real pressure enabled without legacy samples', async (t) => {
    const page = await load(t, emptyPage(100, 100))
    page.begin({ tool: 'pen', color: '#102030', width: 2, opacity: 1 })
    page.append([{ x: 1, y: 2, timeUs: 0n, pressure: 0.1, flags: 1 }])
    assert.ok(Math.abs(page.liveStroke().strialBrush[0].width - 0.56) < 0.00001)
    page.cancel()
    assert.equal(page.liveStroke(), null)
})
