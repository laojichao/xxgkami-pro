package handler

import (
	"strings"
	"sync"
	"testing"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/service"
)

func enableBalancePay(t *testing.T, a *testApp) {
	t.Helper()
	for name, value := range map[string]string{
		"balance_enabled":     "true",
		"balance_pay_enabled": "true",
	} {
		if err := a.core.DB.Model(&model.Setting{}).Where("name = ?", name).Update("value", value).Error; err != nil {
			t.Fatalf("enable %s: %v", name, err)
		}
	}
}

func balanceUser(t *testing.T, a *testApp, username string, cents int64) (model.User, string) {
	t.Helper()
	token := userToken(t, a, username)
	var user model.User
	if err := a.core.DB.Where("username = ?", username).First(&user).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	if _, err := service.NewWalletService(a.core).GetWallet(user.ID); err != nil {
		t.Fatalf("ensure wallet: %v", err)
	}
	if err := a.core.DB.Model(&model.UserWallet{}).Where("user_id = ?", user.ID).Update("balance_cents", cents).Error; err != nil {
		t.Fatalf("set balance: %v", err)
	}
	return user, token
}

func timePricingID(t *testing.T, a *testApp) uint {
	t.Helper()
	var pricing model.CardPricing
	if err := a.core.DB.Where("type = ? AND value = ?", "time", 30).First(&pricing).Error; err != nil {
		t.Fatalf("load pricing: %v", err)
	}
	return pricing.ID
}

func createBalanceOrder(t *testing.T, a *testApp, token string, pricingID uint, quantity int) model.Order {
	t.Helper()
	w := a.request("POST", "/api/orders", token, map[string]any{
		"cardType": "time", "cardSpec": "30天时间卡", "pricingId": pricingID,
		"quantity": quantity, "paymentMethod": "balance",
	})
	if w.Code != 200 {
		t.Fatalf("create order status=%d body=%s", w.Code, w.Body.String())
	}
	out := parseJSON(t, w)
	data := out["data"].(map[string]any)
	orderNo, _ := data["order_id"].(string)
	if orderNo == "" {
		t.Fatalf("missing order id: %s", w.Body.String())
	}
	var order model.Order
	if err := a.core.DB.Where("order_no = ?", orderNo).First(&order).Error; err != nil {
		t.Fatalf("load order: %v", err)
	}
	return order
}

func walletBalance(t *testing.T, a *testApp, userID uint) int64 {
	t.Helper()
	var wallet model.UserWallet
	if err := a.core.DB.Where("user_id = ?", userID).First(&wallet).Error; err != nil {
		t.Fatalf("load wallet: %v", err)
	}
	return wallet.BalanceCents
}

func TestBalancePaymentEndToEndAndIdempotentRetry(t *testing.T) {
	a := newTestApp(t)
	enableBalancePay(t, a)
	user, token := balanceUser(t, a, "balance-e2e", 10000)
	pricingID := timePricingID(t, a)
	order := createBalanceOrder(t, a, token, pricingID, 1)
	// The order response must not contain an epay URL for balance orders.
	if order.PaymentMethod != "balance" || order.TotalPrice != 35 {
		t.Fatalf("unexpected order: method=%s total=%v", order.PaymentMethod, order.TotalPrice)
	}

	w := a.request("POST", "/api/payment/balance", token, map[string]any{"orderNo": order.OrderNo})
	if w.Code != 200 {
		t.Fatalf("pay status=%d body=%s", w.Code, w.Body.String())
	}
	out := parseJSON(t, w)
	data := out["data"].(map[string]any)
	if data["balanceCents"].(float64) != 6500 {
		t.Fatalf("balance after pay = %v, want 6500", data["balanceCents"])
	}
	var got model.Order
	if err := a.core.DB.Where("order_no = ?", order.OrderNo).First(&got).Error; err != nil {
		t.Fatalf("reload order: %v", err)
	}
	if got.Status != "completed" || got.CardKeys == "" || got.PayTime == nil {
		t.Fatalf("order not completed: %+v", got)
	}
	if walletBalance(t, a, user.ID) != 6500 {
		t.Fatalf("wallet balance = %d, want 6500", walletBalance(t, a, user.ID))
	}
	var ledgerCount int64
	a.core.DB.Model(&model.WalletTransaction{}).Where("user_id = ? AND type = ?", user.ID, service.WalletTxPayment).Count(&ledgerCount)
	if ledgerCount != 1 {
		t.Fatalf("payment ledger count = %d, want 1", ledgerCount)
	}
	// A retried request must return success without a second debit.
	w = a.request("POST", "/api/payment/balance", token, map[string]any{"orderNo": order.OrderNo})
	if w.Code != 200 {
		t.Fatalf("idempotent retry status=%d body=%s", w.Code, w.Body.String())
	}
	if walletBalance(t, a, user.ID) != 6500 {
		t.Fatalf("wallet changed on retry: %d", walletBalance(t, a, user.ID))
	}
	a.core.DB.Model(&model.WalletTransaction{}).Where("user_id = ? AND type = ?", user.ID, service.WalletTxPayment).Count(&ledgerCount)
	if ledgerCount != 1 {
		t.Fatalf("payment ledger count after retry = %d, want 1", ledgerCount)
	}
}

