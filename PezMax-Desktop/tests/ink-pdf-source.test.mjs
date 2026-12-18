import test from 'node:test'
import assert from 'node:assert/strict'
import {
    fetchPdfBytes,
    PDF_SOURCE_LIMIT,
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
    const platform = await resolveInkDocument({ fileId: 1007, bytes })
    assert.deepEqual(platform, { docKind: 'file', docKey: `1007:${abc}` })
    assert.notEqual(platform.docKey, '1007', '平台文档键也包含内容版本')
    assert.notEqual(
        (await resolveInkDocument({ fileId: 1007, bytes: new TextEncoder().encode('updated PDF') })).docKey,
        platform.docKey,
        '同 ID 替换了实际 PDF 后不复用旧笔迹'
    )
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
    let forwardedMax = 0
    const bytes = await readLocalPdfBytes('C:/a.pdf', async (_path, options) => {
        forwardedMax = options?.maxBytes
        return { success: true, buffer: new Uint8Array([9]) }
    })
    assert.deepEqual([...bytes], [9])
    assert.equal(forwardedMax, PDF_SOURCE_LIMIT, '主进程读盘前也要收到同一个大小限制')
    await assert.rejects(
        readLocalPdfBytes('C:/a.txt', async () => ({
            success: false,
            message: '仅支持 PDF / EPUB 文件本地预览'
        })),
        /仅支持/
    )
    await assert.rejects(
        readLocalPdfBytes('C:/large.pdf', async () => ({
            success: true,
            buffer: new Uint8Array([1, 2, 3])
        }), { limit: 2 }),
        /超过/,
        '本地文件也必须遵守读取上限'
    )
})

test('streamed PDF responses stop at the byte cap and forward only supplied credentials', async () => {
    const stream = new ReadableStream({
        start(controller) {
            controller.enqueue(new Uint8Array([1, 2]))
            controller.enqueue(new Uint8Array([3, 4]))
            controller.close()
        }
    })
    const oversized = async () => new Response(stream, { headers: { 'Content-Type': 'application/pdf' } })
    await assert.rejects(fetchPdfBytes('https://f.example/large.pdf', { fetcher: oversized, limit: 2 }), /超过/)

    let authorization = ''
    const ok = async (_url, options) => {
        authorization = options.headers.Authorization
        return new Response(new Uint8Array([5]))
    }
    assert.deepEqual([...await fetchPdfBytes('https://f.example/a.pdf', { fetcher: ok, accessToken: 'test-token' })], [5])
    assert.equal(authorization, 'Bearer test-token')
})
