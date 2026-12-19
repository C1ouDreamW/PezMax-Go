// Strial C ABI 的 WebAssembly 薄封装。内存所有权、revision 和状态码遵循
// 子模块 include/strial.h；这里的 JS 只编组，不另写笔迹算法。
const STATUS = [
    'ok',
    'invalid argument',
    'invalid handle',
    'invalid state',
    'buffer too small',
    'stale revision',
    'invalid data',
    'unsupported version',
    'limit exceeded',
    'internal'
]
let runtimePromise

export function encodeBase64(bytes) {
    if (typeof Buffer !== 'undefined') return Buffer.from(bytes).toString('base64')
    let binary = ''
    for (let offset = 0; offset < bytes.length; offset += 16384) {
        binary += String.fromCharCode(...bytes.subarray(offset, offset + 16384))
    }
    return btoa(binary)
}

export function decodeBase64(text) {
    if (
        typeof text !== 'string' ||
        !/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}(?:==)?|[A-Za-z0-9+/]{3}=)?$/.test(text)
    ) {
        throw new Error('Strial 快照编码无效')
    }
    const binary =
        typeof Buffer !== 'undefined'
            ? Buffer.from(text, 'base64')
            : Uint8Array.from(atob(text), (c) => c.charCodeAt(0))
    if (encodeBase64(binary) !== text) throw new Error('Strial 快照编码无效')
    return new Uint8Array(binary)
}

export async function loadStrialRuntime() {
    if (!runtimePromise)
        runtimePromise = (async () => {
            let bytes
            if (typeof window === 'undefined') {
                const nodeFs = 'node:fs/promises'
                const { readFile } = await import(/* @vite-ignore */ nodeFs)
                bytes = await readFile(new URL('../../assets/ink/strial.wasm', import.meta.url))
            } else {
                const response = await fetch(
                    new URL('../../assets/ink/strial.wasm', import.meta.url)
                )
                if (!response.ok) throw new Error(`Strial WASM 读取失败 (${response.status})`)
                bytes = await response.arrayBuffer()
            }
            const { instance } = await WebAssembly.instantiate(bytes, {})
            return new StrialRuntime(instance)
        })().catch((error) => {
            runtimePromise = null
            throw error
        })
    return runtimePromise
}

export class StrialRuntime {
    constructor(instance) {
        this.api = instance.exports
        this.memory = this.api.memory
        if (
            this.api.st_abi_version() !== 1 ||
            (BigInt.asUintN(64, this.api.st_features()) & 0x20017n) !== 0x20017n
        ) {
            throw new Error('Strial ABI 或必需的笔刷 / 视口 / 擦除能力不匹配')
        }
    }

    alloc(size) {
        const pointer = this.api.st_alloc(size)
        if (!pointer) throw new Error(`Strial 无法分配 ${size} 字节`)
        return pointer
    }

    view(pointer) {
        return new DataView(this.memory.buffer, pointer)
    }
    check(status, operation) {
        if (status !== 0)
            throw new Error(`Strial ${operation}: ${STATUS[status] || `status ${status}`}`)
    }

    state(handle) {
        const pointer = this.alloc(32)
        try {
            this.check(this.api.st_get_state(handle, pointer), 'get_state')
            const view = this.view(pointer)
            return {
                revision: view.getBigUint64(0, true),
                count: view.getUint32(8, true),
                activePoints: view.getUint32(12, true),
                active: view.getUint32(16, true) !== 0,
                canUndo: view.getUint32(20, true) !== 0,
                canRedo: view.getUint32(24, true) !== 0
            }
        } finally {
            this.api.st_free(pointer, 32)
        }
    }

    identity(handle, revision, index) {
        const pointer = this.alloc(16)
        try {
            this.check(
                this.api.st_read_stroke_id(handle, revision, index, pointer),
                'read_stroke_id'
            )
            const view = this.view(pointer)
            return (
                view.getBigUint64(0, true).toString(16).padStart(16, '0') +
                view.getBigUint64(8, true).toString(16).padStart(16, '0')
            )
        } finally {
            this.api.st_free(pointer, 16)
        }
    }
}

export function createNativeStrokeId() {
    const bytes = new Uint8Array(16)
    if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes)
    else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
    // 与普通手写笔 ID 及历史 72-bit 可逆扩展划分独立命名空间。
    bytes[0] = (bytes[0] & 15) | 32
    return [...bytes].map((byte) => byte.toString(16).padStart(2, '0')).join('')
}

export function writeNativeId(view, id) {
    if (!/^[0-9a-f]{32}$/.test(id) || /^0+$/.test(id)) throw new Error('Strial 笔画身份无效')
    const value = BigInt(`0x${id}`)
    view.setBigUint64(0, value >> 64n, true)
    view.setBigUint64(8, value & 0xffffffffffffffffn, true)
}

