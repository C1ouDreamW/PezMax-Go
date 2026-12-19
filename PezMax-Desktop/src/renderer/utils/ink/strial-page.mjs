import { emptyPage, parseStoredPage } from './ink-model.mjs'
import { loadStrialRuntime, StrialDocument, createNativeStrokeId } from './strial-runtime.mjs'
import {
    legacyBrush,
    legacySamples,
    strialDocumentMetadata,
    strialSamples
} from './strial-protocol.mjs'

let runtimePromise

export async function prepareStrialPages() {
    if (!runtimePromise) runtimePromise = loadStrialRuntime()
    try {
        return await runtimePromise
    } catch (error) {
        runtimePromise = null
        throw error
    }
}

function nativeColor(stroke) {
    return (
        ((Number.parseInt(stroke.color.slice(1), 16) << 8) | Math.round(stroke.opacity * 255)) >>> 0
    )
}

function legacyHash(id) {
    // FNV-1a64 为任意旧业务 ID 提供版本化、跨设备一致的命名空间；下标和随机数都不能作迁移身份。
    let left = 0xcbf29ce484222325n,
        right = 0x9dc5792825cea07dn
    for (const byte of new TextEncoder().encode(`PezMax/legacy-stroke/v1\0${id}`)) {
        const value = BigInt(byte)
        left = BigInt.asUintN(64, (left ^ value) * 0x100000001b3n)
        right = BigInt.asUintN(64, (right ^ value) * 0x100000001b3n)
    }
    return `4${left.toString(16).padStart(16, '0').slice(1)}${right.toString(16).padStart(16, '0')}`
}

function nativeIdentity(rawId) {
    // 只有历史 18 位十六进制 ID 可逆恢复；无元数据的 32 位旧外部 ID 不能按外形直通。
    if (/^[0-9a-f]{18}$/.test(rawId)) return `10000000000000${rawId}`
    return legacyHash(rawId)
}

function wireStroke(raw, style) {
    const { brush, ...stroke } = raw
    const result = {
        ...stroke,
        id: style.id,
        tool: style.tool,
        color: style.color,
        width: style.width,
        opacity: style.opacity
    }
    // 非枚举派生值只供 SVG 呈现，不参与云端交换或双射比较。
    Object.defineProperty(result, 'strialBrush', { value: brush, enumerable: false })
    if (style.legacyId !== undefined) result.strial = { ...result.strial, legacyId: style.legacyId }
    if (style.brush) result.strial = { ...result.strial, brush: structuredClone(style.brush) }
    return result
}

export class StrialPage {
    constructor(runtime, page) {
        this.runtime = runtime
        this.document = new StrialDocument(runtime)
        this.width = page.w
        this.height = page.h
        this.metadata = page.strial ? structuredClone(page.strial) : strialDocumentMetadata()
        this.styles = new Map()
        this.active = null
    }

    /** 由 v1 JSON 构建，而不是依赖与数组下标绑定的外部 ID 表。 */
    static fromContent(runtime, content, pageNo) {
        const page = parseStoredPage(content)
        const result = new StrialPage(runtime, page)
        const allocated = new Set()
        try {
            result.document.setPageId(pageNo)
            for (const stroke of page.strokes) {
                const id = stroke.strial?.strokeId || nativeIdentity(stroke.id)
                if (allocated.has(id)) throw new Error('旧版笔画身份映射冲突，已停止覆盖原笔迹')
                allocated.add(id)
                const legacyId =
                    stroke.strial?.legacyId ??
                    (!stroke.strial && !/^[0-9a-f]{18}$/.test(stroke.id) ? stroke.id : undefined)
                result.styles.set(id, {
                    id: stroke.id,
                    tool: stroke.tool,
                    color: stroke.color,
                    width: stroke.width,
                    opacity: stroke.opacity,
                    legacyId,
                    brush: stroke.strial?.brush || legacyBrush(stroke, result.metadata.brush)
                })
                result.document.begin(stroke.width, nativeColor(stroke), id)
                result.document.append(
                    stroke.strial ? strialSamples(stroke) : legacySamples(stroke)
                )
                result.document.finish()
            }
            // 逐笔回放只是编码迁移；经同一 handle 恢复 v4 后，云端原有笔划不能成为用户新增历史。
            result.document.load(result.document.snapshot())
            result.verifyNativeSnapshot(pageNo)
            return result
        } catch (error) {
            result.dispose()
            throw error
        }
    }

