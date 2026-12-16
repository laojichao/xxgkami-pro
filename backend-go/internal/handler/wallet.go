package handler

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/service"
)

func walletResponse(w *model.UserWallet) gin.H {
	updatedAt := any(nil)
	if w.UpdateTime != nil {
		updatedAt = *w.UpdateTime
	}
	return gin.H{
		"userId":       w.UserID,
		"balanceCents": w.BalanceCents,
		"balance":      service.CentsToYuan(w.BalanceCents),
		"currency":     "CNY",
		"updatedAt":    updatedAt,
	}
}

func walletTransactionResponse(tx model.WalletTransaction, includeOperator bool) gin.H {
	resp := gin.H{
		"id":                tx.ID,
		"userId":            tx.UserID,
		"type":              tx.Type,
		"amountCents":       tx.AmountCents,
		"amount":            service.CentsToYuan(tx.AmountCents),
		"balanceAfterCents": tx.BalanceAfterCents,
		"balanceAfter":      service.CentsToYuan(tx.BalanceAfterCents),
		"bizType":           tx.BizType,
		"bizNo":             tx.BizNo,
		"remark":            tx.Remark,
		"createTime":        tx.CreateTime,
	}
	if includeOperator {
		resp["operatorType"] = tx.OperatorType
		resp["operatorName"] = tx.OperatorName
	}
	return resp
}

func walletTransactionsResponse(rows []model.WalletTransaction, total int64, page, size int, includeOperator bool) gin.H {
	items := make([]gin.H, len(rows))
	for i, tx := range rows {
		items[i] = walletTransactionResponse(tx, includeOperator)
	}
	return gin.H{"items": items, "total": total, "page": page, "size": size}
}

// GetMyWallet returns the current user's balance snapshot.
func (h *Handler) GetMyWallet(c *gin.Context) {
	userID := h.currentUserID(c)
	if userID == 0 {
		Fail(c, 401, "请先登录")
		return
	}
	wallet, err := service.NewWalletService(h.Core).GetWallet(userID)
	if err != nil {
		HandleError(c, err)
		return
	}
	Success(c, walletResponse(wallet))
}

// ListMyWalletTransactions returns the current user's ledger page.
func (h *Handler) ListMyWalletTransactions(c *gin.Context) {
	userID := h.currentUserID(c)
	if userID == 0 {
		Fail(c, 401, "请先登录")
		return
	}
	page, size := queryInt(c, "page", 1), queryInt(c, "size", 20)
	rows, total, err := service.NewWalletService(h.Core).ListTransactions(userID, page, size, c.Query("type"))
	if err != nil {
		HandleError(c, err)
		return
	}
	Success(c, walletTransactionsResponse(rows, total, page, size, false))
}

// PayWithBalance pays a pending balance order from the current user's wallet.
func (h *Handler) PayWithBalance(c *gin.Context) {
	userID := h.currentUserID(c)
	if userID == 0 {
		Fail(c, 401, "请先登录")
		return
	}
	var req model.BalancePayRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, 400, "请求参数错误")
		return
	}
	order, wallet, err := service.NewOrderService(h.Core).PayOrderWithBalance(userID, req.OrderNo)
	if err != nil {
		HandleError(c, err)
		return
	}
	SuccessMsg(c, "支付成功", gin.H{
		"order":        order,
		"balanceCents": wallet.BalanceCents,
		"balance":      service.CentsToYuan(wallet.BalanceCents),
	})
}

// AdminGetUserWallet returns any user's balance to an administrator.
func (h *Handler) AdminGetUserWallet(c *gin.Context) {
	userID := paramUint(c, "id")
	if userID == 0 {
		Fail(c, 400, "用户ID无效")
		return
	}
	wallet, err := service.NewWalletService(h.Core).GetWallet(userID)
	if err != nil {
		HandleError(c, err)
		return
	}
	Success(c, walletResponse(wallet))
}

