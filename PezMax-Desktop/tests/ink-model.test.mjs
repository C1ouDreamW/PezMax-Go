import test from 'node:test'
import assert from 'node:assert/strict'
import {
    appendPoint,
    createStroke,
    emptyPage,
    hitStroke,
    mergeStrokes,
    pageToSvg,
    parsePage,
    serializePage,
    strokeCenterPath,
    strokeOutlinePath,
    strokeSvgAttributes,
    strokesHitAlong
} from '../src/renderer/utils/ink/ink-model.mjs'

const line = (id, points, options = {}) => {
    const stroke = createStroke({ tool: 'pen', color: '#112233', width: 2, ...options }, id)
    for (const [x, y, p = 0.5] of points) appendPoint(stroke, x, y, p)
    return stroke
}

test('points are quantized and near-duplicate samples are dropped', () => {
    const stroke = createStroke({}, 's1')
    assert.equal(appendPoint(stroke, 10.123, 20.456, 0.333), true)
    assert.equal(appendPoint(stroke, 10.2, 20.5, 0.4), false, '0.09pt 内的采样不入库')
    assert.equal(appendPoint(stroke, Number.NaN, 1), false)
    assert.equal(appendPoint(stroke, 11, 21, 7), true)
    assert.deepEqual(stroke.pts, [10.12, 20.46, 0.33, 11, 21, 1])
})

test('createStroke clamps style fields and defaults highlighter opacity', () => {
    const pen = createStroke({ tool: 'laser', color: 'red', width: 999 }, 'a')
    assert.deepEqual([pen.tool, pen.color, pen.width, pen.opacity], ['pen', '#1f2937', 64, 1])
    const marker = createStroke({ tool: 'highlighter', color: '#FFEE00', width: 12 }, 'b')
    assert.deepEqual([marker.tool, marker.color, marker.opacity], ['highlighter', '#ffee00', 0.35])
})

test('serialize → parse round-trips and drops malformed strokes', () => {
    const page = emptyPage(595.276, 841.89)
    page.strokes.push(
        line('ok', [
            [1, 1],
            [5, 5, 0.9]
        ])
    )
    const wire = JSON.parse(JSON.stringify(serializePage(page)))
    wire.strokes.push(
        { id: 'bad-length', pts: [1, 2] },
        { id: '', pts: [1, 2, 3] },
        { id: 'nan', pts: [1, null, 0.5] }
    )
    const parsed = parsePage(wire)
    assert.equal(parsed.w, 595.28)
    assert.deepEqual(
        parsed.strokes.map((stroke) => stroke.id),
        ['ok']
    )
    assert.deepEqual(parsed.strokes[0].pts, page.strokes[0].pts)
    assert.deepEqual(parsePage(null, 100, 200), emptyPage(100, 200), '新页内容为 null')
    assert.equal(
        parsePage({ v: 2, strokes: [wire.strokes[0]] }).strokes.length,
        0,
        '未知版本不解析'
    )
})

test('serializePage is a deep snapshot unaffected by later edits', () => {
    const page = emptyPage(100, 100)
    const stroke = line('s', [
        [1, 1],
        [9, 9]
    ])
    page.strokes.push(stroke)
    const snapshot = serializePage(page)
    appendPoint(stroke, 30, 30)
    page.strokes.push(line('t', [[2, 2]]))
    assert.equal(snapshot.strokes.length, 1)
    assert.equal(snapshot.strokes[0].pts.length, 6)
})

test('pen outline is a closed filled path; pressure widens it', () => {
    const light = line('l', [
        [0, 0, 0.1],
        [50, 0, 0.1],
        [100, 0, 0.1]
    ])
    const heavy = line('h', [
        [0, 0, 1],
        [50, 0, 1],
        [100, 0, 1]
    ])
    const lightPath = strokeOutlinePath(light)
    assert.match(lightPath, /^M[-\d. ]+.*Z$/)
    // 水平笔画的起点 M x y 中 |y| 即起点半宽
    const halfWidth = (path) => Math.abs(Number(/^M-?[\d.]+ (-?[\d.]+)/.exec(path)[1]))
    assert.ok(halfWidth(strokeOutlinePath(heavy)) > halfWidth(lightPath) * 2.5)
    // 水平向右的笔画：终点圆头向 +x 鼓出（弧的 sweep-flag 为 0）
    assert.match(lightPath, /A[\d.]+ [\d.]+ 0 0 0 /)
    assert.match(
        strokeOutlinePath(line('dot', [[5, 5]])),
        /^M4 5a1 1 0 1 0 2 0a/,
        '单点画成圆点（鼠标压感 0.5 → 半径 1）'
    )
})

