import axios from 'axios'
import { ElMessage } from 'element-plus'
import { getToken } from '@/utils/auth'
import { tansParams } from '@/utils/ruoyi'
import cache from '@/plugins/cache'
import router from '@/router'
import useUserStore from '@/store/modules/user'
import { removeToken } from '@/utils/auth'
import { showSessionExpired } from '@/components/SessionExpiredModal'
import { PTMJ_AUTH_ROUTES, isPtmjAuthRoute } from '@/constants/ptmjAuth'

// 是否显示重新登录
export let isRelogin = { show: false }

// 已知特定错误原因保留原始报错，否则显示通用提示（kadmin HTTP 错误）
const specificPatterns = /上传失败|用户名或密码|用户不存在|账号已被停用|账号已被封禁|验证码错误|密码不一致|已锁定|密保答案|暂不支持|不能为空|格式错误|文件过大|没有权限|非法操作|已被停用|命名错误|大小超过|类型错误|已存在|重复举报|不支持此文件|封面文件/

function clearLocalSession() {
  useUserStore().$patch({
    token: '',
    id: '',
    name: '',
    nickName: '',
    avatar: '',
    count: 0,
    roles: [],
    permissions: []
  })
  removeToken()
}

// HTTP 与主进程上传/下载统一处理；禁用账号立即清除登录态并返回登录页。
export function handleSessionExpired(message = '') {
  if (/账号已被停用|账号已被封禁/.test(message)) {
    const hadToken = !!getToken()
    const currentPath = router.currentRoute.value.fullPath || '/'
    clearLocalSession()
    if (!isPtmjAuthRoute(router.currentRoute.value.path)) {
      router.replace({ path: PTMJ_AUTH_ROUTES.login, query: { redirect: currentPath } }).catch(() => {})
    }
    if (hadToken) ElMessage.error(message)
    return Promise.reject(new Error(message))
  }
  if (!isRelogin.show) {
    isRelogin.show = true
    const currentPath = router.currentRoute.value.path || ''
    const isAuthPage = isPtmjAuthRoute(currentPath)
    if (!getToken() || isAuthPage) {
      clearLocalSession()
      isRelogin.show = false
      return Promise.reject(new Error('无效的会话，或者会话已过期，请重新登录。'))
    }

    showSessionExpired().then(() => {
      clearLocalSession()
      isRelogin.show = false
      router.replace({ path: PTMJ_AUTH_ROUTES.login, query: { redirect: currentPath } })
    }).catch(() => {
      isRelogin.show = false
    })
  }
  return Promise.reject('无效的会话，或者会话已过期，请重新登录。')
}

// kadmin 分页响应归一：{items,total,page,pageSize} 映射为 RuoYi 风格 {rows,total}，
// 列表视图无需逐页改造；非分页响应原样返回。
function normalizeKAdminPage(body) {
  const payload = body && body.data
  if (payload && Array.isArray(payload.items) && typeof payload.total === 'number') {
    body.data = { rows: payload.items, total: payload.total }
  }
  return body
}

axios.defaults.headers['Content-Type'] = 'application/json;charset=utf-8'
// 创建axios实例
const service = axios.create({
  // axios中请求配置有baseURL选项，表示请求URL公共部分
  baseURL: import.meta.env.VITE_APP_BASE_API,
  // 超时
  timeout: 10000,
  headers: {
    'Cache-Control': 'no-cache',
    'Pragma': 'no-cache'
  }
})

function resolveAccessToken() {
  const storageToken = getToken()
  if (storageToken) return storageToken

  try {
    return useUserStore().token || ''
  } catch {
    return ''
  }
}

function isFormDataPayload(data) {
  return typeof FormData !== 'undefined' && data instanceof FormData
}

function clearContentType(headers) {
  if (!headers) return
  if (typeof headers.delete === 'function') {
    headers.delete('Content-Type')
    headers.delete('content-type')
    return
  }
  delete headers['Content-Type']
  delete headers['content-type']
}

