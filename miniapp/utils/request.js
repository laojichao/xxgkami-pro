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
          if (res.statusCode === 401) {
            app.globalData.token = ''
            wx.removeStorageSync('token')
            wx.removeStorageSync('userInfo')
          }
          const message = (res.data && res.data.message) || `HTTP ${res.statusCode}`
          const error = new Error(message)
          error.statusCode = res.statusCode
          error.errMsg = message
          reject(error)
          return
        }
        resolve(res.data)
      },
      fail: (err) => {
        const error = new Error((err && err.errMsg) || '网络错误')
        error.statusCode = 0
        error.errMsg = (err && err.errMsg) || '网络错误'
        reject(error)
      }
    })
  })
}
module.exports = { request }
