# 手写生产验收

- `npm run strial:build` 固定构建 `vendor/Strial` 的提交，更新 `src/renderer/assets/ink/` 中的 WASM 和 SHA-256 清单。
- `npm run test:ink-production` 每次重新编译 `MainEditor`、PDF.js 和 Strial，经本机 HTTP 服务加载 `out/production-mock`，不是 Vite 开发态。
- 测试与 mock 后端完全隔离，不上传真实文档，不连接生产服务器，不写真实账号。证据保存在本机 `DeepSeekHarness/test-results/ink-production-*`。
- 覆盖真实 PDF 像素、Rust 压力笔刷、原始采样、取消与捕获恢复、撤销/重做、清除恢复、HTTP 409 合并、关闭重开和账号隔离。
- CDP 模拟笔输入验证的是实际网页和引擎事件链，不代表物理手写笔、真实硬件压力或多设备实测。

默认使用项目安装依赖中的 Electron。可通过 `INK_PRODUCTION_ELECTRON_PATH` 指定本机 Electron 可执行文件，或用 `ELECTRON_OVERRIDE_DIST_PATH` 复用同主版本的工具链。结果、异常、输入事件和截图在每次运行独立的 `summary.json` 与 PNG 中。
