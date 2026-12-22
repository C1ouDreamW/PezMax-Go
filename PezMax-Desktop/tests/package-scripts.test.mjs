import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const packageJsonUrl = new URL('../package.json', import.meta.url)

test('package.json scripts have no duplicate keys', async () => {
    const raw = (await readFile(packageJsonUrl, 'utf8')).replace(/\r\n/g, '\n')
    const scriptsMatch = raw.match(/"scripts"\s*:\s*\{([\s\S]*?)\n    \}/)
    assert.ok(scriptsMatch, 'package.json must contain a scripts object')

    const keys = [...scriptsMatch[1].matchAll(/^\s*"([^"]+)"\s*:/gm)].map((match) => match[1])
    const seen = new Set()
    const duplicates = new Set()
    for (const key of keys) {
        if (seen.has(key)) duplicates.add(key)
        seen.add(key)
    }

    assert.deepEqual(
        [...duplicates],
        [],
        `package.json scripts must not define duplicate keys: ${[...duplicates].join(', ')}`
    )
})

test('package.json build scripts run agent:build and preserve Windows prebuild hooks', async () => {
    const pkg = JSON.parse(await readFile(packageJsonUrl, 'utf8'))
    const { scripts } = pkg

    for (const name of ['build:unpack', 'build:win', 'build:mac', 'build:linux']) {
        assert.match(
            scripts[name] || '',
            /\bnpm run agent:build\b/,
            `${name} must invoke npm run agent:build`
        )
    }

    assert.equal(scripts['prebuild:unpack'], 'node scripts/ensure-wincodesign.mjs')
    assert.equal(scripts['prebuild:win'], 'node scripts/ensure-wincodesign.mjs')
    assert.doesNotMatch(
        scripts.clean || '',
        /\bpowershell\b/i,
        'clean script must be cross-platform and not invoke PowerShell'
    )
})
