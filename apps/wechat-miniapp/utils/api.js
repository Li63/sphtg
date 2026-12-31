const config = require('../config')

function makeIdempotencyKey(prefix) {
  return `${prefix}_${Date.now()}_${Math.random().toString(36).slice(2, 10)}`
}

function resolveUrl(url) {
  if (!url) return ''
  if (/^https?:\/\//i.test(url)) return url
  return `${config.API_BASE_URL.replace(/\/$/, '')}${url.startsWith('/') ? '' : '/'}${url}`
}

function request(method, path, data, opts = {}) {
  return new Promise((resolve, reject) => {
    const header = { 'Content-Type': 'application/json' }
    if (opts.idempotencyKey) {
      header['X-Idempotency-Key'] = opts.idempotencyKey
    }
    wx.request({
      url: resolveUrl(path),
      method,
      data,
      header,
      success(res) {
        const body = res.data || {}
        if (res.statusCode >= 200 && res.statusCode < 300 && (body.code === 0 || body.code === undefined)) {
          resolve(body.data !== undefined ? body.data : body)
        } else {
          const msg = body.message || `请求失败(${res.statusCode})`
          wx.showToast({ title: msg.slice(0, 24), icon: 'none' })
          reject(new Error(msg))
        }
      },
      fail(err) {
        wx.showToast({ title: '网络连接失败，请检查接口域名', icon: 'none' })
        reject(err)
      }
    })
  })
}

module.exports = {
  config,
  makeIdempotencyKey,
  resolveUrl,
  get: (path, data) => request('GET', path, data),
  post: (path, data, opts) => request('POST', path, data, opts)
}
