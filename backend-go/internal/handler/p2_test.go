package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/service"
	"xxgkami/backend/internal/util"
)

func requestWithHeaders(a *testApp, method, path, token string, headers map[string]string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func enablePaymentSettings(t *testing.T, a *testApp) {
	t.Helper()
	values := map[string]string{
		"payment_enabled": "true",
		"epay_api_url":    "https://pay.example.com",
		"epay_pid":        "1001",
		"epay_key":        "test-epay-key",
	}
	for name, value := range values {
		if err := a.core.DB.Model(&model.Setting{}).Where("name = ?", name).Update("value", value).Error; err != nil {
			t.Fatalf("set setting %s: %v", name, err)
		}
	}
}

func TestAdminUpdateCardValidationAndAdvancedStatusSync(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	w := a.request("POST", "/api/cards/admin/create", token, map[string]any{
		"count": 1, "card_type": "count", "total_count": 5,
	})
	if w.Code != 200 {
		t.Fatalf("create card=%d %s", w.Code, w.Body.String())
	}
	var card model.Card
	if err := a.core.DB.Order("id desc").First(&card).Error; err != nil {
		t.Fatalf("load card: %v", err)
	}
	invalid := []map[string]any{
		{"duration": 10},
		{"remaining_count": 6},
		{"total_count": 0},
	}
	for _, body := range invalid {
		w := a.request("PUT", "/api/cards/admin/"+uintString(card.ID), token, body)
		if w.Code != 400 {
			t.Fatalf("invalid update %v accepted: %d %s", body, w.Code, w.Body.String())
		}
	}
	w = a.request("PUT", "/api/cards/admin/"+uintString(card.ID), token, map[string]any{"remaining_count": 3})
	if w.Code != 200 {
		t.Fatalf("valid update=%d %s", w.Code, w.Body.String())
	}
	var updated model.Card
	a.core.DB.First(&updated, card.ID)
	if updated.RemainingCount != 3 {
		t.Fatalf("remaining count = %d, want 3", updated.RemainingCount)
	}

	advCards, err := service.NewCardService(a.core).CreateCards(model.CreateCardsRequest{
		Count: 1, CardType: "count", TotalCount: 5, EncryptionType: "advanced",
		AllowReverify: 1, AllowReverifySet: true,
	}, "admin", 1, "admin")
	if err != nil || len(advCards) != 1 {
		t.Fatalf("create advanced card: %v", err)
	}
	adv := advCards[0]
	w = a.request("PUT", "/api/cards/admin/"+uintString(adv.ID), token, map[string]any{"remaining_count": 2})
	if w.Code != 200 {
		t.Fatalf("advanced update=%d %s", w.Code, w.Body.String())
	}
	var status model.CardStatus
	if err := a.core.DB.Where("card_hash = ?", adv.EncryptedKey).First(&status).Error; err != nil {
		t.Fatalf("load advanced status: %v", err)
	}
	if status.RemainCount != 2 || status.TotalCount != 5 || status.IsValid != 1 {
		t.Fatalf("unexpected advanced status: %+v", status)
	}
	if err := a.core.DB.Model(&model.Card{}).Where("id = ?", adv.ID).Update("status", 2).Error; err != nil {
		t.Fatalf("pause advanced card: %v", err)
	}
	w = a.request("PUT", "/api/cards/admin/"+uintString(adv.ID), token, map[string]any{"machine_code": "abc"})
	if w.Code != 200 {
		t.Fatalf("advanced status sync update=%d %s", w.Code, w.Body.String())
	}
	a.core.DB.Where("card_hash = ?", adv.EncryptedKey).First(&status)
	if status.IsValid != 0 {
		t.Fatalf("advanced CardStatus.is_valid = %d, want 0 after pause", status.IsValid)
	}
}

func TestApiKeyListMasksSecretsAndSessionsOmitCredentials(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	w := a.request("POST", "/api/admin/apikeys", token, map[string]any{"name": "mask-test"})
	if w.Code != 200 {
		t.Fatalf("create api key=%d %s", w.Code, w.Body.String())
	}
	var created model.ApiKey
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created key: %v", err)
	}
	if created.APIKey == "" || created.KeyValue == "" {
		t.Fatalf("create response must return the full key once: %s", w.Body.String())
	}
	w = a.request("GET", "/api/admin/apikeys", token, nil)
	if w.Code != 200 {
		t.Fatalf("list api keys=%d %s", w.Code, w.Body.String())
	}
	var keys []model.ApiKey
	if err := json.Unmarshal(w.Body.Bytes(), &keys); err != nil {
		t.Fatalf("decode api keys: %v", err)
	}
	found := false
	for _, key := range keys {
		if key.ID != created.ID {
			continue
		}
		found = true
		if key.APIKey == created.APIKey || !strings.Contains(key.APIKey, "****") {
			t.Fatalf("api key not masked: %q", key.APIKey)
		}
		if key.KeyValue == created.KeyValue || !strings.Contains(key.KeyValue, "****") {
			t.Fatalf("key value not masked: %q", key.KeyValue)
		}
	}
	if !found {
		t.Fatalf("created key missing from list")
	}
	w = a.request("GET", "/api/admin/sessions", token, nil)
	if w.Code != 200 {
		t.Fatalf("sessions=%d %s", w.Code, w.Body.String())
	}
	out := parseJSON(t, w)
	data, _ := out["data"].([]any)
	for _, raw := range data {
		row, _ := raw.(map[string]any)
		for _, forbidden := range []string{"sessionToken", "refreshTokenHash", "session_token", "refresh_token"} {
			if _, ok := row[forbidden]; ok {
				t.Fatalf("session response leaked %s: %s", forbidden, w.Body.String())
			}
		}
	}
}