func TestBalancePaymentInsufficientAndCardFailureRollback(t *testing.T) {
	a := newTestApp(t)
	enableBalancePay(t, a)
	user, token := balanceUser(t, a, "balance-rollback", 1000)
	pricingID := timePricingID(t, a)
	order := createBalanceOrder(t, a, token, pricingID, 1)

	w := a.request("POST", "/api/payment/balance", token, map[string]any{"orderNo": order.OrderNo})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "余额不足") {
		t.Fatalf("insufficient status=%d body=%s", w.Code, w.Body.String())
	}
	if got := walletBalance(t, a, user.ID); got != 1000 {
		t.Fatalf("balance after insufficient = %d, want 1000", got)
	}
	var got model.Order
	a.core.DB.Where("order_no = ?", order.OrderNo).First(&got)
	if got.Status != "pending" {
		t.Fatalf("order status after insufficient = %s, want pending", got.Status)
	}

	// Force card generation to fail after the wallet debit inside the
	// transaction: everything must roll back and the order must stay payable.
	if err := a.core.DB.Model(&model.Order{}).Where("id = ?", order.ID).Update("quantity", 0).Error; err != nil {
		t.Fatalf("tamper quantity: %v", err)
	}
	a.core.DB.Model(&model.UserWallet{}).Where("user_id = ?", user.ID).Update("balance_cents", 10000)
	w = a.request("POST", "/api/payment/balance", token, map[string]any{"orderNo": order.OrderNo})
	if w.Code == 200 {
		t.Fatalf("card failure should not succeed: %s", w.Body.String())
	}
	if got := walletBalance(t, a, user.ID); got != 10000 {
		t.Fatalf("balance after card failure = %d, want 10000 (rolled back)", got)
	}
	a.core.DB.Where("order_no = ?", order.OrderNo).First(&got)
	if got.Status != "pending" {
		t.Fatalf("order status after card failure = %s, want pending", got.Status)
	}
	var ledgerCount int64
	a.core.DB.Model(&model.WalletTransaction{}).Where("idempotency_key = ?", "pay:"+order.OrderNo).Count(&ledgerCount)
	if ledgerCount != 0 {
		t.Fatalf("ledger rows after rollback = %d, want 0", ledgerCount)
	}
}

func TestBalancePaymentConcurrentSameOrderOnlyOneDebit(t *testing.T) {
	a := newTestApp(t)
	enableBalancePay(t, a)
	user, token := balanceUser(t, a, "balance-concurrent", 10000)
	pricingID := timePricingID(t, a)
	order := createBalanceOrder(t, a, token, pricingID, 1)
	svc := service.NewOrderService(a.core)

	const workers = 2
	var wg sync.WaitGroup
	results := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _, results[idx] = svc.PayOrderWithBalance(user.ID, order.OrderNo)
		}(i)
	}
	wg.Wait()
	success := 0
	for _, err := range results {
		if err == nil {
			success++
		}
	}
	if success == 0 {
		t.Fatalf("no concurrent request succeeded: %v", results)
	}
	var ledgerCount int64
	a.core.DB.Model(&model.WalletTransaction{}).Where("idempotency_key = ?", "pay:"+order.OrderNo).Count(&ledgerCount)
	if ledgerCount != 1 {
		t.Fatalf("ledger count = %d, want 1", ledgerCount)
	}
	if got := walletBalance(t, a, user.ID); got != 6500 {
		t.Fatalf("balance = %d, want 6500", got)
	}
	var got model.Order
	a.core.DB.Where("order_no = ?", order.OrderNo).First(&got)
	if got.Status != "completed" {
		t.Fatalf("order status = %s, want completed", got.Status)
	}
}

func TestBalancePaymentSwitchOffKeepsLegacyBehaviour(t *testing.T) {
	a := newTestApp(t)
	user, token := balanceUser(t, a, "balance-off", 10000)
	pricingID := timePricingID(t, a)
	w := a.request("POST", "/api/orders", token, map[string]any{
		"cardType": "time", "cardSpec": "30天时间卡", "pricingId": pricingID,
		"quantity": 1, "paymentMethod": "balance",
	})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "余额支付未开启") {
		t.Fatalf("balance off status=%d body=%s", w.Code, w.Body.String())
	}
	var orders int64
	a.core.DB.Model(&model.Order{}).Where("user_id = ?", user.ID).Count(&orders)
	if orders != 0 {
		t.Fatalf("order created while balance disabled: %d", orders)
	}
}

func TestBalancePaymentRejectsOtherUsersOrder(t *testing.T) {
	a := newTestApp(t)
	enableBalancePay(t, a)
	_, ownerToken := balanceUser(t, a, "balance-owner", 10000)
	_, otherToken := balanceUser(t, a, "balance-other", 10000)
	pricingID := timePricingID(t, a)
	order := createBalanceOrder(t, a, ownerToken, pricingID, 1)
	w := a.request("POST", "/api/payment/balance", otherToken, map[string]any{"orderNo": order.OrderNo})
	if w.Code != 403 {
		t.Fatalf("other user pay status=%d body=%s", w.Code, w.Body.String())
	}
	if got := walletBalance(t, a, order.UserID); got != 10000 {
		t.Fatalf("owner balance changed: %d", got)
	}
}
