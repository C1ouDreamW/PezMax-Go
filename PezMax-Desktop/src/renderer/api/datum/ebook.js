import request from '@/utils/request'

// 查询电子书列表（匿名可读，仅已上架；keyword 匹配书名/作者/出版社）
export function listEbook(query) {
    return request({
        url: '/datum/ebook/list',
        method: 'get',
        params: query
    })
}

// 电子书学科聚合（学科 → 书 树的第一层）
export function listEbookSubjects() {
    return request({
        url: '/datum/ebook/subjects',
        method: 'get'
    })
}

// 拉取电子书内容（ArrayBuffer，供 epub.js 渲染；datum 会话鉴权）
export function fetchEbookContent(ebookId) {
    return request({
        url: '/datum/ebook/content',
        method: 'get',
        params: { ebookId },
        responseType: 'arraybuffer'
    })
}

// 在线预览地址（inline 流；iframe/epub.js 直连场景不能带 Authorization 头）。
// 先用已认证会话换取 15 分钟、绑定当前用户与单本电子书的签名票据，绝不把
// 120 小时会话令牌放进 URL/日志/历史。
export async function ebookPreviewUrl(ebookId) {
    const result = await request({
        url: '/datum/ebook/preview-ticket',
        method: 'get',
        params: { ebookId }
    })
    const previewPath = result?.data?.url
    if (!previewPath) {
        throw new Error('电子书预览凭据获取失败')
    }
    if (/^https?:\/\//i.test(previewPath)) {
        return previewPath
    }
    const base = import.meta.env.VITE_APP_BASE_API
    return `${base}${previewPath}`
}

// 下载地址（attachment 流；主进程 downloadFileDirectly 用 Bearer 头携带 token）
export function ebookDownloadUrl(ebookId) {
    const base = import.meta.env.VITE_APP_BASE_API
    return `${base}/datum/download/ebook?ebookId=${ebookId}`
}

// 查询当前用户收藏的电子书 id 集合
export function listEbookFavorite() {
    return request({
        url: '/datum/ebook/favorite/list',
        method: 'get'
    })
}

// 查询单本电子书收藏状态
export function getEbookFavoriteStatus(ebookId) {
    return request({
        url: '/datum/ebook/favorite',
        method: 'get',
        params: { ebookId }
    })
}

// 收藏电子书
export function addEbookFavorite(data) {
    return request({
        url: '/datum/ebook/favorite',
        method: 'post',
        data: data
    })
}

// 取消收藏电子书
export function delEbookFavorite(ebookId) {
    return request({
        url: '/datum/ebook/favorite/' + ebookId,
        method: 'delete'
    })
}

// 举报电子书
export function addEbookReport(data) {
    return request({
        url: '/datum/ebook/report',
        method: 'post',
        data: data
    })
}

// 我的电子书举报列表（我的举报时间线合并用）
export function listMyEbookReports(query) {
    return request({
        url: '/datum/ebook/report/list',
        method: 'get',
        params: query
    })
}

// 我的电子书收藏列表（联查书目详情，我的收藏页用）
export function listDesktopEbookFavorite(userId, query) {
    return request({
        url: '/datum/desktop/ebook/favorite/list/' + userId,
        method: 'get',
        params: {
            pageNum: query?.pageNum,
            pageSize: query?.pageSize
        }
    })
}

// 取消收藏电子书（我的收藏页用）
export function delDesktopEbookFavorite(userId, ebookId) {
    return request({
        url: '/datum/desktop/ebook/favorite/' + userId + '/' + ebookId,
        method: 'delete'
    })
}

// 删除自己的电子书（软删，回退排行榜计数器）
export function delEbook(ebookId) {
    return request({
        url: '/datum/ebook/' + ebookId,
        method: 'delete'
    })
}
