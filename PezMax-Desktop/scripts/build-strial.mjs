import { readFile, writeFile, mkdir } from 'node:fs/promises'
import { createHash } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const desktop = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const engine = join(desktop, 'vendor', 'Strial')
const target = join(engine, 'target', 'wasm32-unknown-unknown', 'release', 'strial.wasm')
const assets = join(desktop, 'src', 'renderer', 'assets', 'ink')

function run(command, args) {
    return execFileSync(command, args, { cwd: engine, encoding: 'utf8' }).trim()
}

const revision = run('git', ['rev-parse', 'HEAD'])
if (revision !== '309d34f3e3c96f037ae74657d09ef4ce6dcbbc0d') {
    throw new Error(
        `Strial submodule must be pinned to 309d34f3e3c96f037ae74657d09ef4ce6dcbbc0d, got ${revision}`
    )
}
const dirty = run('git', ['status', '--short', '--untracked-files=no'])
if (dirty) throw new Error('Refusing to package a modified Strial engine:\n' + dirty)
execFileSync(
    'cargo',
    ['build', '-p', 'strial-ffi', '--release', '--target', 'wasm32-unknown-unknown'],
    {
        cwd: engine,
        stdio: 'inherit'
    }
)
const bytes = await readFile(target)
const digest = createHash('sha256').update(bytes).digest('hex')
await mkdir(assets, { recursive: true })
await writeFile(join(assets, 'strial.wasm'), bytes)
const manifest = {
    engine: 'Strial',
    sdk: '0.1.0',
    abi: 1,
    revision,
    target: 'wasm32-unknown-unknown',
    sha256: digest,
    bytes: bytes.length
}
await writeFile(join(assets, 'strial-build.json'), JSON.stringify(manifest, null, 2) + '\n')
console.log(`Strial WASM ${revision} ${digest} (${bytes.length} bytes)`)
