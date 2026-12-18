const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

async function pageTarget(port, url, timeoutMs) {
    const deadline = Date.now() + timeoutMs
    let lastError
    while (Date.now() < deadline) {
        try {
            const response = await fetch(`http://127.0.0.1:${port}/json/list`, {
                signal: AbortSignal.timeout(1000)
            })
            const targets = await response.json()
            const target = targets.find((item) => item.type === 'page' && item.url.startsWith(url))
            if (target) return target
        } catch (error) {
            lastError = error
        }
        await pause(50)
    }
    throw new Error(`CDP page target unavailable: ${lastError?.message || url}`)
}

export class Cdp {
    constructor(socket) {
        this.socket = socket
        this.nextId = 1
        this.pending = new Map()
        this.events = []
        this.closed = false
        socket.addEventListener('message', (event) => this.receive(event.data))
        socket.addEventListener('close', () => this.failPending(new Error('CDP socket closed')))
        socket.addEventListener('error', () => this.failPending(new Error('CDP socket error')))
    }

    static async attach(port, url, timeoutMs = 25000) {
        const target = await pageTarget(port, url, timeoutMs)
        const socket = new WebSocket(target.webSocketDebuggerUrl)
        await new Promise((resolve, reject) => {
            const timer = setTimeout(() => reject(new Error('CDP WebSocket open timeout')), 5000)
            socket.addEventListener('open', () => {
                clearTimeout(timer)
                resolve()
            }, { once: true })
            socket.addEventListener('error', () => {
                clearTimeout(timer)
                reject(new Error('CDP WebSocket connection failed'))
            }, { once: true })
        })
        const client = new Cdp(socket)
        await Promise.all([client.send('Page.enable'), client.send('Runtime.enable'), client.send('Log.enable')])
        return { client, target }
    }

    receive(raw) {
        const message = JSON.parse(typeof raw === 'string' ? raw : String(raw))
        if (message.id) {
            const pending = this.pending.get(message.id)
            if (!pending) return
            this.pending.delete(message.id)
            clearTimeout(pending.timer)
            if (message.error) pending.reject(new Error(`${pending.method}: ${message.error.message}`))
            else pending.resolve(message.result || {})
            return
        }
        if (['Runtime.exceptionThrown', 'Log.entryAdded', 'Runtime.consoleAPICalled'].includes(message.method)) {
            this.events.push({ method: message.method, params: message.params })
        }
    }

    send(method, params = {}, timeoutMs = 15000) {
        if (this.closed) return Promise.reject(new Error(`CDP closed before ${method}`))
        const id = this.nextId++
        return new Promise((resolve, reject) => {
            const timer = setTimeout(() => {
                this.pending.delete(id)
                reject(new Error(`${method} timeout`))
            }, timeoutMs)
            this.pending.set(id, { method, resolve, reject, timer })
            this.socket.send(JSON.stringify({ id, method, params }))
        })
    }

    async evaluate(expression) {
        const result = await this.send('Runtime.evaluate', {
            expression,
            returnByValue: true,
            awaitPromise: true,
            userGesture: true
        })
        if (result.exceptionDetails) {
            throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text)
        }
        return result.result?.value
    }

    failPending(error) {
        this.closed = true
        for (const pending of this.pending.values()) {
            clearTimeout(pending.timer)
            pending.reject(error)
        }
        this.pending.clear()
    }

    close() {
        this.closed = true
        this.socket.close()
    }
}
