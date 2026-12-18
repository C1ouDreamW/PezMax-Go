// 指针只负责视口变换和输入来源标记；样本直接交给 Strial，不丢末点或压力变化。
export function pointerPagePoint(sample, page, rect) {
    if (!rect || rect.width <= 0 || rect.height <= 0) return null
    return {
        x: ((sample.clientX - rect.left) / rect.width) * page.w,
        y: ((sample.clientY - rect.top) / rect.height) * page.h
    }
}

export function pressureFromPointer(sample) {
    // PointerEvent 没有硬件压力能力位；宿主只把笔输入的值视为真实压力。
    const real =
        sample.pointerType === 'pen' &&
        typeof sample.pressure === 'number' &&
        Number.isFinite(sample.pressure)
    if (real && (sample.pressure < 0 || sample.pressure > 1)) throw new Error('手写笔压力超出 0..1')
    return { pressure: real ? sample.pressure : 0, flags: real ? 1 : 0 }
}

export function pointerSamples(samples, page, getRect) {
    const output = []
    for (const sample of samples) {
        const point = pointerPagePoint(sample, page, getRect(sample))
        if (!point) continue
        if (!Number.isFinite(sample.timeStamp) || sample.timeStamp < 0)
            throw new Error('笔迹时间戳无效')
        output.push({
            ...point,
            ...pressureFromPointer(sample),
            timeUs: BigInt(Math.round(sample.timeStamp * 1000))
        })
    }
    return output
}
