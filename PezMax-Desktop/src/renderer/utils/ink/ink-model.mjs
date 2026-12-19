// 手写笔记数据模型（纯函数，无 DOM 依赖，node --test 可直接测）。
//
// 页文档格式 v1（服务端只校验外形、原样存取，见 k_admin datum_ink.go）：
//   { v: 1, w, h, strokes: [{ id, tool, color, width, opacity, pts: [x, y, p, ...] }] }
// - 坐标是 PDF 页坐标（pt，原点左上，未缩放 viewport），与屏幕像素、缩放无关；
//   缩放与窗口变化只影响显示，不改数据。
// - pts 保留旧客户端可读的兼容压力；有 Strial v1 元数据时以其中的
//   pressureFlags、timeUs 和 128 位 strokeId 为准，无压力不能伪装成 0.5。
// - 笔画一经落笔不可变：编辑只有「新增整笔 / 删除整笔」，多端合并因此可以
//   按笔画 id 做精确的三方集合合并（mergeStrokes）。
// SVG 只是显示层的派生产物，不作为存储真源：原始点与压感才能保证再编辑保真。
import { validateStrialContent } from './strial-protocol.mjs'

export const INK_FORMAT_VERSION = 1
export const INK_TOOLS = Object.freeze(['pen', 'highlighter'])
export const INK_MAX_STROKES = 20000
const MIN_POINT_DISTANCE = 0.35 // pt；更密的采样对显示无增益，只增体积

const round2 = (value) => Math.round(value * 100) / 100
const clamp = (value, min, max) => Math.min(max, Math.max(min, value))
const isFiniteNumber = (value) => typeof value === 'number' && Number.isFinite(value)

export function createStrokeId(random = globalThis.crypto) {
    const bytes = new Uint8Array(9)
    if (random?.getRandomValues) random.getRandomValues(bytes)
    else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
    return Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('')
}

export function emptyPage(width, height) {
    return { v: INK_FORMAT_VERSION, w: round2(width), h: round2(height), strokes: [] }
}

/** 起一笔：tool/color/width/opacity 落笔时固定，之后不再改变。 */
export function createStroke(
    { tool = 'pen', color = '#1f2937', width = 2, opacity, strial } = {},
    id = createStrokeId()
) {
    const safeTool = INK_TOOLS.includes(tool) ? tool : 'pen'
    const stroke = {
        id,
        tool: safeTool,
        color: /^#[0-9a-f]{6}$/i.test(color) ? color.toLowerCase() : '#1f2937',
        width: round2(clamp(Number(width) || 2, 0.2, 64)),
        opacity: round2(clamp(opacity ?? (safeTool === 'highlighter' ? 0.35 : 1), 0.05, 1)),
        pts: []
    }
    if (strial !== undefined) stroke.strial = structuredClone(strial)
    return stroke
}

/** 供兼容层构造样本；实时输入必须直接走 Strial，不再用 0.35pt 丢弃末点或压感变化。 */
/** 追加采样点；与上一点过近时丢弃（返回 false）。 */
export function appendPoint(stroke, x, y, pressure = 0.5) {
    if (!isFiniteNumber(x) || !isFiniteNumber(y)) return false
    const p = clamp(isFiniteNumber(pressure) ? pressure : 0.5, 0, 1)
    const { pts } = stroke
    const n = pts.length
    if (n >= 3) {
        const dx = x - pts[n - 3]
        const dy = y - pts[n - 2]
        if (dx * dx + dy * dy < MIN_POINT_DISTANCE * MIN_POINT_DISTANCE) return false
    }
    pts.push(round2(x), round2(y), round2(p))
    return true
}

/** 归一一页内容：容忍 null（新页）与缺字段，丢弃形状不合法的笔画。 */
export function parsePage(content, width = 0, height = 0) {
    const page = emptyPage(content?.w || width, content?.h || height)
    if (content?.strial !== undefined) page.strial = structuredClone(content.strial)
    if (!content || typeof content !== 'object' || content.v !== INK_FORMAT_VERSION) return page
    if (!Array.isArray(content.strokes)) return page
    for (const raw of content.strokes) {
        if (!raw || typeof raw.id !== 'string' || !raw.id || !Array.isArray(raw.pts)) continue
        if (raw.pts.length < 3 || raw.pts.length % 3 !== 0 || !raw.pts.every(isFiniteNumber))
            continue
        const stroke = createStroke(raw, raw.id)
        stroke.pts = raw.pts.slice()
        page.strokes.push(stroke)
    }
    return page
}

