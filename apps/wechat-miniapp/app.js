const config = require('./config')

App({
  globalData: {
    merchantId: config.MERCHANT_ID,
    apiBaseUrl: config.API_BASE_URL,
    shopName: config.SHOP_NAME,
    shopCache: null
  },
  onLaunch() {
    if (config.SHOP_NAME) {
      wx.setNavigationBarTitle({ title: config.SHOP_NAME })
    }
  }
})
