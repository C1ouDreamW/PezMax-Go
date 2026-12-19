import assert from 'node:assert/strict'
import { UiDriver } from './ui-driver.mjs'

const ERASER = '橡皮：整笔擦除（手写笔笔尾同效）'
const canvasStats = (pageNo) => `(() => {
    const canvas = document.querySelector('.ink-page[data-page="${pageNo}"] .ink-page-canvas')
    if (!canvas?.width || !canvas?.height) return null
    const data = canvas.getContext('2d').getImageData(0, 0, canvas.width, canvas.height).data
    const pixelCount = canvas.width * canvas.height
    const stride = Math.max(1, Math.floor(pixelCount / 10000))
    let sampled = 0, nonWhite = 0
    for (let pixel = 0; pixel < pixelCount; pixel += stride) {
        const i = pixel * 4
        sampled++
        if (data[i + 3] && (data[i] < 240 || data[i + 1] < 240 || data[i + 2] < 240)) nonWhite++
    }
    return { width: canvas.width, height: canvas.height, sampled, nonWhite }
})()`
const savedPage = (pageNo = 1) => `window.__inkSmoke.state().pages['${pageNo}']`
const expectedPoint = ({ geometry, inputEvents }) => {
    const [, , width, height] = geometry.viewBox.split(/\s+/).map(Number)
    // Chromium 回传的 CSS 坐标含亚像素精度；真值来自实际事件，不套用旧采样器的 0.01 量化。
    const event = inputEvents.at(-1)
    return {
        x: ((event.clientX - geometry.left) / geometry.width) * width,
        y: ((event.clientY - geometry.top) / geometry.height) * height
    }
}
const lastPoint = (stroke) => ({ x: stroke.pts.at(-3), y: stroke.pts.at(-2) })

