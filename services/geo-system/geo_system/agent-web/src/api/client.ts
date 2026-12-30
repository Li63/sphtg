import axios, { type AxiosError, type AxiosInstance } from 'axios'
import { message } from 'ant-design-vue'

const http: AxiosInstance = axios.create({
  baseURL: '',
  timeout: 30000,
  withCredentials: true,
})

// 后端 code → 用户友好文案映射,统一登录/鉴权类报错的呈现。
const FRIENDLY_BY_CODE: Record<string, string> = {
  bad_credential: '邮箱或密码不正确',
  missing_password: '请输入邮箱和密码',
  user_disabled: '该账号已被停用,请联系管理员',
  role_mismatch: '账号类型不匹配,请确认登录入口是否正确',
  tenant_not_found: '您所在的企业账号不存在,请联系平台运营',
  tenant_suspended: '您所在的企业已被停用,请联系平台运营',
  tenant_expired: '企业服务已到期,如需续期请联系平台运营',
  no_tenant: '当前会话缺少企业上下文,请重新登录',
}

function friendlyMessage(data: { error?: string; code?: string } | undefined, fallback: string): string {
  if (!data) return fallback
  if (data.code && FRIENDLY_BY_CODE[data.code]) return FRIENDLY_BY_CODE[data.code]
  if (data.error) return data.error
  return fallback
}

http.interceptors.response.use(
  (resp) => resp,
  (err: AxiosError<{ error?: string; code?: string }>) => {
    const url = err.config?.url || ''
    const status = err.response?.status ?? 0
    const isLoginCall = url.includes('/public/') && url.includes('/login')
    // 静默列表:这些路径出错不弹 toast,由调用方自己处理
    const isSilent =
      url.includes('/install/status') ||
      url.includes('/portal/me') ||
      url.includes('/admin/me') ||
      url.includes('/agent/me') ||
      err.config?.headers?.['X-Silent']

    // dim_mismatch 是知识库向量维度异常,调用方自己弹引导(带"立即重建"按钮),
    // 拦截器走 silent 不抢风头。
    const code = err.response?.data?.code
    const isDimMismatch = code === 'dim_mismatch'

    if (status === 401) {
      if (isLoginCall) {
        message.error(friendlyMessage(err.response?.data, '登录失败,请重试'))
      } else {
        // 非登录请求 401:静默通知 UI 层跳登录
        window.dispatchEvent(new CustomEvent('geo:unauthorized'))
      }
    } else if (status === 403) {
      // 403 通常是企业停用/到期/权限不足之类
      message.error(friendlyMessage(err.response?.data, '没有访问该资源的权限'))
    } else if (status === 0 || err.code === 'ECONNABORTED' || err.code === 'ERR_NETWORK') {
      if (!isSilent) message.error('网络不畅,请检查您的网络后重试')
    } else if (!isSilent && !isDimMismatch) {
      message.error(friendlyMessage(err.response?.data, err.message || '请求失败'))
    }
    return Promise.reject(err)
  },
)

export default http
