import { dirname, join } from 'node:path'

function getItemFilename(item) {
  try {
    return item.getFilename() || 'download.pdf'
  } catch {
    return 'download.pdf'
  }
}

function getItemMimeType(item) {
  try {
    return String(item.getMimeType() || '').split(';', 1)[0].trim().toLowerCase()
  } catch {
    return ''
  }
}

export function isPdfDownload(item) {
  const filename = getItemFilename(item).toLowerCase()
  return getItemMimeType(item) === 'application/pdf' || filename.endsWith('.pdf')
}

export function createNativePdfDownloadHandler({
  loadSettings,
  getDownloadsPath,
  fs,
  activeDownloads,
  safeDownloadName,
  nextAvailableDownloadPath,
  logger = console
}) {
  return (event, item) => {
    if (!isPdfDownload(item)) return

    const settings = loadSettings()
    const saveDir = settings.downloadPath || getDownloadsPath()
    let fileName
    try {
      fileName = safeDownloadName(getItemFilename(item))
    } catch (error) {
      logger.warn('原生 PDF 下载文件名无效，使用默认文件名:', error)
      fileName = 'download.pdf'
    }

    const defaultPath = join(saveDir, fileName)
    if (!settings.silentDownload) {
      item.setSaveDialogOptions({
        defaultPath,
        title: '保存文件',
        buttonLabel: '保存'
      })
      return
    }

    let finalSavePath = ''
    try {
      finalSavePath = nextAvailableDownloadPath(
        defaultPath,
        candidate => fs.existsSync(candidate) || activeDownloads.has(candidate)
      )
      fs.mkdirSync(dirname(finalSavePath), { recursive: true })
      activeDownloads.add(finalSavePath)
      item.setSavePath(finalSavePath)
    } catch (error) {
      if (finalSavePath) activeDownloads.delete(finalSavePath)
      event.preventDefault()
      logger.error('接管原生 PDF 下载失败:', error)
      return
    }

    item.once('done', () => {
      activeDownloads.delete(finalSavePath)
    })
  }
}
