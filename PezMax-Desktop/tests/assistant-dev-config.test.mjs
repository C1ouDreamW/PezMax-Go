import test from 'node:test'
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import {
    buildDevEnvironment,
    buildDevLaunch,
    parseEnvFile,
    PINNED_DSH_VERSION,
    validateAssistantDeployment,
    validateDesktopDevelopment
} from '../scripts/assistant-dev.mjs'

const TESTS_DIR = dirname(fileURLToPath(import.meta.url))
const DESKTOP_ROOT = resolve(TESTS_DIR, '..')
const REPO_ROOT = resolve(DESKTOP_ROOT, '..')
const SCRIPT_PATH = join(DESKTOP_ROOT, 'scripts', 'assistant-dev.mjs')
const DOC_PATH = join(REPO_ROOT, 'docs', 'assistant-local.md')

const ASSISTANT_VARIABLES = [
    'VITE_ASSISTANT_DLC',
    'KADMIN_ASSISTANT_ENABLED',
    'KADMIN_DSH_NODE',
    'KADMIN_DSH_CLI',
    'KADMIN_DATUM_BASE_URL',
    'KADMIN_ASSISTANT_BUNDLE_DIR',
    'KADMIN_ASSISTANT_STORAGE',
    'KADMIN_ASSISTANT_ALLOW_LOOPBACK',
    'PEZMAX_ASSISTANT_MASTER_KEY',
    'PESMAX_ASSISTANT_MASTER_KEY'
]

function writeFixture(root, relative, contents) {
    const path = join(root, relative)
    mkdirSync(dirname(path), { recursive: true })
    writeFileSync(path, contents)
    return path
}

function makeWorkspace() {
    const root = mkdtempSync(join(tmpdir(), 'assistant-dev-config-'))
    const repoRoot = join(root, 'repo')
    const kAdminRoot = join(repoRoot, 'k_admin')
    const bundleRoot = join(repoRoot, 'PezMax-Agent', 'dsh')
    mkdirSync(join(kAdminRoot, 'data'), { recursive: true })
    writeFixture(bundleRoot, 'package.json', '{"name":"@pezmax/dsh-study","version":"0.1.0"}')
    writeFixture(bundleRoot, 'cordis.patch.yml', '- insert: []\n')
    writeFixture(bundleRoot, 'src/plugin.js', 'export const id = "fixture"\n')
    writeFixture(bundleRoot, 'skills/subject-manager/SKILL.md', 'name: subject-manager\n')
    const packageRoot = join(root, 'dsh-runtime')
    const cliPath = writeFixture(packageRoot, 'dist/cli.js', '// fixture DSH CLI entry\n')
    writeFixture(
        packageRoot,
        'package.json',
        JSON.stringify({ name: '@deepseek-ai/dsh', version: PINNED_DSH_VERSION })
    )
    const nodePath = writeFixture(root, 'node.exe', '// fixture executable placeholder\n')
    const home = join(root, 'home')
    mkdirSync(join(home, '.dsh'), { recursive: true })
    return { root, repoRoot, kAdminRoot, bundleRoot, packageRoot, cliPath, nodePath, home }
}

function validEnv(fixture) {
    return {
        KADMIN_ASSISTANT_ENABLED: 'true',
        KADMIN_DSH_NODE: fixture.nodePath,
        KADMIN_DSH_CLI: fixture.cliPath,
        KADMIN_ASSISTANT_BUNDLE_DIR: fixture.bundleRoot,
        KADMIN_ASSISTANT_STORAGE: join(fixture.kAdminRoot, 'data', 'assistant'),
        KADMIN_ASSISTANT_ALLOW_LOOPBACK: 'false',
        USERPROFILE: fixture.home,
        HOME: fixture.home,
        PATH: ''
    }
}

function errorCodes(report) {
    return report.errors.map(error => error.code)
}

