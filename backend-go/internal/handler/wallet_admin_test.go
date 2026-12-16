package handler

import (
	"strings"
	"testing"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/service"
	"xxgkami/backend/internal/util"
)

func loginAdminWithRole(t *testing.T, a *testApp, username, role string) string {
	t.Helper()
	hash, err := util.HashPassword("{{SECRET_2yjs7xiu}}")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	admin := model.Admin{Username: username, Password: hash, Email: username + "@example.com", Role: role, TenantID: 1}
	if err := a.core.DB.Create(&admin).Error; err != nil {
		t.Fatalf("create admin: %v", err)
	}
	w := a.request("POST", "/api/auth/admin/login", "", map[string]any{"username": username, "password": "{{SECRET_2yjs7xiu}}"})
	if w.Code != 200 {
		t.Fatalf("admin login status=%d body=%s", w.Code, w.Body.String())
	}
	data := parseJSON(t, w)["data"].(map[string]any)
	token, _ := data["token"].(string)
	if token == "" {
		t.Fatalf("no admin token: %s", w.Body.String())
	}
	return token
}

func adjustWallet(t *testing.T, a *testApp, token string, userID uint, body map[string]any) int {
	t.Helper()
	w := a.request("POST", "/api/admin/users/"+uintString(userID)+"/wallet/adjust", token, body)
	return w.Code
}

func TestAdminWalletAdjustCreditDebitAndIdempotency(t *testing.T) {
	a := newTestApp(t)
	superToken := adminToken(t, a)
	user, _ := balanceUser(t, a, "wallet-adjust", 0)

	code := adjustWallet(t, a, superToken, user.ID, map[string]any{
		"amountCents": 5000, "direction": "credit", "reason": "测试充值", "requestId": "adjust-1",
	})
	if code != 200 {
		t.Fatalf("credit status=%d", code)
	}
	if got := walletBalance(t, a, user.ID); got != 5000 {
		t.Fatalf("balance after credit = %d, want 5000", got)
	}
	// Same request id must not credit twice.
	if code := adjustWallet(t, a, superToken, user.ID, map[string]any{
		"amountCents": 5000, "direction": "credit", "reason": "测试充值", "requestId": "adjust-1",
	}); code != 200 {
		t.Fatalf("idempotent replay status=%d", code)
	}
	if got := walletBalance(t, a, user.ID); got != 5000 {
		t.Fatalf("balance after replay = %d, want 5000", got)
	}
	var ledgerCount int64
	a.core.DB.Model(&model.WalletTransaction{}).Where("user_id = ? AND type = ?", user.ID, service.WalletTxAdminAdjust).Count(&ledgerCount)
	if ledgerCount != 1 {
		t.Fatalf("adjust ledger count = %d, want 1", ledgerCount)
	}
	if code := adjustWallet(t, a, superToken, user.ID, map[string]any{
		"amountCents": 2000, "direction": "debit", "reason": "测试扣减", "requestId": "adjust-2",
	}); code != 200 {
		t.Fatalf("debit status=%d", code)
	}
	if got := walletBalance(t, a, user.ID); got != 3000 {
		t.Fatalf("balance after debit = %d, want 3000", got)
	}
	if code := adjustWallet(t, a, superToken, user.ID, map[string]any{
		"amountCents": 999999, "direction": "debit", "reason": "超额", "requestId": "adjust-3",
	}); code != 400 {
		t.Fatalf("overdraw status=%d, want 400", code)
	}
	var opCount int64
	a.core.DB.Model(&model.OperationLog{}).Where("operation_type = ?", "wallet.adjust").Count(&opCount)
	if opCount < 2 {
		t.Fatalf("audit log count = %d, want >= 2", opCount)
	}
}

func TestAdminWalletAdjustLimitAndValidation(t *testing.T) {
	a := newTestApp(t)
	superToken := adminToken(t, a)
	user, _ := balanceUser(t, a, "wallet-limit", 0)
	if err := a.core.DB.Model(&model.Setting{}).Where("name = ?", "balance_admin_adjust_limit_cents").Update("value", "1000").Error; err != nil {
		t.Fatalf("set limit: %v", err)
	}
	if code := adjustWallet(t, a, superToken, user.ID, map[string]any{
		"amountCents": 1001, "direction": "credit", "reason": "超限", "requestId": "limit-1",
	}); code != 400 {
		t.Fatalf("over limit status=%d, want 400", code)
	}
	if code := adjustWallet(t, a, superToken, user.ID, map[string]any{
		"amountCents": 0, "direction": "credit", "reason": "零", "requestId": "limit-2",
	}); code != 400 {
		t.Fatalf("zero amount status=%d, want 400", code)
	}
	if code := adjustWallet(t, a, superToken, user.ID, map[string]any{
		"amountCents": 100, "direction": "credit", "reason": "", "requestId": "limit-3",
	}); code != 400 {
		t.Fatalf("missing reason status=%d, want 400", code)
	}
}

