const api = require('../../utils/api')

// Old member links open the complete phone-based member center.
Page({
  data: {},
  onShow() { this.onGoMine() },
  onGoMine() { api.navigateSmart('/pages/mine/mine') }
})
