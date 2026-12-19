// electron.vite.config.mjs
import { defineConfig, loadEnv } from 'electron-vite'
import { resolve } from 'path'
import vue from '@vitejs/plugin-vue'
import AutoImport from 'unplugin-auto-import/vite'
// 修改这里：使用命名导入而不是默认导入
import { createSvgIconsPlugin } from 'vite-plugin-svg-icons'
import viteCompression from 'vite-plugin-compression'
import vueSetupExtend from 'unplugin-vue-setup-extend-plus/vite'

export default defineConfig(({ mode, command }) => {
    const env = loadEnv(mode, process.cwd())
    const { VITE_APP_ENV, VITE_APP_TARGET_URL } = env

    // 优先从环境变量获取后端地址，开发环境默认为 localhost
    const baseUrl = VITE_APP_TARGET_URL || 'http://127.0.0.1:9033'

    return {
        main: {
            define: {
                __PEZMAX_CATALOG_BASE_URL__: JSON.stringify(
                    /^https?:\/\//i.test(env.VITE_APP_BASE_API || '')
                        ? env.VITE_APP_BASE_API
                        : baseUrl
                ),
                __PEZMAX_DLC_SERVICE_URL__: JSON.stringify(env.VITE_DLC_SERVICE_URL || ''),
                __PEZMAX_DLC_TRUST_KEYS__: JSON.stringify((() => {
                    try {
                        const keys = JSON.parse(env.VITE_DLC_TRUST_KEYS || '{}')
                        return keys && typeof keys === 'object' && !Array.isArray(keys) ? keys : {}
                    } catch { return {} }
                })()),
                __PEZMAX_DLC_ALLOW_INSECURE_HTTP__: JSON.stringify(env.VITE_DLC_ALLOW_INSECURE_HTTP === 'true')
            },
            resolve: {
                alias: {
                    '@main': resolve('src/main')
                }
            }
        },
        preload: {
            resolve: {
                alias: {
                    '@preload': resolve('src/preload')
                }
            },
            build: {
                rollupOptions: {
                    input: {
                        index: resolve('src/preload/index.js'),
                        dlc: resolve('src/preload/dlc.js')
                    }
                }
            }
        },
        renderer: {
            base: VITE_APP_ENV === 'production' ? '/' : '/',
            resolve: {
                alias: {
                    '@': resolve('src/renderer'),
                    '~': resolve('src/renderer'),
                    '@renderer': resolve('src/renderer')
                },
                extensions: ['.mjs', '.js', '.ts', '.jsx', '.tsx', '.json', '.vue']
            },
            plugins: [
                vue(),
                // vueSetupExtend 可能有类似问题，也改用命名导入试试
                vueSetupExtend(),
                createSvgIconsPlugin({
                    iconDirs: [resolve(process.cwd(), 'src/renderer/assets/icons/svg')],
                    symbolId: 'icon-[dir]-[name]'
                }),
                viteCompression({
                    verbose: true,
                    disable: command !== 'build'
                }),
                AutoImport({
                    // 自动导入这些库的 API
                    imports: [
                        'vue',
                        'vue-router',
                        'pinia' // 如果使用 Pinia
                    ],
                    // 生成类型声明文件（TypeScript 项目）
                    dts: 'auto-imports.d.ts',
                    // 生成 ESLint 配置（如果使用 ESLint）
                    eslintrc: {
                        enabled: true,
                        filepath: './.eslintrc-auto-import.json'
                    }
                })
            ],
            server: {
                port: 80,
                host: true,
                open: false,
                proxy: {
                    '/dev-api': {
                        target: baseUrl,
                        changeOrigin: true,
                        rewrite: (p) => p.replace(/^\/dev-api/, '')
                    },
                    '^/v3/api-docs/(.*)': {
                        target: baseUrl,
                        changeOrigin: true
                    }
                }
            },
            build: {
                emptyOutDir: true,
                sourcemap: command === 'build' ? false : 'inline',
                outDir: 'out/renderer',
                assetsDir: 'assets',
                chunkSizeWarningLimit: 2000,
                rollupOptions: {
                    output: {
                        chunkFileNames: 'static/js/[name]-[hash].js',
                        entryFileNames: 'static/js/[name]-[hash].js',
                        assetFileNames: 'static/[ext]/[name]-[hash].[ext]'
                    }
                }
            },
            assetsInclude: ['**/*.wasm'],
            root: resolve('src/renderer'),
            css: {
                postcss: {
                    plugins: [
                        {
                            postcssPlugin: 'internal:charset-removal',
                            AtRule: {
                                charset: (atRule) => {
                                    if (atRule.name === 'charset') {
                                        atRule.remove()
                                    }
                                }
                            }
                        }
                    ]
                }
            }
        }
    }
})
