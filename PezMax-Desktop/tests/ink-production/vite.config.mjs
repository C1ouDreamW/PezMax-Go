import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import AutoImport from 'unplugin-auto-import/vite'
import { createSvgIconsPlugin } from 'vite-plugin-svg-icons'
import { resolve } from 'node:path'

const desktop = resolve(import.meta.dirname, '../..')
export default defineConfig({
    root: import.meta.dirname,
    base: './',
    assetsInclude: ['**/*.wasm'],
    resolve: {
        alias: { '@': resolve(desktop, 'src/renderer') },
        extensions: ['.mjs', '.js', '.ts', '.jsx', '.tsx', '.json', '.vue']
    },
    plugins: [
        vue(),
        AutoImport({ imports: ['vue', 'vue-router', 'pinia'] }),
        createSvgIconsPlugin({
            iconDirs: [resolve(desktop, 'src/renderer/assets/icons/svg')],
            symbolId: 'icon-[dir]-[name]'
        })
    ],
    build: {
        outDir: resolve(desktop, 'out/production-mock'),
        emptyOutDir: true,
        sourcemap: false,
        target: 'chrome138',
        chunkSizeWarningLimit: 3500,
        rollupOptions: { input: resolve(import.meta.dirname, 'index.html') }
    }
})
