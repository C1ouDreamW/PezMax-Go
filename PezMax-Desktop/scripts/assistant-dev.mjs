#!/usr/bin/env node
// Offline contract checker and local Desktop dev launcher for the study DLC.
// It never starts the Go backend, DSH worker, containers or a model provider;
// `dev` only delegates to the existing electron-vite Desktop dev entry.
import { spawn } from 'node:child_process'
import { existsSync, readFileSync, statSync } from 'node:fs'
import { homedir } from 'node:os'
import {
    basename,
    delimiter,
    dirname,
    isAbsolute,
    join,
    relative,
    resolve,
    sep
} from 'node:path'
import { fileURLToPath } from 'node:url'

export const PINNED_DSH_VERSION = '0.3.0-rc.4'
export const KNOWN_DSH_PACKAGES = ['@deepseek-ai/dsh', '@deepseek-ai/dsh-desktop-host']
export const BUNDLE_PACKAGE = '@pezmax/dsh-study'
export const MASTER_KEY_ENV = 'PEZMAX_ASSISTANT_MASTER_KEY'
export const LEGACY_MASTER_KEY_ENV = 'PESMAX_ASSISTANT_MASTER_KEY'

const SCRIPT_PATH = fileURLToPath(import.meta.url)
const DESKTOP_ROOT = resolve(dirname(SCRIPT_PATH), '..')
const REPO_ROOT = resolve(DESKTOP_ROOT, '..')
const KADMIN_ROOT = join(REPO_ROOT, 'k_admin')

