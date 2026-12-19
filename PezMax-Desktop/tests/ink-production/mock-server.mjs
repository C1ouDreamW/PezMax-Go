import { createServer } from 'node:http'
import { readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'

const JSON_HEADERS = {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
    'Access-Control-Allow-Origin': '*',
    'Access-Control-Allow-Headers':
        'Authorization, Content-Type, Cache-Control, Pragma, If-None-Match',
    'Access-Control-Allow-Methods': 'GET, PUT, DELETE, OPTIONS'
}
const build = (data) => ({ code: 0, msg: 'success', data })
const validIdentity = (kind, key) =>
    (kind === 'file' && /^[1-9]\d{0,18}:[0-9a-f]{64}$/.test(key)) ||
    (kind === 'local' && /^[0-9a-f]{64}$/.test(key))
const serializedDocuments = (users) =>
    Object.fromEntries(
        [...users].map(([token, pages]) => [
            token,
            Object.fromEntries(
                [...pages].map(([key, document]) => [key, Object.fromEntries(document)])
            )
        ])
    )

export async function startInkMock({ pdfPath, output }) {
    const users = new Map([
        ['mock-only-alpha-token', new Map()],
        ['mock-only-beta-token', new Map()]
    ])
    const traffic = []
    const pdf = await readFile(pdfPath)
    const snapshotPath = join(output, 'mock-backend-state.json')
    const server = createServer((req, res) => {
        void serve(req, res).catch((error) => {
            console.error('INK_MOCK_SERVER_ERROR', error)
            if (!res.headersSent) res.writeHead(500, JSON_HEADERS)
            if (!res.writableEnded)
                res.end(JSON.stringify({ code: 500, msg: 'mock backend failure', data: null }))
        })
    })

    function json(req, res, status, body, headers = {}) {
        const bytes = JSON.stringify(body)
        traffic.push({
            method: req.method,
            path: new URL(req.url, 'http://mock.invalid').pathname,
            status,
            revision: body?.data?.revision,
            strokeCount: body?.data?.strokeCount
        })
        res.writeHead(status, { ...JSON_HEADERS, ...headers })
        res.end(bytes)
    }

    const contentSize = (row) => Buffer.byteLength(JSON.stringify(row.content))

    async function serve(req, res) {
        const url = new URL(req.url, 'http://mock.invalid')
        const path = url.pathname
        if (req.method === 'OPTIONS') {
            res.writeHead(204, JSON_HEADERS)
            res.end()
            return
        }
        if (req.method === 'GET' && path === '/mock/document.pdf') {
            res.writeHead(200, {
                'Content-Type': 'application/pdf',
                'Content-Length': pdf.length,
                'Cache-Control': 'no-store',
                'Access-Control-Allow-Origin': '*'
            })
            res.end(pdf)
            traffic.push({ method: req.method, path, status: 200, bytes: pdf.length })
            return
        }
        if (!path.startsWith('/datum/ink/')) {
            json(req, res, 404, { code: 404, msg: 'not found', data: null })
            return
        }
        const token = /^Bearer (.+)$/.exec(req.headers.authorization || '')?.[1]
        if (!users.has(token)) {
            json(req, res, 401, { code: 401, msg: 'invalid local mock token', data: null })
            return
        }
        const pages = users.get(token)
        if (req.method === 'GET' && path === '/datum/ink/index') {
            const kind = url.searchParams.get('docKind'),
                key = url.searchParams.get('docKey')
            if (!validIdentity(kind, key)) {
                json(req, res, 400, { code: 400, msg: '文档标识无效', data: null })
                return
            }
            const document = pages.get(key) || new Map()
            const indexPages = [...document.entries()]
                .sort(([a], [b]) => a - b)
                .map(([pageNo, row]) => ({
                    pageNo,
                    revision: row.revision,
                    size: contentSize(row),
                    strokeCount: row.content.strokes?.length || 0,
                    updateTime: row.updateTime || ''
                }))
            json(
                req,
                res,
                200,
                build({
                    docKind: kind,
                    docKey: key,
                    pageCount: indexPages.length,
                    totalBytes: indexPages.reduce((sum, page) => sum + page.size, 0),
                    pages: indexPages
                })
            )
            return
        }
        if (req.method === 'GET' && path === '/datum/ink/page') {
            const kind = url.searchParams.get('docKind'),
                key = url.searchParams.get('docKey')
            const rawPage = url.searchParams.get('pageNo') || url.searchParams.get('page')
            const pageNo = Number(rawPage)
            if (
                !validIdentity(kind, key) ||
                !Number.isInteger(pageNo) ||
                pageNo < 1 ||
                pageNo > 10000
            ) {
                json(req, res, 400, { code: 400, msg: '页码或文档标识无效', data: null })
                return
            }
            const row = pages.get(key)?.get(pageNo)
            if (!row) {
                json(req, res, 404, { code: 404, msg: '批注页不存在', data: null })
                return
            }
            const etag = `"r${row.revision}"`
            if (
                (req.headers['if-none-match'] || '').split(',').some((tag) => tag.trim() === etag)
            ) {
                traffic.push({ method: req.method, path, status: 304 })
                res.writeHead(304, { ...JSON_HEADERS, ETag: etag })
                res.end()
                return
            }
            json(
                req,
                res,
                200,
                build({
                    pageNo,
                    revision: row.revision,
                    size: contentSize(row),
                    content: row.content,
                    strokeCount: row.content.strokes?.length || 0,
                    updateTime: row.updateTime || ''
                }),
                { ETag: etag, 'Cache-Control': 'private, no-store' }
            )
            return
        }
        if (req.method === 'GET' && path === '/datum/ink/document') {
            const kind = url.searchParams.get('docKind'),
                key = url.searchParams.get('docKey')
            if (!validIdentity(kind, key)) {
                json(req, res, 400, { code: 400, msg: '文档标识无效', data: null })
                return
            }
            const document = pages.get(key)
            const total = [...(document?.values() || [])].reduce(
                (sum, row) => sum + JSON.stringify(row.content).length,
                0
            )
            if (total > 16 << 20) {
                json(req, res, 422, { code: 422, msg: '整份文档的笔记总量超过 16MB', data: null })
                return
            }
            const rows = [...(document?.entries() || [])]
                .sort(([a], [b]) => a - b)
                .map(([pageNo, row]) => ({ pageNo, revision: row.revision, content: row.content }))
            json(req, res, 200, build({ docKind: kind, docKey: key, pages: rows }))
            return
        }
        if (req.method === 'PUT' && path === '/datum/ink/page') {
            let body
            try {
                body = await boundedBody(req, (2 << 20) + (64 << 10))
            } catch (error) {
                if (error.status !== 413) throw error
                json(req, res, 422, { code: 422, msg: '单页笔记过大：不能超过 2MB', data: null })
                return
            }
            const payload = JSON.parse(body)
            const contentBytes = Buffer.byteLength(JSON.stringify(payload.content ?? null))
            if (
                !validIdentity(payload.docKind, payload.docKey) ||
                !Number.isInteger(payload.pageNo) ||
                payload.pageNo < 1 ||
                payload.pageNo > 10000 ||
                !Number.isInteger(payload.baseRevision) ||
                payload.baseRevision < 0 ||
                payload.content?.v !== 1 ||
                !payload.content ||
                typeof payload.content !== 'object' ||
                Array.isArray(payload.content)
            ) {
                json(req, res, 400, { code: 400, msg: '笔记内容格式无效', data: null })
                return
            }
            if (contentBytes > 2 << 20) {
                json(req, res, 422, { code: 422, msg: '单页笔记过大：不能超过 2MB', data: null })
                return
            }
            const document = pages.get(payload.docKey) || new Map()
            const old = document.get(payload.pageNo)
            const totalBytes = [...document.values()].reduce(
                (sum, row) => sum + contentSize(row),
                0
            )
            if (totalBytes - (old ? contentSize(old) : 0) + contentBytes > 16 << 20) {
                json(req, res, 422, {
                    code: 422,
                    msg: '整份文档的笔记总量不能超过 16MB',
                    data: null
                })
                return
            }
            if ((old?.revision || 0) !== payload.baseRevision) {
                json(req, res, 409, {
                    code: 409,
                    msg: '笔记已在其他设备更新',
                    data: {
                        pageNo: payload.pageNo,
                        revision: old?.revision || 0,
                        content: old?.content || null
                    }
                })
                return
            }
            const row = {
                revision: (old?.revision || 0) + 1,
                content: payload.content,
                docTitle: Array.from(String(payload.docTitle || ''))
                    .slice(0, 255)
                    .join(''),
                updateTime: new Date().toISOString()
            }
            document.set(payload.pageNo, row)
            pages.set(payload.docKey, document)
            json(
                req,
                res,
                200,
                build({
                    pageNo: payload.pageNo,
                    revision: row.revision,
                    strokeCount: payload.content.strokes?.length || 0
                })
            )
            return
        }
        if (req.method === 'GET' && path === '/datum/ink/list') {
            const rows = [...pages.values()].map((document) => ({
                pageCount: document.size,
                strokeCount: [...document.values()].reduce(
                    (n, row) => n + (row.content.strokes?.length || 0),
                    0
                ),
                updateTime: new Date().toISOString()
            }))
            json(req, res, 200, build({ rows, total: rows.length }))
            return
        }
        json(req, res, 404, { code: 404, msg: 'not found', data: null })
    }

    await new Promise((resolve, reject) => {
        server.once('error', reject)
        server.listen(0, '127.0.0.1', resolve)
    })
    return {
        url: `http://127.0.0.1:${server.address().port}`,
        pdfPath,
        async inspect() {
            return { traffic: structuredClone(traffic), users: serializedDocuments(users) }
        },
        injectRemoteStroke(docKey, stroke) {
            const row = users.get('mock-only-alpha-token').get(docKey)?.get(1)
            if (!row) throw new Error('仅允许修改已存在的隔离 mock 第一页')
            row.content = structuredClone(row.content)
            row.content.strokes.push(structuredClone(stroke))
            row.revision++
            traffic.push({
                method: 'MOCK_CONCURRENT_EDIT',
                path: '/datum/ink/page',
                revision: row.revision
            })
            return row.revision
        },
        async saveEvidence() {
            await writeFile(
                snapshotPath,
                JSON.stringify(
                    {
                        traffic,
                        pdfPath: 'isolated-test-fixture.pdf',
                        users: serializedDocuments(users)
                    },
                    null,
                    2
                )
            )
        },
        close() {
            return new Promise((resolve) => server.close(() => resolve()))
        }
    }
}

async function boundedBody(request, limit) {
    const chunks = []
    let size = 0
    for await (const chunk of request) {
        size += chunk.length
        if (size > limit) {
            const error = new Error('mock body limit')
            error.status = 413
            throw error
        }
        chunks.push(chunk)
    }
    return Buffer.concat(chunks).toString('utf8')
}
