const { request } = require('../../utils/request')

Page({
  data: { username: '', password: '', orders: [], loading: false, needLogin: false },
  onLoad() {
    if (wx.getStorageSync('token')) {
      this.load()
    } else {
      this.setData({ needLogin: true })
    }
  },
  onUsernameInput(e) { this.setData({ username: e.detail.value }) },
  onPasswordInput(e) { this.setData({ password: e.detail.value }) },
  login() {
    if (!this.data.username || !this.data.password) {
      wx.showToast({ title: '请输入用户名和密码', icon: 'none' })
      return
    }
    this.setData({ loading: true })
    request('/auth/user/login', {
      method: 'POST',
      data: { username: this.data.username, password: this.data.password }
    }).then(res => {
      const data = (res && res.data) || {}
      if (!data.token) throw new Error('登录失败')
      wx.setStorageSync('token', data.token)
      wx.setStorageSync('refreshToken', data.refreshToken || '')
      wx.setStorageSync('userInfo', data.userInfo || {})
      getApp().globalData.token = data.token
      getApp().globalData.userInfo = data.userInfo || null
      this.setData({ needLogin: false, loading: false, password: '' })
      this.load()
    }).catch(err => {
      this.setData({ loading: false })
      wx.showToast({ title: (err && err.message) || '登录失败', icon: 'none' })
    })
  },
  load() {
    if (!wx.getStorageSync('token')) {
      this.setData({ needLogin: true })
      return
    }
    this.setData({ loading: true })
    request('/orders').then(res => {
      this.setData({ orders: Array.isArray(res) ? res : (res.data || []), loading: false })
    }).catch(err => {
      this.setData({ loading: false })
      if (err && err.statusCode === 401) this.setData({ needLogin: true })
      wx.showToast({ title: (err && err.message) || '加载订单失败', icon: 'none' })
    })
  }
})
