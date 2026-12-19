import { spawn } from 'node:child_process'
import { createRequire } from 'node:module'
import { createServer } from 'vite'
import { mkdir, stat, writeFile } from 'node:fs/promises'
import { createServer as createNetServer } from 'node:net'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { Cdp } from './ink-ui/cdp.mjs'
import { runInkSmoke } from './ink-ui/scenario.mjs'

const require = createRequire(import.meta.url)
const desktop = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const fromDesktop = (path) => resolve(desktop, path)
const startedAt = new Date()
const stamp = startedAt.toISOString().replace(/[:.]/g, '-')
const resultRoot = join(process.env.LOCALAPPDATA || desktop, 'DeepSeekHarness', 'test-results')
const output = resolve(
    process.env.INK_SMOKE_OUTPUT || join(resultRoot, `ink-ui-${stamp}-${process.pid}`)
)
await mkdir(output, { recursive: true })
const toolTemp = join(output, 'tool-temp')
await mkdir(toolTemp, { recursive: true })
await mkdir(join(output, 'electron-profile'), { recursive: true })
process.env.TEMP = toolTemp
process.env.TMP = toolTemp
const summary = {
    status: 'running',
    startedAt: startedAt.toISOString(),
    output,
    cwd: desktop,
    node: process.version,
    electronPackage: require('../node_modules/electron/package.json').version,
    assertions: [],
    screenshots: [],
    logs: [],
    rendererEvents: [],
    cleanup: {}
}
let server
let electron
let cdp
let electronExit
let cleanupPromise

function log(step, details = {}) {
    const entry = { at: new Date().toISOString(), step, details }
    summary.logs.push(entry)
    console.log(`INK_UI ${step} ${JSON.stringify(details)}`)
}
async function persist() {
    await writeFile(join(output, 'summary.json'), JSON.stringify(summary, null, 2))
}
function freePort() {
    return new Promise((resolvePort, reject) => {
        const socket = createNetServer()
        socket.unref()
        socket.on('error', reject)
        socket.listen(0, '127.0.0.1', () => {
            const { port } = socket.address()
            socket.close((error) => (error ? reject(error) : resolvePort(port)))
        })
    })
}
async function electronPath() {
    const explicit = process.env.INK_SMOKE_ELECTRON_PATH
    const path = explicit ? resolve(explicit) : require('electron')
    await stat(path)
    return path
}
function launchElectron(executable, debugPort, url) {
    const env = { ...process.env, INK_SMOKE_OUTPUT: output, INK_SMOKE_URL: url }
    // Harness shell 常设此变量；测试进程必须启动真正 Electron 而非 Node 模式。
    delete env.ELECTRON_RUN_AS_NODE
    const child = spawn(
        executable,
        [
            fromDesktop('tests/ink-ui/electron-main.cjs'),
            `--remote-debugging-port=${debugPort}`,
            '--remote-allow-origins=*',
            '--no-sandbox',
            `--user-data-dir=${join(output, 'electron-profile')}`
        ],
        { cwd: desktop, env, stdio: 'inherit', windowsHide: false }
    )
    electronExit = new Promise((resolveExit) => {
        child.once('error', (error) => resolveExit({ error: error.message }))
        child.once('exit', (code, signal) => resolveExit({ code, signal }))
    })
    log('electron-spawned', { pid: child.pid, executable, stdio: 'inherit' })
    return child
}
async function stopElectron() {
    if (!electron) return
    if (cdp && !cdp.closed) {
        try {
            await cdp.send('Browser.close', {}, 5000)
        } catch (error) {
            log('electron-browser-close', { message: error.message })
        }
    }
    const exit = await Promise.race([
        electronExit,
        new Promise((resolveWait) => setTimeout(() => resolveWait(null), 7000))
    ])
    if (!exit && electron.exitCode === null && electron.signalCode === null) {
        const killer = spawn('taskkill', ['/pid', String(electron.pid), '/t', '/f'], {
            stdio: 'ignore',
            windowsHide: true
        })
        await new Promise((resolveKill) => killer.once('exit', resolveKill))
        await Promise.race([
            electronExit,
            new Promise((resolveWait) => setTimeout(resolveWait, 3000))
        ])
        summary.cleanup.forcedTaskkill = true
    }
    summary.cleanup.electronExit = await Promise.race([
        electronExit,
        new Promise((resolveWait) => setTimeout(() => resolveWait({ unknown: true }), 3000))
    ])
}
async function cleanup() {
    if (cleanupPromise) return cleanupPromise
    cleanupPromise = (async () => {
        await stopElectron()
        cdp?.close()
        if (server) await server.close()
        summary.cleanup.viteClosed = !server?.httpServer?.listening
        summary.cleanup.completedAt = new Date().toISOString()
        log('cleanup-complete', summary.cleanup)
        await persist()
    })()
    return cleanupPromise
}
for (const signal of ['SIGINT', 'SIGTERM']) {
    process.once(signal, async () => {
        await cleanup()
        process.exit(signal === 'SIGINT' ? 130 : 143)
    })
}