// 云端可信边界：null 才是新页；非空未知版本、丢笔画或重复 ID 都必须停止保存。
// 不能复用宽松的 parsePage 后继续整页覆盖，否则旧客户端会误删新版本数据。
export function parseStoredPage(content, width = 0, height = 0) {
    if (content === null || content === undefined) return emptyPage(width, height)
    if (typeof content !== 'object' || Array.isArray(content) || content.v !== INK_FORMAT_VERSION) {
        throw new Error('云端笔记版本不受支持，请升级客户端；原内容未被覆盖')
    }
    const w = content.w ?? width
    const h = content.h ?? height
    if (
        !isFiniteNumber(w) ||
        !isFiniteNumber(h) ||
        w <= 0 ||
        h <= 0 ||
        !Array.isArray(content.strokes)
    ) {
        throw new Error('云端笔记页面尺寸或笔画结构异常，已停止读取以保护原数据')
    }
    const page = parsePage(content, w, h)
    if (page.strokes.length !== content.strokes.length) {
        throw new Error('云端笔记含有无法完整读取的笔画，已停止读取以保护原数据')
    }
    const ids = new Set()
    for (const stroke of page.strokes) {
        if (ids.has(stroke.id)) throw new Error('云端笔记含有重复笔画标识，已停止自动合并')
        ids.add(stroke.id)
    }
    validateStrialContent(page)
    return page
}

/** 生成上传用的页文档（深拷贝，之后本地继续编辑不影响已发出的快照）。 */
export function serializePage(page) {
    const result = {
        v: INK_FORMAT_VERSION,
        w: round2(page.w),
        h: round2(page.h),
        strokes: page.strokes.map((stroke) => ({
            id: stroke.id,
            tool: stroke.tool,
            color: stroke.color,
            width: stroke.width,
            opacity: stroke.opacity,
            pts: stroke.pts.slice()
        }))
    }
    if (page.strial !== undefined) result.strial = structuredClone(page.strial)
    for (let i = 0; i < result.strokes.length; i++) {
        if (page.strokes[i].strial !== undefined)
            result.strokes[i].strial = structuredClone(page.strokes[i].strial)
    }
    return result
}

// ---------------------------------------------------------------------------
// 渲染：SVG path
// ---------------------------------------------------------------------------

// 以下 legacy fallback 用于旧 JSON 与原有单元夹具；实际笔记使用 Strial 的 strialBrush。
/** 旧 v1 的压感线宽倍率；不再作为 Strial 页面的笔迹渲染真源。 */
export const pressureScale = (p) => 0.4 + 1.2 * clamp(p, 0, 1)

function strokePoints(stroke) {
    if (stroke.strialBrush) return stroke.strialBrush
    const out = []
    for (let i = 0; i + 2 < stroke.pts.length; i += 3) {
        out.push({ x: stroke.pts[i], y: stroke.pts[i + 1], p: stroke.pts[i + 2] })
    }
    // 三点滑动平均抹掉采样抖动；首尾保持原位，笔画不缩短。
    if (out.length < 3) return out
    return out.map((point, i) => {
        if (i === 0 || i === out.length - 1) return point
        const a = out[i - 1]
        const b = out[i + 1]
        return {
            x: (a.x + point.x * 2 + b.x) / 4,
            y: (a.y + point.y * 2 + b.y) / 4,
            p: (a.p + point.p * 2 + b.p) / 4
        }
    })
}

const fmt = (value) => {
    const rounded = Math.round(value * 100) / 100
    return Object.is(rounded, -0) ? '0' : String(rounded)
}