func TestOnlineEndpointsIgnoreBodyIdentityAndMaskList(t *testing.T) {
	a := newTestApp(t)
	w := a.request("POST", "/api/online/login", "", map[string]any{"userId": 999999, "username": "admin", "nickname": "x"})
	if w.Code != 200 {
		t.Fatalf("online login=%d %s", w.Code, w.Body.String())
	}
	w = a.request("GET", "/api/online/list", "", nil)
	if w.Code != 200 {
		t.Fatalf("online list=%d %s", w.Code, w.Body.String())
	}
	out := parseJSON(t, w)
	data, _ := out["data"].(map[string]any)
	users, _ := data["onlineUsers"].([]any)
	if len(users) == 0 {
		t.Fatalf("online user missing")
	}
	for _, raw := range users {
		row, _ := raw.(map[string]any)
		if int(row["userId"].(float64)) == 999999 {
			t.Fatalf("body-supplied user id was trusted: %s", w.Body.String())
		}
		if row["username"] == "admin" {
			t.Fatalf("body-supplied username was trusted: %s", w.Body.String())
		}
	}
}

func TestWeChatLoginDisabledByDefault(t *testing.T) {
	a := newTestApp(t)
	w := a.request("POST", "/api/wechat/login", "", map[string]any{"code": "test-code"})
	if w.Code != 403 {
		t.Fatalf("wechat login with switch off=%d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "微信登录未启用") {
		t.Fatalf("unexpected message: %s", w.Body.String())
	}
}

func TestPaymentDisabledUnlessFullyConfigured(t *testing.T) {
	a := newTestApp(t)
	if service.NewPaymentService(a.core).IsEnabled() {
		t.Fatalf("payment must be disabled on a fresh install without epay_key")
	}
	if err := a.core.DB.Model(&model.Setting{}).Where("name = ?", "payment_enabled").Update("value", "true").Error; err != nil {
		t.Fatalf("enable flag: %v", err)
	}
	if service.NewPaymentService(a.core).IsEnabled() {
		t.Fatalf("payment must stay disabled while epay_key is empty")
	}
}

func TestNullableEmailAllowsMultipleUsersWithoutEmail(t *testing.T) {
	a := newTestApp(t)
	hash, err := util.HashPassword("{{SECRET_2yjs7xiu}}")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	for _, username := range []string{"no-mail-1", "no-mail-2"} {
		if err := a.core.DB.Create(&model.User{Username: username, Password: hash, Status: 1}).Error; err != nil {
			t.Fatalf("create %s: %v", username, err)
		}
	}
	var email sql.NullString
	if err := a.core.DB.Raw("SELECT email FROM users WHERE username = ?", "no-mail-1").Scan(&email).Error; err != nil {
		t.Fatalf("query email: %v", err)
	}
	if email.Valid {
		t.Fatalf("empty email stored as %q, want SQL NULL", email.String)
	}
}

func TestDeleteUserCascadesCardsAndPendingOrders(t *testing.T) {
	a := newTestApp(t)
	userToken(t, a, "cascade-user")
	var user model.User
	if err := a.core.DB.Where("username = ?", "cascade-user").First(&user).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	cards, err := service.NewCardService(a.core).CreateCards(model.CreateCardsRequest{
		Count: 1, CardType: "count", TotalCount: 3,
	}, "user", user.ID, user.Username)
	if err != nil || len(cards) != 1 {
		t.Fatalf("create card: %v", err)
	}
	order := model.Order{OrderNo: "ORDCASCADE0000000000000000000001", UserID: user.ID, Username: user.Username, Status: "pending", Quantity: 1}
	if err := a.core.DB.Create(&order).Error; err != nil {
		t.Fatalf("create order: %v", err)
	}
	w := a.request("DELETE", "/api/admin/users/"+uintString(user.ID), adminToken(t, a), nil)
	if w.Code != 200 {
		t.Fatalf("delete user=%d %s", w.Code, w.Body.String())
	}
	var card model.Card
	a.core.DB.First(&card, cards[0].ID)
	if card.Status != 2 {
		t.Fatalf("card status = %d, want disabled 2", card.Status)
	}
	var kept model.Order
	if err := a.core.DB.First(&kept, order.ID).Error; err != nil {
		t.Fatalf("order should be retained for audit: %v", err)
	}
	if kept.Status != "cancelled" {
		t.Fatalf("pending order status = %q, want cancelled", kept.Status)
	}
}

func TestDeleteCardRemovesOrderReference(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	w := a.request("POST", "/api/cards/admin/create", token, map[string]any{"count": 1, "card_type": "count", "total_count": 1})
	if w.Code != 200 {
		t.Fatalf("create card=%d", w.Code)
	}
	var card model.Card
	a.core.DB.Order("id desc").First(&card)
	order := model.Order{OrderNo: "ORDCARDDELETE0000000000000000001", CardKeys: card.CardKey, Status: "completed", Quantity: 1}
	if err := a.core.DB.Create(&order).Error; err != nil {
		t.Fatalf("create order: %v", err)
	}
	w = a.request("DELETE", "/api/cards/"+uintString(card.ID), token, nil)
	if w.Code != 200 {
		t.Fatalf("delete card=%d %s", w.Code, w.Body.String())
	}
	var kept model.Order
	if err := a.core.DB.First(&kept, order.ID).Error; err != nil {
		t.Fatalf("order should remain: %v", err)
	}
	if strings.Contains(kept.CardKeys, card.CardKey) {
		t.Fatalf("deleted card still referenced by order: %q", kept.CardKeys)
	}
}

func TestUploadAvatarValidatesMagicAndRemovesOldFile(t *testing.T) {
	a := newTestApp(t)
	token := userToken(t, a, "avatar-user")
	upload := func(filename string, data []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatalf("multipart: %v", err)
		}
		_, _ = part.Write(data)
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/api/user/avatar", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		a.router.ServeHTTP(w, req)
		return w
	}
	pngBytes := func() []byte {
		img := image.NewRGBA(image.Rect(0, 0, 2, 2))
		img.Set(0, 0, color.RGBA{R: 1, G: 2, B: 3, A: 255})
		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		return buf.Bytes()
	}
	if w := upload("evil.png", []byte("not an image")); w.Code != 400 {
		t.Fatalf("forged image accepted: %d %s", w.Code, w.Body.String())
	}
	w := upload("avatar.png", pngBytes())
	if w.Code != 200 {
		t.Fatalf("upload avatar=%d %s", w.Code, w.Body.String())
	}
	out := parseJSON(t, w)
	firstURL, _ := out["url"].(string)
	if firstURL == "" {
		t.Fatalf("missing avatar url: %s", w.Body.String())
	}
	firstPath := filepath.Join(a.core.Cfg.UploadDir, strings.TrimPrefix(firstURL, "/uploads/"))
	if _, err := os.Stat(firstPath); err != nil {
		t.Fatalf("uploaded file missing: %v", err)
	}
	w = upload("avatar2.png", pngBytes())
	if w.Code != 200 {
		t.Fatalf("second upload=%d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(firstPath); !os.IsNotExist(err) {
		t.Fatalf("old avatar was not removed")
	}
}

func TestPluginCreateRejectsInternalURL(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	w := a.request("POST", "/api/plugins", token, map[string]any{"name": "bad-plugin", "entryUrl": "http://127.0.0.1:8080/hook"})
	if w.Code != 400 {
		t.Fatalf("internal plugin URL accepted: %d %s", w.Code, w.Body.String())
	}
}

func TestTotpSetupDoesNotPersistPendingSecret(t *testing.T) {
	a := newTestApp(t)
	token := adminToken(t, a)
	w := a.request("POST", "/api/auth/totp/setup", token, nil)
	if w.Code != 200 {
		t.Fatalf("totp setup=%d %s", w.Code, w.Body.String())
	}
	data, _ := parseJSON(t, w)["data"].(map[string]any)
	if data["secret"] == nil || data["secret"] == "" {
		t.Fatalf("setup did not return pending secret: %s", w.Body.String())
	}
	var admin model.Admin
	if err := a.core.DB.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("load admin: %v", err)
	}
	if admin.TotpSecret != "" || admin.TotpEnabled {
		t.Fatalf("pending TOTP secret must not be persisted: %+v", admin)
	}
	w = a.request("POST", "/api/auth/totp/enable", token, map[string]any{"secret": data["secret"], "code": "123"})
	if w.Code != 400 {
		t.Fatalf("invalid TOTP code accepted: %d %s", w.Code, w.Body.String())
	}
	a.core.DB.Where("username = ?", "admin").First(&admin)
	if admin.TotpSecret != "" || admin.TotpEnabled {
		t.Fatalf("invalid TOTP code persisted secret: %+v", admin)
	}
	userTOTP := userToken(t, a, "totp-user")
	w = a.request("POST", "/api/auth/totp/setup", userTOTP, nil)
	if w.Code != 501 {
		t.Fatalf("user TOTP should be unsupported: %d %s", w.Code, w.Body.String())
	}
}