test('env examples, compose, Dockerfile, package and docs keep assistant default OFF with placeholders only', () => {
    const rootEnv = readFileSync(join(REPO_ROOT, '.env.example'), 'utf8')
    const backendEnv = readFileSync(join(REPO_ROOT, 'k_admin', '.env.example'), 'utf8')
    const compose = readFileSync(join(REPO_ROOT, 'docker-compose.yml'), 'utf8')
    const dockerfile = readFileSync(join(REPO_ROOT, 'k_admin', 'Dockerfile'), 'utf8')
    const desktopEnv = readFileSync(join(DESKTOP_ROOT, '.env.development'), 'utf8')
    const packageJson = JSON.parse(readFileSync(join(DESKTOP_ROOT, 'package.json'), 'utf8'))
    const docs = readFileSync(DOC_PATH, 'utf8')

    const backendVariables = ASSISTANT_VARIABLES.filter(name => name !== 'VITE_ASSISTANT_DLC')
    for (const text of [rootEnv, backendEnv]) {
        for (const name of backendVariables) {
            assert.ok(text.includes(name), `${name} must be documented in env examples`)
        }
        assert.ok(text.includes('0.3.0-rc.4'), 'DSH runtime pin must be documented')
        assert.ok(text.includes('PEZMAX_ASSISTANT_MASTER_KEY'), 'canonical master key name is documented with legacy support')
    }
    for (const name of ASSISTANT_VARIABLES) {
        assert.ok(docs.includes(name), `${name} must be documented in docs/assistant-local.md`)
    }
    assert.ok(docs.includes('0.3.0-rc.4'), 'DSH runtime pin must be documented')
    assert.ok(docs.includes('PEZMAX_ASSISTANT_MASTER_KEY'), 'docs explain canonical and legacy master key names')

    for (const [label, text] of [
        ['root .env.example', rootEnv],
        ['k_admin/.env.example', backendEnv]
    ]) {
        const vars = parseEnvFile(text)
        assert.equal(vars.KADMIN_ASSISTANT_ENABLED, 'false', `${label} defaults assistant OFF`)
        if ('KADMIN_ASSISTANT_ALLOW_LOOPBACK' in vars) {
            assert.equal(vars.KADMIN_ASSISTANT_ALLOW_LOOPBACK, 'false', `${label} defaults loopback OFF`)
        }
        assert.equal(
            /(?:MASTER_KEY|API_KEY|TOKEN|SECRET)\s*=\s*[0-9a-fA-F]{32,}/i.test(text),
            false,
            `${label} must not include a real-looking secret`
        )
        assert.equal('KADMIN_DSH_CLI' in vars, false, `${label} CLI remains an unfilled placeholder`)
    }

    assert.match(
        compose,
        /KADMIN_ASSISTANT_ENABLED:\s*\$\{KADMIN_ASSISTANT_ENABLED:-false\}/,
        'compose maps assistant enable flag with default false'
    )
    for (const name of ASSISTANT_VARIABLES.filter(name => name !== 'VITE_ASSISTANT_DLC')) {
        assert.ok(compose.includes(name), `compose maps ${name}`)
    }
    assert.equal(/npm\s+(?:install|i)\b/i.test(compose), false, 'compose must not claim npm install as runtime')
    assert.equal(/\bnpm\b/i.test(compose), false, 'compose must not rely on npm runtime installation')
    assert.match(dockerfile, /KADMIN_ASSISTANT_ENABLED=false/, 'dev Dockerfile defaults assistant OFF')
    assert.equal(/npm\s+(?:install|i)\b/i.test(dockerfile), false, 'Dockerfile must not claim npm install as runtime')
    assert.equal(/@deepseek-ai\/dsh/.test(dockerfile), false, 'Dockerfile must not fake DSH CLI files')

    const devVars = parseEnvFile(desktopEnv)
    assert.equal(devVars.VITE_ASSISTANT_DLC, 'true', 'Desktop dev explicitly opts into DLC UI')
    assert.equal(
        devVars.VITE_APP_TARGET_URL,
        'http://10.177.2.79:9033',
        'Desktop dev must keep the existing backend target'
    )
    assert.equal(devVars.VITE_APP_BASE_API, '/dev-api')
    for (const key of Object.keys(devVars)) {
        assert.match(key, /^(VITE_(APP|ASSISTANT)_|PTMJ_UPDATE_)/, `unexpected Desktop dev env key ${key}`)
    }
    assert.equal(
        Object.keys(devVars).some(key => /MASTER_KEY|API_KEY|TOKEN|SECRET|KADMIN_|DSH_|PESMAX_/i.test(key)),
        false,
        'frontend env must not contain backend/runtime secrets'
    )

    assert.equal(
        packageJson.scripts['assistant:dev'],
        'node scripts/assistant-dev.mjs dev',
        'npm must expose the Desktop dev launcher'
    )
    const declared = JSON.stringify({
        dependencies: packageJson.dependencies,
        devDependencies: packageJson.devDependencies
    })
    assert.equal(declared.includes('@deepseek-ai/dsh'), false, 'no new DSH dependency may be added')

    for (const expected of [
        '默认工作区',
        '高等数学',
        '程序设计',
        '/subject-manager',
        '编辑后重发',
        '复制消息',
        '真实登录',
        '真实模型服务',
        '未运行',
        '不是服务端事务',
        '宿主机直跑',
        'ELECTRON_RUN_AS_NODE',
        '64 位十六进制',
        '不能指向现有',
        '默认关闭'
    ]) {
        assert.ok(docs.includes(expected), `docs/assistant-local.md must explain ${expected}`)
    }
    assert.equal(/[A-Z]:\\\\Users\\\\|C:\\Users\\|\/home\/|Saiku/i.test(docs), false, 'docs must not hardcode a dev machine path')
})

