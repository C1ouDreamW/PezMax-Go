import { UiDriver } from '../ink-ui/ui-driver.mjs'

const inkReady = `document.querySelectorAll('.ink-page').length === 2 &&
    !document.querySelector('[title="书写：在页面上记笔记"]').disabled`
const statusCount = (count) =>
    `document.querySelectorAll('.ink-page[data-page="1"] .ink-layer > path').length === ${count}`

export async function runProductionScenario(cdp, mock, output, evidence) {
    const ui = new UiDriver(cdp, output, evidence)
    const nativePen = async (values, pressure, interrupt = '') => {
        const rect = await ui.pageGeometry(1)
        const points = values.map(([x, y]) => ({
            x: rect.left + rect.width * x,
            y: rect.top + rect.height * y
        }))
        let interruption = null
        for (let index = 0; index < points.length; index++) {
            const point = points[index]
            const type =
                index === 0
                    ? 'mousePressed'
                    : index === points.length - 1
                      ? 'mouseReleased'
                      : 'mouseMoved'
            await cdp.send('Input.dispatchMouseEvent', {
                type,
                ...point,
                button: 'left',
                buttons: type === 'mouseReleased' ? 0 : 1,
                pointerType: 'pen',
                force: pressure,
                clickCount: type === 'mouseMoved' ? 0 : 1
            })
            if (interrupt && type !== 'mouseReleased' && index === points.length - 2)
                interruption = await helper(`interruptPen(${JSON.stringify(interrupt)})`)
        }
        return { geometry: rect, pressure, points, interruption }
    }
    const clickInkEntry = async () => {
        const point = await ui.waitFor(
            `(() => {
            const element = [...document.querySelectorAll('[title]')].find(el =>
                el.title === '手写笔记（仅自己可见，随账号同步）')
            if (!element) return null
            element.scrollIntoView({ block: 'nearest', inline: 'nearest' })
            const rect = element.getBoundingClientRect()
            const x = rect.left + rect.width / 2, y = rect.top + rect.height / 2
            const target = document.elementFromPoint(x, y)
            return { x, y, width: rect.width, height: rect.height,
                target: target?.outerHTML?.slice(0, 300), title: target?.title }
        })()`,
            '真实 MainEditor 的手写笔记入口'
        )
        evidence.inkEntry = point
        await ui.clickPoint(point)
        evidence.afterInkClick = await cdp.evaluate(`({ body: document.body.innerText,
            inkExists: !!document.querySelector('.pdf-ink-viewer'),
            inkStatus: document.querySelector('.ink-placeholder, .ink-banner')?.textContent,
            events: window.__inkProduction.inputEvents().slice(-8) })`)
    }
    const helper = (path) => cdp.evaluate(`window.__inkProduction.${path}`)
    const currentPage = async () => {
        const backend = await mock.inspect()
        const documents = backend.users['mock-only-alpha-token']
        const entry = Object.entries(documents)[0]
        return { docKey: entry?.[0], page: entry?.[1]?.['1'], backend }
    }
    await ui.waitFor(
        'window.__inkProductionReady === true',
        '真实 MainEditor 与 Strial WASM 已加载',
        25000
    )
    evidence.entryDom = await cdp.evaluate(`({ text: document.body.innerText,
        buttons: [...document.querySelectorAll('button')].map(button => ({ title: button.title, text: button.textContent.trim() })) })`)
    await clickInkEntry()
    await ui.waitFor(inkReady, '从真实工具栏进入 Strial 笔记页面', 25000)
    ui.check(true, 'production MainEditor 的真实手写入口已接通', { tab: await helper('tab') })

    const engine = await helper('engine()')
    ui.check(
        engine.abi === 1 &&
            engine.identityApi &&
            Number(BigInt(engine.features) & 131072n) === 131072,
        'Electron 39 实际加载 Strial WASM 与 128 位身份 API',
        engine
    )
    const pdfReady = await ui.waitFor(
        `(() => {
        const canvas = document.querySelector('.ink-page[data-page="1"] .ink-page-canvas')
        if (!canvas?.width) return false
        const sample = canvas.getContext('2d').getImageData(0, 0, canvas.width, canvas.height).data
        for (let i = 0; i < sample.length; i += 400) if (sample[i] < 230 && sample[i + 3]) return true
        return false
    })()`,
        '实际 mixed-page PDF 像素已由 PDF.js 绘制',
        20000
    )
    ui.check(Boolean(pdfReady), '实际 PDF 像素渲染正常')

    evidence.lightInput = await nativePen(
        [
            [0.16, 0.16],
            [0.3, 0.16],
            [0.5, 0.16],
            [0.7, 0.16]
        ],
        0.1
    )
    await ui.waitFor(
        `${statusCount(1)} && document.querySelector('.ink-status.ok')`,
        '轻压单独保存并拿到服务端 revision',
        15000
    )
    evidence.heavyInput = await nativePen(
        [
            [0.16, 0.28],
            [0.3, 0.28],
            [0.5, 0.28],
            [0.7, 0.28]
        ],
        1
    )
    evidence.afterPressure =
        await cdp.evaluate(`({ body: document.body.innerText, paths: window.__inkProduction.paths(),
        banner: document.querySelector('.ink-banner, .ink-placeholder, .ink-status')?.textContent,
        layers: [...document.querySelectorAll('.ink-layer')].map(layer => layer.getAttribute('class')) })`)
    await ui.waitFor(
        `${statusCount(2)} && document.querySelector('.ink-status.ok')`,
        '两笔不同压感已保存',
        15000
    )
    const pressurePaths = await helper('paths()')
    const light = pressurePaths[0].height,
        heavy = pressurePaths[1].height
    ui.check(
        Math.abs(light - 0.56) < 0.03 && Math.abs(heavy - 2) < 0.03 && heavy > light * 2.5,
        '模拟轻压与重压通过 Strial 产生真实 SVG 线宽差异',
        { light, heavy, ratio: heavy / light }
    )
    const { docKey, page: savedPressure } = await currentPage()
    ui.check(
        savedPressure.revision === 2 &&
            savedPressure.content.strokes.length === 2 &&
            savedPressure.content.strokes.every(
                (stroke) =>
                    /^[0-9a-f]{32}$/.test(stroke.strial.strokeId) &&
                    stroke.strial.pressureFlags.every((flag) => flag === 1) &&
                    stroke.strial.timeUs.every((time) => /^\d+$/.test(time))
            ),
        '压感原始点、pressure presence、完整时间与原生身份已到本机 HTTP 后端',
        { docKey, revision: savedPressure.revision }
    )
    await ui.screenshot('pressure')

    // 真实 MainEditor 的视图切换：保留已加载的 iframe、PDF.js 文档与 Strial 状态。
    // 旧实现每次 v-if 卸载后会再次 fetch PDF 并重建驱动；这里直接守住这个回归。
    evidence.beforePreviewSwitch = await cdp.evaluate(`(() => {
        window.__inkCachedViewer = document.querySelector('.pdf-ink-viewer')
        return {
            pdfFetchCount: performance.getEntriesByType('resource').filter(
                (entry) => entry.initiatorType === 'fetch' && entry.name.includes('.pdf')
            ).length
        }
    })()`)
    await ui.clickButton('回到原预览')
    evidence.previewRestored = await ui.waitFor(
        `(() => {
            const ink = document.querySelector('.pdf-ink-viewer')
            const frame = document.querySelector('.preview-iframe')
            if (!ink || !frame) return null
            return {
                inkCached: ink.classList.contains('ink-cached'),
                inkHidden: getComputedStyle(ink).visibility === 'hidden',
                frameVisible: getComputedStyle(frame).display !== 'none'
            }
        })()`,
        '退出笔记后原 iframe 预览立即恢复',
        15000
    )
    await cdp.evaluate('window.__reenterStartedAt = performance.now()')
    await clickInkEntry()
    await ui.waitFor(
        `${inkReady} && ${statusCount(2)} && document.querySelector('.ink-status.ok')`,
        '切回手写笔记不重新加载',
        10000
    )
    evidence.previewSwitch = await cdp.evaluate(`(() => ({
        sameViewer: document.querySelector('.pdf-ink-viewer') === window.__inkCachedViewer,
        pdfFetchCount: performance.getEntriesByType('resource').filter(
            (entry) => entry.initiatorType === 'fetch' && entry.name.includes('.pdf')
        ).length,
        iframeKeptHidden: !!document.querySelector('.preview-iframe') &&
            getComputedStyle(document.querySelector('.preview-iframe')).display === 'none',
        warmReentryMs: Math.round(performance.now() - window.__reenterStartedAt)
    }))()`)
    ui.check(
        evidence.previewRestored.inkHidden &&
            evidence.previewRestored.frameVisible &&
            evidence.previewSwitch.sameViewer &&
            evidence.previewSwitch.pdfFetchCount === evidence.beforePreviewSwitch.pdfFetchCount &&
            evidence.previewSwitch.iframeKeptHidden,
        '预览与笔记视图切换复用已加载的 iframe、PDF 与 Strial，不重复下载',
        { ...evidence.previewSwitch, ...evidence.previewRestored }
    )

    evidence.mouseInput = await ui.drawStroke([
        [0.2, 0.43],
        [0.35, 0.43],
        [0.55, 0.43],
        [0.75, 0.43]
    ])
    await ui.waitFor(
        'document.querySelectorAll(\'.ink-page[data-page="1"] .ink-layer > path\').length === 3',
        '鼠标笔划已绘制'
    )
    await ui.waitFor(
        `(() => { const text = document.querySelector('.ink-status')?.textContent; return text === '已同步到账号' })()`,
        '鼠标笔划已同步',
        15000
    )
    const mousePage = (await currentPage()).page
    const mouse = mousePage.content.strokes[2]
    ui.check(
        mouse.strial.pressureFlags.every((flag) => flag === 0) &&
            mouse.pts.filter((_, i) => i % 3 === 2).every((p) => p === 0.5),
        '鼠标没有虚构真实压力；兼容压力字段保留 0.5',
        { revision: mousePage.revision }
    )
    const beforeCancel = await currentPage()
    evidence.cancelPen = await nativePen(
        [
            [0.12, 0.35],
            [0.25, 0.38],
            [0.5, 0.38]
        ],
        0.7,
        'lostpointercapture'
    )
    await ui.waitFor(statusCount(3), '丢失捕获只取消活动笔划')
    const afterCancel = await currentPage()
    ui.check(
        afterCancel.page.revision === beforeCancel.page.revision &&
            JSON.stringify(afterCancel.page.content) === JSON.stringify(beforeCancel.page.content),
        '取消 / 丢失指针捕获不会保存半笔',
        { revision: afterCancel.page.revision }
    )

    const thirdId = mouse.strial.strokeId
    evidence.undoControls =
        await cdp.evaluate(`[...document.querySelectorAll('button')].map(button => ({
        title: button.title, disabled: button.disabled, rect: button.getBoundingClientRect().toJSON(),
        pointerEvents: getComputedStyle(button).pointerEvents,
        opacity: getComputedStyle(button).opacity,
        hit: (() => { const r = button.getBoundingClientRect(); const el = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2); return { title: el?.title, html: el?.outerHTML?.slice(0, 220) } })()
    }))`)
    await ui.clickButton('撤销 (Ctrl+Z)')
    evidence.afterUndoClick = await helper('paths()')
    await ui.waitFor(
        `${statusCount(2)} && document.querySelector('.ink-status.ok')`,
        '原生撤销并保存两笔',
        15000
    )
    await ui.clickButton('重做 (Ctrl+Y)')
    evidence.afterRedoClick = await cdp.evaluate(`({ paths: window.__inkProduction.paths(),
        events: window.__inkProduction.inputEvents().slice(-14),
        status: document.querySelector('.ink-status')?.textContent,
        buttons: [...document.querySelectorAll('button')].filter(button => /撤销|重做/.test(button.title))
            .map(button => ({ title: button.title, disabled: button.disabled })) })`)
    await ui.waitFor(
        `${statusCount(3)} && document.querySelector('.ink-status.ok')`,
        '原生重做并保存三笔',
        15000
    )
    const restoredPage = (await currentPage()).page
    const restored = restoredPage.content.strokes[2]
    ui.check(
        restoredPage.content.strokes.length === 3,
        '原始笔势已在 mock 后端完成撤销 / 重做保存',
        { revision: restoredPage.revision }
    )
    ui.check(
        restored.id === thirdId && restored.strial.strokeId === thirdId,
        '原生 undo / redo 保持同一笔不可变身份',
        { id: thirdId }
    )

    const beforeClear = await helper('paths()')
    await ui.clickButton('清空当前页笔记')
    await ui.clickDialog('清空')
    await ui.waitFor(statusCount(0), '一次原生 clear 清空页面')
    evidence.beforeClearUndo = await cdp.evaluate(`({
        scrollTop: document.querySelector('.ink-scroll').scrollTop,
        pageRects: [...document.querySelectorAll('.ink-page')].map(page => ({
            page: page.dataset.page, rect: page.getBoundingClientRect().toJSON() })),
        buttons: [...document.querySelectorAll('.ink-toolbar button')].filter(button => /撤销|重做/.test(button.title))
            .map(button => ({ title: button.title, disabled: button.disabled })) })`)
    await ui.clickButton('撤销 (Ctrl+Z)')
    evidence.afterClearUndo = await helper('paths()')
    await ui.waitFor(
        `${statusCount(3)} && document.querySelector('.ink-status.ok')`,
        '一次 undo 恢复整页并同步',
        15000
    )
    ui.check(
        JSON.stringify(await helper('paths()')) === JSON.stringify(beforeClear) &&
            (await currentPage()).page.content.strokes.every((stroke) =>
                /^[0-9a-f]{32}$/.test(stroke.strial.strokeId)
            ),
        '一次原生 clear / undo 恢复全部笔迹与 SVG'
    )

    const foreign = {
        id: 'mock-remote-stroke',
        tool: 'pen',
        color: '#9333ea',
        width: 3,
        opacity: 1,
        pts: [30, 320, 0.2, 150, 350, 0.85],
        strial: {
            v: 1,
            strokeId: '30000000000000000000000000000001',
            timeUs: ['0', '16000'],
            pressureFlags: [1, 1]
        }
    }
    const remoteRevision = mock.injectRemoteStroke(docKey, foreign)
    evidence.captureRecovery = await nativePen(
        [
            [0.15, 0.45],
            [0.3, 0.45],
            [0.65, 0.45]
        ],
        0.4,
        'recapture'
    )
    evidence.afterCaptureRecovery = await helper('stores()')
    evidence.afterCaptureRecovery.inputEvents = await helper('inputEvents().slice(-16)')
    console.log('INK_CAPTURE_RECOVERY', JSON.stringify(evidence.afterCaptureRecovery))
    await ui.waitFor(
        `${statusCount(5)} && document.querySelector('.ink-status.ok')`,
        '409 后保留远端与本机新增笔迹',
        15000
    )
    ui.check(
        evidence.captureRecovery.interruption.events.some(
            (event) =>
                event.type === 'lostpointercapture' &&
                event.buttons === 1 &&
                event.pointerType === 'pen'
        ),
        '书写中丢失捕获后恢复捕获，并继续到真实抬笔后同步'
    )
    ui.check(
        evidence.captureRecovery.interruption.hasCapture &&
            evidence.captureRecovery.interruption.recaptureCalls.length === 1 &&
            evidence.captureRecovery.interruption.recaptureCalls[0] ===
                evidence.captureRecovery.interruption.pointerId,
        '模拟 buttons=1 的丢失捕获调用真实 setPointerCapture 保留同一指针'
    )
    const merged = await currentPage()
    ui.check(
        merged.page.revision === remoteRevision + 1 &&
            merged.page.content.strokes.some((stroke) => stroke.id === foreign.id) &&
            merged.page.content.strokes.filter((stroke) => stroke.id === foreign.id).length === 1,
        '真实 HTTP 409 三方合并与条件重试成功',
        { remoteRevision, revision: merged.page.revision }
    )

    const beforeRemount = await helper('paths()')
    await helper('remount()')
    await clickInkEntry()
    await ui.waitFor(`${inkReady} && ${statusCount(5)}`, '真实页面关闭后从本机后端恢复', 25000)
    const afterRemount = await helper('paths()')
    ui.check(
        JSON.stringify(beforeRemount) === JSON.stringify(afterRemount),
        '重开后原始压感数据生成逐 path 完全一致的 SVG',
        { paths: afterRemount.length }
    )

    const query = `${mock.url}/datum/ink/document?docKind=file&docKey=${encodeURIComponent(docKey)}`
    const other = await fetch(query, { headers: { Authorization: 'Bearer mock-only-beta-token' } })
    const otherBody = await other.json()
    const unauthenticated = await fetch(query)
    ui.check(
        other.status === 200 && otherBody.data.pages.length === 0 && unauthenticated.status === 401,
        'mock 账号隔离与非授权拒绝生效',
        { otherAccountPages: otherBody.data.pages.length, unauthenticated: unauthenticated.status }
    )
    evidence.finalPage = merged.page
    evidence.traffic = (await mock.inspect()).traffic
    await ui.screenshot('final')
    return { docKey, pressure: { light, heavy }, assertionCount: evidence.assertions.length }
}
