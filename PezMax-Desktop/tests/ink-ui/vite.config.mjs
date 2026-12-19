import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import AutoImport from 'unplugin-auto-import/vite'

const fromHere = (suffix) => fileURLToPath(new URL(suffix, import.meta.url))

// 独立根目录只挂载真实 PdfInkViewer；别名仍指向仓内生产源码。
export default defineConfig({
    root: fromHere('./'),
    base: '/',
    publicDir: false,
    plugins: [
        vue(),
        AutoImport({
            imports: ['vue', 'vue-router', 'pinia'],
            dts: false
        })
    ],
    resolve: {
        alias: {
            '@': fromHere('../../src/renderer')
        },
        extensions: ['.mjs', '.js', '.ts', '.jsx', '.tsx', '.json', '.vue']
    },
    server: {
        host: '127.0.0.1',
        strictPort: true
    },
    optimizeDeps: {
        include: ['pdfjs-dist/legacy/build/pdf.mjs']
    },
    build: {
        outDir: fromHere('./dist'),
        emptyOutDir: true
    }
})