test('validator stays OFF by default and reports missing node/CLI explicitly when ON', () => {
    const off = validateAssistantDeployment({})
    assert.equal(off.enabled, false)
    assert.equal(off.errors.length, 0)
    assert.ok(off.notes.some(note => note.code === 'default-off'))

    const missing = validateAssistantDeployment(
        {
            KADMIN_ASSISTANT_ENABLED: 'true',
            KADMIN_DSH_NODE: '',
            KADMIN_DSH_CLI: '',
            PATH: '',
            USERPROFILE: '',
            HOME: ''
        },
        { repoRoot: makeWorkspace().repoRoot }
    )
    assert.equal(missing.enabled, true)
    assert.ok(errorCodes(missing).includes('node-required'))
    assert.ok(errorCodes(missing).includes('cli-required'))
    const text = JSON.stringify(missing)
    assert.match(text, /does not bundle Node/)
    assert.match(text, /does not bundle a DSH CLI/)
})

test('explicit ON requires pinned 0.3.0-rc.4 CLI manifest and accepts Electron run-as-node plus valid bundle', () => {
    const fixture = makeWorkspace()
    try {
        const env = validEnv(fixture)
        env.KADMIN_DSH_NODE = writeFixture(fixture.root, 'electron.exe', '// fixture electron host\n')
        delete env.KADMIN_DSH_CLI
        delete env.KADMIN_ASSISTANT_BUNDLE_DIR
        delete env.KADMIN_ASSISTANT_STORAGE
        env.KADMIN_DSH_CLI = fixture.cliPath
        const report = validateAssistantDeployment(env, {
            repoRoot: fixture.repoRoot,
            kAdminRoot: fixture.kAdminRoot
        })
        assert.deepEqual(report.errors, [])
        assert.equal(report.enabled, true)
        assert.equal(report.nodeMode, 'electron-run-as-node')
        assert.equal(report.cliState, 'pinned')
        assert.equal(report.bundleState, 'ok')
        assert.equal(report.storageState, 'isolated')
        assert.equal(report.masterKeyState, 'missing')
        assert.ok(report.warnings.some(item => item.code === 'master-key-optional'))
        assert.ok(report.notes.some(note => note.message.includes(PINNED_DSH_VERSION)))
    } finally {
        rmSync(fixture.root, { recursive: true, force: true })
    }
})

