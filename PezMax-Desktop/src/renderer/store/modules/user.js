import router from '@/router'
import { ElMessageBox, } from 'element-plus'
import { login, logout, getInfo } from '@/api/login'
import { getToken, setToken, removeToken } from '@/utils/auth'
import { removeStorageItem } from '@/utils/clientStorage'
import { normalizeAvatar } from '@/utils/avatar'
import defAva from '@/assets/images/default_avatar.jpg'
import { confirmInkNavigation } from '@/utils/ink/ink-lifecycle.mjs'

const useUserStore = defineStore(
  'user',
  {
    state: () => ({
      token: getToken(),
      id: '',
      name: '',
      nickName: '',
      avatar: '',
      count: 0,
      roles: [],
      permissions: []
    }),
    actions: {
      acceptSession(token) {
        if (!token) throw new Error('登录响应缺少会话凭证')
        setToken(token)
        this.$reset()
      },
      // 登录
      login(userInfo) {
        const username = (userInfo.userName ?? userInfo.username ?? '').trim() //LYZ三次修改：兼容userName/username两种登录字段
        const password = userInfo.password
        const code = userInfo.code
        const uuid = userInfo.uuid
        return new Promise((resolve, reject) => {
          login(username, password, code, uuid).then(res => {
          this.acceptSession(res.data?.token)

           //LYZ四次修改：登录成功后立即获取用户信息，检查是否被封号
          getInfo().then(info => {
          const payload = info.data || info
          const status = payload?.user?.status

          if (String(status) === '0') {
            removeToken()
            this.token = ''
            reject(new Error('账号已被封禁，无法登录'))
            return
          }

          resolve()
        }).catch(reject)    
          }).catch(error => {
            reject(error)
          })
        })
      },
      // 获取用户信息
      getInfo() {
        return new Promise((resolve, reject) => {
          getInfo().then(res => {
            const payload = res.data || res //LYZ三次修改：兼容后端AjaxResult的data包装
            const user = payload.user
            if (!user) {
              reject(new Error('获取用户信息失败：响应缺少 user'))
              return
            }
            const avatar = normalizeAvatar(user.avatar)
            console.log('===== 头像处理结果 =====', '输入:', user.avatar, '输出:', avatar)
            const roles = payload.roles || []
            const permissions = payload.permissions || []
            if (roles.length > 0) { // 验证返回的roles是否是一个非空数组
              this.roles = roles
              this.permissions = permissions
            } else {
              this.roles = ['ROLE_DEFAULT']
              this.permissions = permissions
            }
            this.id = user.userId
            this.name = user.userName
            this.nickName = user.nickName
            this.avatar = avatar
            this.count = Number(user.count || user.uploadCount || 0)
            /* 初始密码提示 */
            if(payload.isDefaultModifyPwd) {
              ElMessageBox.confirm('您的密码还是初始密码，请修改密码！',  '安全提示', {  confirmButtonText: '确定',  cancelButtonText: '取消',  type: 'warning' }).then(() => {
                router.push({ name: 'PtmjUserCenter', query: { activeSection: 'resetPwd' } })
              }).catch(() => {})
            }
            /* 过期密码提示 */
            if(!payload.isDefaultModifyPwd && payload.isPasswordExpired) {
              ElMessageBox.confirm('您的密码已过期，请尽快修改密码！',  '安全提示', {  confirmButtonText: '确定',  cancelButtonText: '取消',  type: 'warning' }).then(() => {
                router.push({ name: 'PtmjUserCenter', query: { activeSection: 'resetPwd' } })
              }).catch(() => {})
            }
            resolve(payload)
          }).catch(error => {
            reject(error)
          })
        })
      },
      // 退出系统
      async logOut() {
        // 主动登出先给当前笔迹一次同步机会；用户明确取消时不清登录态。
        if (!await confirmInkNavigation()) return false
        return new Promise((resolve) => {
          // 服务端吊销失败（如 token 已过期返回 401）不阻断本地清理：
          // 过期会话在服务端本已失效，本地必须无条件清干净，
          // 否则守卫/退出按钮的后续导航永不执行，应用卡死回不了登录页。
          logout(this.token).catch(() => {}).then(() => {
            this.token = ''
            this.roles = []
            this.permissions = []
            removeToken()
            // 清除密码缓存，保留账号
            removeStorageItem('password')
            removeStorageItem('rememberMe')
            resolve(true)
          })
        })
      }
    }
  })

export default useUserStore