export function parseEnvFile(text) {
    const result = {}
    for (const rawLine of String(text ?? '').split(/\r?\n/)) {
        const line = rawLine.trim()
        if (!line || line.startsWith('#')) continue
        const match = line.match(/^([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$/)
        if (!match) continue
        let value = match[2].trim()
        if (
            (value.startsWith("'") && value.endsWith("'")) ||
            (value.startsWith('"') && value.endsWith('"'))
        ) {
            value = value.slice(1, -1)
        }
        result[match[1]] = value
    }
    return result
}

export function parseBoolean(value) {
    // Matches the Go services: only an explicit case-insensitive "true" enables.
    return String(value ?? '').trim().toLowerCase() === 'true'
}

function isSameOrInside(parent, child) {
    const rel = relative(resolve(parent), resolve(child))
    return rel === '' || (rel !== '..' && !rel.startsWith(`..${sep}`) && !isAbsolute(rel))
}

function samePath(a, b) {
    return resolve(a).toLowerCase() === resolve(b).toLowerCase()
}

function isFile(path) {
    try {
        return statSync(path).isFile()
    } catch {
        return false
    }
}

function isDirectory(path) {
    try {
        return statSync(path).isDirectory()
    } catch {
        return false
    }
}

function homeFromEnv(env) {
    return String(env.USERPROFILE || env.HOME || homedir()).trim()
}

function overlapsExistingProfile(target, env) {
    const candidates = []
    for (const key of ['DSH_HOME', 'DSH_PROFILE_DIR']) {
        const value = String(env[key] ?? '').trim()
        if (value) candidates.push(resolve(value))
    }
    const home = homeFromEnv(env)
    if (home) candidates.push(resolve(home, '.dsh'))
    const candidateResolved = resolve(target)
    return candidates.some(
        candidate =>
            isSameOrInside(candidate, candidateResolved) ||
            isSameOrInside(candidateResolved, candidate)
    )
}

function privatePathError(label, target, env) {
    const normalized = resolve(target)
    const segments = normalized
        .split(/[\\/]+/)
        .filter(Boolean)
        .map(segment => segment.toLowerCase())
    if (segments.includes('.dsh')) {
        return `${label} must not point into an existing DSH profile (.dsh)`
    }
    if (basename(normalized).toLowerCase() === 'auth.json') {
        return `${label} must not point to auth.json`
    }
    if (overlapsExistingProfile(normalized, env)) {
        return `${label} must not overlap existing DSH_HOME/DSH_PROFILE_DIR or ~/.dsh`
    }
    return ''
}

function resolveConfiguredPath(value, backendCwd) {
    return isAbsolute(value) ? resolve(value) : resolve(backendCwd, value)
}

function findExecutableOnPath(command, env) {
    const pathValue = String(env.PATH ?? env.Path ?? '')
    const names = process.platform === 'win32' ? [`${command}.exe`, command] : [command]
    for (const directory of pathValue.split(delimiter)) {
        if (!directory) continue
        for (const name of names) {
            const candidate = resolve(directory, name)
            if (isFile(candidate)) return candidate
        }
    }
    return ''
}

function pushNote(report, code, message) {
    report.notes.push({ code, message })
}

function pushWarning(report, code, message) {
    report.warnings.push({ code, message })
}

function pushError(report, code, message) {
    report.errors.push({ code, message })
}

function isLoopbackHostname(hostname) {
    const host = String(hostname || '').toLowerCase().replace(/^\[|\]$/g, '')
    if (host === 'localhost' || host.endsWith('.localhost')) return true
    if (host === '::1') return true
    const parts = host.split('.')
    return (
        parts.length === 4 &&
        parts[0] === '127' &&
        parts.every(part => /^\d{1,3}$/.test(part) && Number(part) <= 255)
    )
}

function checkAssistantApiUrl(report, value) {
    const raw = String(value ?? '').trim()
    if (!raw) return
    const reject = message => pushError(report, 'front-assistant-url', `VITE_ASSISTANT_API_URL ${message}`)
    if (raw.length > 2048) {
        reject('must be at most 2048 characters')
        return
    }
    if (/[\u0000-\u001f\u007f\s\\]/.test(raw)) {
        reject('must not contain whitespace, control characters or backslashes')
        return
    }
    if (raw.startsWith('/')) {
        if (
            raw.startsWith('//') ||
            raw.split('/').some(segment => segment === '.' || segment === '..') ||
            /[?#]/.test(raw)
        ) {
            reject('relative paths must stay on this site without dot segments, query or hash')
            return
        }
        try {
            const parsed = new URL(raw, 'https://assistant.invalid')
            if (
                parsed.origin !== 'https://assistant.invalid' ||
                parsed.username ||
                parsed.password ||
                parsed.search ||
                parsed.hash
            ) {
                reject('relative paths must stay on this site without credentials, query or hash')
            }
        } catch {
            reject('is not a valid site-relative path')
        }
        return
    }
    let parsed
    try {
        parsed = new URL(raw)
    } catch {
        reject('must be a site-relative path or an absolute URL')
        return
    }
    if (parsed.username || parsed.password || parsed.search || parsed.hash) {
        reject('must not embed credentials, query or hash')
        return
    }
    if (parsed.protocol === 'https:') return
    // The development env file is the explicit dev exception; only loopback
    // HTTP fixtures are accepted, never an external plaintext endpoint.
    if (parsed.protocol === 'http:' && isLoopbackHostname(parsed.hostname)) return
    reject('must use HTTPS (loopback HTTP is allowed only for local dev fixtures)')
}

function checkMasterKey(report, env) {
    const canonical = String(env[MASTER_KEY_ENV] ?? '').trim()
    const legacy = String(env[LEGACY_MASTER_KEY_ENV] ?? '').trim()
    if (!canonical && !legacy) {
        report.masterKeyState = 'missing'
        pushWarning(
            report,
            'master-key-optional',
            `${MASTER_KEY_ENV} (or legacy ${LEGACY_MASTER_KEY_ENV}) is not set; remember=true encrypted model-key storage is unavailable, in-memory keys remain possible`
        )
        return
    }
    if (canonical && legacy && canonical !== legacy) {
        report.masterKeyState = 'invalid'
        pushError(report, 'master-key-conflict', 'Both master-key names are set with different values; refuse to guess which key decrypts existing settings. Values are not printed')
        return
    }
    const trimmed = canonical || legacy
    if (!/^[0-9a-fA-F]{64}$/.test(trimmed)) {
        report.masterKeyState = 'invalid'
        pushError(
            report,
            'master-key',
            `${canonical ? MASTER_KEY_ENV : LEGACY_MASTER_KEY_ENV} must be exactly 64 hexadecimal characters; the value is not printed`
        )
        return
    }
    if (!canonical && legacy) {
        pushNote(report, 'master-key-legacy', `Accepted legacy ${LEGACY_MASTER_KEY_ENV}; prefer ${MASTER_KEY_ENV} for new deployments. Both names unset or equal are compatible.`)
    }
    report.masterKeyState = 'valid'
}

function checkNode(report, env) {
    const raw = String(env.KADMIN_DSH_NODE ?? '').trim()
    let nodePath = ''
    if (raw) {
        if (!isAbsolute(raw)) {
            pushError(report, 'node-absolute', 'KADMIN_DSH_NODE must be an absolute path')
            return ''
        }
        nodePath = resolve(raw)
        const privacy = privatePathError('KADMIN_DSH_NODE', nodePath, env)
        if (privacy) {
            pushError(report, 'private-path', privacy)
            return ''
        }
        if (!isFile(nodePath)) {
            pushError(
                report,
                'node-exists',
                'KADMIN_DSH_NODE does not point to an existing executable file; the backend does not bundle Node'
            )
            return ''
        }
    } else {
        nodePath = findExecutableOnPath('node', env)
        if (!nodePath) {
            pushError(
                report,
                'node-required',
                'the backend does not bundle Node; set KADMIN_DSH_NODE to an absolute node or Electron executable path, or place node on PATH'
            )
            return ''
        }
        pushNote(
            report,
            'node-from-path',
            'KADMIN_DSH_NODE is unset; resolved node from PATH (the backend does not bundle Node)'
        )
    }
    report.nodeMode = /(?:electron|deepseek[ -]?harness)/i.test(basename(nodePath))
        ? 'electron-run-as-node'
        : 'node'
    pushNote(
        report,
        'node-runtime',
        'KADMIN_DSH_NODE accepts Node or Electron executables; the worker sets ELECTRON_RUN_AS_NODE=1 and never reads an existing user profile'
    )
    return nodePath
}

function checkCli(report, env) {
    const raw = String(env.KADMIN_DSH_CLI ?? '').trim()
    if (!raw) {
        pushError(
            report,
            'cli-required',
            'KADMIN_DSH_CLI is required when KADMIN_ASSISTANT_ENABLED=true; the backend does not bundle a DSH CLI'
        )
        return
    }
    if (!isAbsolute(raw)) {
        pushError(report, 'cli-absolute', 'KADMIN_DSH_CLI must be an absolute path')
        return
    }
    const cliPath = resolve(raw)
    const privacy = privatePathError('KADMIN_DSH_CLI', cliPath, env)
    if (privacy) {
        pushError(report, 'private-path', privacy)
        return
    }
    // Node on PATH cannot read Electron's ASAR virtual filesystem. An ASAR CLI
    // can only be accepted for an explicitly configured Electron executable;
    // the backend's runtime version check validates the manifest in that host.
    if (/[\\/]app\.asar[\\/]/i.test(cliPath)) {
        if (report.nodeMode !== 'electron-run-as-node') {
            pushError(report, 'cli-electron-runtime', 'An ASAR CLI path requires KADMIN_DSH_NODE to point to an Electron executable (ordinary Node cannot read app.asar)')
            return
        }
        report.cliState = 'electron-asar'
        pushNote(report, 'cli-electron-asar', 'Accepted an Electron ASAR CLI without pretending Node can stat it; the backend must validate its pinned manifest through Electron run-as-node')
        return
    }
    if (!isFile(cliPath)) {
        pushError(report, 'cli-exists', 'KADMIN_DSH_CLI does not point to an existing CLI entry file')
        return
    }
    const manifestPath = join(dirname(cliPath), '..', 'package.json')
    let manifest
    try {
        manifest = JSON.parse(readFileSync(manifestPath, 'utf8'))
    } catch {
        report.cliState = 'invalid'
        pushError(
            report,
            'cli-manifest',
            `KADMIN_DSH_CLI manifest is missing or unreadable; expected ${KNOWN_DSH_PACKAGES.join(' or ')} ${PINNED_DSH_VERSION}`
        )
        return
    }
    if (
        !manifest ||
        !KNOWN_DSH_PACKAGES.includes(manifest.name) ||
        manifest.version !== PINNED_DSH_VERSION
    ) {
        report.cliState = 'invalid'
        pushError(
            report,
            'cli-version',
            `KADMIN_DSH_CLI must be ${KNOWN_DSH_PACKAGES.join(' or ')} at the pinned version ${PINNED_DSH_VERSION}; npm install is not accepted as version proof`
        )
        return
    }
    report.cliState = 'pinned'
    pushNote(
        report,
        'cli-pinned',
        `KADMIN_DSH_CLI manifest matches ${manifest.name} ${PINNED_DSH_VERSION}`
    )
}

function checkBundle(report, env, repoRoot, backendCwd) {
    const raw = String(env.KADMIN_ASSISTANT_BUNDLE_DIR || '').trim()
    const bundlePath = raw
        ? resolveConfiguredPath(raw, backendCwd)
        : join(repoRoot, 'PezMax-Agent', 'dsh')
    const privacy = privatePathError('KADMIN_ASSISTANT_BUNDLE_DIR', bundlePath, env)
    if (privacy) {
        pushError(report, 'private-path', privacy)
        return
    }
    if (!isDirectory(bundlePath)) {
        report.bundleState = 'invalid'
        pushError(
            report,
            'bundle-exists',
            'KADMIN_ASSISTANT_BUNDLE_DIR does not point to an existing study bundle directory'
        )
        return
    }
    const manifestPath = join(bundlePath, 'package.json')
    let manifest
    try {
        manifest = JSON.parse(readFileSync(manifestPath, 'utf8'))
    } catch {
        report.bundleState = 'invalid'
        pushError(
            report,
            'bundle-manifest',
            `KADMIN_ASSISTANT_BUNDLE_DIR must contain a ${BUNDLE_PACKAGE} package manifest`
        )
        return
    }
    if (!manifest || manifest.name !== BUNDLE_PACKAGE || !manifest.version) {
        report.bundleState = 'invalid'
        pushError(
            report,
            'bundle-manifest',
            `KADMIN_ASSISTANT_BUNDLE_DIR manifest must be ${BUNDLE_PACKAGE} with a version`
        )
        return
    }
    const required = ['cordis.patch.yml', 'src', 'skills/subject-manager/SKILL.md']
    if (required.some(entry => !existsSync(join(bundlePath, entry)))) {
        report.bundleState = 'invalid'
        pushError(
            report,
            'bundle-files',
            'KADMIN_ASSISTANT_BUNDLE_DIR is missing required study bundle files (cordis.patch.yml, src, skills/subject-manager/SKILL.md)'
        )
        return
    }
    report.bundleState = 'ok'
    pushNote(
        report,
        'bundle-ok',
        `KADMIN_ASSISTANT_BUNDLE_DIR matches ${BUNDLE_PACKAGE} ${manifest.version}; provision copies only reviewed files into isolated conversation storage`
    )
}

function checkCatalog(report, env) {
    const raw = String(env.KADMIN_DATUM_BASE_URL || '').trim()
    const catalog = raw || 'http://127.0.0.1:9033'
    let parsed
    try {
        parsed = new URL(catalog)
    } catch {
        pushError(
            report,
            'catalog-url',
            'KADMIN_DATUM_BASE_URL must be an absolute http(s) URL without credentials, query or fragment'
        )
        return
    }
    if (!['http:', 'https:'].includes(parsed.protocol)) {
        pushError(report, 'catalog-url', 'KADMIN_DATUM_BASE_URL must use http or https')
        return
    }
    if (parsed.username || parsed.password) {
        pushError(report, 'catalog-url', 'KADMIN_DATUM_BASE_URL must not embed credentials')
        return
    }
    if (parsed.search || parsed.hash) {
        pushError(
            report,
            'catalog-url',
            'KADMIN_DATUM_BASE_URL must not contain a query string or fragment'
        )
        return
    }
    const host = parsed.hostname.toLowerCase().replace(/^\[|\]$/g, '')
    const loopback =
        host === 'localhost' ||
        host.endsWith('.localhost') ||
        host === '::1' ||
        host.startsWith('127.')
    if (parsed.protocol === 'http:' && !loopback) {
        pushError(
            report,
            'catalog-tls',
            'remote KADMIN_DATUM_BASE_URL must use HTTPS; plain http is only accepted for loopback local fixtures'
        )
        return
    }
    pushNote(
        report,
        'catalog-ok',
        raw
            ? 'KADMIN_DATUM_BASE_URL accepted (remote requires HTTPS; loopback http is local-only)'
            : 'KADMIN_DATUM_BASE_URL is unset; default http://127.0.0.1:9033 (loopback local catalog)'
    )
}

function checkStorage(report, env, repoRoot, backendCwd) {
    const raw = String(env.KADMIN_ASSISTANT_STORAGE || '').trim()
    const storagePath = raw
        ? resolveConfiguredPath(raw, backendCwd)
        : join(backendCwd, 'data', 'assistant')
    if (!isSameOrInside(repoRoot, storagePath)) {
        report.storageState = 'invalid'
        pushError(
            report,
            'storage-confined',
            'KADMIN_ASSISTANT_STORAGE must be a dedicated directory inside the workspace; do not use paths outside the repository'
        )
        return
    }
    const forbidden = [
        repoRoot,
        backendCwd,
        join(repoRoot, 'PezMax-Agent'),
        join(repoRoot, 'PezMax-Desktop'),
        join(backendCwd, 'data')
    ].map(path => resolve(path))
    if (forbidden.some(path => samePath(path, storagePath))) {
        report.storageState = 'invalid'
        pushError(
            report,
            'storage-dedicated',
            'KADMIN_ASSISTANT_STORAGE must be a dedicated subdirectory, not the workspace, project or data root'
        )
        return
    }
    const privacy = privatePathError('KADMIN_ASSISTANT_STORAGE', storagePath, env)
    if (privacy) {
        report.storageState = 'invalid'
        pushError(report, 'private-path', privacy)
        return
    }
    if (existsSync(storagePath) && !isDirectory(storagePath)) {
        report.storageState = 'invalid'
        pushError(
            report,
            'storage-directory',
            'KADMIN_ASSISTANT_STORAGE exists but is not a directory'
        )
        return
    }
    report.storageState = 'isolated'
    pushNote(
        report,
        'storage-isolated',
        'KADMIN_ASSISTANT_STORAGE is workspace-local and separate from DSH_HOME/auth; each owner/conversation gets a private DSH_HOME under it'
    )
}

function checkLoopback(report, env) {
    const allow = parseBoolean(env.KADMIN_ASSISTANT_ALLOW_LOOPBACK)
    report.allowLoopback = allow
    pushNote(
        report,
        'loopback-boundary',
        allow
            ? 'KADMIN_ASSISTANT_ALLOW_LOOPBACK=true: loopback model URLs are allowed only for local fixtures; remote model URLs still require HTTPS and certificates'
            : 'KADMIN_ASSISTANT_ALLOW_LOOPBACK=false (default): loopback/private model URLs are rejected; remote model URLs require HTTPS'
    )
}

export function validateAssistantDeployment(env = process.env, options = {}) {
    const repoRoot = resolve(options.repoRoot || REPO_ROOT)
    const backendCwd = resolve(
        options.kAdminRoot || (options.repoRoot ? join(repoRoot, 'k_admin') : KADMIN_ROOT)
    )
    const enabled = parseBoolean(env.KADMIN_ASSISTANT_ENABLED)
    const report = {
        enabled,
        errors: [],
        warnings: [],
        notes: [],
        nodeMode: 'none',
        cliState: 'missing',
        bundleState: 'missing',
        storageState: 'missing',
        masterKeyState: 'missing',
        allowLoopback: false
    }
    if (!enabled) {
        pushNote(
            report,
            'default-off',
            'KADMIN_ASSISTANT_ENABLED is not true (default OFF); no DSH CLI, runtime worker, model provider or storage is started'
        )
        return report
    }
    checkMasterKey(report, env)
    checkNode(report, env)
    checkCli(report, env)
    checkBundle(report, env, repoRoot, backendCwd)
    checkCatalog(report, env)
    checkStorage(report, env, repoRoot, backendCwd)
    checkLoopback(report, env)
    return report
}

export function validateDesktopDevelopment(options = {}) {
    const desktopRoot = resolve(options.desktopRoot || DESKTOP_ROOT)
    const file = join(desktopRoot, '.env.development')
    const report = { errors: [], warnings: [], notes: [] }
    let text = options.envFileText
    if (text === undefined) {
        try {
            text = readFileSync(file, 'utf8')
        } catch {
            pushError(
                report,
                'dev-env-file',
                'PezMax-Desktop/.env.development is missing or unreadable; set VITE_ASSISTANT_DLC=true explicitly for DLC dev'
            )
            return report
        }
    }
    const vars = parseEnvFile(text)
    if (vars.VITE_ASSISTANT_DLC !== 'true') {
        pushError(
            report,
            'dlc-dev-flag',
            'PezMax-Desktop/.env.development must explicitly set VITE_ASSISTANT_DLC=true for the DLC dev entry'
        )
    }
    for (const key of Object.keys(vars)) {
        if (
            /^(KADMIN_|DSH_|PESMAX_|PEZMAX_MODEL_)/i.test(key) ||
            /(API_KEY|TOKEN|SECRET|PASSWORD|MASTER_KEY)$/i.test(key)
        ) {
            pushError(
                report,
                'front-secret',
                `PezMax-Desktop/.env.development must not contain backend/runtime or secret variable ${key}`
            )
        }
    }
    checkAssistantApiUrl(report, vars.VITE_ASSISTANT_API_URL)
    if (!vars.VITE_APP_TARGET_URL && !vars.VITE_APP_BASE_API) {
        pushWarning(
            report,
            'backend-target',
            'PezMax-Desktop/.env.development has no VITE_APP_TARGET_URL/VITE_APP_BASE_API; the existing backend address was not changed by this tool'
        )
    }
    pushNote(
        report,
        'dev-entry',
        'desktop dev uses the existing electron-vite dev entry; no extra listener or writes outside the workspace are performed'
    )
    return report
}

// Pass only public dev flags to electron-vite. Backend/runtime secrets never
// enter the Electron process or front storage.
export function buildDevEnvironment(env = process.env) {
    const result = {}
    for (const [key, value] of Object.entries(env)) {
        if (/^(KADMIN_|DSH_|PESMAX_)/i.test(key)) continue
        if (/(API_KEY|TOKEN|SECRET|PASSWORD|MASTER_KEY)$/i.test(key)) continue
        if (typeof value === 'string') result[key] = value
    }
    result.VITE_AUTH_ENTRY_MODE = 'client'
    result.VITE_ASSISTANT_DLC = 'true'
    return result
}

export function buildDevLaunch(options = {}) {
    const platform = options.platform || process.platform
    const desktopRoot = resolve(options.desktopRoot || DESKTOP_ROOT)
    const command = platform === 'win32' ? 'npm.cmd' : 'npm'
    return {
        command,
        args: ['run', 'dev'],
        cwd: desktopRoot,
        shell: platform === 'win32'
    }
}

function printReport(label, report) {
    if (report.enabled !== undefined) {
        console.log(`${label}: ${report.enabled ? 'ON' : 'OFF'}`)
    } else {
        console.log(`${label}: checked`)
    }
    for (const item of report.notes) console.log(`NOTE ${item.code}: ${item.message}`)
    for (const item of report.warnings) console.log(`WARN ${item.code}: ${item.message}`)
    for (const item of report.errors) console.log(`FAIL ${item.code}: ${item.message}`)
}

async function startDev(launch, env) {
    return new Promise(resolvePromise => {
        let child
        try {
            child = spawn(launch.command, launch.args, {
                cwd: launch.cwd,
                env,
                stdio: 'inherit',
                shell: launch.shell
            })
        } catch {
            console.log('FAIL dev-launch: cannot start the existing Desktop dev entry')
            resolvePromise(1)
            return
        }
        child.once('error', () => {
            console.log('FAIL dev-launch: cannot start the existing Desktop dev entry')
            resolvePromise(1)
        })
        child.once('exit', code => resolvePromise(code ?? 1))
    })
}

async function main(argv) {
    const command = argv[0] || 'check'
    if (command === 'check') {
        const devReport = validateDesktopDevelopment()
        const runtimeReport = validateAssistantDeployment(process.env)
        printReport('desktop-dev', devReport)
        printReport('assistant-runtime', runtimeReport)
        return devReport.errors.length || runtimeReport.errors.length ? 1 : 0
    }
    if (command === 'dev') {
        const dryRun = argv.includes('--dry-run')
        const devReport = validateDesktopDevelopment()
        printReport('desktop-dev', devReport)
        if (devReport.errors.length) return 1
        const launch = buildDevLaunch()
        if (dryRun) {
            console.log('NOTE dev-dry-run: validated only; Electron/electron-vite was not started and no port was opened')
            console.log(
                `NOTE dev-launch: would run ${launch.command} ${launch.args.join(' ')} in PezMax-Desktop (existing electron-vite dev entry; existing local renderer port only)`
            )
            console.log('NOTE dev-env: backend/runtime secrets are excluded from the spawned Desktop dev environment')
            return 0
        }
        return startDev(launch, buildDevEnvironment(process.env))
    }
    console.log('FAIL usage: expected "check", "dev" or "dev --dry-run"')
    return 2
}

if (process.argv[1] && resolve(process.argv[1]) === SCRIPT_PATH) {
    const code = await main(process.argv.slice(2))
    process.exitCode = code
}
