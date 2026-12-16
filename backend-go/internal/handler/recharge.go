package handler

import (
	"strings"

	"github.com/gin-gonic/gin"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/service"
)

// CreateRecharge creates a pending recharge order and returns the Epay URL.
func (h *Handler) CreateRecharge(c *gin.Context) {
	userID := h.currentUserID(c)
	if userID == 0 {
		Fail(c, 401, "请先登录")
		return
	}
	var req model.RechargeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, 400, "请求参数错误")
		return
	}
	order, payURL, err := service.NewRechargeService(h.Core).CreateRechargePaymentURL(userID, req.AmountCents, req.PaymentMethod)
	if err != nil {
		HandleError(c, err)
		return
	}
	Success(c, gin.H{
		"rechargeNo":  order.RechargeNo,
		"payUrl":      payURL,
		"amountCents": order.AmountCents,
		"amount":      service.FormatCents(order.AmountCents),
	})
}

// RechargeNotify is the independent Epay callback for wallet top-ups.
func (h *Handler) RechargeNotify(c *gin.Context) {
	_ = c.Request.ParseForm()
	params := make(map[string]string)
	for k, v := range c.Request.URL.Query() {
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	for k, v := range c.Request.PostForm {
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	if err := service.NewRechargeService(h.Core).HandleRechargeNotify(params); err != nil {
		c.String(200, "fail")
		return
	}
	c.String(200, "success")
}

// RechargeReturn redirects the user back to the wallet page after Epay.
func (h *Handler) RechargeReturn(c *gin.Context) {
	// Only show a success state if the notification passed signature and
	// amount verification; the return URL itself is not trustworthy.
	status := "pending"
	params := make(map[string]string)
	for k, v := range c.Request.URL.Query() {
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	if err := service.NewRechargeService(h.Core).HandleRechargeNotify(params); err == nil {
		status = "success"
	}
	siteURL := strings.TrimRight((&service.SettingsService{Core: h.Core}).Get("site_url", h.Core.Cfg.SiteURL), "/")
	c.Redirect(302, siteURL+"/#/user?recharge="+status)
}

// ListMyRechargeOrders returns the current user's recharge history.
func (h *Handler) ListMyRechargeOrders(c *gin.Context) {
	userID := h.currentUserID(c)
	if userID == 0 {
		Fail(c, 401, "请先登录")
		return
	}
	page, size := queryInt(c, "page", 1), queryInt(c, "size", 20)
	rows, total, err := service.NewRechargeService(h.Core).ListRechargeOrders(userID, page, size)
	if err != nil {
		HandleError(c, err)
		return
	}
	items := make([]map[string]any, len(rows))
	for i, row := range rows {
		items[i] = service.RechargeOrderResponse(row)
	}
	Success(c, gin.H{"items": items, "total": total, "page": page, "size": size})
}
