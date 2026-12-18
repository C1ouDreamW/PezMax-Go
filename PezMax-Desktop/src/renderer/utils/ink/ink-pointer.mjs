import { appendPoint } from './ink-model.mjs'

// 不能复用落笔时的 rect：书写期间的滚动、缩放、窗口 resize 都会移动页面。
export function pointerPagePoint(sample, page, rect) {
    if (!rect || rect.width <= 0 || rect.height <= 0) return null
    return {
        x: ((sample.clientX - rect.left) / rect.width) * page.w,
        y: ((sample.clientY - rect.top) / rect.height) * page.h
    }
}

export function appendPointerSamples(stroke, samples, page, getRect, getPressure) {
    // 每个合并采样都走同一转换；up 与 move 使用此函数，避免漏掉收笔末段。
    for (const sample of samples) {
        const point = pointerPagePoint(sample, page, getRect(sample))
        if (point) appendPoint(stroke, point.x, point.y, getPressure(sample))
    }
}