function circlePath(x, y, r) {
    return `M${fmt(x - r)} ${fmt(y)}a${fmt(r)} ${fmt(r)} 0 1 0 ${fmt(r * 2)} 0a${fmt(r)} ${fmt(r)} 0 1 0 ${fmt(-r * 2)} 0Z`
}

function smoothThrough(points) {
    if (points.length === 1) return ''
    let d = ''
    for (let i = 1; i < points.length - 1; i++) {
        const mx = (points[i].x + points[i + 1].x) / 2
        const my = (points[i].y + points[i + 1].y) / 2
        d += `Q${fmt(points[i].x)} ${fmt(points[i].y)} ${fmt(mx)} ${fmt(my)}`
    }
    const last = points[points.length - 1]
    return d + `L${fmt(last.x)} ${fmt(last.y)}`
}

/**
 * 钢笔：按压感变宽的填充轮廓（左右偏移线 + 圆头），用 fill 渲染。
 * 荧光笔不走这里，见 strokeCenterPath。
 */
export function strokeOutlinePath(stroke) {
    const points = strokePoints(stroke)
    if (points.length === 0) return ''
    const radius = (point) =>
        point.width !== undefined
            ? Math.max(0.1, point.width / 2)
            : Math.max(0.1, (stroke.width * pressureScale(point.p)) / 2)
    if (points.length === 1) return circlePath(points[0].x, points[0].y, radius(points[0]))
    const left = []
    const right = []
    for (let i = 0; i < points.length; i++) {
        const prev = points[Math.max(0, i - 1)]
        const next = points[Math.min(points.length - 1, i + 1)]
        let tx = next.x - prev.x
        let ty = next.y - prev.y
        const length = Math.hypot(tx, ty) || 1
        tx /= length
        ty /= length
        const r = radius(points[i])
        left.push({ x: points[i].x - ty * r, y: points[i].y + tx * r })
        right.push({ x: points[i].x + ty * r, y: points[i].y - tx * r })
    }
    const endR = radius(points[points.length - 1])
    const startR = radius(points[0])
    const backward = right.slice().reverse()
    return (
        `M${fmt(left[0].x)} ${fmt(left[0].y)}` +
        smoothThrough(left) +
        `A${fmt(endR)} ${fmt(endR)} 0 0 0 ${fmt(backward[0].x)} ${fmt(backward[0].y)}` +
        smoothThrough(backward) +
        `A${fmt(startR)} ${fmt(startR)} 0 0 0 ${fmt(left[0].x)} ${fmt(left[0].y)}Z`
    )
}

/** 荧光笔：等宽中心线，用 stroke 渲染（半透明叠加不会因轮廓自交出现深色斑）。 */
export function strokeCenterPath(stroke) {
    const points = strokePoints(stroke)
    if (points.length === 0) return ''
    if (points.length === 1) return `M${fmt(points[0].x)} ${fmt(points[0].y)}l0.01 0`
    return `M${fmt(points[0].x)} ${fmt(points[0].y)}` + smoothThrough(points)
}

/** 统一的 SVG 属性：组件与 SVG 导出共用，保证两处显示一致。 */
export function strokeSvgAttributes(stroke) {
    if (stroke.tool === 'highlighter') {
        return {
            d: strokeCenterPath(stroke),
            fill: 'none',
            stroke: stroke.color,
            'stroke-width': fmt(stroke.width),
            'stroke-linecap': 'round',
            'stroke-linejoin': 'round',
            opacity: fmt(stroke.opacity)
        }
    }
    return { d: strokeOutlinePath(stroke), fill: stroke.color, opacity: fmt(stroke.opacity) }
}

const escapeAttribute = (value) =>
    String(value).replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;')

/** 派生一页的独立 SVG 文本（导出 / 缩略图用，不回写存储）。 */
export function pageToSvg(page) {
    const body = page.strokes
        .map((stroke) => {
            const attributes = Object.entries(strokeSvgAttributes(stroke))
                .map(([key, value]) => `${key}="${escapeAttribute(value)}"`)
                .join(' ')
            return `<path ${attributes}/>`
        })
        .join('')
    return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${fmt(page.w)} ${fmt(page.h)}" width="${fmt(page.w)}" height="${fmt(page.h)}">${body}</svg>`
}