    get canUndo() {
        return this.document.runtime.state(this.document.handle).canUndo
    }
    get canRedo() {
        return this.document.runtime.state(this.document.handle).canRedo
    }

    brush(tool) {
        return this.metadata.brush[tool] || this.metadata.brush.pen
    }

    projectStroke(index, revision, state) {
        if (revision !== state.revision) throw new Error('Strial 读取了不一致的 revision')
        const id = this.document.runtime.identity(this.document.handle, revision, index)
        const style = this.styles.get(id) || this.active
        if (!style) throw new Error('Strial 笔划缺少对应的外部身份')
        const raw = this.document.stroke(index, revision, style.brush || this.brush(style.tool))
        // 同一次 state/revision 中所有样本、身份与派生几何组成一个完整视图。
        return wireStroke(raw, style)
    }

    strokes(includeActive = false) {
        const state = this.document.runtime.state(this.document.handle)
        const result = []
        for (let index = 0; index < state.count; index++)
            result.push(this.projectStroke(index, state.revision, state))
        if (includeActive && state.active && state.activePoints > 0) {
            result.push(this.projectStroke(state.count, state.revision, state))
        }
        return result
    }

    liveStroke() {
        const state = this.document.runtime.state(this.document.handle)
        return state.active && state.activePoints > 0
            ? this.projectStroke(state.count, state.revision, state)
            : null
    }

    toWire() {
        const page = emptyPage(this.width, this.height)
        page.strial = structuredClone(this.metadata)
        page.strokes = this.strokes()
        return page
    }

    begin(style) {
        const id = createNativeStrokeId()
        this.active = structuredClone(style)
        this.active.nativeId = id
        this.active.brush = structuredClone(
            style.strial?.brush || legacyBrush(style, this.metadata.brush)
        )
        this.styles.set(id, this.active)
        this.document.begin(style.width, nativeColor(style), id)
        return id
    }

    append(points) {
        this.document.append(points)
    }

    finish() {
        if (!this.document.runtime.state(this.document.handle).activePoints) {
            this.cancel()
            return false
        }
        this.document.finish()
        this.active = null
        return true
    }

    cancel() {
        this.document.cancel()
        this.active = null
    }

    addStroke(stroke) {
        const localId = stroke.id
        this.begin(stroke)
        // 既有 API 和平行测试使用任意外部 ID；native style map 保留其原样，不断言 ID 是新 UUID。
        this.styles.get(this.active.nativeId).id = localId
        this.styles.get(this.active.nativeId).legacyId =
            stroke.strial?.legacyId ||
            (/^[0-9a-f]{18}$/.test(localId) || localId === this.active.nativeId
                ? undefined
                : localId)
        this.append(stroke.strial ? strialSamples(stroke) : legacySamples(stroke))
        return this.finish()
    }

    hit(x, y, radius) {
        return this.document.hitTest(x, y, radius)
    }

    eraseIndices(indices) {
        if (!this.document.eraseIndices(indices)) return false
        return true
    }

    undo() {
        if (!this.canUndo || !this.document.undo()) return false
        this.active = null
        return true
    }

    redo() {
        if (!this.canRedo || !this.document.redo()) return false
        return true
    }

    clear() {
        if (!this.strokes().length) return false
        this.document.clear()
        return true
    }

    /** 原生快照只作事务性恢复验证，绝不作为第二份云端文档。 */
    verifyNativeSnapshot(pageNo) {
        const bytes = this.document.snapshot()
        const count = this.document.runtime.state(this.document.handle).count
        if (count > 0 && new TextDecoder().decode(bytes.subarray(0, 8)) !== 'STRIAL04') {
            throw new Error('Strial 当前文档尚未具备完整持久身份')
        }
        const restored = new StrialDocument(this.runtime)
        try {
            restored.load(bytes)
            if (restored.pageId() !== BigInt(pageNo)) throw new Error('Strial 页面标识不匹配')
            const expected = this.strokes()
            for (let index = 0; index < expected.length; index++) {
                const actual = this.runtime.identity(
                    restored.handle,
                    restored.runtime.state(restored.handle).revision,
                    index
                )
                if (actual !== expected[index].strial.strokeId)
                    throw new Error('Strial 原生快照身份恢复失败')
            }
        } finally {
            restored.dispose()
        }
    }

    dispose() {
        this.document.dispose()
    }
}