test('validator rejects wrong DSH version/package and malformed bundle', () => {
    const fixture = makeWorkspace()
    try {
        const env = validEnv(fixture)
        writeFixture(
            fixture.packageRoot,
            'package.json',
            JSON.stringify({ name: '@deepseek-ai/dsh', version: '0.3.0-rc.2' })
        )
        const oldVersion = validateAssistantDeployment(env, {
            repoRoot: fixture.repoRoot,
            kAdminRoot: fixture.kAdminRoot
        })
        assert.ok(errorCodes(oldVersion).includes('cli-version'))

        writeFixture(
            fixture.packageRoot,
            'package.json',
            JSON.stringify({ name: '@deepseek-ai/dsh-desktop-host', version: PINNED_DSH_VERSION })
        )
        const electronPackage = validateAssistantDeployment(env, {
            repoRoot: fixture.repoRoot,
            kAdminRoot: fixture.kAdminRoot
        })
        assert.equal(electronPackage.cliState, 'pinned')

        writeFixture(
            fixture.packageRoot,
            'package.json',
            JSON.stringify({ name: 'unrelated-package', version: PINNED_DSH_VERSION })
        )
        const wrongPackage = validateAssistantDeployment(env, {
            repoRoot: fixture.repoRoot,
            kAdminRoot: fixture.kAdminRoot
        })
        assert.ok(errorCodes(wrongPackage).includes('cli-version'))

        writeFixture(fixture.bundleRoot, 'package.json', '{"name":"other","version":"1.0.0"}')
        const wrongBundle = validateAssistantDeployment(env, {
            repoRoot: fixture.repoRoot,
            kAdminRoot: fixture.kAdminRoot
        })
        assert.ok(errorCodes(wrongBundle).includes('bundle-manifest'))
    } finally {
        rmSync(fixture.root, { recursive: true, force: true })
    }
})

test('local storage is confined to the workspace and rejected for existing DSH_HOME/profile/auth', () => {
    const fixture = makeWorkspace()
    try {
        const base = validEnv(fixture)
        const options = { repoRoot: fixture.repoRoot, kAdminRoot: fixture.kAdminRoot }

        const outside = validateAssistantDeployment(
            { ...base, KADMIN_ASSISTANT_STORAGE: join(fixture.root, 'outside') },
            options
        )
        assert.ok(errorCodes(outside).includes('storage-confined'))

        const rootStorage = validateAssistantDeployment(
            { ...base, KADMIN_ASSISTANT_STORAGE: fixture.repoRoot },
            options
        )
        assert.ok(errorCodes(rootStorage).includes('storage-dedicated'))

        const dshHome = join(fixture.repoRoot, 'existing-dsh-home')
        mkdirSync(dshHome, { recursive: true })
        const overlapping = validateAssistantDeployment(
            {
                ...base,
                DSH_HOME: dshHome,
                KADMIN_ASSISTANT_STORAGE: join(dshHome, 'nested')
            },
            options
        )
        assert.ok(errorCodes(overlapping).includes('private-path'))

        const profileDir = join(fixture.repoRoot, 'existing-profile')
        mkdirSync(profileDir, { recursive: true })
        const profileOverlap = validateAssistantDeployment(
            {
                ...base,
                DSH_PROFILE_DIR: profileDir,
                KADMIN_ASSISTANT_STORAGE: join(profileDir, 'nested')
            },
            options
        )
        assert.ok(errorCodes(profileOverlap).includes('private-path'))

        const dotDsh = validateAssistantDeployment(
            { ...base, KADMIN_ASSISTANT_STORAGE: join(fixture.repoRoot, '.dsh', 'data') },
            options
        )
        assert.ok(errorCodes(dotDsh).includes('private-path'))

        const authSentinel = 'AUTH-JSON-SENTINEL-DO-NOT-ECHO'
        const authPath = writeFixture(fixture.repoRoot, 'auth.json', authSentinel)
        const authStorage = validateAssistantDeployment(
            { ...base, KADMIN_ASSISTANT_STORAGE: authPath },
            options
        )
        assert.ok(errorCodes(authStorage).includes('private-path'))
        assert.equal(JSON.stringify(authStorage).includes(authSentinel), false)

        const cliInsideProfile = validateAssistantDeployment(
            { ...base, DSH_HOME: dshHome, KADMIN_DSH_CLI: join(dshHome, 'dist', 'cli.js') },
            options
        )
        assert.ok(errorCodes(cliInsideProfile).includes('private-path'))
    } finally {
        rmSync(fixture.root, { recursive: true, force: true })
    }
})

