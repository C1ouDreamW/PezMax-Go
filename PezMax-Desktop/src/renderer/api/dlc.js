export async function dlcCall(method, ...args) {
  const bridge = window.electronAPI?.dlc
  if (typeof bridge?.[method] !== 'function') throw new Error('请在完整的 PezMax 桌面客户端中使用 DLC 中心')
  const result = await bridge[method](...args)
  if (!result?.ok) {
    const error = new Error(result?.error || 'DLC 操作失败，请稍后重试')
    if (result?.code) error.code = result.code
    if (result?.status) error.status = result.status
    if (Number.isFinite(result?.currentRevision)) error.currentRevision = result.currentRevision
    throw error
  }
  return result.data
}

export function dlcErrorText(error) {
  return error?.message || 'DLC 操作失败，请稍后重试'
}
