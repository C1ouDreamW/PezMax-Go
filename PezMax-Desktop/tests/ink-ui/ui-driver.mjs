import { writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import assert from 'node:assert/strict'

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const pointExpression = (selector) => `(() => {
    const element = ${selector}
    if (!element || element.disabled) return null
    element.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    const rect = element.getBoundingClientRect()
    const x = rect.left + rect.width / 2, y = rect.top + rect.height / 2
    const hit = document.elementFromPoint(x, y)
    if (!hit || !(hit === element || element.contains(hit))) return null
    return { x, y,
        width: rect.width, height: rect.height }
})()`
const buttonByTitle = (title) =>
    `[...document.querySelectorAll('button')].find((el) => el.title === ${JSON.stringify(title)})`
const buttonByText = (text) =>
    `[...document.querySelectorAll('.el-message-box__btns button')].find((el) => el.textContent.trim() === ${JSON.stringify(text)})`

export class UiDriver {
    constructor(cdp, output, evidence = {}) {
        this.cdp = cdp
        this.output = output
        this.assertions = evidence.assertions || []
        this.screenshots = evidence.screenshots || []
    }

    check(condition, name, details = {}) {
        assert.ok(condition, name)
        this.assertions.push({ name, passed: true, details, at: new Date().toISOString() })
        console.log(`PASS ${name} ${JSON.stringify(details)}`)
    }

    async waitFor(expression, name, timeoutMs = 10000) {
        const deadline = Date.now() + timeoutMs
        let lastValue
        while (Date.now() < deadline) {
            lastValue = await this.cdp.evaluate(expression)
            if (lastValue) return lastValue
            await pause(50)
        }
        throw new Error(`Timed out: ${name}; last=${JSON.stringify(lastValue)}`)
    }

    state() {
        return this.cdp.evaluate('window.__inkSmoke.state()')
    }

    async mouse(type, point, buttons = 0) {
        await this.cdp.send('Input.dispatchMouseEvent', {
            type,
            x: point.x,
            y: point.y,
            button: type === 'mouseMoved' ? 'none' : 'left',
            buttons,
            clickCount: type === 'mouseMoved' ? 0 : 1
        })
    }

    async clickPoint(point) {
        await this.mouse('mouseMoved', point)
        await this.mouse('mousePressed', point, 1)
        await this.mouse('mouseReleased', point, 0)
    }

    async clickButton(title) {
        const selector = buttonByTitle(title)
        const point = await this.waitFor(pointExpression(selector), `button ${title}`)
        await this.clickPoint(point)
    }

    async clickDialog(text) {
        const point = await this.waitFor(
            pointExpression(buttonByText(text)),
            `dialog button ${text}`
        )
        await this.clickPoint(point)
        // Element Plus 的退场动画会暂时保留遮罩；等实际退出，不把遮罩点击误判成应用不响应。
        await this.waitFor(
            `!document.querySelector('.el-message-box__btns')`,
            `dialog ${text} closed`
        )
    }

    async pageGeometry(pageNo = 1) {
        return this.cdp.evaluate(`(() => {
            const page = document.querySelector('.ink-page[data-page="${pageNo}"]')
            const svg = page?.querySelector('.ink-layer')
            if (!svg) return null
            const rect = svg.getBoundingClientRect()
            return { left: rect.left, top: rect.top, width: rect.width, height: rect.height,
                viewBox: svg.getAttribute('viewBox') }
        })()`)
    }

    async drawStroke(points, pageNo = 1) {
        await this.cdp.evaluate(`(() => {
            const scroller = document.querySelector('.ink-scroll')
            scroller.scrollTop = ${pageNo === 1 ? 0 : `document.querySelector('.ink-page[data-page="${pageNo}"]').offsetTop - 16`}
        })()`)
        await this.waitFor(
            `(() => {
            const svg = document.querySelector('.ink-page[data-page="${pageNo}"] .ink-layer')
            return svg?.getBoundingClientRect().width > 0
        })()`,
            `page ${pageNo} visible`
        )
        const rect = await this.pageGeometry(pageNo)
        const screen = points.map(([x, y]) => ({
            x: rect.left + rect.width * x,
            y: rect.top + rect.height * y
        }))
        await this.mouse('mouseMoved', screen[0])
        await this.mouse('mousePressed', screen[0], 1)
        for (const point of screen.slice(1, -1)) await this.mouse('mouseMoved', point, 1)
        await this.mouse('mouseReleased', screen.at(-1), 0)
        const inputEvents = await this.cdp.evaluate(
            '(window.__inkProduction || window.__inkSmoke).inputEvents().slice(-12)'
        )
        return { geometry: rect, screen, inputEvents }
    }

    async pathCount(pageNo = 1) {
        return this.cdp.evaluate(
            `document.querySelectorAll('.ink-page[data-page="${pageNo}"] .ink-layer > path').length`
        )
    }

    async screenshot(name) {
        const result = await this.cdp.send(
            'Page.captureScreenshot',
            {
                format: 'png',
                captureBeyondViewport: false
            },
            30000
        )
        const path = join(this.output, `${name}.png`)
        await writeFile(path, Buffer.from(result.data, 'base64'))
        this.screenshots.push(path)
        console.log(`SCREENSHOT ${path}`)
        return path
    }

    async resize(width, height) {
        await this.cdp.send('Emulation.setDeviceMetricsOverride', {
            width,
            height,
            deviceScaleFactor: 1,
            mobile: false
        })
        await this.waitFor(
            `innerWidth === ${width} && innerHeight === ${height}`,
            `viewport ${width}x${height}`
        )
        await this.waitFor(
            `document.querySelector('.ink-page')?.getBoundingClientRect().width > 0`,
            'resize layout'
        )
        return this.cdp.evaluate('({ width: innerWidth, height: innerHeight })')
    }

    async toolbarAudit() {
        return this.cdp.evaluate(`(async () => {
            const names = ['阅读：笔记只显示不接管输入', '书写：在页面上记笔记', '钢笔',
                '荧光笔', '橡皮：整笔擦除（手写笔笔尾同效）', '撤销 (Ctrl+Z)', '重做 (Ctrl+Y)',
                '清空当前页笔记', '缩小', '适应宽度', '放大', '更多', '回到原预览']
            const toolbar = document.querySelector('.ink-toolbar')
            const results = []
            for (const title of names) {
                const element = [...toolbar.querySelectorAll('button')].find((el) => el.title === title)
                if (!element) return { missing: title, results }
                element.scrollIntoView({ block: 'nearest', inline: 'nearest' })
                await new Promise(requestAnimationFrame)
                const rect = element.getBoundingClientRect()
                const shell = toolbar.getBoundingClientRect()
                const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)
                results.push({ title, width: rect.width, height: rect.height,
                    inToolbar: rect.top >= shell.top - 1 && rect.bottom <= shell.bottom + 1 &&
                        rect.left >= shell.left - 1 && rect.right <= shell.right + 1,
                    hit: Boolean(hit && (element === hit || element.contains(hit))) })
            }
            const extras = []
            const controls = [...toolbar.querySelectorAll('.ink-swatch, .ink-width')]
            for (const [index, element] of controls.entries()) {
                element.scrollIntoView({ block: 'nearest', inline: 'nearest' })
                await new Promise(requestAnimationFrame)
                const rect = element.getBoundingClientRect()
                const shell = toolbar.getBoundingClientRect()
                const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)
                extras.push({ title: element.title || ('range-' + index), width: rect.width, height: rect.height,
                    inToolbar: rect.top >= shell.top - 1 && rect.bottom <= shell.bottom + 1 &&
                        rect.left >= shell.left - 1 && rect.right <= shell.right + 1,
                    hit: Boolean(hit && (element === hit || element.contains(hit))) })
            }
            document.querySelector('[title="回到原预览"]').scrollIntoView({ block: 'nearest' })
            await new Promise(requestAnimationFrame)
            return { results, extras }
        })()`)
    }
}