test('catalog URL enforces loopback boundary and remote HTTPS boundary', () => {
    const fixture = makeWorkspace()
    try {
        const base = validEnv(fixture)
        const options = { repoRoot: fixture.repoRoot, kAdminRoot: fixture.kAdminRoot }
        assert.deepEqual(
            validateAssistantDeployment(base, options).errors,
            [],
            'unset catalog uses local loopback default'
        )
        assert.equal(
            errorCodes(
                validateAssistantDeployment(
                    { ...base, KADMIN_DATUM_BASE_URL: 'http://catalog.example.invalid' },
                    options
                )
            ).includes('catalog-tls'),
            true
        )
        assert.equal(
            errorCodes(
                validateAssistantDeployment(
                    { ...base, KADMIN_DATUM_BASE_URL: 'https://user:pass@catalog.example.invalid' },
                    options
                )
            ).includes('catalog-url'),
            true
        )
        assert.deepEqual(
            validateAssistantDeployment(
                { ...base, KADMIN_DATUM_BASE_URL: 'http://127.0.0.1:9033' },
                options
            ).errors,
            []
        )
        const allowLoopback = validateAssistantDeployment(
            { ...base, KADMIN_ASSISTANT_ALLOW_LOOPBACK: 'true' },
            options
        )
        assert.equal(allowLoopback.allowLoopback, true)
        assert.deepEqual(allowLoopback.errors, [])
    } finally {
        rmSync(fixture.root, { recursive: true, force: true })
    }
})

test('master key validates length without echoing secrets and front dev env excludes backend secrets', () => {
    const sentinel = 'SECRET-MASTER-KEY-SENTINEL-DO-NOT-ECHO'
    const fixture = makeWorkspace()
    try {
        const base = validEnv(fixture)
        const options = { repoRoot: fixture.repoRoot, kAdminRoot: fixture.kAdminRoot }
        const invalid = validateAssistantDeployment(
            { ...base, PESMAX_ASSISTANT_MASTER_KEY: sentinel },
            options
        )
        assert.ok(errorCodes(invalid).includes('master-key'))
        assert.equal(JSON.stringify(invalid).includes(sentinel), false)

        const placeholderHex = '0'.repeat(64)
        const valid = validateAssistantDeployment(
            { ...base, PESMAX_ASSISTANT_MASTER_KEY: placeholderHex },
            options
        )
        assert.deepEqual(valid.errors, [])
        assert.equal(valid.masterKeyState, 'valid')
        assert.equal(JSON.stringify(valid).includes(placeholderHex), false)
    } finally {
        rmSync(fixture.root, { recursive: true, force: true })
    }

    const filtered = buildDevEnvironment({
        PATH: 'fixture',
        USERPROFILE: 'fixture-home',
        PESMAX_ASSISTANT_MASTER_KEY: sentinel,
        KADMIN_ASSISTANT_ENABLED: 'true',
        DSH_HOME: 'fixture-dsh-home',
        PEZMAX_MODEL_API_KEY: sentinel,
        PEZMAX_AGENT_PYTHON: 'fixture-python'
    })
    assert.equal(filtered.PESMAX_ASSISTANT_MASTER_KEY, undefined)
    assert.equal(filtered.KADMIN_ASSISTANT_ENABLED, undefined)
    assert.equal(filtered.DSH_HOME, undefined)
    assert.equal(filtered.PEZMAX_MODEL_API_KEY, undefined)
    assert.equal(filtered.PEZMAX_AGENT_PYTHON, 'fixture-python')
    assert.equal(JSON.stringify(filtered).includes(sentinel), false)
    assert.equal(filtered.VITE_ASSISTANT_DLC, 'true')

    const devReport = validateDesktopDevelopment({
        envFileText: `VITE_ASSISTANT_DLC=true\nPESMAX_ASSISTANT_MASTER_KEY=${sentinel}\n`
    })
    assert.ok(errorCodes(devReport).includes('front-secret'))
    assert.equal(JSON.stringify(devReport).includes(sentinel), false)
})