func TestCustomUseDoesNotGuessAPIKeyFromBodyAndMasksCardKey(t *testing.T) {
	a := newTestApp(t)
	cfg := `{"params":[{"key":"card_key","type":"variable","value":"card_key"}],"response":[{"key":"card_key","type":"variable","value":"card_key"},{"key":"success","type":"variable","value":"success"}],"statusCodes":[{"key":"success","value":"200"}]}`
	key := model.ApiKey{KeyName: "custom-mask", APIKey: util.NewUUIDCompact(), KeyValue: util.NewUUID(), Name: "API Key", Status: 1, WebhookConfig: cfg}
	if err := a.core.DB.Create(&key).Error; err != nil {
		t.Fatalf("create api key: %v", err)
	}
	cards, err := service.NewCardService(a.core).CreateCards(model.CreateCardsRequest{Count: 1, CardType: "count", TotalCount: 1}, "admin", 1, "admin")
	if err != nil || len(cards) != 1 {
		t.Fatalf("create card: %v", err)
	}
	body := map[string]any{"card_key": cards[0].CardKey, "api_key": key.APIKey}
	w := a.request("POST", "/api/custom/use", "", body)
	out := parseJSON(t, w)
	if out["success"] != false {
		t.Fatalf("custom use guessed api key from body: %s", w.Body.String())
	}
	w = requestWithHeaders(a, "POST", "/api/custom/use", "", map[string]string{"X-API-KEY": key.APIKey}, map[string]any{"card_key": cards[0].CardKey})
	out = parseJSON(t, w)
	got, _ := out["card_key"].(string)
	if got == "" || got == cards[0].CardKey || !strings.Contains(got, "****") {
		t.Fatalf("custom response did not mask card key: %s", w.Body.String())
	}
}

