package handler

import (
	"hash/crc32"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/service"
	"xxgkami/backend/internal/util"
)

// ---- maintenance ----

func (h *Handler) MaintenanceStatus(c *gin.Context) {
	s := service.NewMaintenanceService(h.Core).Get()
	if role, _ := c.Get("role"); role == "admin" || role == "super_admin" {
		Success(c, s)
		return
	}
	Success(c, gin.H{
		"enabled": s.Enabled, "content": s.Content,
		"maintenanceTime": s.MaintenanceTime, "startTime": s.StartTime,
	})
}

func (h *Handler) MaintenanceUpdate(c *gin.Context) {
	var settings model.MaintenanceSettings
	if err := c.ShouldBindJSON(&settings); err != nil {
		Fail(c, 400, "请求参数错误")
		return
	}
	if err := service.NewMaintenanceService(h.Core).Update(settings); err != nil {
		HandleError(c, err)
		return
	}
	SuccessMsg(c, "更新成功", nil)
}

func (h *Handler) ClearCache(c *gin.Context) {
	if err := service.NewMaintenanceService(h.Core).ClearCache(); err != nil {
		HandleError(c, err)
		return
	}
	SuccessMsg(c, "缓存清理成功", nil)
}

func (h *Handler) ClearLogs(c *gin.Context) {
	if err := service.NewMaintenanceService(h.Core).ClearLogs(); err != nil {
		HandleError(c, err)
		return
	}
	SuccessMsg(c, "日志清理成功", nil)
}

func (h *Handler) CreateBackup(c *gin.Context) {
	path, err := service.NewBackupService(h.Core).CreateBackup()
	if err != nil {
		HandleError(c, err)
		return
	}
	h.audit(c, "backup.create", "创建数据库备份")
	SuccessMsg(c, "Backup created successfully", path)
}

// ---- online users ----

func (h *Handler) OnlineLogin(c *gin.Context) {
	userID, username := h.onlineIdentity(c)
	h.Online.UserOnline(userID, username, "", c.GetString("sessionID"), c.ClientIP())
	c.String(200, "用户上线成功")
}

func (h *Handler) OnlineLogout(c *gin.Context) {
	userID, _ := h.onlineIdentity(c)
	h.Online.UserOffline(userID)
	c.String(200, "用户下线成功")
}

func (h *Handler) OnlineHeartbeat(c *gin.Context) {
	userID, _ := h.onlineIdentity(c)
	h.Online.UpdateActivity(userID)
	c.String(200, "活动时间更新成功")
}

// onlineIdentity derives identity exclusively from the authenticated token.
// Anonymous callers receive a deterministic, non-privileged guest ID based on
// their client IP; body-supplied user IDs are never trusted.
func (h *Handler) onlineIdentity(c *gin.Context) (uint, string) {
	if id := h.currentUserID(c); id > 0 {
		username, _ := c.Get("username")
		name, _ := username.(string)
		return id, name
	}
	guestID := uint(crc32.ChecksumIEEE([]byte(c.ClientIP()))) | 1<<31
	return guestID, "游客"
}

func (h *Handler) OnlineCheck(c *gin.Context) {
	self := h.currentUserID(c)
	if self == 0 {
		Fail(c, 401, "请先登录")
		return
	}
	id, _ := strconv.Atoi(c.Param("userId"))
	if uint(id) != self {
		role := c.GetString("role")
		if role != "admin" && role != "super_admin" {
			Fail(c, 403, "无权查看其他用户在线状态")
			return
		}
	}
	Success(c, gin.H{"userId": id, "isOnline": h.Online.IsOnline(uint(id))})
}

func (h *Handler) OnlineList(c *gin.Context) {
	users := h.Online.List()
	Success(c, gin.H{"onlineCount": len(users), "onlineUsers": users, "lastCheck": time.Now().Format("2006-01-02 15:04:05")})
}

// ---- system monitor ----

func (h *Handler) monitorService() *service.SystemMonitorService {
	return service.NewSystemMonitorService(h.Core, h.Monitor)
}

func (h *Handler) MonitorDatabase(c *gin.Context) { c.JSON(200, h.monitorService().Database()) }
func (h *Handler) MonitorSystem(c *gin.Context)   { c.JSON(200, h.monitorService().System()) }
func (h *Handler) MonitorAPI(c *gin.Context)      { c.JSON(200, h.monitorService().API()) }
func (h *Handler) MonitorUsers(c *gin.Context)    { c.JSON(200, h.monitorService().Users(h.Online)) }
func (h *Handler) MonitorAll(c *gin.Context)      { c.JSON(200, h.monitorService().All(h.Online)) }

func (h *Handler) CheckUpdate(c *gin.Context) {
	// Version metadata is bundled with the Go release; avoid a third-party
	// network dependency during normal operation.
	c.Data(200, "application/json; charset=utf-8", []byte(`{"version":"2.0.0","latestVersion":"2.0.0","downloadUrl":"https://github.com/xiaoxiaoguai-yyds/xxgkami-pro","releaseNotes":"Go migration release"}`))
}

// ---- oauth ----

