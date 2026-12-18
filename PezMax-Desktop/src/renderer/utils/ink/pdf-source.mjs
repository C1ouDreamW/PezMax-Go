// 为笔记视图取得 PDF 原始字节与文档身份。
// - 平台文件：按预览 URL 拉取（与阅读问答 pdf-text.mjs 同样只放行 http/https）。
// - 本地文件：经主进程 readFileBuffer 读盘；renderer CSP 的 connect-src 不含 blob:，
//   不能 fetch 标签页里的 blob: 预览地址。
// - 本地文档以内容 SHA-256 作跨设备身份：路径和临时标签 ID 换台电脑就失效。

export const PDF_SOURCE_LIMIT = 100 * 1024 * 1024

export class PdfSourceError extends Error {}

export async function fetchPdfBytes(
    source,
    { fetcher = fetch, signal, limit = PDF_SOURCE_LIMIT, accessToken = '' } = {}
) {
    let url
    try {
        url = new URL(source, globalThis.location?.href || 'https://reader.invalid')
    } catch {
        throw new PdfSourceError('文档地址无效')
    }
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) {
        throw new PdfSourceError('文档地址无效')
    }
    let response
    try {
        response = await fetcher(url.href, {
            signal,
            credentials: 'same-origin',
            cache: 'no-cache',
            headers: accessToken ? { Authorization: `Bearer ${accessToken}` } : {}
        })
    } catch (error) {
        if (signal?.aborted) throw error
        throw new PdfSourceError('文档下载失败，请检查网络')
    }
    if (!response.ok) throw new PdfSourceError('文档读取失败，请确认当前资料仍可预览')
    if (+response.headers.get('Content-Length') > limit) {
        void response.body?.cancel().catch(() => {})
        throw new PdfSourceError('文档超过 100MB，暂不支持手写笔记')
    }
    const chunks = []
    let length = 0
    try {
        if (response.body?.getReader) {
            const reader = response.body.getReader()
            try {
                while (true) {
                    const { value, done } = await reader.read()
                    if (done) break
                    length += value.byteLength
                    if (length > limit) throw new PdfSourceError('文档超过 100MB，暂不支持手写笔记')
                    chunks.push(value)
                }
            } finally {
                void reader.cancel().catch(() => {})
            }
        } else {
            const value = new Uint8Array(await response.arrayBuffer())
            length = value.byteLength
            if (length > limit) throw new PdfSourceError('文档超过 100MB，暂不支持手写笔记')
            chunks.push(value)
        }
        const buffer = new Uint8Array(length)
        let offset = 0
        for (const chunk of chunks) {
            buffer.set(chunk, offset)
            offset += chunk.byteLength
        }
        return buffer
    } catch (error) {
        if (error instanceof PdfSourceError || signal?.aborted) throw error
        throw new PdfSourceError('文档下载失败，请检查网络')
    }
}

export async function readLocalPdfBytes(
    localPath,
    readFileBuffer = globalThis.window?.electronAPI?.readFileBuffer,
    { limit = PDF_SOURCE_LIMIT } = {}
) {
    if (!readFileBuffer) throw new PdfSourceError('当前环境不支持读取本地文件')
    const result = await readFileBuffer(localPath, { maxBytes: limit })
    if (!result?.success || !result.buffer)
        throw new PdfSourceError(result?.message || '本地文件读取失败')
    const { buffer } = result
    const bytes = buffer instanceof Uint8Array ? buffer : new Uint8Array(buffer)
    if (bytes.byteLength > limit) throw new PdfSourceError('文档超过 100MB，暂不支持手写笔记')
    return bytes
}

export async function sha256Hex(bytes, subtle = globalThis.crypto?.subtle) {
    if (!subtle) throw new PdfSourceError('当前环境不支持计算文档指纹')
    const digest = await subtle.digest('SHA-256', bytes)
    return Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, '0')).join('')
}

/**
 * 解析笔记归属：平台文件 → 文件 ID + 实际 PDF 内容 SHA-256，避免替换源文件后错套旧笔迹；
 * 本地文件 → { docKind: 'local', docKey: 内容 SHA-256 }。无法确定时返回 null。
 */
export async function resolveInkDocument({ type, fileId, bytes }) {
    if (type === 'local') return { docKind: 'local', docKey: await sha256Hex(bytes) }
    const id = String(fileId ?? '').trim()
    if (/^[1-9]\d{0,18}$/.test(id)) {
        return { docKind: 'file', docKey: `${id}:${await sha256Hex(bytes)}` }
    }
    return null
}
