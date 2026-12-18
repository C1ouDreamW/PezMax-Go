import { createServer } from 'node:http'
import { readFile } from 'node:fs/promises'
import { extname, resolve, sep } from 'node:path'

const TYPES = {
    '.html': 'text/html; charset=utf-8',
    '.css': 'text/css; charset=utf-8',
    '.js': 'text/javascript; charset=utf-8',
    '.mjs': 'text/javascript; charset=utf-8',
    '.wasm': 'application/wasm',
    '.svg': 'image/svg+xml',
    '.png': 'image/png',
    '.jpg': 'image/jpeg',
    '.jpeg': 'image/jpeg',
    '.gif': 'image/gif',
    '.json': 'application/json'
}

/** 只服务刚构建的隔离测试入口，不替真实应用启动替代开发服务器。 */
export async function startProductionAssets(root, port) {
    const base = resolve(root)
    const server = createServer(async (request, response) => {
        try {
            const path = decodeURIComponent(new URL(request.url, 'http://mock.invalid').pathname)
            const file = resolve(base, '.' + (path === '/' ? '/index.html' : path))
            if (!file.startsWith(base + sep)) {
                response.writeHead(403)
                response.end()
                return
            }
            const body = await readFile(file)
            response.writeHead(200, {
                'Content-Type': TYPES[extname(file)] || 'application/octet-stream',
                'Content-Length': body.length,
                'Cache-Control': 'no-store'
            })
            response.end(body)
        } catch {
            // 缺失编译资源会接着使明确的运行时或布局断言失败，不能返回旧入口假装正常。
            response.writeHead(404)
            response.end('missing compiled asset')
        }
    })
    await new Promise((ok, fail) => {
        server.once('error', fail)
        server.listen(port, '127.0.0.1', ok)
    })
    return { url: `http://127.0.0.1:${port}/`, close: () => new Promise((ok) => server.close(ok)) }
}