func TestOpenAPIDocumentedAPIKeyAndOmitsSecrets(t *testing.T) {
	a := newTestApp(t)
	key := model.ApiKey{KeyName: "documented-key", APIKey: util.NewUUIDCompact(), KeyValue: util.NewUUID(), Name: "API Key", Status: 1}
	if err := a.core.DB.Create(&key).Error; err != nil {
		t.Fatalf("create api key: %v", err)
	}
	cards, err := service.NewCardService(a.core).CreateCards(model.CreateCardsRequest{Count: 2, CardType: "count", TotalCount: 1}, "admin", 1, "admin")
	if err != nil || len(cards) != 2 {
		t.Fatalf("create cards: %v", err)
	}
	w := a.request("POST", "/api/v1/use_card", "", map[string]any{"api_key": key.APIKey, "card_key": cards[0].CardKey})
	if w.Code != 200 {
		t.Fatalf("documented body api_key rejected: %d %s", w.Code, w.Body.String())
	}
	w = requestWithHeaders(a, "POST", "/api/v1/use_card", "", map[string]string{"X-API-KEY": key.APIKey}, map[string]any{"card_key": cards[1].CardKey})
	if w.Code != 200 {
		t.Fatalf("header api key failed: %d %s", w.Code, w.Body.String())
	}
	out := parseJSON(t, w)
	data, _ := out["data"].(map[string]any)
	for _, forbidden := range []string{"card_key", "encrypted_key", "device_id"} {
		if _, ok := data[forbidden]; ok {
			t.Fatalf("openapi response leaked %s: %s", forbidden, w.Body.String())
		}
	}
}

