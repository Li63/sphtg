const config = require('../config')

const DEFAULT_TAB_PAGES = [
  'pages/index/index',
  'pages/menu/menu',
  'pages/orders/orders',
  'pages/mine/mine'
]

function getTabPages() {
  if (Array.isArray(config.TAB_PAGES) && config.TAB_PAGES.length >= 2) {
    return new Set(config.TAB_PAGES.map((p) => String(p).replace(/^\//, '')))
  }
  return new Set(DEFAULT_TAB_PAGES)
}

function getMerchantId() {
  const override = wx.getStorageSync('laike_active_merchant_id')
  const num = Number(override || config.MERCHANT_ID || 1)
  return Number.isFinite(num) && num > 0 ? num : 1
}

function setActiveMerchantId(id) {
  const num = Number(id)
  if (Number.isFinite(num) && num > 0) {
    wx.setStorageSync('laike_active_merchant_id', num)
  }
}

// 严格按 merchant_id 隔离本地存储，防止平台公共小程序跨商家泄漏手机号、姓名或订单记录
function storageKey(name, merchantId) {
  const mid = merchantId || getMerchantId()
  return `laike_m${mid}_${name}`
}

function getMerchantStorage(name, fallback = '') {
  const val = wx.getStorageSync(storageKey(name))
  return val === undefined || val === null || val === '' ? fallback : val
}

function setMerchantStorage(name, value) {
  wx.setStorageSync(storageKey(name), value)
}

function removeMerchantStorage(name) {
  wx.removeStorageSync(storageKey(name))
}

function makeIdempotencyKey(prefix) {
  return `${prefix}_${Date.now()}_${Math.random().toString(36).slice(2, 10)}`
}

function resolveUrl(url) {
  if (!url) return ''
  if (/^(https?:\/\/|data:|wxfile:)/i.test(url)) return url
  if (url.startsWith('//')) return `https:${url}`
  return `${config.API_BASE_URL.replace(/\/$/, '')}${url.startsWith('/') ? '' : '/'}${url}`
}

function normalizePath(url) {
  return String(url || '').split('?')[0].replace(/^\//, '')
}

function navigateSmart(url) {
  if (!url) return
  const full = url.startsWith('/') ? url : `/${url}`
  const path = normalizePath(full)
  if (getTabPages().has(path)) {
    wx.switchTab({ url: `/${path}` })
  } else {
    wx.navigateTo({ url: full })
  }
}

function request(method, path, data, opts = {}) {
  return new Promise((resolve, reject) => {
    const cookieKey = storageKey('visitor_cookie')
    const header = { 'Content-Type': 'application/json' }
    const cookie = wx.getStorageSync(cookieKey)
    if (cookie) header.Cookie = cookie
    if (opts.idempotencyKey) {
      header['X-Idempotency-Key'] = opts.idempotencyKey
    }
    wx.request({
      url: resolveUrl(path),
      method,
      data,
      header,
      success(res) {
        const cookies = res.cookies || [res.header && (res.header['Set-Cookie'] || res.header['set-cookie'])].filter(Boolean)
        const visitor = cookies.map(value => String(value).split(';')[0]).find(value => value.startsWith('laike_visitor='))
        if (visitor) wx.setStorageSync(cookieKey, visitor)
        const body = res.data || {}
        if (res.statusCode >= 200 && res.statusCode < 300 && (body.code === 0 || body.code === undefined)) {
          resolve(resolveMedia(body.data !== undefined ? body.data : body))
        } else {
          const msg = body.message || `请求失败(${res.statusCode})`
          wx.showToast({ title: String(msg).slice(0, 24), icon: 'none' })
          const err = new Error(msg)
          err.statusCode = res.statusCode
          err.businessCode = body.code
          reject(err)
        }
      },
      fail(err) {
        wx.showToast({ title: '网络连接失败，请检查接口域名', icon: 'none' })
        const netErr = new Error('网络异常')
        netErr.isNetworkError = true
        netErr.raw = err
        reject(netErr)
      }
    })
  })
}

function resolveMedia(value) {
  if (typeof value === 'string' && /^\/?(media|showcase)\//.test(value)) return resolveUrl(value)
  if (Array.isArray(value)) return value.map(resolveMedia)
  if (value && typeof value === 'object') {
    const result = {}
    for (const key of Object.keys(value)) result[key] = resolveMedia(value[key])
    return result
  }
  return value
}

module.exports = {
  config,
  getTabPages,
  getMerchantId,
  setActiveMerchantId,
  getMerchantStorage,
  setMerchantStorage,
  removeMerchantStorage,
  makeIdempotencyKey,
  resolveUrl,
  navigateSmart,
  get: (path, data) => request('GET', path, data),
  post: (path, data, opts) => request('POST', path, data, opts)
}