try {
    const executable = await electronPath()
    const vitePort = await freePort()
    server = await createServer({
        configFile: fromDesktop('tests/ink-ui/vite.config.mjs'),
        server: { host: '127.0.0.1', port: vitePort, strictPort: true },
        logLevel: 'info'
    })
    await server.listen()
    const url = server.resolvedUrls.local[0]
    log('vite-listening', { url })

    const debugPort = await freePort()
    electron = launchElectron(executable, debugPort, url)
    const attached = await Cdp.attach(debugPort, url)
    cdp = attached.client
    summary.target = attached.target
    const userAgent = await cdp.evaluate('navigator.userAgent')
    summary.electronRuntime = {
        userAgent,
        electron: userAgent.match(/Electron\/([\d.]+)/)?.[1] || ''
    }
    log('cdp-attached', summary.electronRuntime)

    const result = await runInkSmoke(cdp, output, summary)
    summary.finalState = result.finalState
    summary.rendererEvents = cdp.events.slice(-250)
    const failedAssertions = summary.assertions.filter((assertion) => !assertion.passed)
    if (failedAssertions.length) {
        throw new Error(
            `${failedAssertions.length} assertion(s) failed: ${failedAssertions.map((item) => item.name).join('; ')}`
        )
    }
    const exceptions = cdp.events.filter((event) => event.method === 'Runtime.exceptionThrown')
    if (exceptions.length)
        throw new Error(`Renderer emitted ${exceptions.length} uncaught exception(s)`)
    summary.status = 'passed'
} catch (error) {
    summary.status = 'failed'
    summary.error = { message: error.message, stack: error.stack }
    if (cdp && !cdp.closed) {
        try {
            summary.failureUiState = await cdp.evaluate(`({
                status: document.querySelector('.ink-status')?.textContent,
                banner: document.querySelector('.ink-banner')?.textContent,
                controls: [...document.querySelectorAll('.ink-toolbar button')].map(button => ({
                    title: button.title, className: button.className, disabled: button.disabled })),
                layers: [...document.querySelectorAll('.ink-layer')].map(layer => layer.getAttribute('class')),
                events: window.__inkSmoke?.inputEvents().slice(-20),
                backend: window.__inkSmoke?.state() })`)
            const shot = await cdp.send('Page.captureScreenshot', {
                format: 'png',
                captureBeyondViewport: false
            })
            const failurePath = join(output, 'failure.png')
            await writeFile(failurePath, Buffer.from(shot.data, 'base64'))
            summary.screenshots.push(failurePath)
        } catch (shotError) {
            summary.failureScreenshotError = shotError.message
        }
    }
    console.error(error)
} finally {
    summary.rendererEvents = cdp?.events.slice(-250) || summary.rendererEvents
    await cleanup()
    summary.completedAt = new Date().toISOString()
    await persist()
    console.log(`INK_UI_RESULT ${JSON.stringify(summary)}`)
    process.exitCode = summary.status === 'passed' ? 0 : 1
}
