package handler

import (
	"testing"

	"xxgkami/backend/internal/service"
)

func TestReconcileWalletsAfterAdjustPayAndRefund(t *testing.T) {
	a := newTestApp(t)
	enableBalancePay(t, a)
	superToken := adminToken(t, a)
	user, token := balanceUser(t, a, "reconcile-user", 0)

	// Top up via admin adjustment, then pay and refund a real balance order.
	if code := adjustWallet(t, a, superToken, user.ID, map[string]any{
		"amountCents": 10000, "direction": "credit", "reason": "对账测试充值", "requestId": "reconcile-adjust-1",
	}); code != 200 {
		t.Fatalf("adjust status=%d", code)
	}
	order := createBalanceOrder(t, a, token, timePricingID(t, a), 1)
	if w := a.request("POST", "/api/payment/balance", token, map[string]any{"orderNo": order.OrderNo}); w.Code != 200 {
		t.Fatalf("pay status=%d body=%s", w.Code, w.Body.String())
	}
	if w := a.request("POST", "/api/admin/orders/"+order.OrderNo+"/refund", superToken, map[string]any{
		"reason": "对账测试退款", "requestId": "reconcile-refund-1",
	}); w.Code != 200 {
		t.Fatalf("refund status=%d body=%s", w.Code, w.Body.String())
	}

	result, err := service.ReconcileWallets(a.core.DB)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if len(result.Issues) != 0 {
		t.Fatalf("expected clean reconciliation, got %+v", result.Issues)
	}
	if result.WalletsChecked == 0 {
		t.Fatal("expected at least one wallet checked")
	}

	// Tamper with the latest ledger snapshot: reconciliation must detect it.
	var txRow struct {
		ID uint
	}
	if err := a.core.DB.Table("wallet_transactions").Select("id").Where("user_id = ?", user.ID).Order("id DESC").First(&txRow).Error; err != nil {
		t.Fatalf("load latest tx: %v", err)
	}
	if err := a.core.DB.Table("wallet_transactions").Where("id = ?", txRow.ID).Update("balance_after_cents", 1).Error; err != nil {
		t.Fatalf("tamper ledger: %v", err)
	}
	result, err = service.ReconcileWallets(a.core.DB)
	if err != nil {
		t.Fatalf("reconcile after tamper: %v", err)
	}
	if len(result.Issues) == 0 {
		t.Fatal("expected reconciliation to detect tampered ledger")
	}
	found := false
	for _, issue := range result.Issues {
		if issue.UserID == user.ID && issue.Reason == "latest_ledger_mismatch" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected latest_ledger_mismatch, got %+v", result.Issues)
	}
}