// ---------------------------------------------------------------------------
// 擦除命中
// ---------------------------------------------------------------------------

function distanceToSegmentSquared(px, py, ax, ay, bx, by) {
    const dx = bx - ax
    const dy = by - ay
    const lengthSquared = dx * dx + dy * dy
    let t = lengthSquared ? ((px - ax) * dx + (py - ay) * dy) / lengthSquared : 0
    t = clamp(t, 0, 1)
    const x = ax + t * dx - px
    const y = ay + t * dy - py
    return x * x + y * y
}

/** 整笔擦除：橡皮圆（页坐标半径）碰到笔画任意一段即命中。 */
export function hitStroke(stroke, x, y, radius) {
    const { pts } = stroke
    if (pts.length < 3) return false
    const reach = radius + (stroke.width * pressureScale(1)) / 2
    const reachSquared = reach * reach
    if (pts.length === 3) {
        return (pts[0] - x) ** 2 + (pts[1] - y) ** 2 <= reachSquared
    }
    for (let i = 3; i + 2 < pts.length; i += 3) {
        if (
            distanceToSegmentSquared(x, y, pts[i - 3], pts[i - 2], pts[i], pts[i + 1]) <=
            reachSquared
        ) {
            return true
        }
    }
    return false
}

/**
 * 橡皮扫过一段（from → to，页坐标）命中的笔画 id。指针事件是离散采样，
 * 快速一扫两次采样可能相隔几十 pt，只测采样点会漏掉中间压过的笔画，
 * 因此沿线段按半径的一半步进逐点检测。
 */
export function strokesHitAlong(strokes, from, to, radius) {
    const distance = from ? Math.hypot(to.x - from.x, to.y - from.y) : 0
    const steps = Math.max(1, Math.ceil(distance / Math.max(radius / 2, 0.5)))
    const hits = new Set()
    for (let i = 0; i <= steps; i++) {
        const t = from ? i / steps : 1
        const x = from ? from.x + (to.x - from.x) * t : to.x
        const y = from ? from.y + (to.y - from.y) * t : to.y
        for (const stroke of strokes) {
            if (!hits.has(stroke.id) && hitStroke(stroke, x, y, radius)) hits.add(stroke.id)
        }
    }
    return hits
}

// ---------------------------------------------------------------------------
// 多端合并
// ---------------------------------------------------------------------------

/**
 * 三方合并（笔画不可变，按 id 做集合运算）：
 * - base：上次与服务端一致时的笔画 id 集合；
 * - local：本机当前笔画；server：服务端当前笔画。
 * 结果 = 服务端笔画 − 本机已删的（在 base 而不在 local）
 *       + 本机新增的（不在 base 也不在 server），服务端顺序在前。
 * 服务端删掉、本机未改动的笔画不会复活。
 */
export function mergeStrokes(baseIds, local, server) {
    const base = baseIds instanceof Set ? baseIds : new Set(baseIds)
    const localIds = new Set(local.map((stroke) => stroke.id))
    const serverIds = new Set(server.map((stroke) => stroke.id))
    for (const stroke of local) {
        const remote = server.find((candidate) => candidate.id === stroke.id)
        if (remote) {
            // 旧 v1 没保存 Strial 元数据；投影生成的新 nativeId 不是旧 ID 变化。
            // 已带 Strial 元数据的两份内容则必须逐字段一致，不能把同一实体换成另一身份。
            const equivalent =
                stroke.strial && remote.strial
                    ? JSON.stringify(remote) === JSON.stringify(stroke)
                    : JSON.stringify({ ...stroke, strial: undefined }) ===
                      JSON.stringify({ ...remote, strial: undefined })
            if (!equivalent) throw new Error('多端同时修改了同一笔，已停止自动合并以保护原笔迹')
        }
    }
    const merged = server.filter((stroke) => !(base.has(stroke.id) && !localIds.has(stroke.id)))
    for (const stroke of local) {
        if (!base.has(stroke.id) && !serverIds.has(stroke.id)) merged.push(stroke)
    }
    return merged
}
