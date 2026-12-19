import { createServer as createNetServer } from 'node:net'
import { spawn } from 'node:child_process'
import { createRequire } from 'node:module'
import { stat, writeFile, mkdir } from 'node:fs/promises'
import { join, resolve, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build as viteBuild } from 'vite'
import { Cdp } from './ink-ui/cdp.mjs'
import { startInkMock } from './ink-production/mock-server.mjs'
import { runProductionScenario } from './ink-production/scenario.mjs'
import { startProductionAssets } from './ink-production/static-server.mjs'

const desktop = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const require = createRequire(import.meta.url)
const started = new Date()
const stamp = started.toISOString().replace(/[:.]/g, '-')
const defaultRoot = join(process.env.LOCALAPPDATA || desktop, 'DeepSeekHarness', 'test-results')
const output = resolve(
    process.env.INK_PRODUCTION_OUTPUT || join(defaultRoot, `ink-production-${stamp}-${process.pid}`)
)
await mkdir(output, { recursive: true })
await mkdir(join(output, 'electron-profile'), { recursive: true })
const toolTemp = join(desktop, '.verification', 'ink-production', `${stamp}-${process.pid}`)
await mkdir(toolTemp, { recursive: true })
process.env.TEMP = toolTemp
process.env.TMP = toolTemp
const evidence = {
    status: 'running',
    startedAt: started.toISOString(),
    output,
    mode: 'local-compiled-production-main-editor-and-real-engine-with-http-mock',
    productionServersTouched: false,
    compiledProductionBundle: false,
    limitation: '本机模拟输入验证真实事件链，不声称真实硬件压感或多设备实测。',
    realHardwarePressureVerified: false,
    assertions: [],
    screenshots: [],
    logs: []
}
let mock, assets, electron, electronExit, cdp
const paths = (...parts) => join(desktop, ...parts)

function save() {
    return writeFile(join(output, 'summary.json'), JSON.stringify(evidence, null, 2))
}
function note(step, detail = {}) {
    evidence.logs.push({ step, at: new Date().toISOString(), detail })
    console.log(`INK_PRODUCTION ${step} ${JSON.stringify(detail)}`)
}
async function port() {
    const probe = createNetServer()
    probe.unref()
    return new Promise((resolve, reject) => {
        probe.once('error', reject)
        probe.listen(0, '127.0.0.1', () => {
            const assigned = probe.address().port
            probe.close((error) => (error ? reject(error) : resolve(assigned)))
        })
    })
}
async function stop() {
    if (cdp && !cdp.closed) {
        try {
            await cdp.send('Browser.close', {}, 5000)
        } catch {
            /* CDP 已断开时交给进程退出和 taskkill 兜底。 */
        }
    }
    if (electron) {
        const result = await Promise.race([
            electronExit,
            new Promise((resolve) => setTimeout(() => resolve(null), 7000))
        ])
        if (!result && electron.exitCode === null) {
            const killer = spawn('taskkill', ['/pid', String(electron.pid), '/t', '/f'], {
                stdio: 'ignore',
                windowsHide: true
            })
            await new Promise((resolve) => killer.once('exit', resolve))
        }
    }
    cdp?.close()
    if (assets) await assets.close()
    if (mock) {
        await mock.saveEvidence()
        await mock.close()
    }
}

try {
    mock = await startInkMock({ pdfPath: paths('tests/ink-ui/ink-smoke.pdf'), output })
    process.env.VITE_APP_TARGET_URL = mock.url
    process.env.VITE_APP_BASE_API = mock.url
    process.env.VITE_APP_ENV = 'production'
    process.env.VITE_AUTH_ENTRY_MODE = 'client'
    await viteBuild({
        configFile: paths('tests/ink-production/vite.config.mjs'),
        mode: 'production',
        logLevel: 'info'
    })
    evidence.compiledProductionBundle = true
    evidence.bundle = paths('out/production-mock/index.html')
    assets = await startProductionAssets(paths('out/production-mock'), await port())
    note('production-assets-and-mock-listening', { assets: assets.url, backend: mock.url })

    const electronPath =
        process.env.INK_PRODUCTION_ELECTRON_PATH || process.env.ELECTRON_OVERRIDE_DIST_PATH
    const executable = electronPath || require('electron')
    await stat(executable)
    const debugPort = await port()
    const env = { ...process.env, INK_PRODUCTION_URL: assets.url, INK_PRODUCTION_OUTPUT: output }
    delete env.ELECTRON_RUN_AS_NODE
    electron = spawn(
        executable,
        [
            paths('tests/ink-production/electron-main.cjs'),
            `--remote-debugging-port=${debugPort}`,
            '--remote-allow-origins=*',
            '--no-sandbox',
            `--user-data-dir=${join(output, 'electron-profile')}`
        ],
        { cwd: desktop, env, stdio: 'inherit', windowsHide: false }
    )
    electronExit = new Promise((resolve) => {
        electron.once('error', (error) => resolve({ error: error.message }))
        electron.once('exit', (code, signal) => resolve({ code, signal }))
    })
    const target = await Cdp.attach(debugPort, assets.url)
    cdp = target.client
    evidence.target = target.target
    evidence.electronRuntime = await cdp.evaluate('navigator.userAgent')
    const result = await runProductionScenario(cdp, mock, output, evidence)
    evidence.result = result
    if (evidence.assertions.some((assertion) => !assertion.passed))
        throw new Error('mock assertion failures')
    const exceptions = cdp.events.filter((event) => event.method === 'Runtime.exceptionThrown')
    if (exceptions.length)
        throw new Error(`renderer emitted ${exceptions.length} uncaught exceptions`)
    evidence.status = 'passed'
} catch (error) {
    evidence.status = 'failed'
    evidence.error = { message: error.message, stack: error.stack }
    evidence.rendererEvents = cdp?.events.slice(-160) || []
    console.error(error)
    if (cdp && !cdp.closed) {
        try {
            evidence.failureUiState =
                await cdp.evaluate(`({ status: document.querySelector('.ink-status')?.textContent,
                banner: document.querySelector('.ink-banner')?.textContent,
                scrollTop: document.querySelector('.ink-scroll')?.scrollTop,
                scrollHeight: document.querySelector('.ink-scroll')?.scrollHeight,
                pageRects: [...document.querySelectorAll('.ink-page')].map(page => ({
                    page: page.dataset.page, rect: page.getBoundingClientRect().toJSON() })),
                paths: [...document.querySelectorAll('.ink-page')].map(page => ({
                    page: page.dataset.page, count: page.querySelectorAll('.ink-layer > path').length })),
                buttons: [...document.querySelectorAll('.ink-toolbar button')].filter(button => /撤销|重做/.test(button.title))
                    .map(button => ({ title: button.title, disabled: button.disabled })),
                events: window.__inkProduction?.inputEvents().slice(-16) || [] })`)
            const shot = await cdp.send('Page.captureScreenshot', {
                format: 'png',
                captureBeyondViewport: false
            })
            const path = join(output, 'failure.png')
            await writeFile(path, Buffer.from(shot.data, 'base64'))
            evidence.screenshots.push(path)
        } catch {
            /* 失败后仍优先保存服务端原始状态和 summary。 */
        }
    }
} finally {
    await stop()
    evidence.completedAt = new Date().toISOString()
    evidence.rendererEvents = cdp?.events.slice(-160) || evidence.rendererEvents
    await save()
    console.log(
        `INK_PRODUCTION_RESULT ${JSON.stringify({ status: evidence.status, output, assertions: evidence.assertions.length, error: evidence.error })}`
    )
    process.exitCode = evidence.status === 'passed' ? 0 : 1
}