export class StrialDocument {
    constructor(runtime) {
        this.runtime = runtime
        this.handle = 0n
        const pointer = runtime.alloc(8)
        try {
            runtime.check(runtime.api.st_create(pointer), 'create')
            this.handle = runtime.view(pointer).getBigUint64(0, true)
        } finally {
            runtime.api.st_free(pointer, 8)
        }
    }

    begin(width, color, id) {
        const pointer = this.runtime.alloc(16)
        try {
            writeNativeId(this.runtime.view(pointer), id)
            this.runtime.check(
                this.runtime.api.st_begin_with_id(this.handle, width, color, pointer),
                'begin_with_id'
            )
        } finally {
            this.runtime.api.st_free(pointer, 16)
        }
    }

    setPageId(pageNo) {
        this.runtime.check(
            this.runtime.api.st_set_page_id(this.handle, BigInt(pageNo)),
            'set_page_id'
        )
    }

    pageId() {
        const pointer = this.runtime.alloc(8)
        try {
            this.runtime.check(this.runtime.api.st_get_page_id(this.handle, pointer), 'get_page_id')
            return this.runtime.view(pointer).getBigUint64(0, true)
        } finally {
            this.runtime.api.st_free(pointer, 8)
        }
    }

    append(points) {
        if (!points.length) return
        if (points.length > 65536) throw new Error('Strial 单批采样超过 65536')
        const size = points.length * 32
        const pointer = this.runtime.alloc(size)
        try {
            const view = this.runtime.view(pointer)
            points.forEach((point, i) => {
                const offset = i * 32
                if (
                    !Number.isFinite(point.x) ||
                    !Number.isFinite(point.y) ||
                    !Number.isFinite(point.pressure) ||
                    typeof point.timeUs !== 'bigint' ||
                    point.timeUs < 0n ||
                    ![0, 1].includes(point.flags) ||
                    (point.flags === 1
                        ? point.pressure < 0 || point.pressure > 1
                        : point.pressure !== 0)
                ) {
                    throw new Error('无效的笔迹采样')
                }
                view.setFloat64(offset, point.x, true)
                view.setFloat64(offset + 8, point.y, true)
                view.setBigUint64(offset + 16, point.timeUs, true)
                view.setFloat32(offset + 24, point.pressure, true)
                view.setUint32(offset + 28, point.flags, true)
            })
            this.runtime.check(
                this.runtime.api.st_append(this.handle, pointer, points.length),
                'append'
            )
        } finally {
            this.runtime.api.st_free(pointer, size)
        }
    }

    finish() {
        this.runtime.check(this.runtime.api.st_finish(this.handle), 'finish')
    }
    cancel() {
        if (this.runtime.state(this.handle).active)
            this.runtime.check(this.runtime.api.st_cancel(this.handle), 'cancel')
    }

    undo() {
        const result = this.runtime.api.st_undo(this.handle)
        if (result === 3) return false
        this.runtime.check(result, 'undo')
        return true
    }

    redo() {
        const result = this.runtime.api.st_redo(this.handle)
        if (result === 3) return false
        this.runtime.check(result, 'redo')
        return true
    }

    hitTest(x, y, radius) {
        const pointer = this.runtime.alloc(8)
        try {
            const state = this.runtime.state(this.handle)
            this.runtime.check(
                this.runtime.api.st_hit_test(
                    this.handle,
                    state.revision,
                    x,
                    y,
                    radius,
                    pointer,
                    pointer + 4
                ),
                'hit_test'
            )
            const view = this.runtime.view(pointer)
            return view.getUint32(4, true)
                ? { index: view.getUint32(0, true), revision: state.revision }
                : null
        } finally {
            this.runtime.api.st_free(pointer, 8)
        }
    }

    eraseIndices(indices) {
        if (!indices.length) return false
        const size = indices.length * 4
        const pointer = this.runtime.alloc(size)
        try {
            const view = this.runtime.view(pointer)
            indices.forEach((index, offset) => view.setUint32(offset * 4, index, true))
            this.runtime.check(
                this.runtime.api.st_erase_indices(
                    this.handle,
                    this.runtime.state(this.handle).revision,
                    pointer,
                    indices.length
                ),
                'erase_indices'
            )
            return true
        } finally {
            this.runtime.api.st_free(pointer, size)
        }
    }

    clear() {
        this.runtime.check(
            this.runtime.api.st_clear(this.handle, this.runtime.state(this.handle).revision),
            'clear'
        )
    }

