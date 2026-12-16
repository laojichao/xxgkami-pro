package service

import (
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"xxgkami/backend/internal/config"
	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/store"
)

func newRechargeTestCore(t *testing.T) *Core {
	t.Helper()
	cfg := &config.Config{
		DBDriver:          "sqlite",
		DBDSN:             filepath.Join(t.TempDir(), "recharge.db"),
		SiteURL:           "http://localhost:5173",
		RunMigrations:     true,
		Seed:              true,
		SeedAdminPassword: "test-admin-password",
	}
	db, err := store.Init(cfg)
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	core := &Core{DB: db, Cfg: cfg}
	settings := &SettingsService{Core: core}
	for key, value := range map[string]string{
		"epay_api_url":             "https://pay.example.com",
		"epay_pid":                 "1001",
		"epay_key":                 "testkey",
		"balance_enabled":          "true",
		"balance_recharge_enabled": "true",
	} {
		if err := settings.Set(key, value); err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}
	return core
}

func createRechargeTestUser(t *testing.T, core *Core, balanceCents int64) model.User {
	t.Helper()
	user := model.User{Username: "recharge-user", Email: "recharge@example.com", Password: "x", Status: 1, TenantID: 1}
	if err := core.DB.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if balanceCents != 0 {
		if _, _, err := NewWalletService(core).AdjustBalance(AdjustWalletParams{
			TargetUserID: user.ID, AmountCents: balanceCents, Direction: "credit",
			Reason: "seed", RequestID: "seed-" + user.Username, OperatorName: "test",
		}); err != nil {
			t.Fatalf("seed balance: %v", err)
		}
	}
	return user
}

func signedRechargeParams(order *model.RechargeOrder, tradeNo, money string, key string) map[string]string {
	params := map[string]string{
		"pid": "1001", "trade_status": "TRADE_SUCCESS", "out_trade_no": order.RechargeNo,
		"trade_no": tradeNo, "money": money, "sign_type": "MD5",
	}
	params["sign"] = generateEpaySign(params, key)
	return params
}

func TestRechargeCallbackIdempotent(t *testing.T) {
	core := newRechargeTestCore(t)
	user := createRechargeTestUser(t, core, 0)
	svc := NewRechargeService(core)
	order, payURL, err := svc.CreateRechargePaymentURL(user.ID, 10000, "alipay")
	if err != nil {
		t.Fatalf("create recharge: %v", err)
	}
	u, _ := url.Parse(payURL)
	if u.Query().Get("out_trade_no") != order.RechargeNo {
		t.Fatalf("pay url out_trade_no = %s, want %s", u.Query().Get("out_trade_no"), order.RechargeNo)
	}
	params := signedRechargeParams(order, "TRADE-R-1", "100.00", "testkey")
	if err := svc.HandleRechargeNotify(params); err != nil {
		t.Fatalf("first notify: %v", err)
	}
	if err := svc.HandleRechargeNotify(params); err != nil {
		t.Fatalf("replay notify: %v", err)
	}
	wallet, err := NewWalletService(core).GetWallet(user.ID)
	if err != nil {
		t.Fatalf("wallet: %v", err)
	}
	if wallet.BalanceCents != 10000 {
		t.Fatalf("balance = %d, want 10000", wallet.BalanceCents)
	}
	var ledgerCount int64
	core.DB.Model(&model.WalletTransaction{}).Where("user_id = ? AND type = ?", user.ID, WalletTxRecharge).Count(&ledgerCount)
	if ledgerCount != 1 {
		t.Fatalf("recharge ledger count = %d, want 1", ledgerCount)
	}
	var stored model.RechargeOrder
	core.DB.Where("recharge_no = ?", order.RechargeNo).First(&stored)
	if stored.Status != RechargeStatusCompleted {
		t.Fatalf("recharge status = %s, want completed", stored.Status)
	}
}

func TestRechargeAmountTamperRejected(t *testing.T) {
	core := newRechargeTestCore(t)
	user := createRechargeTestUser(t, core, 0)
	svc := NewRechargeService(core)
	order, _, err := svc.CreateRechargePaymentURL(user.ID, 5000, "wxpay")
	if err != nil {
		t.Fatalf("create recharge: %v", err)
	}
	params := signedRechargeParams(order, "TRADE-R-2", "0.01", "testkey")
	if err := svc.HandleRechargeNotify(params); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("amount tamper error = %v, want mismatch", err)
	}
	wallet, _ := NewWalletService(core).GetWallet(user.ID)
	if wallet.BalanceCents != 0 {
		t.Fatalf("balance = %d, want 0", wallet.BalanceCents)
	}
}

func TestRechargeConcurrentCallbacksCreditOnce(t *testing.T) {
	core := newRechargeTestCore(t)
	user := createRechargeTestUser(t, core, 0)
	svc := NewRechargeService(core)
	order, _, err := svc.CreateRechargePaymentURL(user.ID, 3000, "qqpay")
	if err != nil {
		t.Fatalf("create recharge: %v", err)
	}
	params := signedRechargeParams(order, "TRADE-R-3", "30.00", "testkey")
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errCh <- svc.HandleRechargeNotify(params)
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil && !strings.Contains(err.Error(), "其他请求处理") && !strings.Contains(err.Error(), "状态不允许") {
			t.Fatalf("concurrent notify: %v", err)
		}
	}
	wallet, _ := NewWalletService(core).GetWallet(user.ID)
	if wallet.BalanceCents != 3000 {
		t.Fatalf("balance = %d, want 3000", wallet.BalanceCents)
	}
	var ledgerCount int64
	core.DB.Model(&model.WalletTransaction{}).Where("user_id = ? AND type = ?", user.ID, WalletTxRecharge).Count(&ledgerCount)
	if ledgerCount != 1 {
		t.Fatalf("recharge ledger count = %d, want 1", ledgerCount)
	}
}

func TestRechargeSwitchOffAndAmountLimits(t *testing.T) {
	core := newRechargeTestCore(t)
	user := createRechargeTestUser(t, core, 0)
	settings := &SettingsService{Core: core}
	if err := settings.Set("balance_recharge_enabled", "false"); err != nil {
		t.Fatalf("disable recharge: %v", err)
	}
	svc := NewRechargeService(core)
	if _, _, err := svc.CreateRechargePaymentURL(user.ID, 10000, "alipay"); err == nil {
		t.Fatal("expected recharge switch-off error")
	}
	if err := settings.Set("balance_recharge_enabled", "true"); err != nil {
		t.Fatalf("enable recharge: %v", err)
	}
	if _, _, err := svc.CreateRechargePaymentURL(user.ID, 99, "alipay"); err == nil {
		t.Fatal("expected minimum amount error")
	}
	if _, _, err := svc.CreateRechargePaymentURL(user.ID, rechargeMaxCents+1, "alipay"); err == nil {
		t.Fatal("expected maximum amount error")
	}
}
