function navigateToStore(store) {
  const address = store && (store.address || store.name)
  function copyFallback(message) {
    wx.showModal({ title: '门店导航', content: message, confirmText: address ? '复制地址' : '知道了', showCancel: !!address,
      success: result => { if (result.confirm && address) wx.setClipboardData({ data: address }) } })
  }
  const valid = store && store.lat != null && store.lng != null && String(store.lat).trim() !== '' && String(store.lng).trim() !== ''
    && Number.isFinite(Number(store.lat)) && Number.isFinite(Number(store.lng))
    && Math.abs(Number(store.lat)) <= 90 && Math.abs(Number(store.lng)) <= 180
  if (!valid) return copyFallback(address ? `门店暂未配置导航坐标，可复制地址到手机地图搜索：${address}` : '门店暂未配置地址，请联系门店。')
  wx.openLocation({ latitude: Number(store.lat), longitude: Number(store.lng), name: store.name || '门店',
    address: address || '', scale: 16, fail: () => copyFallback('暂时无法打开地图，可复制门店地址后重试。') })
}
module.exports.navigateToStore = navigateToStore
