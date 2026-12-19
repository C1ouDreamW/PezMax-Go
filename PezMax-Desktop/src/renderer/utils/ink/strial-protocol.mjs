// 云端 v1 中 Strial 的扩展：每点是原始坐标和兼容压力 + 完整时间 / presence；
// 不把完整 WASM 快照当作第二份云端真源。
export const STRIAL_PROTOCOL_VERSION = 1
export const STRIAL_BRUSHES = Object.freeze({
    pen: Object.freeze({ alpha: 0.85, minWidthRatio: 0.2, pressureEnabled: 1 }),
    highlighter: Object.freeze({ alpha: 1, minWidthRatio: 1, pressureEnabled: 0 })
})

const finite = (value) => typeof value === 'number' && Number.isFinite(value)
const invalid = (message) => {
    throw new Error(`Strial ${message}，已停止覆盖原笔迹`)
}
const legacyTime = /^(?:0|[1-9][0-9]{0,19})$/

function brush(value) {
    return (
        value &&
        typeof value === 'object' &&
        finite(value.alpha) &&
        value.alpha > 0 &&
        value.alpha <= 1 &&
        finite(value.minWidthRatio) &&
        value.minWidthRatio > 0 &&
        value.minWidthRatio <= 1 &&
        (value.pressureEnabled === 0 || value.pressureEnabled === 1)
    )
}

export function strialDocumentMetadata() {
    return {
        v: STRIAL_PROTOCOL_VERSION,
        abi: 1,
        brush: {
            pen: { ...STRIAL_BRUSHES.pen },
            highlighter: { ...STRIAL_BRUSHES.highlighter }
        }
    }
}

export function validateStrialContent(page) {
    const hasRoot = page.strial !== undefined
    const hasStroke = page.strokes.some((stroke) => stroke.strial !== undefined)
    if (!hasRoot && !hasStroke) return // 纯旧 v1：按明确的兼容规则导入。
    const root = page.strial
    if (!root || root.v !== 1 || root.abi !== 1 || root.v !== STRIAL_PROTOCOL_VERSION) {
        invalid('元数据版本不受支持')
    }
    if (!brush(root.brush?.pen) || !brush(root.brush?.highlighter)) invalid('笔刷配置无效')
    const nativeIds = new Set()
    for (const stroke of page.strokes) {
        const data = stroke.strial
        if (!data || data.v !== 1) invalid('元数据不完整或版本不受支持')
        if (
            !/^[0-9a-f]{32}$/.test(data.strokeId) ||
            /^0+$/.test(data.strokeId) ||
            nativeIds.has(data.strokeId)
        )
            invalid('身份映射不是单射')
        if (data.legacyId !== undefined && data.legacyId !== stroke.id)
            invalid('旧版身份映射不一致')
        if (data.brush !== undefined && !brush(data.brush)) invalid('笔划的笔刷配置无效')
        nativeIds.add(data.strokeId)
        const count = stroke.pts.length / 3
        if (
            !Array.isArray(data.timeUs) ||
            !Array.isArray(data.pressureFlags) ||
            data.timeUs.length !== count ||
            data.pressureFlags.length !== count
        )
            invalid('采样元数据长度不匹配')
        let last = -1n
        for (let i = 0; i < count; i++) {
            if (!legacyTime.test(data.timeUs[i])) invalid('时间戳无效')
            const time = BigInt(data.timeUs[i])
            if (time > 0xffffffffffffffffn || time < last) invalid('时间戳逆序或越界')
            last = time
            if (data.pressureFlags[i] !== 0 && data.pressureFlags[i] !== 1) invalid('压力标志无效')
        }
    }
}

export function legacySamples(stroke) {
    const unavailable = stroke.pts.every((value, index) => index % 3 !== 2 || value === 0.5)
    const result = []
    for (let i = 0; i < stroke.pts.length; i += 3) {
        // 旧鼠标全为 0.5，不能伪称当时读取到了真实压力。其他旧压力无法恢复 presence，
        // 兼容读取保留其数值；恒定 0.5 轨迹另以 pressureEnabled=0 保持原线宽。
        result.push({
            x: stroke.pts[i],
            y: stroke.pts[i + 1],
            timeUs: BigInt((i / 3) * 16000),
            pressure: unavailable ? 0 : stroke.pts[i + 2],
            flags: unavailable ? 0 : 1
        })
    }
    return result
}

export function legacyBrush(stroke, defaults) {
    const value = { ...(defaults[stroke.tool] || defaults.pen) }
    // 新笔尚无样本，不能把空数组的 every() 当成旧鼠标压力证据，否则真实压感会被关闭。
    if (
        stroke.pts?.length > 0 &&
        stroke.pts.every((sample, index) => index % 3 !== 2 || sample === 0.5)
    )
        value.pressureEnabled = 0
    return value
}

export function strialSamples(stroke) {
    const meta = stroke.strial
    return Array.from({ length: stroke.pts.length / 3 }, (_, index) => ({
        x: stroke.pts[index * 3],
        y: stroke.pts[index * 3 + 1],
        timeUs: BigInt(meta.timeUs[index]),
        pressure: meta.pressureFlags[index] ? stroke.pts[index * 3 + 2] : 0,
        flags: meta.pressureFlags[index]
    }))
}