test('highlighter renders as a stroked centerline, pen as fill', () => {
    const marker = line(
        'm',
        [
            [0, 0],
            [10, 0],
            [20, 0]
        ],
        { tool: 'highlighter', width: 12 }
    )
    const attributes = strokeSvgAttributes(marker)
    assert.equal(attributes.fill, 'none')
    assert.equal(attributes['stroke-width'], '12')
    assert.equal(attributes.d, strokeCenterPath(marker))
    assert.equal(
        strokeSvgAttributes(
            line('p', [
                [0, 0],
                [1, 1]
            ])
        ).fill,
        '#112233'
    )
})

test('pageToSvg derives a standalone SVG in page coordinates', () => {
    const page = emptyPage(200, 100)
    page.strokes.push(
        line('a', [
            [10, 10],
            [20, 20]
        ])
    )
    const svg = pageToSvg(page)
    assert.match(svg, /^<svg xmlns="http:\/\/www\.w3\.org\/2000\/svg" viewBox="0 0 200 100"/)
    assert.equal((svg.match(/<path /g) || []).length, 1)
})

test('hitStroke checks every segment against eraser radius plus stroke width', () => {
    const stroke = line(
        's',
        [
            [0, 0],
            [100, 0],
            [100, 100]
        ],
        { width: 2 }
    )
    assert.equal(hitStroke(stroke, 50, 2.5, 1), true, '1 + 2×1.6/2 = 2.6 的可达半径内')
    assert.equal(hitStroke(stroke, 50, 10, 1), false)
    assert.equal(hitStroke(stroke, 103, 60, 2), true)
    assert.equal(hitStroke(line('dot', [[5, 5]]), 6, 6, 1), true)
})

test('mergeStrokes keeps both devices additions and honours deletions on either side', () => {
    const s = (id) =>
        line(id, [
            [0, 0],
            [1, 1]
        ])
    const base = ['a', 'b', 'c']
    // 本机：删 b，新增 x；服务端：删 c，新增 y
    const local = [s('a'), s('c'), s('x')]
    const server = [s('a'), s('b'), s('y')]
    const merged = mergeStrokes(new Set(base), local, server)
    assert.deepEqual(
        merged.map((stroke) => stroke.id),
        ['a', 'y', 'x']
    )
    // 无共同基线（首存冲突）：两边全部保留
    assert.deepEqual(
        mergeStrokes([], [s('l')], [s('r')]).map((stroke) => stroke.id),
        ['r', 'l']
    )
})

test('a fast eraser swipe hits strokes between two distant samples', () => {
    // 回归：原实现只测采样点，(270,100)→(270,160) 一扫会漏掉 y≈130 的横线
    const horizontal = line('h', [
        [60, 130],
        [480, 130]
    ])
    const far = line('far', [
        [60, 400],
        [480, 400]
    ])
    const hits = strokesHitAlong([horizontal, far], { x: 270, y: 100 }, { x: 270, y: 160 }, 4)
    assert.deepEqual([...hits], ['h'])
    assert.deepEqual(
        [...strokesHitAlong([horizontal], null, { x: 270, y: 131 }, 4)],
        ['h'],
        '落笔点单独检测'
    )
    assert.equal(strokesHitAlong([horizontal], null, { x: 270, y: 100 }, 4).size, 0)
})

test('Strial brush points supply complete width to SVG assembly', () => {
    const stroke = line('native', [
        [10, 10],
        [60, 10]
    ])
    Object.defineProperty(stroke, 'strialBrush', {
        value: [
            { x: 10, y: 10, width: 0.56 },
            { x: 60, y: 10, width: 2 }
        ]
    })
    // 回归：传 pressure 字段而不是完整派生点，会在这里读取 undefined.width。
    const attributes = strokeSvgAttributes(stroke)
    // 起点左下偏移为 10 + 0.56/2；终点重压 2 对应半径 1。
    assert.match(attributes.d, /^M10 10.28/)
    assert.ok(attributes.d.includes('L60 11A1 1'))
    assert.equal(attributes.fill, '#112233')
})
