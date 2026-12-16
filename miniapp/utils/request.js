const request = (path, options = {}) => {
  const app = getApp()
  return new Promise((resolve, reject) => {
    wx.request({
      url: app.globalData.apiBase + path,
      method: options.method || 'GET',
      data: options.data || {},
      header: Object.assign({ 'Content-Type': 'application/json' }, app.globalData.token ? { Authorization: 'Bearer ' + app.globalData.token } : {}),
      success: (res) => {
        if (res.statusCode < 200 || res.statusCode >= 300) {
          const message = (res.data && res.data.message) || `HTTP ${res.statusCode}`
          reject(new Error(message))
          return
        }
        resolve(res.data)
      },
      fail: (err) => reject(err)
    })
  })
}
module.exports = { request }