export async function runInkSmoke(cdp, output, evidence = {}) {
    const ui = new UiDriver(cdp, output, evidence)
    await ui.waitFor('window.__inkSmokeReady === true', 'Vue harness ready')
    await ui.waitFor(
        `document.querySelectorAll('.ink-page').length === 2 &&
        !document.querySelector('[title="书写：在页面上记笔记"]').disabled`,
        'PDF and ink ready',
        20000
    )

    const shapes = await cdp.evaluate(`[...document.querySelectorAll('.ink-page')].map((page) => ({
        page: page.dataset.page, viewBox: page.querySelector('svg').getAttribute('viewBox') }))`)
    ui.check(
        JSON.stringify(shapes) ===
            JSON.stringify([
                { page: '1', viewBox: '0 0 320 420' },
                { page: '2', viewBox: '0 0 360 300' }
            ]),
        '真实 PDF.js 加载混页尺寸与第二页 90° rotation',
        { shapes }
    )
    const capabilities = await cdp.evaluate(`({
        mapGetOrInsertComputed: typeof Map.prototype.getOrInsertComputed,
        mapGetOrInsert: typeof Map.prototype.getOrInsert,
        promiseWithResolvers: typeof Promise.withResolvers,
        userAgent: navigator.userAgent
    })`)
    evidence.runtimeCapabilities = capabilities
    ui.check(
        capabilities.mapGetOrInsertComputed === 'function',
        'PDF.js legacy 兼容层可用，Map.getOrInsertComputed 已就绪',
        capabilities
    )

    const pdf1 = await ui.waitFor(
        `(() => { const s = ${canvasStats(1)}; return s?.nonWhite > 100 && s })()`,
        'page 1 pixels'
    )
    ui.check(pdf1.nonWhite > 100, '第 1 页 canvas 有真实非白 PDF 像素', pdf1)
    await cdp.evaluate(`document.querySelector('.ink-scroll').scrollTop =
        document.querySelector('.ink-page[data-page="2"]').offsetTop - 16`)
    const pdf2 = await ui.waitFor(
        `(() => { const s = ${canvasStats(2)}; return s?.nonWhite > 100 && s })()`,
        'page 2 pixels'
    )
    ui.check(pdf2.nonWhite > 100, '第 2 页旋转 viewport 有真实非白 PDF 像素', pdf2)
    await cdp.evaluate(`document.querySelector('.ink-scroll').scrollTop = 0`)
    await ui.waitFor(
        `(() => { const s = ${canvasStats(1)}; return s?.nonWhite > 100 && s })()`,
        'return to page 1'
    )

    const firstPoints = [
        [0.18, 0.2],
        [0.3, 0.3],
        [0.45, 0.4],
        [0.7, 0.48]
    ]
    const firstDraw = await ui.drawStroke(firstPoints)
    evidence.firstDraw = firstDraw
    await ui.waitFor(
        `document.querySelectorAll('.ink-page[data-page="1"] .ink-layer > path').length === 1`,
        'mouse stroke path'
    )
    await ui.waitFor(`${savedPage()}?.revision === 1`, 'first save')
    let state = await ui.state()
    const firstStroke = state.pages['1'].content.strokes[0]
    const firstEnd = lastPoint(firstStroke)
    assert.deepEqual(firstEnd, expectedPoint(firstDraw))
    ui.check(
        state.pages['1'].content.strokes.length === 1 && firstStroke.pts.length >= 9,
        '鼠标新增一条 path，保存 revision=1 且 pointerup 末点保留',
        { revision: 1, pts: firstStroke.pts, lastPoint: firstEnd }
    )

    await ui.clickButton('撤销 (Ctrl+Z)')
    await ui.waitFor(
        `${savedPage()}?.revision === 2 && ${savedPage()}.content.strokes.length === 0`,
        'undo saved'
    )
    ui.check((await ui.pathCount()) === 0, 'undo 移除新增笔画并保存 revision=2', { revision: 2 })
    await ui.clickButton('重做 (Ctrl+Y)')
    await ui.waitFor(
        `${savedPage()}?.revision === 3 && ${savedPage()}.content.strokes.length === 1`,
        'redo saved'
    )
    state = await ui.state()
    ui.check(
        state.pages['1'].content.strokes[0].id === firstStroke.id && (await ui.pathCount()) === 1,
        'redo 恢复同一笔画并保存 revision=3',
        { revision: 3, id: firstStroke.id }
    )

    await ui.clickButton(ERASER)
    evidence.eraserInput = await ui.drawStroke([
        [0.35, 0.35],
        [0.5, 0.42],
        [0.7, 0.48]
    ])
    evidence.afterEraserInput = state = await ui.state()
    await ui.waitFor(
        `${savedPage()}?.revision === 4 && ${savedPage()}.content.strokes.length === 0`,
        'erase saved'
    )
    ui.check((await ui.pathCount()) === 0, '橡皮整笔擦除并保存 revision=4', { revision: 4 })
    await ui.clickButton('撤销 (Ctrl+Z)')
    await ui.waitFor(
        `${savedPage()}?.revision === 5 && ${savedPage()}.content.strokes.length === 1`,
        'erase undo saved'
    )
    state = await ui.state()
    ui.check(
        state.pages['1'].content.strokes[0].id === firstStroke.id && (await ui.pathCount()) === 1,
        '一次 undo 恢复整笔擦除并保存 revision=5',
        { revision: 5 }
    )

    const beforeZoom = await ui.pageGeometry()
    await ui.clickButton('放大')
    await ui.waitFor(
        `document.querySelector('.ink-page[data-page="1"] .ink-layer')
        .getBoundingClientRect().width > ${beforeZoom.width + 5}`,
        'zoom changed layout'
    )
    const afterZoom = await ui.pageGeometry()
    state = await ui.state()
    ui.check(
        afterZoom.viewBox === beforeZoom.viewBox &&
            JSON.stringify(state.pages['1'].content.strokes[0].pts) ===
                JSON.stringify(firstStroke.pts),
        '缩放改变显示尺寸但 viewBox 与既有 PDF 页坐标不变',
        { beforeWidth: beforeZoom.width, afterWidth: afterZoom.width, viewBox: afterZoom.viewBox }
    )

    await ui.clickButton('钢笔')
    const secondPoints = [
        [0.16, 0.25],
        [0.35, 0.35],
        [0.55, 0.43],
        [0.8, 0.52]
    ]
    const secondDraw = await ui.drawStroke(secondPoints)
    await ui.waitFor(
        `${savedPage()}?.revision === 6 && ${savedPage()}.content.strokes.length === 2`,
        'zoomed stroke saved'
    )
    state = await ui.state()
    const secondStroke = state.pages['1'].content.strokes[1]
    const secondEnd = lastPoint(secondStroke)
    assert.deepEqual(secondEnd, expectedPoint(secondDraw))
    ui.check(
        secondEnd.x === Math.round(320 * 0.8 * 100) / 100 && (await ui.pathCount()) === 2,
        '缩放后新笔画末点与同一 viewBox 页坐标一致',
        { lastPoint: secondEnd, revision: 6 }
    )
    await ui.screenshot('wide')

    const beforePaths = await cdp.evaluate(
        `[...document.querySelectorAll('.ink-page[data-page="1"] path')].map((p) => p.getAttribute('d'))`
    )
    await cdp.evaluate('window.__inkSmoke.unmount()')
    await ui.waitFor(`document.querySelector('#unmounted-proof')`, 'viewer unmounted')
    await cdp.evaluate('window.__inkSmoke.mount()')
    await ui.waitFor(
        `window.__inkSmoke.state().loads.length === 2 &&
        document.querySelectorAll('.ink-page[data-page="1"] .ink-layer > path').length === 2 &&
        !document.querySelector('[title="书写：在页面上记笔记"]').disabled`,
        'same API remounted',
        20000
    )
    const afterPaths = await cdp.evaluate(
        `[...document.querySelectorAll('.ink-page[data-page="1"] path')].map((p) => p.getAttribute('d'))`
    )
    state = await ui.state()
    ui.check(
        JSON.stringify(beforePaths) === JSON.stringify(afterPaths) &&
            state.pages['1'].revision === 6,
        'unmount/re-mount 使用同一 API 恢复两条 stroke',
        { loads: state.loads.length, revision: 6 }
    )
    await ui.waitFor(
        `(() => { const s = ${canvasStats(1)}; return s?.nonWhite > 100 && s })()`,
        'remounted PDF pixels'
    )

    const viewport = await ui.resize(390, 800)
    await ui.clickButton('适应宽度')
    await ui.waitFor(
        `document.querySelector('.ink-page[data-page="1"]').getBoundingClientRect().width < 390`,
        'narrow fit width'
    )
    const audit = await ui.toolbarAudit()
    ui.check(
        !audit.missing &&
            audit.results.length === 13 &&
            audit.extras.length === 6 &&
            [...audit.results, ...audit.extras].every((item) => item.inToolbar && item.hit),
        '390px 窄屏 13 个主按钮、5 个色块和 range 均可滚动到达且命中可见',
        { viewport, audit }
    )
    await ui.screenshot('narrow')

    await cdp.evaluate('window.__inkSmoke.setFailures(1000)')
    await ui.drawStroke([
        [0.14, 0.2],
        [0.3, 0.3],
        [0.55, 0.42],
        [0.75, 0.5]
    ])
    await ui.waitFor(
        `window.__inkSmoke.state().failureCount >= 1 &&
        document.querySelector('.ink-status.error')`,
        'forced autosave failure'
    )
    state = await ui.state()
    ui.check(
        (await ui.pathCount()) === 3 && state.pages['1'].revision === 6,
        '保存故障保留本地第三笔，内存后端 revision 未伪增长',
        { failureCount: state.failureCount }
    )

    await ui.clickButton('回到原预览')
    await ui.waitFor(
        `document.querySelector('.el-message-box__title')?.textContent.trim() === '笔迹尚未保存'`,
        'unsaved exit dialog'
    )
    ui.check(
        (await ui.state()).exitCount === 0,
        '第一次保存失败后弹出“笔迹尚未保存”，尚未 emit exit'
    )
    await ui.screenshot('error')
    await ui.clickDialog('继续编辑')
    await ui.waitFor(`!document.querySelector('.el-message-box')`, 'continue editing closed dialog')
    ui.check(
        (await ui.state()).exitCount === 0 && (await ui.pathCount()) === 3,
        '确认继续编辑不退出且本地笔迹仍在'
    )

    const failuresBeforeSecondExit = (await ui.state()).failureCount
    await ui.clickButton('回到原预览')
    await ui.waitFor(
        `window.__inkSmoke.state().failureCount > ${failuresBeforeSecondExit} &&
        document.querySelector('.el-message-box__title')?.textContent.trim() === '笔迹尚未保存'`,
        'second failed exit dialog'
    )
    await ui.clickDialog('放弃修改并离开')
    await ui.waitFor('window.__inkSmoke.state().exitCount === 1', 'discard emitted exit')
    state = await ui.state()
    ui.check(
        state.exitCount === 1 && state.pages['1'].revision === 6,
        '第二次失败可明确放弃并 emit exit 一次',
        { exitCount: state.exitCount, failureCount: state.failureCount }
    )

    // 宿主收到 exit 后会卸载笔记视图；同步此行为以避免 beforeunload 拦截测试窗口关闭。
    await cdp.evaluate('window.__inkSmoke.unmount()')
    await ui.waitFor(`document.querySelector('#unmounted-proof')`, 'host unmounted after exit')
    return { assertions: ui.assertions, screenshots: ui.screenshots, finalState: state }
}