test('canonical/legacy master-key names are compatible without guessing conflicting keys', () => {
    const fixture = makeWorkspace()
    try {
        const options = { repoRoot: fixture.repoRoot, kAdminRoot: fixture.kAdminRoot }
        const sentinels = { canonical: 'CANONICAL-SECRET-DO-NOT-ECHO', legacy: 'LEGACY-SECRET-DO-NOT-ECHO' }
        const conflict = validateAssistantDeployment({
            ...validEnv(fixture),
            PEZMAX_ASSISTANT_MASTER_KEY: sentinels.canonical,
            PESMAX_ASSISTANT_MASTER_KEY: sentinels.legacy
        }, options)
        assert.ok(errorCodes(conflict).includes('master-key-conflict'))
        const serialized = JSON.stringify(conflict)
        assert.equal(serialized.includes(sentinels.canonical), false)
        assert.equal(serialized.includes(sentinels.legacy), false)

        for (const env of [
            { PESMAX_ASSISTANT_MASTER_KEY: '0'.repeat(64) },
            { PEZMAX_ASSISTANT_MASTER_KEY: '0'.repeat(64), PESMAX_ASSISTANT_MASTER_KEY: '0'.repeat(64) }
        ]) {
            const report = validateAssistantDeployment({ ...validEnv(fixture), ...env }, options)
            assert.deepEqual(report.errors, [])
            assert.equal(report.masterKeyState, 'valid')
            assert.equal(JSON.stringify(report).includes('0'.repeat(64)), false)
        }
    } finally {
        rmSync(fixture.root, { recursive: true, force: true })
    }
})

test('Electron can address an ASAR CLI but ordinary Node rejects the virtual path', () => {
    const fixture = makeWorkspace()
    try {
        const options = { repoRoot: fixture.repoRoot, kAdminRoot: fixture.kAdminRoot }
        const env = validEnv(fixture)
        env.KADMIN_DSH_NODE = writeFixture(fixture.root, 'electron.exe', '// fixture Electron host\n')
        env.KADMIN_DSH_CLI = join(fixture.root, 'runtime', 'app.asar', 'dsh', 'node_modules', '@deepseek-ai', 'dsh', 'lib', 'bin.js')
        const electron = validateAssistantDeployment(env, options)
        assert.deepEqual(electron.errors, [], JSON.stringify(electron.errors))
        assert.equal(electron.nodeMode, 'electron-run-as-node')
        assert.equal(electron.cliState, 'electron-asar')

        const node = validateAssistantDeployment({ ...env, KADMIN_DSH_NODE: fixture.nodePath }, options)
        assert.ok(errorCodes(node).includes('cli-electron-runtime'))
    } finally {
        rmSync(fixture.root, { recursive: true, force: true })
    }
})

test('desktop development env accepts only bounded site/HTTPS/loopback assistant API URLs', () => {
    const base = 'VITE_ASSISTANT_DLC=true\nVITE_APP_TARGET_URL=https://pezmax.example\nVITE_APP_BASE_API=/dev-api\n'
    for (const value of [
        undefined,
        '/datum/assistant',
        '/gateway/assistant/',
        'https://assistant.example.invalid/api',
        'http://127.0.0.1:9034'
    ]) {
        const report = validateDesktopDevelopment({
            envFileText: value === undefined ? base : `${base}VITE_ASSISTANT_API_URL=${value}\n`
        })
        assert.deepEqual(report.errors, [], `must accept ${String(value)}`)
    }
    for (const value of [
        'http://assistant.example.invalid',
        'http://10.0.0.1:9034',
        '//evil.example/path',
        '/../assistant',
        'javascript:alert(1)',
        'https://user:pass@assistant.example.invalid',
        'https://assistant.example.invalid/?x=1',
        `https://assistant.example.invalid/${'a'.repeat(2049)}`
    ]) {
        const report = validateDesktopDevelopment({
            envFileText: `${base}VITE_ASSISTANT_API_URL=${value}\n`
        })
        assert.equal(
            errorCodes(report).includes('front-assistant-url'),
            true,
            `must reject ${value}`
        )
        assert.equal(JSON.stringify(report).includes(value), false)
    }
})

