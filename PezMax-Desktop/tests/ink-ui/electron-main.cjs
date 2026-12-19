const { app, BrowserWindow } = require('electron')
const { join } = require('node:path')

const url = process.env.INK_SMOKE_URL
const output = process.env.INK_SMOKE_OUTPUT
if (!url || !output) throw new Error('INK_SMOKE_URL and INK_SMOKE_OUTPUT are required')

app.disableHardwareAcceleration()
const profile = join(output, 'electron-profile')
app.setPath('userData', profile)
console.log(`INK_RUNTIME ${JSON.stringify(process.versions)}`)

let window
async function createSmokeWindow() {
    window = new BrowserWindow({
        width: 1000,
        height: 900,
        useContentSize: true,
        show: true,
        backgroundColor: '#f5f5f5',
        webPreferences: {
            nodeIntegration: false,
            contextIsolation: true,
            sandbox: true
        }
    })
    window.on('closed', () => {
        window = null
    })
    await window.loadURL(url)
}

app.whenReady().then(createSmokeWindow).catch((error) => {
    console.error(error)
    app.exit(1)
})
app.on('window-all-closed', () => app.quit())