func TestCompleteOrderFixturesEnablePayment(t *testing.T) {
	// Keep the existing completion tests deterministic after the secure default
	// switched payment_enabled to false on fresh installs.
	a := newTestApp(t)
	enablePaymentSettings(t, a)
	if !service.NewPaymentService(a.core).IsEnabled() {
		t.Fatalf("payment test fixture did not become enabled")
	}
}

func uintString(v uint) string {
	return strconv.FormatUint(uint64(v), 10)
}

func TestOrderAndAdvancedBatchLimits(t *testing.T) {
	a := newTestApp(t)
	enablePaymentSettings(t, a)
	userTokenValue := userToken(t, a, "limit-user")
	var pricing model.CardPricing
	if err := a.core.DB.Where("type = ? AND value = ?", "time", 30).First(&pricing).Error; err != nil {
		t.Fatalf("pricing: %v", err)
	}
	w := a.request("POST", "/api/orders", userTokenValue, map[string]any{
		"cardType": "time", "cardSpec": "30", "pricingId": pricing.ID, "quantity": 6,
	})
	if w.Code != 400 {
		t.Fatalf("public order quantity 6 accepted: %d %s", w.Code, w.Body.String())
	}
	admin := adminToken(t, a)
	w = a.request("POST", "/api/orders", admin, map[string]any{
		"cardType": "time", "cardSpec": "30", "pricingId": pricing.ID, "quantity": 101,
	})
	if w.Code != 400 {
		t.Fatalf("admin order quantity 101 accepted: %d %s", w.Code, w.Body.String())
	}
	w = a.request("POST", "/api/cards/admin/create", admin, map[string]any{
		"count": 101, "card_type": "count", "total_count": 1, "encryption_type": "advanced",
	})
	if w.Code != 400 {
		t.Fatalf("advanced batch 101 accepted: %d %s", w.Code, w.Body.String())
	}
}

func TestPublicCardQueryMasksMachineAndUnbindOwnership(t *testing.T) {
	a := newTestApp(t)
	token := userToken(t, a, "unbind-owner")
	var user model.User
	if err := a.core.DB.Where("username = ?", "unbind-owner").First(&user).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	cards, err := service.NewCardService(a.core).CreateCards(model.CreateCardsRequest{
		Count: 1, CardType: "count", TotalCount: 2, AllowSelfUnbind: true,
	}, "user", user.ID, user.Username)
	if err != nil || len(cards) != 1 {
		t.Fatalf("create card: %v", err)
	}
	card := cards[0]
	if err := a.core.DB.Model(&model.Card{}).Where("id = ?", card.ID).Updates(map[string]any{
		"status": 1, "machine_code": "MACHINE-SECRET-123456", "device_id": "DEVICE-SECRET-654321",
	}).Error; err != nil {
		t.Fatalf("bind machine: %v", err)
	}
	w := a.request("GET", "/api/public/cards/query?card_key="+url.QueryEscape(card.CardKey), "", nil)
	if w.Code != 200 {
		t.Fatalf("query card=%d %s", w.Code, w.Body.String())
	}
	data, _ := parseJSON(t, w)["data"].(map[string]any)
	for _, field := range []string{"machine_code", "device_id"} {
		value, _ := data[field].(string)
		if value == "" || !strings.Contains(value, "****") {
			t.Fatalf("%s not masked: %q (%s)", field, value, w.Body.String())
		}
	}
	w = a.request("POST", "/api/public/cards/machine-bind/unbind", "", map[string]any{"card_key": card.CardKey})
	if w.Code != 403 {
		t.Fatalf("anonymous unbind of user card=%d %s", w.Code, w.Body.String())
	}
	w = a.request("POST", "/api/public/cards/machine-bind/unbind", token, map[string]any{"card_key": card.CardKey})
	if w.Code != 200 {
		t.Fatalf("owner unbind=%d %s", w.Code, w.Body.String())
	}
	var unbound model.Card
	a.core.DB.First(&unbound, card.ID)
	if unbound.MachineCode != "" || unbound.DeviceID != "" {
		t.Fatalf("card still bound after unbind: %+v", unbound)
	}
}