test('child_process check/dev dry-run never echo secrets and never write front storage or start services', () => {
    const sentinel = 'CHILD-PROCESS-SECRET-SENTINEL-DO-NOT-ECHO'
    const desktopEnvPath = join(DESKTOP_ROOT, '.env.development')
    const before = readFileSync(desktopEnvPath, 'utf8')
    const scriptSource = readFileSync(SCRIPT_PATH, 'utf8')
    assert.equal(/writeFile|appendFile|copyFile|mkdirSync|renameSync/.test(scriptSource), false)

    const fixture = makeWorkspace()
    try {
        const outline = spawnSync(process.execPath, [SCRIPT_PATH, 'check'], {
            cwd: REPO_ROOT,
            encoding: 'utf8',
            env: {
                ...validEnv(fixture),
                PESMAX_ASSISTANT_MASTER_KEY: sentinel
            }
        })
        assert.equal(outline.status, 1, 'invalid master key must fail the check')
        assert.equal(`${outline.stdout}${outline.stderr}`.includes(sentinel), false)

        const validChildEnv = {
            ...validEnv(fixture),
            PESMAX_ASSISTANT_MASTER_KEY: '0'.repeat(64)
        }
        // The child uses the repository defaults for bundle/storage; point them
        // at the repo-local paths so no temp path is rejected as outside workspace.
        validChildEnv.KADMIN_ASSISTANT_BUNDLE_DIR = join(REPO_ROOT, 'PezMax-Agent', 'dsh')
        validChildEnv.KADMIN_ASSISTANT_STORAGE = join(REPO_ROOT, 'k_admin', 'data', 'assistant')
        const on = spawnSync(process.execPath, [SCRIPT_PATH, 'check'], {
            cwd: REPO_ROOT,
            encoding: 'utf8',
            env: validChildEnv
        })
        assert.equal(on.status, 0, `${on.stdout}${on.stderr}`)
        assert.equal(`${on.stdout}${on.stderr}`.includes('0'.repeat(64)), false)
        assert.match(on.stdout, /assistant-runtime: ON/)
        assert.match(on.stdout, /0\.3\.0-rc\.4/)

        const off = spawnSync(process.execPath, [SCRIPT_PATH, 'check'], {
            cwd: REPO_ROOT,
            encoding: 'utf8',
            env: {
                PATH: '',
                USERPROFILE: fixture.home,
                HOME: fixture.home,
                PESMAX_ASSISTANT_MASTER_KEY: sentinel
            }
        })
        assert.equal(off.status, 0, `${off.stdout}${off.stderr}`)
        assert.equal(`${off.stdout}${off.stderr}`.includes(sentinel), false)
        assert.match(off.stdout, /assistant-runtime: OFF/)

        const dryRun = spawnSync(process.execPath, [SCRIPT_PATH, 'dev', '--dry-run'], {
            cwd: REPO_ROOT,
            encoding: 'utf8',
            env: {
                PATH: process.env.PATH,
                USERPROFILE: fixture.home,
                HOME: fixture.home,
                PESMAX_ASSISTANT_MASTER_KEY: sentinel,
                KADMIN_ASSISTANT_ENABLED: 'true'
            }
        })
        assert.equal(dryRun.status, 0, `${dryRun.stdout}${dryRun.stderr}`)
        assert.equal(`${dryRun.stdout}${dryRun.stderr}`.includes(sentinel), false)
        assert.match(dryRun.stdout, /npm(?:\.cmd)? run dev/)
        assert.match(dryRun.stdout, /no port was opened/)
        assert.equal(readFileSync(desktopEnvPath, 'utf8'), before, 'dev tool must not write frontend env')

        const launch = buildDevLaunch({ platform: 'win32', desktopRoot: DESKTOP_ROOT })
        assert.equal(launch.command, 'npm.cmd')
        assert.deepEqual(launch.args, ['run', 'dev'])
        assert.equal(resolve(launch.cwd), DESKTOP_ROOT)
    } finally {
        rmSync(fixture.root, { recursive: true, force: true })
    }
})
