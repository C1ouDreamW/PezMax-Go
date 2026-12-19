import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const htmlPath = new URL('../src/renderer/index.html', import.meta.url)

test('renderer CSP allows compiling the bundled Strial WebAssembly', async () => {
    const html = await readFile(htmlPath, 'utf8')
    const policies = [
        ...html.matchAll(/http-equiv="Content-Security-Policy"\s+content="([^"]+)"/g)
    ].map((match) => match[1])

    assert.ok(policies.length > 0, 'renderer must declare a Content-Security-Policy')
    for (const policy of policies) {
        const scriptSrc = policy
            .split(';')
            .map((directive) => directive.trim())
            .find((directive) => directive.startsWith('script-src '))
        assert.ok(scriptSrc, 'CSP must declare script-src')
        assert.ok(
            scriptSrc.split(/\s+/).includes("'wasm-unsafe-eval'"),
            'script-src must allow wasm-unsafe-eval for Strial'
        )
        assert.ok(
            !scriptSrc.split(/\s+/).includes("'unsafe-eval'"),
            'WebAssembly support must not broaden script-src to unsafe-eval'
        )
    }
})
