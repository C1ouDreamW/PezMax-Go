import { readFileSync, writeFileSync, rmSync, mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'
import vue from '@vitejs/plugin-vue'

const root = dirname(fileURLToPath(import.meta.url))
const temp = join(root, '.vite-build')
const dist = join(root, 'dist')
const output = join(dist, 'study-assistant.html')
rmSync(temp, { recursive: true, force: true })
rmSync(dist, { recursive: true, force: true })
await build({
  root,
  configFile: false,
  base: './',
  plugins: [vue()],
  build: {
    outDir: temp,
    emptyOutDir: true,
    sourcemap: false,
    cssCodeSplit: false,
    modulePreload: false,
    assetsInlineLimit: 100000000,
    rollupOptions: { output: { inlineDynamicImports: true } }
  }
})
let html = readFileSync(join(temp, 'index.html'), 'utf8')
const scripts = [...html.matchAll(/<script\b[^>]*\bsrc="(\.\/assets\/[^"]+\.js)"[^>]*><\/script>/g)]
if (scripts.length !== 1) throw new Error('expected exactly one bundled script')
for (const match of scripts) {
  const js = readFileSync(join(temp, match[1]), 'utf8').replace(/<\/script/gi, '<\\/script')
  // A function replacement prevents "$&"/"$`" sequences inside bundle code
  // from being interpreted as replacement patterns.
  html = html.replace(match[0], () => `<script type="module">\n${js}\n</script>`)
}
const styles = [...html.matchAll(/<link\b[^>]*\brel="stylesheet"[^>]*\bhref="(\.\/assets\/[^"]+\.css)"[^>]*>/g)]
for (const match of styles) {
  const css = readFileSync(join(temp, match[1]), 'utf8').replace(/<\/style/gi, '<\\/style')
  html = html.replace(match[0], () => `<style>\n${css}\n</style>`)
}
if (/<script\b[^>]*\bsrc=|<link\b[^>]*\brel=["']stylesheet["']|url\(\s*["']?https?:/i.test(html)) {
  throw new Error('built DLC package still has an external resource')
}
html = html.replace('<html lang="zh-CN">', '<html lang="zh-CN" data-dlc="study-assistant">')
mkdirSync(dist, { recursive: true })
writeFileSync(output, html, { encoding: 'utf8', mode: 0o644 })
rmSync(temp, { recursive: true, force: true })
const size = Buffer.byteLength(html, 'utf8')
console.log(JSON.stringify({ output: 'dist/study-assistant.html', bytes: size, selfContained: true }))
