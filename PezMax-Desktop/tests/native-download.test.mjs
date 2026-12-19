import assert from 'node:assert/strict'
import { EventEmitter } from 'node:events'
import path from 'node:path'
import test from 'node:test'
import { createNativePdfDownloadHandler, isPdfDownload } from '../src/main/main-utils/native-download.mjs'

function item({ filename = 'report.pdf', mime = 'application/pdf' } = {}) {
  const value = new EventEmitter()
  value.getFilename = () => filename
  value.getMimeType = () => mime
  value.setSavePath = (savePath) => { value.savePath = savePath }
  value.setSaveDialogOptions = (options) => { value.dialogOptions = options }
  return value
}

function handler({ silentDownload = true, existing = [], active = [] } = {}) {
  const files = new Set(existing)
  const activeDownloads = new Set(active)
  const fs = {
    existsSync: (candidate) => files.has(candidate),
    mkdirSync: (directory, options) => { fs.created = { directory, options } }
  }
  const logs = []
  const downloadHandler = createNativePdfDownloadHandler({
    loadSettings: () => ({ silentDownload, downloadPath: 'downloads' }),
    getDownloadsPath: () => 'fallback-downloads',
    fs,
    activeDownloads,
    safeDownloadName: (name) => name.replaceAll('..', ''),
    nextAvailableDownloadPath: (destination, exists) => {
      if (!exists(destination)) return destination
      return `${destination.replace(/\.pdf$/, '')} (1).pdf`
    },
    logger: { warn: (...args) => logs.push(['warn', ...args]), error: (...args) => logs.push(['error', ...args]) }
  })
  return { downloadHandler, fs, activeDownloads, logs }
}

test('only PDF MIME types or filenames are intercepted', () => {
  assert.equal(isPdfDownload(item()), true)
  assert.equal(isPdfDownload(item({ filename: 'report.bin', mime: 'application/pdf' })), true)
  assert.equal(isPdfDownload(item({ filename: 'report.pdf', mime: 'application/octet-stream' })), true)
  assert.equal(isPdfDownload(item({ filename: 'report.zip', mime: 'application/zip' })), false)
})

test('silent PDF downloads use the configured directory and avoid collisions', () => {
  const { downloadHandler, activeDownloads, fs } = handler({ existing: [path.join('downloads', 'report.pdf')] })
  const value = item()
  downloadHandler({}, value)
  assert.equal(value.savePath, path.join('downloads', 'report (1).pdf'))
  assert.deepEqual(fs.created, { directory: 'downloads', options: { recursive: true } })
  assert.equal(activeDownloads.has(value.savePath), true)
  value.emit('done', {}, 'completed')
  assert.equal(activeDownloads.size, 0)
})

test('non-silent PDF downloads retain Electron save dialog with configured default path', () => {
  const { downloadHandler } = handler({ silentDownload: false })
  const value = item()
  downloadHandler({}, value)
  assert.deepEqual(value.dialogOptions, {
    defaultPath: path.join('downloads', 'report.pdf'),
    title: '保存文件',
    buttonLabel: '保存'
  })
  assert.equal(value.savePath, undefined)
})

test('a path setup failure cancels the native download and releases reservation', () => {
  const event = { prevented: false, preventDefault() { this.prevented = true } }
  const value = item()
  const { downloadHandler, activeDownloads, logs } = handler()
  value.setSavePath = () => { throw new Error('cannot set path') }
  downloadHandler(event, value)
  assert.equal(event.prevented, true)
  assert.equal(activeDownloads.size, 0)
  assert.equal(logs[0][0], 'error')
})
