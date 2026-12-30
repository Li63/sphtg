import axios, { type AxiosError, type AxiosInstance } from 'axios'
import { message } from 'ant-design-vue'

// 共享 axios:
//   - baseURL 留空,路径都是 /api/v1/...,通过 vite proxy 或同源访问 Go server
//   - withCredentials 让 cookie 跟着请求走
//   - 401 → 跳登录页(由调用方 / router 处理)
const http: AxiosInstance = axios.create({
  baseURL: '',
  timeout: 30000,
  withCredentials: true,
})

const FRIENDLY_BY_CODE: Record<string, string> = {
  bad_credential: '邮箱或密码不正确',
  missing_password: '请输入邮箱和密码',
  user_disabled: '该账号已被停用,请联系超级管理员',
  role_mismatch: '账号类型不匹配,请确认登录入口是否正确',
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
    const isSilent =
      url.includes('/install/status') ||
      url.includes('/portal/me') ||
      url.includes('/admin/me') ||
      err.config?.headers?.['X-Silent']

    if (status === 401) {
      if (isLoginCall) {
        message.error(friendlyMessage(err.response?.data, '登录失败,请重试'))
      } else {
        window.dispatchEvent(new CustomEvent('geo:unauthorized'))
      }
    } else if (status === 403) {
      message.error(friendlyMessage(err.response?.data, '没有访问该资源的权限'))
    } else if (status === 0 || err.code === 'ECONNABORTED' || err.code === 'ERR_NETWORK') {
      if (!isSilent) message.error('网络不畅,请检查您的网络后重试')
    } else if (!isSilent) {
      message.error(friendlyMessage(err.response?.data, err.message || '请求失败'))
    }
    return Promise.reject(err)
  },
)

export default http