// request拦截器
service.interceptors.request.use(config => {
  // 是否需要设置 token
  const isToken = (config.headers || {}).isToken === false
  // 是否需要防止数据重复提交
  const isRepeatSubmit = (config.headers || {}).repeatSubmit === false
  // 间隔时间(ms)，小于此时间视为重复提交
  const interval = (config.headers || {}).interval || 1000
  const accessToken = resolveAccessToken()
  if (isFormDataPayload(config.data)) {
    clearContentType(config.headers)
  }
  if (accessToken && !isToken) {
    config.headers['Authorization'] = 'Bearer ' + accessToken // 让每个请求携带自定义token 请根据实际情况自行修改
  }
  // get请求映射params参数
  if (config.method === 'get' && config.params) {
    let url = config.url + '?' + tansParams(config.params)
    url = url.slice(0, -1)
    config.params = {}
    config.url = url
  }
  if (!isRepeatSubmit && !isFormDataPayload(config.data) && (config.method === 'post' || config.method === 'put')) {
    const requestObj = {
      url: config.url,
      data: typeof config.data === 'object' ? JSON.stringify(config.data) : config.data,
      time: new Date().getTime()
    }
    const requestSize = Object.keys(JSON.stringify(requestObj)).length // 请求数据大小
    const limitSize = 5 * 1024 * 1024 // 限制存放数据5M
    if (requestSize >= limitSize) {
      console.warn(`[${config.url}]: ` + '请求数据大小超出允许的5M限制，无法进行防重复提交验证。')
      return config
    }
    const sessionObj = cache.session.getJSON('sessionObj')
    if (sessionObj === undefined || sessionObj === null || sessionObj === '') {
      cache.session.setJSON('sessionObj', requestObj)
    } else {
      const s_url = sessionObj.url                // 请求地址
      const s_data = sessionObj.data              // 请求数据
      const s_time = sessionObj.time              // 请求时间
      if (s_data === requestObj.data && requestObj.time - s_time < interval && s_url === requestObj.url) {
        const message = '数据正在处理，请勿重复提交'
        console.warn(`[${s_url}]: ` + message)
        return Promise.reject(new Error(message))
      } else {
        cache.session.setJSON('sessionObj', requestObj)
      }
    }
  }
  return config
}, error => {
    console.log(error)
    return Promise.reject(error)
})

// 响应拦截器
service.interceptors.response.use(res => {
    // 条件读取需要拿 ETag/304 响应头；只有显式请求才返回原始 axios 响应。
    if (res.config.returnRawResponse) return Promise.resolve(res)
    // 二进制数据则直接返回
    if (res.config.responseType === 'blob' || res.config.responseType === 'arraybuffer') {
      return res.data
    }
    // kadmin 信封：HTTP 200 即业务成功（body.code 恒为 0），错误以真实 HTTP 状态码承载，走 error 分支
    return Promise.resolve(normalizeKAdminPage(res.data))
  },
  error => {
    console.log('err' + error)
    // kadmin 原生端点以 HTTP 状态码承载错误，body 的 msg/message 为业务文案：
    // 401 走会话失效流程，其余优先展示匹配已知模式的业务提示；
    // skipErrorMsg 请求（贡献者信息等辅助查询）静默失败，由调用方自行兜底。
    const responseData = error.response && error.response.data
    const serverMsg = responseData && (responseData.msg || responseData.message)
    if (error.response && error.response.status === 401) {
      return handleSessionExpired(serverMsg)
    }
    if (!error.config?.skipErrorMsg) {
      let { message } = error
      if (message == "Network Error") {
        message = "后端接口连接异常"
      } else if (message.includes("timeout")) {
        message = "系统接口请求超时"
      } else if (message.includes("Request failed with status code")) {
        message = "系统接口" + message.slice(-3) + "异常"
      }
      let displayMsg = message
      if (serverMsg && specificPatterns.test(serverMsg)) {
        displayMsg = serverMsg
      }
      ElMessage({ message: displayMsg, type: 'error', duration: 5 * 1000 })
      const friendlyError = new Error(displayMsg)
      friendlyError.response = error.response
      return Promise.reject(friendlyError)
    }
    const silentError = new Error(serverMsg || error.message || '请求失败')
    silentError.response = error.response
    silentError.silent = true
    return Promise.reject(silentError)
  }
)

export default service