    stroke(index, revision, brush) {
        const runtime = this.runtime
        const infoPointer = runtime.alloc(56)
        const inputPointer = runtime.alloc(24)
        try {
            const infoView = runtime.view(infoPointer)
            const optionsView = runtime.view(inputPointer)
            optionsView.setFloat64(0, brush.alpha, true)
            optionsView.setFloat64(8, brush.minWidthRatio, true)
            optionsView.setUint32(16, brush.pressureEnabled, true)
            optionsView.setUint32(20, 0, true)
            runtime.check(
                runtime.api.st_get_stroke(this.handle, revision, index, infoPointer),
                'get_stroke'
            )
            // 立即取出标量，后续 Rust Vec / WASM memory 扩容会使旧 DataView 失效。
            const width = infoView.getFloat64(0, true)
            const count = infoView.getUint32(44, true)
            const color = infoView.getUint32(40, true)
            const id = runtime.identity(this.handle, revision, index)
            if (/^0+$/.test(id)) throw new Error('Strial 笔划尚未分配持久身份，已停止同步')
            const rawSize = count * 32
            const brushSize = count * 24
            const rawPointer = count ? runtime.alloc(rawSize) : 0
            const brushPointer = count ? runtime.alloc(brushSize) : 0
            try {
                const written = runtime.alloc(4)
                try {
                    runtime.check(
                        runtime.api.st_read_points(
                            this.handle,
                            revision,
                            index,
                            0,
                            rawPointer,
                            count,
                            written
                        ),
                        'read_points'
                    )
                    runtime.check(
                        runtime.api.st_read_brush_points(
                            this.handle,
                            revision,
                            index,
                            0,
                            inputPointer,
                            brushPointer,
                            count,
                            written
                        ),
                        'read_brush_points'
                    )
                    runtime.check(
                        runtime.view(written).getUint32(0, true) === count ? 0 : 1,
                        'read_brush_points count'
                    )
                } finally {
                    runtime.api.st_free(written, 4)
                }
                const stroke = this.decodeStroke(width, rawPointer, brushPointer, count, id, color)
                Object.defineProperty(stroke, 'strialBrush', {
                    value: stroke.brush,
                    enumerable: false
                })
                return stroke
            } finally {
                if (count) {
                    runtime.api.st_free(rawPointer, rawSize)
                    runtime.api.st_free(brushPointer, brushSize)
                }
            }
        } finally {
            runtime.api.st_free(infoPointer, 56)
            runtime.api.st_free(inputPointer, 24)
        }
    }

    decodeStroke(width, rawPointer, brushPointer, count, id, color) {
        const runtime = this.runtime
        const raw = runtime.view(rawPointer)
        const derived = runtime.view(brushPointer)
        const round = (value) => Math.round(value * 100) / 100
        const pts = [],
            timeUs = [],
            pressureFlags = [],
            brush = []
        for (let index = 0; index < count; index++) {
            const sample = index * 32
            const x = raw.getFloat64(sample, true)
            const y = raw.getFloat64(sample + 8, true)
            const pressure = raw.getFloat32(sample + 24, true)
            const flags = raw.getUint32(sample + 28, true)
            if (flags > 1) throw new Error('Strial 笔划带有当前同步协议不能表达的切点')
            // x/y 是原生 f64，pressure 是原生 f32；额外的 round2 会让下一次派生笔刷漂移。
            pts.push(x, y, flags ? pressure : 0.5)
            timeUs.push(raw.getBigUint64(sample + 16, true).toString())
            pressureFlags.push(flags)
            const point = index * 24
            brush.push({
                x: derived.getFloat64(point, true),
                y: derived.getFloat64(point + 8, true),
                width: derived.getFloat64(point + 16, true)
            })
        }
        const opacity = Math.round(((color & 255) / 255) * 100) / 100
        return {
            id,
            tool: opacity < 1 ? 'highlighter' : 'pen',
            color: '#' + (color >>> 8).toString(16).padStart(6, '0'),
            width: round(width),
            opacity,
            pts,
            strial: { v: 1, strokeId: id, timeUs, pressureFlags },
            brush
        }
    }

    snapshot() {
        const runtime = this.runtime
        const size = runtime.alloc(4)
        try {
            if (runtime.api.st_save(this.handle, 0, 0, size) !== 4)
                throw new Error('Strial 快照查询失败')
            const capacity = runtime.view(size).getUint32(0, true)
            const pointer = runtime.alloc(capacity)
            try {
                runtime.check(runtime.api.st_save(this.handle, pointer, capacity, size), 'save')
                return new Uint8Array(runtime.memory.buffer, pointer, capacity).slice()
            } finally {
                runtime.api.st_free(pointer, capacity)
            }
        } finally {
            runtime.api.st_free(size, 4)
        }
    }

    load(bytes) {
        const pointer = this.runtime.alloc(bytes.length)
        try {
            new Uint8Array(this.runtime.memory.buffer, pointer, bytes.length).set(bytes)
            this.runtime.check(this.runtime.api.st_load(this.handle, pointer, bytes.length), 'load')
        } finally {
            this.runtime.api.st_free(pointer, bytes.length)
        }
    }

    dispose() {
        if (!this.handle) return
        this.runtime.check(this.runtime.api.st_destroy(this.handle), 'destroy')
        this.handle = 0n
    }
}
