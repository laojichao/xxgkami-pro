package handler

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"xxgkami/backend/internal/config"
	"xxgkami/backend/internal/i18n"
	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/service"
	"xxgkami/backend/internal/store"
	"xxgkami/backend/internal/util"
)

type testApp struct {
	router *gin.Engine
	core   *service.Core
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		Port: "0", ContextPath: "/api", DBDriver: "sqlite",
		DBDSN: filepath.Join(dir, "test.db"), JWTSecret: "test-secret-key-which-is-long-enough-for-hs256",
		JWTIssuer: "test", AccessTTLMin: 60, RefreshTTLMin: 10080,
		UploadDir: filepath.Join(dir, "uploads"), BackupDir: filepath.Join(dir, "backups"),
		LogDir: filepath.Join(dir, "logs"), KeyDir: filepath.Join(dir, "keys"),
		SiteURL: "http://localhost:5173", RunMigrations: true, Seed: true,
		SeedAdminPassword: "admin123", GinMode: gin.TestMode,
	}
	db, err := store.Init(cfg)
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	if err := store.Seed(db); err != nil {
		t.Fatalf("seed: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	keys, err := util.LoadOrCreateKeyManager(cfg.KeyDir)
	if err != nil {
		t.Fatalf("keys: %v", err)
	}
	jwt := util.NewJWTManager(cfg.JWTSecret, cfg.JWTIssuer, time.Hour, 7*24*time.Hour)
	core := service.NewCore(db, cfg, jwt, keys, i18n.New())
	h := New(core, service.NewMonitorService(core), service.NewOnlineUserService())
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h.RegisterRoutes(r)
	return &testApp{router: r, core: core}
}

func (a *testApp) request(method, path, token string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func parseJSON(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid json (%d): %s", w.Code, w.Body.String())
	}
	return out
}

func adminToken(t *testing.T, a *testApp) string {
	t.Helper()
	w := a.request("POST", "/api/auth/admin/login", "", map[string]any{"username": "admin", "password": "admin123"})
	if w.Code != 200 {
		t.Fatalf("admin login status=%d body=%s", w.Code, w.Body.String())
	}
	out := parseJSON(t, w)
	data, _ := out["data"].(map[string]any)
	token, _ := data["token"].(string)
	if token == "" {
		t.Fatalf("no token: %s", w.Body.String())
	}
	return token
}

func userToken(t *testing.T, a *testApp, username string) string {
	t.Helper()
	hash, err := util.HashPassword("{{SECRET_2yjs7xiu}}")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user := model.User{Username: username, Email: model.NullableString(username + "@example.com"), Password: hash, Status: 1}
	if err := a.core.DB.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	w := a.request("POST", "/api/auth/user/login", "", map[string]any{"username": username, "password": "{{SECRET_2yjs7xiu}}"})
	if w.Code != 200 {
		t.Fatalf("user login status=%d body=%s", w.Code, w.Body.String())
	}
	data, _ := parseJSON(t, w)["data"].(map[string]any)
	token, _ := data["token"].(string)
	if token == "" {
		t.Fatalf("no user token: %s", w.Body.String())
	}
	return token
}

func TestHealthAndSettings(t *testing.T) {
	a := newTestApp(t)
	if w := a.request("GET", "/api/health", "", nil); w.Code != 200 {
		t.Fatalf("health=%d", w.Code)
	}
	w := a.request("GET", "/api/settings/all", "", nil)
	out := parseJSON(t, w)
	data := out["data"].(map[string]any)
	if data["site_title"] != "小小怪卡密验证系统" {
		t.Fatalf("unexpected settings: %v", data["site_title"])
	}
}

func TestPublicSettingsHidesSecrets(t *testing.T) {
	a := newTestApp(t)
	if err := a.core.DB.Model(&model.Setting{}).Where("name = ?", "epay_key").Update("value", "secret-epay-key").Error; err != nil {
		t.Fatalf("set epay key: %v", err)
	}
	if err := a.core.DB.Create(&model.Setting{Name: "bind_token:1", Value: "secret-bind-token"}).Error; err != nil {
		t.Fatalf("set bind token: %v", err)
	}

	w := a.request("GET", "/api/settings/all", "", nil)
	data := parseJSON(t, w)["data"].(map[string]any)
	for _, key := range []string{"epay_key", "smtp_password", "oauth_appkey", "wechat_secret", "ai_api_key", "bind_token:1"} {
		if _, exists := data[key]; exists {
			t.Fatalf("public settings leaked %s: %v", key, data[key])
		}
	}
	if title, _ := data["site_title"].(string); title == "" {
		t.Fatalf("public settings lost site_title")
	}

	token := adminToken(t, a)
	w = a.request("GET", "/api/settings/all", token, nil)
	data = parseJSON(t, w)["data"].(map[string]any)
	if data["epay_key"] != "secret-epay-key" {
		t.Fatalf("admin settings should include editable secrets: %v", data["epay_key"])
	}
	if _, exists := data["bind_token:1"]; exists {
		t.Fatalf("bind tokens must never be returned in bulk")
	}
}

func TestAdminLoginWrongPassword(t *testing.T) {
	a := newTestApp(t)
	w := a.request("POST", "/api/auth/admin/login", "", map[string]any{"username": "admin", "password": "wrong"})
	if w.Code != 400 {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateAndUseTimeCard(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	w := a.request("POST", "/api/cards/admin/create", token, map[string]any{
		"count": 1, "card_type": "time", "duration": 7, "allow_reverify": 1,
	})
	if w.Code != 200 {
		t.Fatalf("create=%d %s", w.Code, w.Body.String())
	}
	var card model.Card
	if err := a.core.DB.Order("id desc").First(&card).Error; err != nil {
		t.Fatalf("query card: %v", err)
	}
	if len(card.CardKey) != 32 || card.EncryptionType != "sha1" {
		t.Fatalf("unexpected standard card (want 32-hex 128-bit key): %+v", card)
	}
	w = a.request("POST", "/api/cards/use", "", map[string]any{"card_key": card.CardKey, "device_id": "device-1", "machine_code": "machine-1"})
	if w.Code != 200 {
		t.Fatalf("use=%d %s", w.Code, w.Body.String())
	}
	var used model.Card
	a.core.DB.First(&used, card.ID)
	if used.Status != 1 || used.ExpireTime == nil || used.MachineCode != "machine-1" {
		t.Fatalf("card not activated: %+v", used)
	}
	// repeat verification is allowed and must keep expiry stable
	firstExpire := *used.ExpireTime
	time.Sleep(5 * time.Millisecond)
	w = a.request("POST", "/api/cards/use", "", map[string]any{"card_key": card.CardKey, "device_id": "device-1", "machine_code": "machine-1"})
	if w.Code != 200 {
		t.Fatalf("reverify=%d %s", w.Code, w.Body.String())
	}
	a.core.DB.First(&used, card.ID)
	if !used.ExpireTime.Equal(firstExpire) {
		t.Fatalf("expiry changed on reverify: %v → %v", firstExpire, used.ExpireTime)
	}
}

func TestCreateAndUseCountCard(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	w := a.request("POST", "/api/cards/admin/create", token, map[string]any{
		"count": 1, "card_type": "count", "total_count": 2, "allow_reverify": 0,
	})
	if w.Code != 200 {
		t.Fatalf("create=%d %s", w.Code, w.Body.String())
	}
	var card model.Card
	a.core.DB.Order("id desc").First(&card)
	for i := 0; i < 2; i++ {
		w = a.request("POST", "/api/cards/use", "", map[string]any{"card_key": card.CardKey, "device_id": "d1"})
		if w.Code != 200 {
			t.Fatalf("use %d=%d %s", i, w.Code, w.Body.String())
		}
	}
	var used model.Card
	a.core.DB.First(&used, card.ID)
	if used.RemainingCount != 0 || used.Status != 1 {
		t.Fatalf("unexpected count card: %+v", used)
	}
	w = a.request("POST", "/api/cards/use", "", map[string]any{"card_key": card.CardKey, "device_id": "d1"})
	if w.Code != 403 {
		t.Fatalf("expected exhausted 403, got %d %s", w.Code, w.Body.String())
	}
}

func TestAdvancedCardRoundTrip(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	w := a.request("POST", "/api/cards/admin/create", token, map[string]any{
		"count": 1, "card_type": "time", "duration": 30, "encryption_type": "advanced",
	})
	if w.Code != 200 {
		t.Fatalf("create=%d %s", w.Code, w.Body.String())
	}
	out := parseJSON(t, w)
	generated := out["data"].([]any)
	if len(generated) != 1 {
		t.Fatalf("unexpected create response: %v", out)
	}
	fullKey, _ := generated[0].(map[string]any)["card_key"].(string)
	if len(splitDollar(fullKey)) != 3 {
		t.Fatalf("create response must return the full one-time key: %q", fullKey)
	}
	var card model.Card
	a.core.DB.Order("id desc").First(&card)
	if card.EncryptionType != "advanced" || card.CardKey == fullKey || !strings.HasPrefix(card.CardKey, "advanced:") {
		t.Fatalf("advanced plaintext key must not be persisted: %+v", card)
	}
	var status model.CardStatus
	if err := a.core.DB.Where("card_hash = ?", card.EncryptedKey).First(&status).Error; err != nil {
		t.Fatalf("missing card_status: %v", err)
	}
	w = a.request("GET", "/api/cards/admin/all", token, nil)
	list := parseJSON(t, w)["data"].([]any)
	if len(list) != 1 {
		t.Fatalf("unexpected card list: %v", list)
	}
	listedKey, _ := list[0].(map[string]any)["card_key"].(string)
	if listedKey == fullKey || !strings.Contains(listedKey, "****") {
		t.Fatalf("advanced key must be masked in admin lists: %q", listedKey)
	}
	w = a.request("POST", "/api/cards/use", "", map[string]any{"card_key": fullKey, "device_id": "adv-device", "machine_code": "adv-machine"})
	if w.Code != 200 {
		t.Fatalf("use advanced=%d %s", w.Code, w.Body.String())
	}
	var used model.Card
	a.core.DB.First(&used, card.ID)
	if used.Status != 1 || used.ExpireTime == nil {
		t.Fatalf("advanced card not activated: %+v", used)
	}
	if err := a.core.DB.Where("card_hash = ?", card.EncryptedKey).First(&status).Error; err != nil || status.ExpireTime == nil {
		t.Fatalf("card_status not activated: %+v err=%v", status, err)
	}
}

func splitDollar(s string) []string {
	out := []string{}
	cur := ""
	for _, r := range s {
		if r == '$' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	return append(out, cur)
}

func TestApiKeyProtectionAndOpenAPI(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	// create dedicated api key
	w := a.request("POST", "/api/admin/apikeys", token, map[string]any{"name": "test-key", "description": "test"})
	if w.Code != 200 {
		t.Fatalf("apikey create=%d %s", w.Code, w.Body.String())
	}
	var key model.ApiKey
	a.core.DB.Order("id desc").First(&key)
	if key.APIKey == "" {
		t.Fatalf("empty api key")
	}
	w = a.request("POST", "/api/cards/admin/create", token, map[string]any{"count": 2, "card_type": "count", "total_count": 1, "api_key_id": key.ID})
	if w.Code != 200 {
		t.Fatalf("create protected card=%d %s", w.Code, w.Body.String())
	}
	var card model.Card
	a.core.DB.Order("id desc").First(&card)
	w = a.request("POST", "/api/cards/use", "", map[string]any{"card_key": card.CardKey, "device_id": "d"})
	if w.Code != 403 {
		t.Fatalf("expected exclusive-card rejection, got %d", w.Code)
	}
	// The documented GET/POST api_key parameter remains supported for the
	// public open API; the header is preferred when both are supplied.
	w = a.request("POST", "/api/v1/use_card", "", map[string]any{"api_key": key.APIKey, "card_key": card.CardKey, "device_id": "d"})
	if w.Code != 200 {
		t.Fatalf("body api key rejected, got %d %s", w.Code, w.Body.String())
	}
	var second model.Card
	a.core.DB.Where("id <> ?", card.ID).Order("id desc").First(&second)
	w = requestWithHeaders(a, "POST", "/api/v1/use_card", "", map[string]string{"X-API-KEY": key.APIKey}, map[string]any{"card_key": second.CardKey, "device_id": "d"})
	if w.Code != 200 {
		t.Fatalf("openapi use=%d %s", w.Code, w.Body.String())
	}
}

func TestOrderWithoutPaymentRejectsNonAdmin(t *testing.T) {
	a := newTestApp(t)
	token := userToken(t, a, "orderuser")
	if err := a.core.DB.Model(&model.Setting{}).Where("name = ?", "payment_enabled").Update("value", "false").Error; err != nil {
		t.Fatalf("disable payment: %v", err)
	}
	var pricing model.CardPricing
	if err := a.core.DB.Where("type = ? AND value = ?", "time", 30).First(&pricing).Error; err != nil {
		t.Fatalf("pricing: %v", err)
	}
	w := a.request("POST", "/api/orders", token, map[string]any{
		"userId": 999999, "username": "attacker", "cardType": "time", "cardSpec": "30", "pricingId": pricing.ID, "quantity": 1,
	})
	if w.Code != 403 {
		t.Fatalf("non-admin free order must be rejected: %d %s", w.Code, w.Body.String())
	}
	var count int64
	a.core.DB.Model(&model.Order{}).Where("user_id = ?", 999999).Count(&count)
	if count != 0 {
		t.Fatalf("body-supplied user id must be ignored, found %d orders", count)
	}
}

func TestUserRefreshRotationRejectsReplay(t *testing.T) {
	a := newTestApp(t)
	userToken(t, a, "refreshuser")
	w := a.request("POST", "/api/auth/user/login", "", map[string]any{"username": "refreshuser", "password": "{{SECRET_2yjs7xiu}}"})
	if w.Code != 200 {
		t.Fatalf("login=%d %s", w.Code, w.Body.String())
	}
	loginData := parseJSON(t, w)["data"].(map[string]any)
	oldRefresh, _ := loginData["refreshToken"].(string)
	if oldRefresh == "" {
		t.Fatalf("missing refresh token: %s", w.Body.String())
	}
	w = a.request("POST", "/api/auth/refresh", "", map[string]any{"refreshToken": oldRefresh})
	if w.Code != 200 {
		t.Fatalf("first refresh=%d %s", w.Code, w.Body.String())
	}
	newRefresh, _ := parseJSON(t, w)["data"].(map[string]any)["refreshToken"].(string)
	if newRefresh == "" || newRefresh == oldRefresh {
		t.Fatalf("refresh token was not rotated: %q", newRefresh)
	}
	w = a.request("POST", "/api/auth/refresh", "", map[string]any{"refreshToken": oldRefresh})
	if w.Code != 401 {
		t.Fatalf("old refresh replay must fail: %d %s", w.Code, w.Body.String())
	}
}

func TestOrderWithoutPaymentCompletes(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	if err := a.core.DB.Model(&model.Setting{}).Where("name = ?", "payment_enabled").Update("value", "false").Error; err != nil {
		t.Fatalf("disable payment: %v", err)
	}
	var pricing model.CardPricing
	if err := a.core.DB.Where("type = ? AND value = ?", "time", 30).First(&pricing).Error; err != nil {
		t.Fatalf("pricing: %v", err)
	}
	w := a.request("POST", "/api/orders", token, map[string]any{
		"userId": 1, "username": "tester", "cardType": "time", "cardSpec": "30", "pricingId": pricing.ID, "quantity": 1,
	})
	if w.Code != 200 {
		t.Fatalf("order=%d %s", w.Code, w.Body.String())
	}
	out := parseJSON(t, w)
	data := out["data"].(map[string]any)
	if data["status"] != "completed" {
		t.Fatalf("payment disabled order should complete: %v", data["status"])
	}
	if data["card_keys"] == "" || data["card_keys"] == nil {
		t.Fatalf("order did not issue cards: %v", data)
	}
}

func TestCompleteOrderUsesServerSnapshot(t *testing.T) {
	a := newTestApp(t)
	enablePaymentSettings(t, a)
	var pricing model.CardPricing
	if err := a.core.DB.Where("type = ? AND value = ?", "time", 30).First(&pricing).Error; err != nil {
		t.Fatalf("pricing: %v", err)
	}
	orderSvc := service.NewOrderService(a.core)
	order, err := orderSvc.CreateOrder(model.CreateOrderRequest{
		UserID: 1, Username: "snapshot-user", PricingID: pricing.ID, Quantity: 1,
	})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	if order.Status != "pending" || order.Duration != 30 {
		t.Fatalf("unexpected order snapshot: status=%s duration=%d", order.Status, order.Duration)
	}
	// A client cannot change the server-side snapshot through card_spec after
	// the order has been persisted.
	if err := a.core.DB.Model(&model.Order{}).Where("id = ?", order.ID).Update("card_spec", "180天").Error; err != nil {
		t.Fatalf("tamper spec: %v", err)
	}
	if err := orderSvc.CompleteOrder(order.OrderNo); err != nil {
		t.Fatalf("complete order: %v", err)
	}
	var card model.Card
	if err := a.core.DB.Where("creator_type = ? AND creator_id = ?", "user", 1).Order("id desc").First(&card).Error; err != nil {
		t.Fatalf("query card: %v", err)
	}
	if card.Duration != 30 {
		t.Fatalf("order used tampered card_spec, got duration=%d", card.Duration)
	}
}

func TestCompleteOrderIsIdempotent(t *testing.T) {
	a := newTestApp(t)
	enablePaymentSettings(t, a)
	var pricing model.CardPricing
	if err := a.core.DB.Where("type = ? AND value = ?", "time", 30).First(&pricing).Error; err != nil {
		t.Fatalf("pricing: %v", err)
	}
	orderSvc := service.NewOrderService(a.core)
	order, err := orderSvc.CreateOrder(model.CreateOrderRequest{
		UserID: 1, Username: "idempotent-user", PricingID: pricing.ID, Quantity: 1,
	})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	fulfilled, err := orderSvc.CompleteOrderWithTradeNo(order.OrderNo, "trade-idempotent-1")
	if err != nil || !fulfilled {
		t.Fatalf("first completion: fulfilled=%v err=%v", fulfilled, err)
	}
	fulfilled, err = orderSvc.CompleteOrderWithTradeNo(order.OrderNo, "trade-idempotent-1")
	if err != nil || fulfilled {
		t.Fatalf("duplicate completion must be idempotent: fulfilled=%v err=%v", fulfilled, err)
	}
	var count int64
	if err := a.core.DB.Model(&model.Card{}).Where("creator_type = ? AND creator_id = ?", "user", 1).Count(&count).Error; err != nil {
		t.Fatalf("count cards: %v", err)
	}
	if count != 1 {
		t.Fatalf("duplicate completion issued extra cards: count=%d", count)
	}
}

func TestLegacyPhpVerifyEndpoint(t *testing.T) {
	a := newTestApp(t)
	var key model.ApiKey
	if err := a.core.DB.First(&key).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	now := time.Now()
	legacyCard := model.Card{
		CardKey: "LEGACYKEY000001", EncryptedKey: util.SHA1Hex("LEGACYKEY000001" + service.LegacyCardSalt),
		Status: 0, CreateTime: &now, Duration: 7, CardType: "time", AllowReverify: 1, EncryptionType: "sha1",
	}
	if err := a.core.DB.Create(&legacyCard).Error; err != nil {
		t.Fatalf("create legacy card: %v", err)
	}
	req := httptest.NewRequest("POST", "/api/verify.php", bytes.NewBufferString(`{"card_key":"LEGACYKEY000001","device_id":"legacy-device"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-KEY", key.APIKey)
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	out := parseJSON(t, w)
	if w.Code != 200 || out["code"].(float64) != 0 || out["message"] != "验证成功" {
		t.Fatalf("legacy verify=%d %s", w.Code, w.Body.String())
	}
	var updated model.Card
	a.core.DB.First(&updated, legacyCard.ID)
	if updated.Status != 1 || updated.DeviceID != "legacy-device" || updated.ExpireTime == nil {
		t.Fatalf("legacy card not activated: %+v", updated)
	}
}

func TestLegacyVerifyFormBodyAndExpiry(t *testing.T) {
	a := newTestApp(t)
	var key model.ApiKey
	if err := a.core.DB.First(&key).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	now := time.Now()
	past := now.Add(-time.Hour)
	expired := model.Card{
		CardKey: "LEGACYEXPIRED01", EncryptedKey: util.SHA1Hex("LEGACYEXPIRED01" + service.LegacyCardSalt),
		Status: 1, CreateTime: &now, UseTime: &now, ExpireTime: &past, DeviceID: "form-device",
		Duration: 7, CardType: "time", AllowReverify: 1, EncryptionType: "sha1",
	}
	if err := a.core.DB.Create(&expired).Error; err != nil {
		t.Fatalf("create expired card: %v", err)
	}
	form := strings.NewReader("card_key=LEGACYEXPIRED01&device_id=form-device")
	req := httptest.NewRequest("POST", "/api/verify.php", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-API-KEY", key.APIKey)
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	out := parseJSON(t, w)
	if w.Code != 403 || out["message"] != "卡密已过期" {
		t.Fatalf("expired legacy form verify=%d %s", w.Code, w.Body.String())
	}
}

func TestLegacyVerifyRejectsOtherApiKeyCard(t *testing.T) {
	a := newTestApp(t)
	var key model.ApiKey
	if err := a.core.DB.First(&key).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	other := model.ApiKey{KeyName: "other", APIKey: "other-secret-key", KeyValue: "other-key-value", Status: 1}
	if err := a.core.DB.Create(&other).Error; err != nil {
		t.Fatalf("create other api key: %v", err)
	}
	now := time.Now()
	// status=1 with an empty device is the legacy "bind without consuming"
	// shortcut that used to return before ownership checks.
	card := model.Card{
		CardKey: "DEDICATED0000001", EncryptedKey: util.SHA1Hex("DEDICATED0000001"),
		Status: 1, UseTime: &now, CreateTime: &now, Duration: 7, CardType: "time",
		AllowReverify: 1, EncryptionType: "sha1", APIKeyID: &other.ID,
	}
	if err := a.core.DB.Create(&card).Error; err != nil {
		t.Fatalf("create card: %v", err)
	}
	req := httptest.NewRequest("POST", "/api/verify.php", bytes.NewBufferString(`{"card_key":"DEDICATED0000001","device_id":"d1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-KEY", key.APIKey)
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "专属") {
		t.Fatalf("cross-api-key card must be rejected: %d %s", w.Code, w.Body.String())
	}
	var stored model.Card
	a.core.DB.First(&stored, card.ID)
	if stored.DeviceID != "" {
		t.Fatalf("rejected request must not bind device: %+v", stored)
	}
}

func TestLegacyVerifyRequiresMachineCodeBeforeBinding(t *testing.T) {
	a := newTestApp(t)
	var key model.ApiKey
	if err := a.core.DB.First(&key).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	if err := a.core.DB.Model(&key).Update("require_machine_code", true).Error; err != nil {
		t.Fatalf("set require machine code: %v", err)
	}
	now := time.Now()
	card := model.Card{
		CardKey: "LEGACYBIND000001", EncryptedKey: util.SHA1Hex("LEGACYBIND000001"),
		Status: 1, UseTime: &now, CreateTime: &now, Duration: 7, CardType: "time",
		AllowReverify: 1, EncryptionType: "sha1", APIKeyID: &key.ID,
	}
	if err := a.core.DB.Create(&card).Error; err != nil {
		t.Fatalf("create card: %v", err)
	}
	req := httptest.NewRequest("POST", "/api/verify.php", bytes.NewBufferString(`{"card_key":"LEGACYBIND000001","device_id":"d1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-KEY", key.APIKey)
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "机器码") {
		t.Fatalf("missing machine code must be rejected before binding: %d %s", w.Code, w.Body.String())
	}
	var stored model.Card
	a.core.DB.First(&stored, card.ID)
	if stored.DeviceID != "" {
		t.Fatalf("rejected request must not bind device: %+v", stored)
	}
}

func TestResetPasswordWithoutEmail(t *testing.T) {
	a := newTestApp(t)
	hash, _ := util.HashPassword("oldpass1")
	user := model.User{Username: "resetuser", Email: "reset@example.com", Password: hash, Status: 1}
	if err := a.core.DB.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	codeHash := util.SHA256Hex(strings.ToLower(strings.TrimSpace(string(user.Email))) + "|reset_password|123456|" + a.core.Cfg.JWTSecret)
	vc := model.VerificationCode{Email: string(user.Email), Code: codeHash, Type: "reset_password", ExpireTime: time.Now().Add(5 * time.Minute), CreateTime: time.Now()}
	if err := a.core.DB.Create(&vc).Error; err != nil {
		t.Fatalf("create code: %v", err)
	}
	w := a.request("POST", "/api/auth/reset-password", "", map[string]any{
		"username": "resetuser", "code": "123456", "password": "newpass1",
	})
	if w.Code != 200 {
		t.Fatalf("reset=%d %s", w.Code, w.Body.String())
	}
	var updated model.User
	a.core.DB.First(&updated, user.ID)
	if !util.VerifyPassword("newpass1", updated.Password) {
		t.Fatalf("password not updated")
	}
}

func TestCustomUseAdvancedCardWithEncryptionEnabled(t *testing.T) {
	a := newTestApp(t)
	cfg := `{"params":[{"key":"card_key","type":"variable","value":"card_key"}],"response":[{"key":"code","type":"variable","value":"status_code"}],"statusCodes":[{"key":"success","value":"200"}]}`
	key := model.ApiKey{
		KeyName: "custom", APIKey: util.NewUUIDCompact(), KeyValue: util.NewUUID(), Name: "API Key",
		Status: 1, EnableCardEncryption: true, WebhookConfig: cfg,
	}
	if err := a.core.DB.Create(&key).Error; err != nil {
		t.Fatalf("create api key: %v", err)
	}
	cards, err := service.NewCardService(a.core).CreateCards(model.CreateCardsRequest{
		Count: 1, CardType: "count", TotalCount: 2, EncryptionType: "advanced",
		AllowReverify: 1, AllowReverifySet: true, APIKeyID: &key.ID,
	}, "admin", 2, "admin")
	if err != nil || len(cards) != 1 {
		t.Fatalf("create advanced card: %v", err)
	}
	req := httptest.NewRequest("GET", "/api/custom/"+key.APIKey+"/use?card_key="+url.QueryEscape(cards[0].CardKey), nil)
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	out := parseJSON(t, w)
	if w.Code != 200 || out["code"].(float64) != 200 {
		t.Fatalf("custom advanced use=%d %s", w.Code, w.Body.String())
	}
}

func TestSettingsSaveAcceptsMixedTypes(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	w := a.request("POST", "/api/settings/save", token, map[string]any{
		"site_url": "http://localhost:5173", "autoBackup": true, "backupRetention": 8,
		"payment_enabled": false, "site_title": "测试站点",
	})
	if w.Code != 200 {
		t.Fatalf("save settings=%d %s", w.Code, w.Body.String())
	}
	var setting model.Setting
	if err := a.core.DB.Where("name = ?", "backupRetention").First(&setting).Error; err != nil || setting.Value != "8" {
		t.Fatalf("setting not saved: %+v err=%v", setting, err)
	}
}
