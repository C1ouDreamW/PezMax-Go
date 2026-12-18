import test from 'node:test'
import assert from 'node:assert/strict'
import {
    fetchPdfBytes,
    readLocalPdfBytes,
    resolveInkDocument,
    sha256Hex
} from '../src/renderer/utils/ink/pdf-source.mjs'

test('local documents are keyed by content SHA-256, platform files by id', async () => {
    const bytes = new TextEncoder().encode('abc')
    // FIPS 180-2 附录 B.1 的标准向量，独立于被测实现
    const abc = 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad'
    assert.equal(await sha256Hex(bytes), abc)
    assert.deepEqual(await resolveInkDocument({ type: 'local', bytes }), {
        docKind: 'local',
        docKey: abc
    })
    assert.deepEqual(await resolveInkDocument({ fileId: 1007 }), {
        docKind: 'file',
        docKey: '1007'
    })
    assert.equal(await resolveInkDocument({ fileId: 'item-3' }), null)
    assert.equal(await resolveInkDocument({ fileId: '' }), null)
})

test('fetchPdfBytes only accepts http(s) and enforces the size limit', async () => {
    const ok = async () => new Response(new Uint8Array([1, 2, 3]))
    assert.deepEqual(
        [...(await fetchPdfBytes('https://f.example/a.pdf', { fetcher: ok }))],
        [1, 2, 3]
    )
    await assert.rejects(fetchPdfBytes('blob:https://x/1', { fetcher: ok }), /地址无效/)
    await assert.rejects(fetchPdfBytes('file:///C:/a.pdf', { fetcher: ok }), /地址无效/)
    await assert.rejects(
        fetchPdfBytes('https://f.example/a.pdf', { fetcher: ok, limit: 2 }),
        /超过/
    )
    const missing = async () => new Response('', { status: 404 })
    await assert.rejects(fetchPdfBytes('https://f.example/a.pdf', { fetcher: missing }), /读取失败/)
})

test('readLocalPdfBytes surfaces the main-process error message', async () => {
    const bytes = await readLocalPdfBytes('C:/a.pdf', async () => ({
        success: true,
        buffer: new Uint8Array([9])
    }))
    assert.deepEqual([...bytes], [9])
    await assert.rejects(
        readLocalPdfBytes('C:/a.txt', async () => ({
            success: false,
            message: '仅支持 PDF / EPUB 文件本地预览'
        })),
        /仅支持/
    )
})