// AdminListUserWalletTransactions returns any user's ledger page.
func (h *Handler) AdminListUserWalletTransactions(c *gin.Context) {
	userID := paramUint(c, "id")
	if userID == 0 {
		Fail(c, 400, "用户ID无效")
		return
	}
	page, size := queryInt(c, "page", 1), queryInt(c, "size", 20)
	rows, total, err := service.NewWalletService(h.Core).ListTransactions(userID, page, size, c.Query("type"))
	if err != nil {
		HandleError(c, err)
		return
	}
	Success(c, walletTransactionsResponse(rows, total, page, size, true))
}

// AdminListWalletTransactions returns the global ledger with optional filters.
func (h *Handler) AdminListWalletTransactions(c *gin.Context) {
	userID := uint(0)
	if v := queryInt(c, "userId", 0); v > 0 {
		userID = uint(v)
	}
	page, size := queryInt(c, "page", 1), queryInt(c, "size", 20)
	var startTime, endTime *time.Time
	if raw := strings.TrimSpace(c.Query("startTime")); raw != "" {
		if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
			startTime = &t
		}
	}
	if raw := strings.TrimSpace(c.Query("endTime")); raw != "" {
		if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
			end := t.Add(24*time.Hour - time.Nanosecond)
			endTime = &end
		}
	}
	rows, total, err := service.NewWalletService(h.Core).AdminListTransactions(userID, c.Query("type"), startTime, endTime, page, size)
	if err != nil {
		HandleError(c, err)
		return
	}
	Success(c, walletTransactionsResponse(rows, total, page, size, true))
}

// AdminAdjustWallet credits or debits a user wallet. Route-level RBAC limits
// this endpoint to super_admin.
func (h *Handler) AdminAdjustWallet(c *gin.Context) {
	targetUserID := paramUint(c, "id")
	if targetUserID == 0 {
		Fail(c, 400, "用户ID无效")
		return
	}
	var req model.WalletAdjustRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, 400, "请求参数错误")
		return
	}
	operatorID, operatorName := h.adminIdentity(c)
	wallet, ledger, err := service.NewWalletService(h.Core).AdjustBalance(service.AdjustWalletParams{
		TargetUserID: targetUserID, AmountCents: req.AmountCents, Direction: req.Direction,
		Reason: req.Reason, RequestID: req.RequestID, OperatorID: operatorID,
		OperatorName: operatorName, IPAddress: c.ClientIP(),
	})
	if err != nil {
		HandleError(c, err)
		return
	}
	SuccessMsg(c, "余额调整成功", gin.H{
		"balanceCents":  wallet.BalanceCents,
		"balance":       service.CentsToYuan(wallet.BalanceCents),
		"transactionId": ledger.ID,
	})
}

// AdminRefundOrder refunds a completed balance order. Route-level RBAC limits
// this endpoint to super_admin.
func (h *Handler) AdminRefundOrder(c *gin.Context) {
	orderNo := strings.TrimSpace(c.Param("orderNo"))
	if orderNo == "" {
		Fail(c, 400, "订单号无效")
		return
	}
	var req model.WalletRefundRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, 400, "请求参数错误")
		return
	}
	disableCards := true
	if req.DisableCards != nil {
		disableCards = *req.DisableCards
	}
	operatorID, operatorName := h.adminIdentity(c)
	order, wallet, ledger, err := service.NewWalletService(h.Core).RefundBalanceOrder(service.RefundOrderParams{
		OrderNo: orderNo, Reason: req.Reason, RequestID: req.RequestID, DisableCards: disableCards,
		OperatorID: operatorID, OperatorName: operatorName, IPAddress: c.ClientIP(),
	})
	if err != nil {
		HandleError(c, err)
		return
	}
	SuccessMsg(c, "退款成功", gin.H{
		"order":         order,
		"refundedCents": ledger.AmountCents,
		"balanceCents":  wallet.BalanceCents,
		"balance":       service.CentsToYuan(wallet.BalanceCents),
	})
}

func (h *Handler) adminIdentity(c *gin.Context) (uint, string) {
	id := h.currentUserID(c)
	if id == 0 {
		id = claimID(c)
	}
	name := ""
	if v, ok := c.Get("username"); ok {
		if s, ok := v.(string); ok {
			name = s
		}
	}
	return id, name
}
