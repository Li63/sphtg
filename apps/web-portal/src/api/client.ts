export interface ApiEnvelope<T = any> {
  code: number
  message: string
  request_id?: string
  data: T
}

export class ApiError extends Error {
  code: number
  status: number
  data?: any

  constructor(message: string, code = -1, status = 500, data?: any) {
    super(message)
    this.code = code
    this.status = status
    this.data = data
  }
}

const TOKEN_KEY = 'laike_access_token'
const BRAND_HOST_KEY = 'laike_brand_host'

export function getStoredToken(): string {
  return localStorage.getItem(TOKEN_KEY) || ''
}

export function setStoredToken(token: string) {
  if (token) localStorage.setItem(TOKEN_KEY, token)
  else localStorage.removeItem(TOKEN_KEY)
}

export function getBrandHost(): string {
  return localStorage.getItem(BRAND_HOST_KEY) || window.location.hostname || 'localhost'
}

export function setBrandHost(host: string) {
  if (host) localStorage.setItem(BRAND_HOST_KEY, host)
  else localStorage.removeItem(BRAND_HOST_KEY)
}

export function makeIdempotencyKey(prefix = 'idem'): string {
  if (typeof crypto !== 'undefined' && crypto.randomUUID) {
    return `${prefix}_${crypto.randomUUID()}`
  }
  return `${prefix}_${Date.now()}_${Math.random().toString(36).slice(2, 10)}`
}

export interface RequestOptions {
  method?: string
  body?: any
  params?: Record<string, any>
  idempotent?: boolean
  idempotencyKey?: string
  isFormData?: boolean
}

export async function apiRequest<T = any>(path: string, opts: RequestOptions = {}): Promise<T> {
  let url = path
  if (opts.params) {
    const sp = new URLSearchParams()
    Object.entries(opts.params).forEach(([k, v]) => {
      if (v !== undefined && v !== null && v !== '') sp.set(k, String(v))
    })
    const q = sp.toString()
    if (q) url += (url.includes('?') ? '&' : '?') + q
  }

  const headers: Record<string, string> = {
    'X-Brand-Host': getBrandHost(),
  }
  const token = getStoredToken()
  if (token) {
    headers['Authorization'] = `Bearer ${token}`
  }
  if (opts.idempotent || opts.idempotencyKey) {
    headers['X-Idempotency-Key'] = opts.idempotencyKey || makeIdempotencyKey()
  }

  let body: BodyInit | undefined
  if (opts.body !== undefined) {
    if (opts.isFormData || opts.body instanceof FormData) {
      body = opts.body
    } else {
      headers['Content-Type'] = 'application/json'
      body = JSON.stringify(opts.body)
    }
  }

  const resp = await fetch(url, {
    method: opts.method || 'GET',
    headers,
    body,
  })

  const ct = resp.headers.get('content-type') || ''
  if (!ct.includes('application/json')) {
    if (!resp.ok) {
      throw new ApiError(`请求失败 (HTTP ${resp.status})`, resp.status, resp.status)
    }
    return (await resp.text()) as unknown as T
  }

  const json = (await resp.json()) as ApiEnvelope<T>
  if (!resp.ok || (typeof json.code === 'number' && json.code !== 0)) {
    throw new ApiError(json.message || `请求异常 (${resp.status})`, json.code ?? resp.status, resp.status, json.data)
  }
  return json.data
}

export const api = {
  get: <T = any>(path: string, params?: Record<string, any>) => apiRequest<T>(path, { method: 'GET', params }),
  post: <T = any>(path: string, body?: any, opts: Omit<RequestOptions, 'method' | 'body'> = {}) =>
    apiRequest<T>(path, { ...opts, method: 'POST', body }),
  put: <T = any>(path: string, body?: any, opts: Omit<RequestOptions, 'method' | 'body'> = {}) =>
    apiRequest<T>(path, { ...opts, method: 'PUT', body }),
  patch: <T = any>(path: string, body?: any, opts: Omit<RequestOptions, 'method' | 'body'> = {}) =>
    apiRequest<T>(path, { ...opts, method: 'PATCH', body }),
  delete: <T = any>(path: string, params?: Record<string, any>) => apiRequest<T>(path, { method: 'DELETE', params }),
}
