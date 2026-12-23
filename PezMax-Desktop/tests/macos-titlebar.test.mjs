import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const readText = async (relativePath) =>
    (await readFile(new URL(relativePath, import.meta.url), 'utf8')).replace(/\r\n/g, '\n')

test('TitleHeader avoids duplicate custom traffic lights on macOS and keeps Windows controls', async () => {
    const vue = await readText('../src/renderer/components/TitleHeader/index.vue')

    assert.doesNotMatch(
        vue,
        /window-controls\s+mac-style|\.window-controls\.mac-style/,
        'TitleHeader must not render duplicate custom macOS traffic light buttons'
    )
    assert.match(
        vue,
        /<div\s+class="header-left\s+mac-traffic-light-spacer"[^>]*v-if="isMac"[^>]*>\s*<\/div>/,
        'TitleHeader must reserve a left spacer for native macOS traffic lights'
    )

    const spacerMatch = vue.match(/<div\s+class="header-left\s+mac-traffic-light-spacer"[^>]*>/)
    assert.ok(spacerMatch)
    assert.doesNotMatch(
        spacerMatch[0],
        /no-drag/,
        'macOS traffic light spacer must remain draggable'
    )

    assert.match(
        vue,
        /<div\s+class="window-controls\s+win-style"\s+v-if="!isMac">/,
        'TitleHeader must preserve Windows/Linux window controls'
    )
})

test('main window centers native macOS traffic lights inside the 48px header', async () => {
    const main = await readText('../src/main/index.js')

    assert.match(main, /titleBarStyle:\s*'hidden'/)
    assert.match(
        main,
        /process\.platform\s*===\s*'darwin'\s*\?\s*\{\s*trafficLightPosition:\s*\{\s*x:\s*16,\s*y:\s*17\s*\}\s*\}\s*:\s*\{\s*\}/,
        'BrowserWindow must set trafficLightPosition { x: 16, y: 17 } on darwin'
    )
})