func (h *Handler) OAuthLogin(c *gin.Context) {
	provider := c.Param("type")
	c.SetCookie("oauth_type", provider, 300, "/", "", false, true)
	bindUserID := uint(h.currentUserID(c))
	// A top-level redirect cannot carry the Authorization header. The SPA
	// therefore exchanges its access token for a short-lived bind token and
	// passes the pair as query parameters; validate it here.
	if bindUserID == 0 {
		if userID := uint(queryInt(c, "bind_user_id", 0)); userID > 0 {
			if token := strings.TrimSpace(c.Query("bind_token")); token != "" && service.NewAuthService(h.Core).ValidateBindToken(userID, token) {
				bindUserID = userID
			}
		}
	}
	loginURL, err := service.NewOAuthService(h.Core).GetLoginURL(provider, bindUserID)
	if err != nil {
		HandleError(c, err)
		return
	}
	// Bind the OAuth state to this browser so an attacker cannot force a
	// victim to complete a login flow started elsewhere (login CSRF).
	if u, parseErr := url.Parse(loginURL); parseErr == nil {
		if st := u.Query().Get("state"); st != "" {
			c.SetCookie("oauth_state", st, 600, "/", "", false, true)
			// Non-HttpOnly companion cookie lets the SPA verify that the
			// callback belongs to a flow initiated by this browser.
			c.SetCookie("oauth_state_client", st, 600, "/", "", false, false)
		}
	}
	c.Redirect(302, loginURL)
}

func (h *Handler) OAuthCallback(c *gin.Context) {
	provider := c.Query("type")
	if provider == "" {
		provider, _ = c.Cookie("oauth_type")
	}
	if provider == "" {
		provider = "qq"
	}
	code := c.Query("code")
	state := c.Query("state")
	if state == "" {
		state = c.PostForm("state")
	}
	expectedState, _ := c.Cookie("oauth_state")
	if expectedState == "" || state == "" || state != expectedState {
		c.Redirect(302, "/#/oauth/callback?error="+url.QueryEscape("登录状态已失效，请重新发起登录"))
		return
	}
	c.SetCookie("oauth_state", "", -1, "/", "", false, true)
	result, err := service.NewOAuthService(h.Core).HandleCallback(provider, code, state, c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		// Never reflect provider/config errors (they can contain app credentials).
		log.Printf("[oauth] callback failed: %v", err)
		c.Redirect(302, "/#/oauth/callback?error="+url.QueryEscape("授权失败，请稍后重试"))
		return
	}
	svc := service.NewOAuthService(h.Core)
	if bound, _ := result["bound"].(bool); bound {
		c.Redirect(302, "/#/oauth/callback?bound=true&state="+url.QueryEscape(state))
		return
	}
	if need, _ := result["needRegister"].(bool); need {
		nick, _ := result["nickname"].(string)
		token, _ := result["registerToken"].(string)
		c.Redirect(302, svc.CallbackURL(true, token, "", nick, state))
		return
	}
	token, _ := result["token"].(string)
	refresh, _ := result["refreshToken"].(string)
	c.Redirect(302, svc.CallbackURL(false, token, refresh, "", state))
}

// ---- payment ----

func (h *Handler) PaymentPay(c *gin.Context) {
	var req struct {
		OrderNo       string `json:"orderNo"`
		PaymentMethod string `json:"paymentMethod"`
	}
	_ = c.ShouldBindJSON(&req)
	// Login is required: without ownership checks anyone could mint a payment
	// URL for an arbitrary order number.
	userID := h.currentUserID(c)
	if userID == 0 {
		Fail(c, 401, "请先登录")
		return
	}
	var order model.Order
	if err := h.Core.DB.Where("order_no = ?", req.OrderNo).First(&order).Error; err != nil {
		Fail(c, 404, "订单不存在")
		return
	}
	if order.UserID != userID {
		Fail(c, 403, "无权操作此订单")
		return
	}
	if order.Status != "pending" {
		Fail(c, 400, "订单状态已变更，无法继续支付")
		return
	}
	if order.PaymentMethod == "balance" || strings.EqualFold(strings.TrimSpace(req.PaymentMethod), "balance") {
		Fail(c, 400, "该订单为余额支付订单，请使用余额支付")
		return
	}
	url, err := service.NewPaymentService(h.Core).CreatePaymentURL(&order, req.PaymentMethod)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	c.JSON(200, gin.H{"success": true, "payUrl": url})
}

func (h *Handler) PaymentNotify(c *gin.Context) {
	params := map[string]string{}
	for k, v := range c.Request.URL.Query() {
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	if c.Request.Method == "POST" {
		_ = c.Request.ParseForm()
		for k, v := range c.Request.PostForm {
			if len(v) > 0 {
				params[k] = v[0]
			}
		}
	}
	if err := service.NewPaymentService(h.Core).HandleNotify(params); err != nil {
		c.String(200, "fail")
		return
	}
	c.String(200, "success")
}

func (h *Handler) PaymentReturn(c *gin.Context) {
	params := map[string]string{}
	for k, v := range c.Request.URL.Query() {
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	// The return URL must reflect the real order state. A user whose payment
	// failed (or was never verified) must not land on a success page.
	status := "success"
	if err := service.NewPaymentService(h.Core).HandleNotify(params); err != nil {
		// HandleNotify is idempotent: a completed order replays without
		// error, so this branch means the payment genuinely did not verify.
		status = "pending"
	}
	site := (&service.SettingsService{Core: h.Core}).Get("site_url", "http://localhost:5173")
	site = util.TrimSiteURL(site)
	c.Redirect(302, site+"/#/user?payment="+status)
}

// ---- webhook test ----

func (h *Handler) WebhookTest(c *gin.Context) {
	c.String(200, "Webhook received")
}
