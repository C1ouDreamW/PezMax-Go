import request from '@/utils/request'

// 手写笔记（账号私有，全部接口需登录）。错误由调用方（InkDocumentStore /
// PdfInkViewer）统一提示，因此一律 skipErrorMsg；保存请求关闭防重复提交校验：
// 同一页的连续保存 URL 相同、间隔可能很短，且内容可达 MB 级。

export function listInkDocuments(query) {
    return request({
        url: '/datum/ink/list',
        method: 'get',
        params: query,
        skipErrorMsg: true
    })
}

export async function getInkDocument(docKind, docKey) {
    const response = await request({
        url: '/datum/ink/document',
        method: 'get',
        params: { docKind, docKey },
        timeout: 30000,
        skipErrorMsg: true
    })
    return response?.data || { pages: [] }
}

export async function saveInkPage(payload) {
    try {
        const response = await request({
            url: '/datum/ink/page',
            method: 'put',
            data: payload,
            timeout: 30000,
            skipErrorMsg: true,
            headers: { repeatSubmit: false }
        })
        return response?.data || {}
    } catch (error) {
        // 409：服务端版本已前进，附带当前页供 InkDocumentStore 合并后重试。
        if (error?.response?.status === 409) {
            const conflictError = new Error(error.message || '笔记已在其他设备更新')
            conflictError.conflict = error.response.data?.data || { revision: 0, content: null }
            throw conflictError
        }
        throw error
    }
}

export function deleteInkDocument(docKind, docKey) {
    return request({
        url: '/datum/ink/document',
        method: 'delete',
        params: { docKind, docKey },
        skipErrorMsg: true
    })
}

export const inkApi = {
    getDocument: getInkDocument,
    savePage: saveInkPage,
    deleteDocument: deleteInkDocument
}
