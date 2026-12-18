const { app, BrowserWindow } = require('electron')
const { join } = require('node:path')

const url = process.env.INK_PRODUCTION_URL
const output = process.env.INK_PRODUCTION_OUTPUT
if (!url || !output) throw new Error('本机 mock 测试参数不完整')
app.disableHardwareAcceleration()
app.setPath('userData', join(output, 'electron-profile'))
console.log(`INK_PRODUCTION_RUNTIME ${JSON.stringify(process.versions)}`)

app.whenReady()
    .then(async () => {
        const window = new BrowserWindow({
            width: 1240,
            height: 920,
            show: false,
            webPreferences: {
                sandbox: true,
                contextIsolation: true,
                nodeIntegration: false,
                webSecurity: true
            }
        })
        window.on('closed', () => app.quit())
        await window.loadURL(url)
        window.show()
    })
    .catch((error) => {
        console.error(error)
        app.exit(1)
    })
app.on('window-all-closed', () => app.quit())
