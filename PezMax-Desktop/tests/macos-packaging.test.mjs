import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const readText = async (relativePath) =>
    (await readFile(new URL(relativePath, import.meta.url), 'utf8')).replace(/\r\n/g, '\n')

test('macOS entitlements include disable-library-validation and required CS flags', async () => {
    const plist = await readText('../build/entitlements.mac.plist')
    const requiredKeys = [
        'com.apple.security.cs.allow-jit',
        'com.apple.security.cs.allow-unsigned-executable-memory',
        'com.apple.security.cs.allow-dyld-environment-variables',
        'com.apple.security.cs.disable-library-validation'
    ]

    for (const key of requiredKeys) {
        const pattern = new RegExp(`<key>${key.replaceAll('.', '\\.')}</key>\\s*<true\\s*/>`)
        assert.match(plist, pattern, `entitlements.mac.plist must enable ${key}`)
    }
})

test('electron-builder.yml configures mac entitlements and mapping-based extendInfo', async () => {
    const config = await readText('../electron-builder.yml')
    const macMatch = config.match(/^mac:\n((?:  .*\n|\n)*)/m)
    assert.ok(macMatch, 'electron-builder.yml must declare mac section')
    const macSection = macMatch[1]

    assert.match(
        macSection,
        /^  entitlements:\s*build\/entitlements\.mac\.plist$/m,
        'mac.entitlements must point to build/entitlements.mac.plist'
    )
    assert.match(
        macSection,
        /^  entitlementsInherit:\s*build\/entitlements\.mac\.plist$/m,
        'mac.entitlementsInherit must point to build/entitlements.mac.plist'
    )

    const extendInfoMatch = macSection.match(/^  extendInfo:\n((?:    .*\n)+)/m)
    assert.ok(extendInfoMatch, 'mac.extendInfo must be declared')
    const extendInfoBlock = extendInfoMatch[1]

    assert.doesNotMatch(
        extendInfoBlock,
        /^    -\s+/m,
        'mac.extendInfo must be a YAML mapping, not a sequence'
    )

    for (const key of [
        'NSCameraUsageDescription',
        'NSMicrophoneUsageDescription',
        'NSDocumentsFolderUsageDescription',
        'NSDownloadsFolderUsageDescription'
    ]) {
        assert.match(
            extendInfoBlock,
            new RegExp(`^    ${key}:\\s+.+`, 'm'),
            `mac.extendInfo must define ${key}`
        )
    }
})

test('release-desktop.yml verifies macOS signing and runtime without overwriting with --deep', async () => {
    const workflow = await readText('../../.github/workflows/release-desktop.yml')

    assert.doesNotMatch(
        workflow,
        /codesign\s+--force\s+--deep\s+--sign\s+-/,
        'release-desktop.yml must not overwrite entitlements via codesign --deep --sign -'
    )
    assert.match(workflow, /codesign\s+--verify\s+--deep\s+--strict/)
    assert.match(workflow, /ELECTRON_RUN_AS_NODE=1/)
    assert.match(workflow, /pezmax-agent["']?\s+--check/)
})