func TestAdminWalletRBAC(t *testing.T) {
	a := newTestApp(t)
	user, userToken := balanceUser(t, a, "wallet-rbac", 0)
	adminOnlyToken := loginAdminWithRole(t, a, "admin-only", "admin")

	// admin can view balances and ledger, but cannot adjust.
	if w := a.request("GET", "/api/admin/users/"+uintString(user.ID)+"/wallet", adminOnlyToken, nil); w.Code != 200 {
		t.Fatalf("admin view wallet status=%d body=%s", w.Code, w.Body.String())
	}
	if code := adjustWallet(t, a, adminOnlyToken, user.ID, map[string]any{
		"amountCents": 100, "direction": "credit", "reason": "越权", "requestId": "rbac-1",
	}); code != 403 {
		t.Fatalf("admin adjust status=%d, want 403", code)
	}
	// A normal user cannot access admin APIs.
	if code := adjustWallet(t, a, userToken, user.ID, map[string]any{
		"amountCents": 100, "direction": "credit", "reason": "越权", "requestId": "rbac-2",
	}); code != 403 {
		t.Fatalf("user adjust status=%d, want 403", code)
	}
	if w := a.request("GET", "/api/admin/users/"+uintString(user.ID)+"/wallet", userToken, nil); w.Code != 403 {
		t.Fatalf("user view admin wallet status=%d, want 403", w.Code)
	}
}

func TestBalanceOrderRefundAndUsedCardGuard(t *testing.T) {
	a := newTestApp(t)
	enableBalancePay(t, a)
	superToken := adminToken(t, a)
	user, token := balanceUser(t, a, "wallet-refund", 10000)
	pricingID := timePricingID(t, a)
	order := createBalanceOrder(t, a, token, pricingID, 1)
	if w := a.request("POST", "/api/payment/balance", token, map[string]any{"orderNo": order.OrderNo}); w.Code != 200 {
		t.Fatalf("pay status=%d body=%s", w.Code, w.Body.String())
	}
	if got := walletBalance(t, a, user.ID); got != 6500 {
		t.Fatalf("balance before refund = %d, want 6500", got)
	}
	w := a.request("POST", "/api/admin/orders/"+order.OrderNo+"/refund", superToken, map[string]any{
		"reason": "测试退款", "requestId": "refund-1",
	})
	if w.Code != 200 {
		t.Fatalf("refund status=%d body=%s", w.Code, w.Body.String())
	}
	if got := walletBalance(t, a, user.ID); got != 10000 {
		t.Fatalf("balance after refund = %d, want 10000", got)
	}
	var got model.Order
	a.core.DB.Where("order_no = ?", order.OrderNo).First(&got)
	if got.Status != "refunded" {
		t.Fatalf("order status = %s, want refunded", got.Status)
	}
	var cardCount, disabledCount int64
	a.core.DB.Model(&model.Card{}).Where("order_no = ?", order.OrderNo).Count(&cardCount)
	a.core.DB.Model(&model.Card{}).Where("order_no = ? AND status = 2", order.OrderNo).Count(&disabledCount)
	if cardCount == 0 || disabledCount != cardCount {
		t.Fatalf("cards total=%d disabled=%d, want all disabled", cardCount, disabledCount)
	}
	// Retry is idempotent.
	w = a.request("POST", "/api/admin/orders/"+order.OrderNo+"/refund", superToken, map[string]any{
		"reason": "测试退款", "requestId": "refund-2",
	})
	if w.Code != 200 {
		t.Fatalf("refund retry status=%d body=%s", w.Code, w.Body.String())
	}
	if got := walletBalance(t, a, user.ID); got != 10000 {
		t.Fatalf("balance after retry = %d, want 10000", got)
	}

	// A used card makes the order non-refundable.
	order2 := createBalanceOrder(t, a, token, pricingID, 1)
	if w := a.request("POST", "/api/payment/balance", token, map[string]any{"orderNo": order2.OrderNo}); w.Code != 200 {
		t.Fatalf("pay order2 status=%d body=%s", w.Code, w.Body.String())
	}
	if err := a.core.DB.Model(&model.Card{}).Where("order_no = ?", order2.OrderNo).Update("status", 1).Error; err != nil {
		t.Fatalf("mark card used: %v", err)
	}
	w = a.request("POST", "/api/admin/orders/"+order2.OrderNo+"/refund", superToken, map[string]any{
		"reason": "已使用退款", "requestId": "refund-3",
	})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "卡密已被使用") {
		t.Fatalf("used card refund status=%d body=%s", w.Code, w.Body.String())
	}
}
