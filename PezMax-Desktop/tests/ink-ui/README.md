# 笔迹界面冒烟

该目录启动独立 Vite + Electron，只挂载真实的 `PdfInkViewer`，通过 Pointer Events 驱动两页混尺寸 PDF（第二页旋转 90°）。不启动前端登录页，也不访问真实平台 PDF。

## 运行

先完成项目的正常依赖安装，再在 `PezMax-Desktop` 执行：

```powershell
npm run test:ink-ui
```

若本机依赖包没有下载 Electron 可执行文件，可通过 `INK_SMOKE_ELECTRON_PATH` 指定与项目匹配的 Electron 39.8.6。运行器会清除子进程的 `ELECTRON_RUN_AS_NODE`，避免误入 Node 模式。

```powershell
$env:INK_SMOKE_ELECTRON_PATH='C:\path\to\electron.exe'
npm run test:ink-ui
```

每轮写入 `%LOCALAPPDATA%\DeepSeekHarness\test-results\ink-ui-<时间戳>-<PID>`，包含 `summary.json`、wide/narrow/error PNG 和运行日志。退出时关闭 Electron 与 Vite，无需手工停止常驻服务。

## 证据边界

- 验证真实 PDF.js canvas 像素、SVG path、收笔末点、revision 1–6、撤销/重做、整笔擦除、缩放、同 API 重开恢复、390px 控件可达、保存失败及显式放弃离开。
- UI 通过组件的 `api` prop 注入内存 API；失败在写入前发生，不能据此宣称真实后端成功。后端由 `go test` 和受 `KADMIN_TEST_MIGRATION_DSN` 保护的一次性 PostgreSQL 16 集成测试单独验证。
- Python `generate-fixture.py` 可幂等重建同一份纯矢量 `ink-smoke.pdf`，不把用户资料或真实笔迹写进测试夹具。
