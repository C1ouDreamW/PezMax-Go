// 当前笔迹视图注册的离开守卫：路由树外的标签栏、文件树和账号退出共用。
// 模块不依赖 Vue，也不替业务决定“是否放弃”，把失败交回可见的界面处理。
let activeGuard = null

export function registerInkNavigationGuard(guard) {
    activeGuard = guard
    return () => {
        if (activeGuard === guard) activeGuard = null
    }
}

export async function confirmInkNavigation() {
    return activeGuard ? (await activeGuard()) !== false : true
}

export function createInkFlushGuard(getStore, confirmDiscard) {
    let pending = null
    return () => {
        if (pending) return pending
        pending = (async () => {
            const store = getStore()
            if (!store?.hasUnsaved()) return true
            try {
                await store.flush()
                if (store.hasUnsaved()) throw new Error('仍有未同步的笔迹')
                return true
            } catch (error) {
                if (!(await confirmDiscard(error))) return false
                // 明确放弃后停止自动重试；dispose 不应把已放弃的修改再次上传。
                store.abandonUnsaved()
                return true
            }
        })().finally(() => {
            pending = null
        })
        return pending
    }
}
